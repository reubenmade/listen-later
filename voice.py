"""Voice notes from the e-reader: audio comes up in chunks while the owner is
speaking, and one call at the end turns it into text.

The reader has no audio hardware of its own; it relays what a Bluetooth
microphone sends, untouched, because decoding and recognising speech is the
server's job (the reader's processor is small). So the upload is a raw stream
in whichever format the capture path produced:

    btcvsd   32-byte records from the reader's Bluetooth voice driver: 30 bytes
             of air payload + a little-endian u16 "valid" flag. The payload is
             either mSBC (16 kHz; 60-byte frames: 2-byte H2 header, 57-byte
             frame starting 0xAD, pad) or the CVSD bitstream (8 kHz).
    pcm16k   signed 16-bit little-endian mono at 16 kHz (a USB microphone).

    POST /api/kobo/voice/<sid>/chunk?seq=N      body = raw bytes; any order,
                                                re-sending a seq overwrites it
    POST /api/kobo/voice/<sid>/finish           {"format": "btcvsd"|"pcm16k",
                                                 "prompt": "optional context"}
                                                -> {"text", "seconds", ...}

<sid> is chosen by the reader (hex). Chunks land on disk, so it does not
matter which web worker receives them. The model is loaded when the first
chunk of a session arrives, so it is usually warm by the time finish is called.
"""

import json
import logging
import os
import re
import shutil
import subprocess
import threading
import time
import wave
from pathlib import Path

from flask import Blueprint, jsonify, request

from config import Config

logger = logging.getLogger(__name__)
bp = Blueprint('voice', __name__)

MODEL = os.environ.get('VOICE_WHISPER_MODEL', 'small')
KEEP_DAYS = 7                 # recordings are kept this long, for debugging
MAX_SESSION_BYTES = 40 << 20  # about an hour of Bluetooth voice
_SID = re.compile(r'^[0-9a-f]{8,40}$')

_model = None
_model_lock = threading.Lock()


def _root():
    base = Path(os.path.dirname(os.path.abspath(Config.DATABASE_PATH)) or '.')
    return base / 'voice'


def _load_model():
    """Whisper, loaded once per web worker. Returns None if unavailable."""
    global _model
    with _model_lock:
        if _model is None:
            try:
                from faster_whisper import WhisperModel
                model_dir = Path(Config.WHISPER_MODEL_DIR)
                model_dir.mkdir(parents=True, exist_ok=True)
                logger.info(f"voice: loading Whisper '{MODEL}' (first use may download it)")
                _model = WhisperModel(MODEL, device='cpu', compute_type='int8', download_root=str(model_dir))
                logger.info('voice: Whisper ready')
            except Exception as e:
                logger.error(f'voice: no speech model: {e}')
                return None
        return _model


def _warm():
    if _model is None:
        threading.Thread(target=_load_model, daemon=True).start()


# ------------------------------------------------------------------ decoding

MSBC_FRAME = 57
SAMPLES_PER_FRAME = 120  # 7.5 ms at 16 kHz


def split_btcvsd(raw):
    """Driver records -> (air payload, records, records flagged lost)."""
    out, lost, n = bytearray(), 0, 0
    for i in range(0, len(raw) - 31, 32):
        out += raw[i:i + 30]
        n += 1
        if not (raw[i + 30] | raw[i + 31] << 8):
            lost += 1
    return bytes(out), n, lost


def msbc_frames(stream):
    """Find the mSBC frames in an air payload. Returns [(position, frame)]."""
    frames, i, n = [], 0, len(stream)
    while i + 2 + MSBC_FRAME <= n:
        if stream[i] == 0x01 and (stream[i + 1] & 0x0f) == 0x08 and stream[i + 2] == 0xad:
            frames.append((i, stream[i + 2:i + 2 + MSBC_FRAME]))
            i += 60
        else:
            i += 1
    return frames


def _ffmpeg(args, data):
    p = subprocess.run(['ffmpeg', '-hide_banner', '-loglevel', 'error', *args],
                       input=data, capture_output=True, timeout=120)
    if p.returncode != 0:
        raise RuntimeError('ffmpeg: ' + p.stderr.decode('utf-8', 'replace')[-300:])
    return p.stdout


def decode_btcvsd(raw):
    """-> (16 kHz mono S16LE PCM, info dict)."""
    stream, records, lost = split_btcvsd(raw)
    info = {'records': records, 'lost_records': lost}
    frames = msbc_frames(stream)
    if len(frames) * 60 >= len(stream) // 4:  # wideband: most of it parses as mSBC
        info['codec'] = 'msbc'
        info['frames'] = len(frames)
        # Decode each unbroken run on its own and put silence where frames are
        # missing, so the timing of the speech is kept.
        pcm, run, prev, gaps = bytearray(), bytearray(), None, 0
        def flush():
            if run:
                pcm.extend(_ffmpeg(['-f', 'sbc', '-i', 'pipe:0', '-f', 's16le', '-ar', '16000', '-ac', '1', 'pipe:1'],
                                   bytes(run)))
                run.clear()
        for pos, frame in frames:
            if prev is not None and pos - prev > 60:
                missing = min((pos - prev) // 60 - 1, 400)  # cap a long dropout at 3 s
                flush()
                pcm.extend(b'\x00\x00' * SAMPLES_PER_FRAME * missing)
                gaps += missing
            run.extend(frame)
            prev = pos
        flush()
        info['lost_frames'] = gaps
        return bytes(pcm), info
    # narrowband: the CVSD bitstream (untested against a real capture so far)
    info['codec'] = 'cvsd'
    return _decode_cvsd(stream), info


def _decode_cvsd(stream):
    """Bluetooth CVSD (1 bit per sample at 64 kHz, MSB first) -> 16 kHz S16LE."""
    # Parameters from the Bluetooth core specification (Vol 2 Part B §9.2).
    step_min, step_max, beta_num, h = 10.0, 1280.0, 1023.0 / 1024.0, 1.0 - 1.0 / 32.0
    acc, step, hist = 0.0, step_min, 0
    out = bytearray()
    k, box = 0, 0.0
    for byte in stream:
        for bit in range(7, -1, -1):
            b = (byte >> bit) & 1
            hist = ((hist << 1) | b) & 0x0f
            step = min(step + step_min, step_max) if hist in (0x0, 0xf) else max(step * beta_num, step_min)
            acc = acc * h + (-step if b else step)
            acc = max(min(acc, 32767.0), -32768.0)
            box += acc
            k += 1
            if k == 4:  # 64 kHz -> 16 kHz by averaging
                v = int(box / 4)
                out += v.to_bytes(2, 'little', signed=True)
                k, box = 0, 0.0
    return bytes(out)


def _write_wav(path, pcm):
    with wave.open(str(path), 'wb') as w:
        w.setnchannels(1)
        w.setsampwidth(2)
        w.setframerate(16000)
        w.writeframes(pcm)


def transcribe(pcm, prompt=''):
    """16 kHz mono S16LE -> text. Raises if no model is available."""
    import numpy as np
    model = _load_model()
    if model is None:
        raise RuntimeError('no speech model on this server')
    audio = np.frombuffer(pcm, dtype=np.int16).astype(np.float32) / 32768.0
    kwargs = {'beam_size': 5, 'vad_filter': True, 'condition_on_previous_text': False}
    if Config.WHISPER_LANGUAGE:
        kwargs['language'] = Config.WHISPER_LANGUAGE
    if prompt:
        kwargs['initial_prompt'] = prompt[:400]
    segments, _ = model.transcribe(audio, **kwargs)
    return ' '.join(s.text.strip() for s in segments if s.text.strip())


# ------------------------------------------------------------------- routes

def _session_dir(sid, create=False):
    if not _SID.match(sid or ''):
        return None
    d = _root() / sid
    if create:
        d.mkdir(parents=True, exist_ok=True)
    return d


def _prune():
    """Drop recordings older than KEEP_DAYS. Cheap; runs on finish."""
    cutoff = time.time() - KEEP_DAYS * 86400
    try:
        for d in _root().iterdir():
            if d.is_dir() and d.stat().st_mtime < cutoff:
                shutil.rmtree(d, ignore_errors=True)
    except FileNotFoundError:
        pass


def init_app(app, require_device):
    @bp.route('/api/kobo/voice/<sid>/chunk', methods=['POST'])
    @require_device
    def chunk(sid):
        d = _session_dir(sid, create=True)
        if d is None:
            return jsonify({'error': 'bad session id'}), 400
        try:
            seq = int(request.args.get('seq', ''))
        except ValueError:
            return jsonify({'error': 'seq missing'}), 400
        if not 0 <= seq < 100000:
            return jsonify({'error': 'seq out of range'}), 400
        data = request.get_data(cache=False)
        have = sum(f.stat().st_size for f in d.glob('*.bin'))
        if have + len(data) > MAX_SESSION_BYTES:
            return jsonify({'error': 'recording too long'}), 413
        tmp = d / f'{seq:05d}.tmp'
        tmp.write_bytes(data)
        tmp.replace(d / f'{seq:05d}.bin')
        _warm()
        return jsonify({'ok': True, 'seq': seq, 'bytes': len(data)})

    @bp.route('/api/kobo/voice/<sid>/finish', methods=['POST'])
    @require_device
    def finish(sid):
        d = _session_dir(sid)
        if d is None or not d.is_dir():
            return jsonify({'error': 'no such recording'}), 404
        body = request.get_json(silent=True) or {}
        fmt = body.get('format') or 'btcvsd'
        raw = b''.join(f.read_bytes() for f in sorted(d.glob('*.bin')))
        t0 = time.time()
        try:
            if fmt == 'pcm16k':
                pcm, info = raw[:len(raw) & ~1], {'codec': 'pcm'}
            elif fmt == 'btcvsd':
                pcm, info = decode_btcvsd(raw)
            else:
                return jsonify({'error': f'unknown format {fmt!r}'}), 400
            _write_wav(d / 'audio.wav', pcm)
            seconds = len(pcm) / 32000
            text = transcribe(pcm, str(body.get('prompt') or '')) if seconds >= 0.3 else ''
        except Exception as e:
            logger.exception(f'voice: {sid} failed')
            return jsonify({'error': str(e)[:300]}), 500
        info.update({'text': text, 'seconds': round(seconds, 2), 'took': round(time.time() - t0, 2), 'model': MODEL})
        (d / 'result.json').write_text(json.dumps(info))
        logger.info(f"voice: {sid}: {seconds:.1f}s of {info.get('codec')} -> {len(text)} chars in {info['took']}s "
                    f"(lost {info.get('lost_frames', 0)} frames)")
        _prune()
        return jsonify(info)

    app.register_blueprint(bp)
