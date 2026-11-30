from pkm.anchoring import resolve, words_of

from conftest import FOXES

BLOCKS = [
    {'t': 'p', 'text': 'The quick brown fox jumps over the lazy dog while the "careful" reader watches.'},
    {'t': 'img', 'text': 'a fox in the snow', 'src': '0'},
    {'t': 'h', 'text': 'Habits', 'level': 2},
    {'t': 'p', 'text': 'Foxes are crepuscular — they hunt at dawn and dusk, and they cache food for well‑known later use.'},
    {'t': 'p', 'text': 'They hunt at dawn again, a second time.'},
]


def test_global_word_indices_skip_figures():
    ws = words_of(BLOCKS)
    assert ws[0] == (0, 0, 'The')
    # block 1 is a figure: no words; "Habits" (block 2) follows the 14 words of block 0
    assert ws[14] == (2, 14, 'Habits')


def test_exact():
    r = resolve(BLOCKS, 'quick brown fox')
    assert r['anchor'] == 'exact' and (r['block'], r['start'], r['end']) == (0, 1, 3)
    assert r['text'] == 'quick brown fox'


def test_exact_ignores_whitespace_differences():
    r = resolve(BLOCKS, 'quick\n  brown   fox')
    assert r['anchor'] == 'exact' and (r['start'], r['end']) == (1, 3)


def test_normalized_quotes_case_and_dashes():
    r = resolve(BLOCKS, 'the “careful” READER')
    assert r['anchor'] == 'normalized' and r['block'] == 0
    assert r['text'] == 'the "careful" reader'
    r = resolve(BLOCKS, 'crepuscular - they hunt')       # em dash in the text, hyphen in the quote
    assert r['anchor'] == 'normalized' and r['block'] == 3
    r = resolve(BLOCKS, 'well-known later use')          # non-breaking hyphen in the text
    assert r['anchor'] == 'normalized' and r['block'] == 3


def test_normalized_punctuation_folded():
    r = resolve(BLOCKS, 'they hunt at dawn and dusk and they cache food')   # comma missing
    assert r['anchor'] == 'normalized' and r['block'] == 3


def test_near_block_picks_the_closer_occurrence():
    assert resolve(BLOCKS, 'hunt at dawn')['matches'] == 2
    assert resolve(BLOCKS, 'hunt at dawn', near_block=4)['block'] == 4
    assert resolve(BLOCKS, 'hunt at dawn', near_block=3)['block'] == 3


def test_block_fallback():
    r = resolve(BLOCKS, 'foxes hunt at dusk and cache their food for later')  # paraphrase
    assert r['anchor'] == 'block' and r['block'] == 3
    words = words_of(BLOCKS)
    ids = [g for b, g, _ in words if b == 3]
    assert (r['start'], r['end']) == (ids[0], ids[-1])


def test_document_fallback():
    r = resolve(BLOCKS, 'entirely unrelated sentence about submarines')
    assert r['anchor'] == 'document' and r['block'] is None and r['start'] is None


def test_note_on_real_document_matches_device_highlight(app_module, agent):
    """The device highlighted words 1-3 of On Foxes as 'quick brown fox'; an
    agent quoting the same words lands on the same range."""
    from pkm import annotations
    _, p = agent
    r = annotations.note_add(p, FOXES, 'Classic pangram.', quote='quick brown fox')
    assert (r['anchor'], r['block'], r['start'], r['end']) == ('exact', 0, 1, 3)
    r = annotations.note_add(p, FOXES, 'On the reader.', quote='the “careful” reader watches')
    assert r['anchor'] == 'normalized' and r['quote_found']
    r = annotations.note_add(p, FOXES, 'General thought.')
    assert r['anchor'] == 'document'
