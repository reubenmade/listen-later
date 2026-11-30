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
                                                -> {"partial": "<rough text so far>", ...}
    POST /api/kobo/voice/<sid>/finish           {"format": "btcvsd"|"pcm16k",
                                                 "prompt": "optional context"}
                                                -> {"text", "seconds", ...}

<sid> is chosen by the reader (hex). Chunks land on disk, so it does not
matter which web worker receives them. The model is loaded when the first
chunk of a session arrives, so it is usually warm by the time finish is called.

Two passes. Whisper costs about the same per call whatever the length (it
works on a 30-second window), and the accurate model takes several seconds a
call on this machine — too slow to run repeatedly. So while the owner is
still speaking a small fast model transcribes what has arrived so far, over
and over, and each chunk's reply carries its latest text ("partial") for the
reader to show as a rough preview. finish then runs the accurate model once
and that is the text that is kept.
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
PARTIAL_MODEL = os.environ.get('VOICE_PARTIAL_MODEL', 'tiny')  # '' turns the live preview off
PARTIAL_MAX_SECONDS = 90      # past this the preview stops growing (each pass redoes all of it)
KEEP_DAYS = 7                 # recordings are kept this long, for debugging
MAX_SESSION_BYTES = 40 << 20  # about an hour of Bluetooth voice
_SID = re.compile(r'^[0-9a-f]{8,40}$')

_models = {}
_model_lock = threading.Lock()


def _root():
    base = Path(os.path.dirname(os.path.abspath(Config.DATABASE_PATH)) or '.')
    return base / 'voice'


def _load_model(name=None):
    """A Whisper model, loaded once per web worker. None if unavailable."""
    name = name or MODEL
    with _model_lock:
        if name not in _models:
            try:
                from faster_whisper import WhisperModel
                model_dir = Path(Config.WHISPER_MODEL_DIR)
                model_dir.mkdir(parents=True, exist_ok=True)
                logger.info(f"voice: loading Whisper '{name}' (first use may download it)")
                _models[name] = WhisperModel(name, device='cpu', compute_type='int8', download_root=str(model_dir))
                logger.info(f"voice: Whisper '{name}' ready")
            except Exception as e:
                logger.error(f'voice: no speech model {name!r}: {e}')
                return None
        return _models[name]


def _warm():
    for name in (PARTIAL_MODEL, MODEL):
        if name and name not in _models:
            threading.Thread(target=_load_model, args=(name,), daemon=True).start()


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


def transcribe(pcm, prompt='', model_name=None, fast=False):
    """16 kHz mono S16LE -> text. Raises if no model is available."""
    import numpy as np
    model = _load_model(model_name)
    if model is None:
        raise RuntimeError('no speech model on this server')
    audio = np.frombuffer(pcm, dtype=np.int16).astype(np.float32) / 32768.0
    kwargs = {'beam_size': 1 if fast else 5, 'vad_filter': True, 'condition_on_previous_text': False}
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


def _decode(raw, fmt):
    if fmt == 'pcm16k':
        return raw[:len(raw) & ~1], {'codec': 'pcm'}
    return decode_btcvsd(raw)


def _partial_pass(d, fmt):
    """Transcribe what a session holds so far with the fast model, again and
    again while chunks keep arriving. One pass at a time per session, whichever
    worker gets there first (a lock file), so the machine is never asked to
    preview the same recording twice at once."""
    lock = d / 'partial.lock'
    try:
        fd = os.open(str(lock), os.O_CREAT | os.O_EXCL | os.O_WRONLY)
        os.close(fd)
    except FileExistsError:
        try:
            if time.time() - lock.stat().st_mtime < 60:
                return
            lock.unlink()  # a worker died mid-pass
        except FileNotFoundError:
            pass
        return
    try:
        done = -1
        while not (d / 'result.json').exists():
            files = sorted(d.glob('*.bin'))
            if len(files) <= done:
                break  # nothing new arrived while the last pass ran
            done = len(files)
            raw = b''.join(f.read_bytes() for f in files)
            t0 = time.time()
            pcm, _ = _decode(raw, fmt)
            seconds = len(pcm) / 32000
            if seconds < 1.0 or seconds > PARTIAL_MAX_SECONDS:
                break
            text = transcribe(pcm, model_name=PARTIAL_MODEL, fast=True)
            tmp = d / 'partial.tmp'
            tmp.write_text(json.dumps({'text': text, 'seconds': round(seconds, 2), 'chunks': done,
                                       'took': round(time.time() - t0, 2)}))
            tmp.replace(d / 'partial.json')
    except Exception:
        logger.exception('voice: preview pass failed')
    finally:
        try:
            lock.unlink()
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
        out = {'ok': True, 'seq': seq, 'bytes': len(data)}
        if PARTIAL_MODEL and request.args.get('partial', '1') != '0':
            fmt = request.args.get('format') or 'btcvsd'
            threading.Thread(target=_partial_pass, args=(d, fmt), daemon=True).start()
            try:
                p = json.loads((d / 'partial.json').read_text())
                out.update({'partial': p.get('text', ''), 'partial_seconds': p.get('seconds'),
                            'partial_took': p.get('took')})
            except (FileNotFoundError, ValueError):
                pass
        return jsonify(out)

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
        model = body.get('model') if body.get('model') in ('tiny', 'base', 'small') else MODEL
        try:
            if fmt not in ('pcm16k', 'btcvsd'):
                return jsonify({'error': f'unknown format {fmt!r}'}), 400
            pcm, info = _decode(raw, fmt)
            _write_wav(d / 'audio.wav', pcm)
            seconds = len(pcm) / 32000
            text = transcribe(pcm, str(body.get('prompt') or ''), model_name=model,
                              fast=bool(body.get('fast'))) if seconds >= 0.3 else ''
        except Exception as e:
            logger.exception(f'voice: {sid} failed')
            return jsonify({'error': str(e)[:300]}), 500
        info.update({'text': text, 'seconds': round(seconds, 2), 'took': round(time.time() - t0, 2), 'model': model})
        if model == MODEL:  # a timing run with another model is not the result
            (d / 'result.json').write_text(json.dumps(info))
        logger.info(f"voice: {sid}: {seconds:.1f}s of {info.get('codec')} -> {len(text)} chars in {info['took']}s "
                    f"(lost {info.get('lost_frames', 0)} frames)")
        _prune()
        return jsonify(info)

    app.register_blueprint(bp)
