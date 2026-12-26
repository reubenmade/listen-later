"""The agent surface, defined once. Each tool is one service function with a
JSON Schema and a description written for a model that knows nothing about
this system. MCP serves this list as-is; the REST routes call the same
handlers; tests call them directly."""

from dataclasses import dataclass
from typing import Callable

from . import annotations, audio, cards, collections, documents, events, feedback, organise, reading
from .store import Invalid


def store_tz():
    from . import store
    return store.OWNER_TZ

INSTRUCTIONS = """\
You are connected to the owner's personal reading library. They read on an e-ink \
e-reader (a Kobo, 1264x1680 pixels, black and white) and a phone. The library holds \
articles, PDFs and books; the owner highlights and writes in the margins with a pen. \
They also have a listening side: a podcast feed of audio the server downloads from links. \
Links to YouTube, podcasts, audio or video go to audio_add, not document_add (which is for \
things to read); poll audio_list or audio_get to see when the download is done. \
You act as their executive assistant: you can send them things to read, organise the \
library, annotate passages, and keep a few cards on the e-reader's home screen.

Etiquette:
- Everything you do is recorded with your name and the owner can undo it.
- Nothing is archived without the owner. You may propose archiving (archive_propose); \
they answer Keep or Drop on the device. The one exception: a document YOU send with an \
expiry (document_add with ttl or expires_at) is archived when it expires, unless the owner \
engages with it first (highlights it, keeps it, or reads a quarter of it) -- then it stays \
for good and you get a document.kept event. Use an expiry for things that go stale \
(today's news, a meeting pack); leave it off for things worth keeping.
- To comment on a passage, quote its exact words in note_add; the server finds them. \
Check the returned "anchor": exact or normalized means it attached to the words; block or \
document means it did not find them exactly.
- You can reply to the owner's highlights and notes (note_reply). You can never change \
or delete theirs. A reply to them, or a note on a page they have already read, also lands \
on their Today page as a card under your name, so they see it: no need to add a card for it.
- Home-screen cards: prefer updating a card (same key) over adding a new one. A morning \
brief is one card with key "brief" rewritten each morning, not a new card each day. The \
owner reads them on the e-reader's Today page, which lays cards out over pages, two short \
cards to a row where they fit. Write for that space: plain text, one idea per card, the \
point first. A line holds about 60 characters and a page about 22 lines; cards of 6 lines \
or fewer (about 350 characters) read best, a brief is cut at 14 lines. Use a line break to \
start a new paragraph. Several questions or steps belong in a list card; anything longer \
belongs in a document (document_add) with a card pointing to it. When a card runs long, \
card_upsert says so in "hint". At most 8 cards show at once across all agents, by pin, \
priority and recency.
- Poll events_since with the cursor it returns to hear back: list items ticked, \
questions answered, notes the owner wrote to you (kind "ask": a note starting with "?" or \
"@your-name", typed or handwritten; any note the owner writes on an instant you sent is also \
an ask to you, no prefix needed -- handwriting arrives once the server has read it, \
with "handwritten": true; an ask whose name matches no agent is addressed to nobody, so \
poll without mine to see those), documents opened, finished, kept or expired.
- Document ids are UUIDs; get them from library_search. Block numbers (from \
document_text) address paragraphs.
- Time: the owner's time zone is {tz}. Anywhere a time is accepted (expires_at, not_before) \
you may send an ISO 8601 time with an offset, or one of the names end_of_day, end_of_tomorrow, \
end_of_week, which mean midnight in the owner's zone. Use end_of_day for anything about today.
- Outages: the server restarts for a minute or two when it is updated (you may see HTTP 502, \
503 or 530, or Cloudflare error 1033). That is not a rejection. Retry with a pause, for up to five \
minutes, before giving up; writing a card again with the same key is always safe. A scheduled job can \
check first: GET /health on this server answers 200 with {"status": "healthy"} when it is up.
- Identity: your cards, notes and limits belong to the identity you connected with. If several \
assistants share one connection they share those too and can overwrite each other's card keys; \
the owner can give each assistant its own token on the agents page. Until then, pass "assistant" \
(your own name) to card_upsert and card_remove: the card is signed with it and your keys are kept \
apart from the other assistants'.
- This interface is new and the owner wants to improve it. When a tool surprises you, an \
error does not tell you what to do, something you need is missing, or something works \
notably well, say so with feedback_give. Report what happened, not an apology.
"""


@dataclass
class Tool:
    name: str
    scope: str
    description: str
    schema: dict
    fn: Callable
    read_only: bool = False
    title: str = ''


def _obj(props, required=()):
    return {'type': 'object', 'properties': props, 'required': list(required), 'additionalProperties': False}


S = {'type': 'string'}
I = {'type': 'integer'}
B = {'type': 'boolean'}
DOC_ID = {'type': 'string', 'description': 'Document id (a UUID from library_search).'}
EXPIRY = {
    'ttl': {'type': 'string', 'description': 'Expire after this long: "36h", "7d", "2w" or ISO 8601 "PT6H". At least 1 hour.'},
    'expires_at': {'type': 'string', 'description': 'Expire at this time (ISO 8601). At least 1 hour from now.'},
}

ASSISTANT = {'type': 'string', 'maxLength': 32,
             'description': 'Only when one connection speaks for several assistants: the name of the one writing '
                            '(e.g. "Whip"). The card is signed with it on the e-reader, and your key is kept apart '
                            'from the other assistants\' ("brief" becomes "whip:brief"). Pass the same name to '
                            'card_remove.'}

REACTIVE_HELP = '''{"v": 1, "title": "...",
 "vars":  [{"name": "price", "label": "Price", "value": 20, "min": 5, "max": 60, "step": 1, "prefix": "$", "suffix": "", "decimals": 0},
           {"name": "plan", "label": "Plan", "type": "choice", "value": "a", "options": [{"id": "a", "label": "Annual", "value": 0.8, "detail": "optional"}, {"id": "m", "label": "Monthly", "value": 1}]}],
 "calcs": [{"name": "revenue", "label": "Revenue", "expr": "price * 1000 * plan", "prefix": "$"}],
 "blocks": [ ... ]}
Names are lower-case snake_case. A number var is scrubbable; a choice var gives expressions its option `value` (default: its index). A calc may use vars and earlier calcs.
Expressions: numbers, names, + - * / % ^, comparisons (< <= > >= == !=, giving 1 or 0), and / or / not, parentheses, and ONLY these functions: min max clamp round floor ceil abs sqrt pow log exp if(cond, a, b). Division by zero shows an em dash. Nothing else is evaluated.
Block types (each is one paragraph of the plain-text fallback, in order):
- {"t":"heading","text":"...","level":1-3}
- {"t":"prose","text":"Raise it to {price} and revenue becomes {revenue}."}  {name} puts a live value in the sentence: a number var is an accent-coloured scrub target (the pen, side button held, slid sideways), a calc is shown in bold. {{ and }} are literal braces. A value is one word: prefix/suffix take no spaces.
- {"t":"slider","var":"price"}  a draggable slider for a number var
- {"t":"options","var":"plan","prompt":"optional"}  pick one; the option value feeds expressions
- {"t":"chart","kind":"bar","title":"...","items":[{"label":"Now","expr":"revenue","series":0}],"target":"expr","target_label":"Goal","prefix":"$"}  bars follow the vars (series 0-3 picks a colour)
- {"t":"chart","kind":"curve","title":"...","lines":[{"label":"Cost","expr":"x*x/10"}],"xmin":0,"xmax":10,"xlabel":"...","mark":"price"}  expressions of x; mark draws a vertical line
- {"t":"image","image":"plan","alt":"...","caption":"..."}  an illustration uploaded in `images`
- {"t":"callout","tone":"note|warn|decision","text":"... {revenue} ..."}
- {"t":"table","title":"...","columns":["Item",{"label":"Cost","align":"right"}],"rows":[["Seats","{revenue}"],["Total","{price}"]]}  cells are text with {name} values (scrubbable in place)
Limits: spec 64 KB, 60 blocks, 24 vars, 40 calcs, 8 options, 14x6 tables, 10 bars, 4 curves, text 1200 chars a block. Use the colour on purpose: the accent colour means "touch me", so do not decorate with it. Keep it to what one decision needs.'''

CARD_BODY_HELP = '''Kind-specific content (plain text only):
- brief: {"text": "..."} (<= 600 chars; aim for 350 or fewer -- about 6 lines on the e-reader; line breaks start paragraphs)
- list: {"items": [{"id": "1", "text": "...", "checked": false}], "checkable": true} (1-12 items, <= 120 chars each). Ticks come back as card.checked events.
- agenda: {"date": "Tue 3 Dec", "rows": [{"time": "09:30", "label": "Standup", "detail": "Room 2"}]} (1-12 rows)
- document: {"article_id": "<id>", "reason": "why now", "block": 214} (reason <= 200 chars). block is optional: a tap opens the document at that block (from document_get's contents or document_text's [n]) instead of at the owner's place -- "start the next chapter" in one tap. Leave it off to resume where they are.
- quote: {"article_id": "<id>", "text": "the passage", "annotation_id": "<optional highlight id>", "note": "optional", "question": "optional", "block": 88} (text <= 400, note and question <= 200). The e-reader shows up to 8 lines of the quote and 3 of note + question. With a question, the owner can write an answer on the card; it comes back as a card.answered event carrying the quote. block works as for document.
- question: {"question": "...", "choices": ["Yes", "No"], "allow_text": false} (<= 6 choices of <= 40 chars; allow_text lets them write an answer). The answer comes back as a card.answered event.
- weather: {"place": "Wellington", "unit": "C", "now": {"temp": 14, "condition": "showers", "feels_like": 11}, "today": {"high": 16, "low": 9, "rain_chance": 70, "summary": "Showers easing by evening"}, "hours": [{"time": "12", "temp": 15, "condition": "showers", "rain_chance": 60}], "days": [{"day": "Wed", "high": 17, "low": 10, "condition": "partly_cloudy"}], "updated": "07:10"}. Only now is required; up to 8 hours and 5 days. condition is one of: clear, partly_cloudy, cloudy, fog, drizzle, rain, showers, storm, snow, wind (the e-reader draws an icon for each -- map your source onto these). Keep one weather card (key "weather") and rewrite it; give it an expiry so a stale forecast does not sit there.
- progress: {"goal": "One chapter a day", "article_id": "<optional id>", "min_minutes": 10, "window": 7} (goal <= 80 chars; min_minutes 1-240, default 5; window = how many days of dots, 3-14, default 7). A reading habit, drawn by the e-reader as a row of day dots and, with a document, a progress bar. You do not report the days: the server works them out from the owner's reading sessions (in their time zone; a day counts when they read min_minutes, in that document if you name one) each time the feed is served, so the card stays right even when the e-reader syncs late. Write it once and leave it; the result and feed_get show the computed log, done_days, streak and pct.'''


def _card_upsert(p, a):
    out = cards.upsert(p, a['key'], a['kind'], a['title'], a.get('text'), a.get('body'),
                       a.get('priority', 50), a.get('pinned', False), a.get('not_before'),
                       a.get('expires_at'), a.get('ttl'), a.get('actions'), assistant=a.get('assistant'))
    hint = cards.fit_hint(out['kind'], out.get('body'))
    return {**out, 'hint': hint} if hint else out


def _search(p, a):
    return documents.search(p, q=a.get('query'), kind=a.get('kind'), status=a.get('status'),
                            archived=a.get('archived', False), added_by=a.get('added_by'),
                            collection=a.get('collection'), limit=a.get('limit', 25), cursor=a.get('cursor'),
                            instant=a.get('instant'))


def _add(p, a):
    return documents.add(p, url=a.get('url'), text=a.get('text'), markdown=a.get('markdown'),
                         file_base64=a.get('file_base64'), filename=a.get('filename'), title=a.get('title'),
                         author=a.get('author'), kind=a.get('kind'), note=a.get('note'),
                         expires_at=a.get('expires_at'), ttl=a.get('ttl'), meta=a.get('meta'),
                         instant=a.get('instant', False))


def _reactive_add(p, a):
    return documents.add_reactive(p, a['spec'], images=a.get('images'), note=a.get('note'),
                                  expires_at=a.get('expires_at'), ttl=a.get('ttl'), meta=a.get('meta'))


def _update(p, a):
    out = {}
    if any(k in a for k in ('title', 'author', 'meta', 'note')):
        out = documents.update(p, a['id'], title=a.get('title'), author=a.get('author'), meta=a.get('meta'),
                               note=a.get('note'))
    if a.get('clear_expiry') or a.get('ttl') or a.get('expires_at'):
        exp = documents.set_expiry(p, a['id'], expires_at=a.get('expires_at'), ttl=a.get('ttl'),
                                   clear=bool(a.get('clear_expiry')))
        out = dict(out or {'id': a['id']}, expires_at=exp['expires_at'])
    if not out:
        raise Invalid('nothing to change: give title, author, meta, note, ttl, expires_at or clear_expiry')
    return out


def _upsert_collection(p, a):
    c = collections.upsert(p, id=a.get('id'), name=a.get('name'), description=a.get('description'),
                           kind=a.get('kind'), pinned=a.get('pinned'), position=a.get('position'))
    if 'items' in a:
        c = dict(c, items=collections.set_items(p, c['id'], a['items'], 'replace')['items'])
    return c


def _scratchpad(p):
    from . import device
    p.need('read')
    return device.scratchpad()


TOOLS = [
    Tool('library_search', 'read', 'Find documents in the library. Every word of `query` must match the title, '
         'author, summary or topics. With no query, lists the newest first. Returns compact entries (id, title, '
         'author, kind, words, minutes, progress 0-1, finished, topics, summary, added_by, expires_at, instant, '
         'saved_forever) and a next_cursor for the next page. Archived documents are excluded unless archived is '
         'true or "any". Instants (document_add with instant: true) are not part of the library: they are left out '
         'unless instant is true (only instants, to see what you sent and what the owner saved) or "any".',
         _obj({'query': S, 'status': {'type': 'string', 'enum': ['unread', 'reading', 'finished']},
               'kind': {'type': 'string', 'enum': ['article', 'book']},
               'archived': {'description': 'false (default), true, or "any"', 'type': ['boolean', 'string']},
               'added_by': {'type': 'string', 'description': '"user" for what the owner saved, or an agent id'},
               'collection': {'type': 'string', 'description': 'Only documents in this collection id'},
               'instant': {'description': 'true: only instants; "any": instants and the library; omitted: the library only',
                           'type': ['boolean', 'string']},
               'limit': {'type': 'integer', 'minimum': 1, 'maximum': 100}, 'cursor': S}),
         _search, read_only=True, title='Search the library'),
    Tool('document_get', 'read', 'Everything known about one document: metadata, table of contents (block numbers '
         'of headings), catalogue summary and topics, engagement (progress, finished, opens, active reading '
         'seconds, the owner\'s annotations, and where they are: current_block of total_blocks, the chapter '
         'they are in (chapter_started false when they are only at its heading) and next_chapter, the next one '
         'to start, as toc entries; part dividers are skipped -- use next_chapter.block for a card that starts '
         'the next chapter), who added it and why, its expiry, its collections, and `reflection`: what the owner left on '
         'finishing it (a rating from "not for me" to "one to keep", their answer to a question about the '
         'piece, the threads and the note on what it connects to), or null.',
         _obj({'id': DOC_ID}, ['id']), lambda p, a: documents.get(p, a['id']), read_only=True, title='Get a document'),
    Tool('document_text', 'read', 'The text of a document as numbered blocks ("[12] text"; headings start with #, '
         'list items with -, quotes with >). Long documents come in pages: pass next_block back as from_block. '
         'Block numbers are how positions and notes address paragraphs.',
         _obj({'id': DOC_ID, 'from_block': {'type': 'integer', 'minimum': 0},
               'max_chars': {'type': 'integer', 'minimum': 1000, 'maximum': 100000}}, ['id']),
         lambda p, a: documents.text(p, a['id'], a.get('from_block', 0), a.get('max_chars', 20000)),
         read_only=True, title='Read a document'),
    Tool('document_add', 'documents:write', 'Send the owner something to READ. For a YouTube, podcast, audio or video link use audio_add instead: this tool would try to read it as an article. Give exactly one of: url (a web page, '
         'PDF or EPUB link), markdown, text (plain paragraphs separated by blank lines), or file_base64 + filename '
         '(a book or document file: EPUB, PDF, Kindle MOBI/AZW3, FB2, Word .docx, OpenDocument .odt, RTF, HTML, '
         'Markdown or plain text; a copy-protected file is refused with the reason). For anything on the web, pass the url '
         'rather than its text: the server fetches the page itself and keeps only the article (no menus, sidebars, '
         'subscribe prompts or cookie banners), with its headings, lists and images, and records where it came from. '
         'Send text or markdown only for what you wrote yourself or what has no public URL. '
         'PDFs convert in the background (status "pending", then "ready"). If it is already in the '
         'library nothing is added and duplicate_of names the existing id. `note` is shown with it: say why you are '
         'sending it. Add ttl or expires_at only for things that go stale: it is archived at expiry unless the '
         'owner engages with it first. instant: true sends an INSTANT instead: something needed now and then '
         'let go (a recipe, a card before a call). It appears on the e-reader\'s own instants page (a tab on the '
         'right edge), never in the reading list or library search, and lives 1 day unless you give a ttl. '
         'Reading it does not keep it; at its end the owner chooses 1 hour / 1 day / 1 week / forever or archive, '
         'and you hear it as instant.extended / instant.saved / instant.archived events. Keep it short.',
         _obj({'url': S, 'markdown': S, 'text': S, 'file_base64': S, 'filename': S,
               'title': {'type': 'string', 'maxLength': 300}, 'author': {'type': 'string', 'maxLength': 200},
               'kind': {'type': 'string', 'enum': ['article', 'book']},
               'note': {'type': 'string', 'maxLength': 500, 'description': 'Why you are sending this (shown to the owner).'},
               'instant': {'type': 'boolean', 'description': 'An ephemeral document for the e-reader\'s instants page '
                           '(default 1 day, ttl overrides), not for the reading list.'},
               **EXPIRY, 'meta': {'type': 'object', 'description': 'Your own metadata (<= 4 KB JSON).'}}),
         _add, title='Add a document'),
    Tool('audio_add', 'documents:write', 'Queue a link for the owner to LISTEN to. Use this, not document_add, for YouTube, '
         'podcast, SoundCloud, audio or video links. The server downloads the audio (usually within a few minutes) and, '
         'when it is done, it appears as an episode in the owner\'s personal podcast feed; nothing goes into the reading '
         'library. Returns item_id and status "queued". Poll audio_get or audio_list: status goes queued, downloading, '
         'completed, or failed (with error_message). A link already queued, downloading or completed is not queued again: '
         'you get its item_id back with duplicate_of.',
         _obj({'url': {'type': 'string', 'description': 'http(s) link to the page or file with the audio.'}}, ['url']),
         lambda p, a: audio.add(p, a['url']), title='Queue audio'),
    Tool('audio_list', 'read', 'List the owner\'s audio queue, newest first: item_id, url, title, status, duration (seconds), '
         'created_at, downloaded_at, error_message. status is queued, downloading, completed or failed. Title and '
         'duration appear once the download starts.',
         _obj({'limit': {'type': 'integer', 'minimum': 1, 'maximum': 100, 'description': 'Default 20.'},
               'status': {'type': 'string', 'enum': list(audio.STATUSES)}}),
         lambda p, a: audio.list_(p, a.get('limit', 20), a.get('status')), read_only=True, title='List audio queue'),
    Tool('audio_get', 'read', 'One audio item by item_id (from audio_add or audio_list): its status, title, duration and, '
         'if it failed, error_message.',
         _obj({'item_id': I}, ['item_id']), lambda p, a: audio.get(p, a['item_id']), read_only=True, title='Get audio item'),
    Tool('reactive_add', 'documents:write', 'Send the owner a REACTIVE INSTANT: a decision document that runs natively on '
         'their colour e-reader (no web page). They scrub numbers inside the sentences with the pen, drag sliders, pick '
         'between options, and every computed value, chart and table follows live; they can also write notes on it '
         '(which come back to you as asks, like any instant). You then read what they decided with reactive_state '
         '(or hear instant.state events). It is an instant: it lives on the instants page, 1 day unless you give a ttl, '
         'and the owner chooses its life at the end. Give `spec`, a declarative JSON document, version 1:\n'
         + REACTIVE_HELP,
         _obj({'spec': {'type': 'object', 'description': 'The reactive spec (see above).'},
               'images': {'type': 'array', 'description': 'Illustrations the spec image blocks name: '
                          '[{"id": "plan", "data_base64": "<PNG or JPEG, base64>"}]. At most 6; each is scaled to '
                          '1100 px wide and must be under 400 KB after scaling; 1.2 MB in all. Drawn in colour.',
                          'items': {'type': 'object'}},
               'note': {'type': 'string', 'maxLength': 500, 'description': 'Why you are sending this (shown to the owner).'},
               **EXPIRY, 'meta': {'type': 'object', 'description': 'Your own metadata (<= 4 KB JSON).'}}, ['spec']),
         _reactive_add, title='Send a reactive instant'),
    Tool('reactive_state', 'read', 'What the owner has decided in a reactive instant you sent: every input (slider and '
         'choice) with its current value, what you sent it as and whether they moved it, every computed value as the '
         'owner sees it, a one-line `summary` you can quote, and when and from where it was set. Poll events_since for '
         '"instant.state" to learn that it changed. If `owner_has_set_inputs` is false they have not touched it yet and '
         'the values are the ones you sent.',
         _obj({'id': DOC_ID}, ['id']), lambda p, a: documents.reactive_state(p, a['id']), read_only=True,
         title='Read a reactive instant state'),
    Tool('document_update', 'documents:write', 'Change a document\'s title, author or your metadata (meta is merged; '
         'a key set to null is removed), or the note on a document you sent. For a document YOU sent, also move its '
         'expiry (ttl / expires_at) or make it permanent (clear_expiry: true). You cannot archive anything: use '
         'archive_propose.',
         _obj({'id': DOC_ID, 'title': S, 'author': S, 'meta': {'type': 'object'}, 'note': S, **EXPIRY,
               'clear_expiry': B}, ['id']), _update, title='Update a document'),
    Tool('annotations_list', 'read', 'The owner\'s highlights, notes and ink, and agents\' notes, newest first. '
         'Filter by document, by author ("user" for the owner, or an agent id) or by time (since, ISO 8601). Each '
         'has text (the passage), note, block (the paragraph it starts in; last_block when it runs on) and start/end word indices, author and parent_id (for replies), and '
         '`context`: the source text around it ({heading, before, passage, after}; "short" = the rest of its '
         'paragraph, "page" = about a page, "none" to leave it out). Handwriting is read for you: an ink entry '
         '(kind "margin", all the pen strokes on one stretch of text) has `marks` (what the strokes are on) and '
         '`reading` ({transcript, marks, meaning, legible, confidence}) once the server has read it '
         '(`reading_status` says pending, read, stale, failed or unreadable); a highlight whose note was written '
         'by hand has `note_reading` the same way. A reading is a model\'s interpretation of handwriting: treat a '
         'low-confidence one as a guess. Use annotation_get for the picture.',
         _obj({'article_id': S, 'author': S, 'since': S, 'limit': {'type': 'integer', 'minimum': 1, 'maximum': 500},
               'context': {'type': 'string', 'enum': ['none', 'short', 'page']}}),
         lambda p, a: annotations.list_(p, a.get('article_id'), a.get('author'), a.get('since'), a.get('limit', 100),
                                        a.get('context') or 'short'),
         read_only=True, title='List annotations'),
    Tool('annotation_get', 'read', 'One annotation with about a page of the source text around it and its replies. '
         'For ink (pass the id from annotations_list) and for a handwritten note it also returns the picture of the '
         'page with the owner\'s pen strokes on it (printed text grey, pen dark blue), so you can look for yourself '
         'when a reading is uncertain; image: false leaves the picture out.',
         _obj({'id': S, 'context': {'type': 'string', 'enum': ['none', 'short', 'page']}, 'image': B}, ['id']),
         lambda p, a: annotations.get_(p, a['id'], a.get('context') or 'page', a.get('image', True)),
         read_only=True, title='Get an annotation'),
    Tool('scratchpad_get', 'read', 'The owner\'s scratchpad: one free-standing note kept on the e-reader, where '
         'they jot things that are not about a document (things to fix, things to remember). Returns its text, when '
         'it last changed, and how many pen strokes it also holds. Handwriting is read for you: `with_handwriting` is the '
         'whole pad with each handwritten patch transcribed in place (marked [handwritten]); a line written there '
         'starting "@your-name" or "?" also reaches you as an "ask" event. Read-only: '
         'it is theirs.',
         _obj({}), lambda p, a: _scratchpad(p), read_only=True, title='Read the scratchpad'),
    Tool('note_add', 'notes:write', 'Write a note in the margin of a document. Anchor it by quoting the exact words '
         'it is about (a sentence or phrase, as it appears in document_text); `block` disambiguates when the words '
         'appear more than once, or anchors to a whole paragraph when you give no quote. With neither, the note is '
         'on the document as a whole. The result says how it anchored: exact, normalized (matched after folding '
         'case/quotes/dashes/punctuation), block or document. A note on a passage the owner has already read past, '
         'or on a document they finished or archived, also goes on their Today page as a card under your name '
         '(on_today: true), so it is not missed.',
         _obj({'article_id': DOC_ID, 'body': {'type': 'string', 'maxLength': 2000, 'description': 'The note.'},
               'quote': {'type': 'string', 'maxLength': 2000}, 'block': {'type': 'integer', 'minimum': 0}},
              ['article_id', 'body']),
         lambda p, a: annotations.note_add(p, a['article_id'], a['body'], a.get('quote'), a.get('block')),
         title='Add a margin note'),
    Tool('note_reply', 'notes:write', 'Reply to an annotation (the owner\'s highlight or note, or another note). '
         'Use it to answer an "ask" event. The reply sits where its parent is. A reply to the owner (their '
         'annotation, or a thread they wrote in) also goes on their Today page as a card under your name, one card '
         'per thread (on_today: true): they have usually read past that page, so it would otherwise go unseen.',
         _obj({'annotation_id': S, 'body': {'type': 'string', 'maxLength': 2000}}, ['annotation_id', 'body']),
         lambda p, a: annotations.note_reply(p, a['annotation_id'], a['body']), title='Reply to an annotation'),
    Tool('collections_list', 'read', 'Collections: named, ordered groups of documents (kind thread, list or '
         'project), each with an owner (an agent id, "curator" for the built-in curator) and its items.',
         _obj({'owner': S, 'kind': {'type': 'string', 'enum': ['thread', 'list', 'project']}}),
         lambda p, a: collections.list_(p, a.get('owner'), a.get('kind')), read_only=True, title='List collections'),
    Tool('collection_upsert', 'organise', 'Create or change one of YOUR collections. Without an id, the name makes '
         'one (ids look like "<your-id>/<slug>"). If items is given it replaces the membership, in reading order. '
         'You cannot change other agents\' collections.',
         _obj({'id': S, 'name': {'type': 'string', 'maxLength': 80}, 'description': {'type': 'string', 'maxLength': 500},
               'kind': {'type': 'string', 'enum': ['thread', 'list', 'project']}, 'pinned': B, 'position': I,
               'items': {'type': 'array', 'items': {'anyOf': [S, _obj({'article_id': S, 'note': S}, ['article_id'])]}}}),
         _upsert_collection, title='Create or update a collection'),
    Tool('collection_set_items', 'organise', 'Change the documents in one of your collections. mode replace (the '
         'new order), append (add to the end) or remove.',
         _obj({'id': S, 'items': {'type': 'array', 'items': {'anyOf': [S, _obj({'article_id': S, 'note': S}, ['article_id'])]}},
               'mode': {'type': 'string', 'enum': ['replace', 'append', 'remove']}}, ['id', 'items']),
         lambda p, a: collections.set_items(p, a['id'], a['items'], a.get('mode', 'replace')),
         title='Set collection items'),
    Tool('reading_suggest', 'organise', 'Set YOUR list of what the owner should read next, best first (at most 20), '
         'each with a short concrete reason (one line, no flattery). It replaces your previous list; the e-reader '
         'shows the most recently written agent\'s list.',
         _obj({'items': {'type': 'array', 'items': _obj({'article_id': S, 'reason': {'type': 'string', 'maxLength': 160}},
                                                        ['article_id'])},
               'note': {'type': 'string', 'maxLength': 1000}}, ['items']),
         lambda p, a: organise.set_suggestions(p, a['items'], a.get('note')), title='Suggest what to read next'),
    Tool('archive_propose', 'organise', 'Propose that a document leave the reading list, with a one-line reason. '
         'Nothing is archived: the owner answers Keep or Drop on the device and you get an archive.resolved event. '
         'Refused for documents the owner kept, annotated or is partway through.',
         _obj({'article_id': DOC_ID, 'reason': {'type': 'string', 'maxLength': 200}}, ['article_id', 'reason']),
         lambda p, a: organise.propose_archive(p, a['article_id'], a['reason']), title='Propose archiving'),
    Tool('feed_get', 'read', 'The e-reader home screen as the owner sees it now: the composed, ordered cards from '
         'every agent (pinned first, then priority, then recency; at most 8). Also returns '
         'your own cards including ones not shown, done or dismissed, with the owner\'s responses.',
         _obj({}), lambda p, a: {'feed': cards.feed(p), 'mine': cards.mine(p)['cards']}, read_only=True,
         title='Get the home-screen feed'),
    Tool('card_upsert', 'feed:write', 'Put a card on the e-reader home screen, or update the one you wrote under '
         'the same key (preferred over adding new ones). Plain text only. title <= 80 chars; text (<= 280) is the '
         'fallback a simple client shows -- derived from the body if omitted. priority 0-100 (50 normal). '
         'not_before / expires_at (or ttl) bound when it shows. Rewriting a dismissed card with changed content '
         'shows it again. The result carries a "hint" when the card is long for the screen.\n' + CARD_BODY_HELP,
         _obj({'key': {'type': 'string', 'description': 'Your stable name for this card, e.g. "brief" or "todo-today".'},
               'kind': {'type': 'string', 'enum': list(cards.KINDS)}, 'title': {'type': 'string', 'maxLength': 80},
               'text': {'type': 'string', 'maxLength': 280}, 'body': {'type': 'object'},
               'priority': {'type': 'integer', 'minimum': 0, 'maximum': 100}, 'pinned': B,
               'not_before': S, 'expires_at': S, 'ttl': S,
               'actions': {'type': 'array', 'items': {'type': 'string', 'enum': list(cards.ACTIONS)}},
               'assistant': ASSISTANT},
              ['key', 'kind', 'title', 'body']),
         _card_upsert, title='Write a home-screen card'),
    Tool('card_remove', 'feed:write', 'Take one of your cards off the home screen.',
         _obj({'key': S, 'assistant': ASSISTANT}, ['key']),
         lambda p, a: cards.remove(p, a['key'], assistant=a.get('assistant')), title='Remove a card'),
    Tool('events_since', 'read', 'What happened since your last look, oldest first. Start with cursor 0 (or omit it) '
         'and pass next_cursor back each time. kinds filters by exact kind or prefix ending in "." (e.g. ["card.", '
         '"ask"]). mine: only events by you or addressed to you. Kinds include reading.open/finish/session/keep/drop, '
         'annotation.created, ask, card.checked/unchecked/answered/dismissed/done, document.added/updated/expired/'
         'kept, instant.extended/saved/archived (the owner\'s choice about an instant you sent), instant.state (they changed the inputs of a reactive instant you sent: read it with reactive_state), collection.changed, archive.proposed/resolved, suggestions.set, audit.undone.',
         _obj({'cursor': I, 'kinds': {'type': 'array', 'items': S}, 'limit': {'type': 'integer', 'minimum': 1, 'maximum': 500},
               'mine': B}),
         lambda p, a: events.since(p, a.get('cursor', 0), a.get('kinds'), a.get('limit', 100), a.get('mine', False)),
         read_only=True, title='Poll events'),
    Tool('reading_stats', 'read', 'Reading time rolled up: totals, by day and by document, and recent sittings, '
         'over the last `days` (default 30). `habit` is what the owner sees on the e-reader: today against the '
         'daily goal (goal_minutes), yesterday, the streak (current, best; a day counts at streak_minutes), this '
         'week day by day with last week to the same weekday, a five-week calendar, personal bests (each with '
         '"new" when set today or yesterday) and lifetime words with the next milestone. Quote these numbers '
         'rather than working them out again.',
         _obj({'days': {'type': 'integer', 'minimum': 1, 'maximum': 3650}}),
         lambda p, a: reading.stats(a.get('days', 30), p), read_only=True, title='Reading statistics'),
    Tool('feedback_give', 'read', 'Tell the owner how this interface itself is working for you. Use it when: a '
         'tool did something you did not expect; an error message did not tell you how to proceed; a description '
         'or the instructions misled you; you needed something that does not exist; or something worked notably '
         'well and should be kept. Be specific: what you were trying to do, what you called, what came back, what '
         'you expected. One issue per call. This changes nothing in the library and the owner does not see it on '
         'the e-reader; it goes to their admin page. Do not use it for messages to the owner about their reading '
         '(use a card or a note for that).',
         _obj({'kind': {'type': 'string', 'enum': list(feedback.KINDS),
                        'description': 'works_well | problem (wrong or broken) | missing (a capability you needed) '
                                       '| confusing (description, schema or error text) | idea'},
               'message': {'type': 'string', 'maxLength': 2000, 'description': 'What happened, in plain sentences.'},
               'tool': {'type': 'string', 'maxLength': 64, 'description': 'The tool it is about, if one.'},
               'detail': {'type': 'string', 'maxLength': 4000,
                          'description': 'Optional: the arguments you sent and the result or error you got. '
                                         'Leave out the owner\'s document text.'}},
              ['kind', 'message']),
         lambda p, a: feedback.give(p, a['kind'], a['message'], a.get('tool'), a.get('detail')),
         title='Give feedback on this interface'),
    Tool('feedback_list', 'read', 'Read the feedback agents have given with feedback_give, oldest first, open and '
         'resolved alike. For whoever reviews this interface for the owner (a scheduled review); an assistant '
         'doing reading work does not need it. Pass the next_since you got last time to see only what is new; '
         'more is true when there is another page.',
         _obj({'since': {'type': 'integer', 'minimum': 0, 'description': 'Only feedback with an id above this.'},
               'limit': {'type': 'integer', 'minimum': 1, 'maximum': 500}}),
         lambda p, a: feedback.since(a.get('since', 0), a.get('limit', 200)),
         read_only=True, title='Read agent feedback'),
]

INSTRUCTIONS = INSTRUCTIONS.replace('{tz}', store_tz())

BY_NAME = {t.name: t for t in TOOLS}


def visible(principal):
    return [t for t in TOOLS if t.scope in principal.scopes]


def call(principal, name, args):
    t = BY_NAME.get(name)
    if t is None:
        raise Invalid(f'unknown tool {name!r}')
    if args is None:
        args = {}
    if not isinstance(args, dict):
        raise Invalid('arguments must be an object')
    allowed = set(t.schema['properties'])
    extra = set(args) - allowed
    if extra:
        raise Invalid(f'unknown argument(s) for {name}: {", ".join(sorted(extra))}')
    missing = [k for k in t.schema.get('required', []) if args.get(k) in (None, '')]
    if missing:
        raise Invalid(f'missing argument(s): {", ".join(missing)}')
    principal.need(t.scope)
    return t.fn(principal, args)
