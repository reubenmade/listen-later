"""A book's print page breaks reach the device as (block, word) positions."""
import kobo_sync


HTML = ('<h1>Book</h1>'
        '<p>Front matter.</p>'
        '<a data-anchor="c1.html#page_ix"></a>'                      # between paragraphs
        '<p>Chapter one opens here and runs on.</p>'
        '<p>It goes on a while <a data-anchor="c1.html#page2"></a>until a page turns.</p>'
        '<p>A word split by the pa<a data-anchor="c1.html#page3"></a>ge itself.</p>'
        '<p id="p4">A paragraph id is not a page.</p>'
        '<p>Last <span epub:type="pagebreak" title="5"></span>words.</p>')


def test_pages_found_as_block_and_word():
    pages = []
    blocks, _ = kobo_sync.html_to_blocks(HTML, 'Book', pages=pages)
    plain, _ = kobo_sync.html_to_blocks(HTML, 'Book')
    assert blocks == plain                                              # the text never changes
    got = {p['label']: (p['block'], p['word']) for p in pages}
    assert got == {'ix': (1, 0), '2': (2, 5), '3': (3, 5), '5': (5, 1)}
    assert blocks[2]['text'].split()[5] == 'until'
    assert blocks[3]['text'].split()[5] == 'page'                       # a mid-word break starts on that word
    assert '' not in ''.join(b['text'] for b in blocks)


def test_book_download_carries_pages_listing_does_not(app_module, client, device_headers):
    with app_module.app.app_context():
        aid = app_module.db.add_article('Book', HTML, ttl_days=30)['id']
        conn = app_module.db.get_connection()
        conn.execute("UPDATE articles SET kind = 'book' WHERE id = ?", (aid,))
        conn.commit()
        conn.close()
    got = client.get(f'/api/kobo/articles/{aid}', headers=device_headers).get_json()
    assert [p['label'] for p in got['pages']] == ['ix', '2', '3', '5']
    listing = client.get('/api/kobo/sync', headers=device_headers).get_json()
    meta = next(a for a in listing['articles'] if a['id'] == aid)
    assert 'pages' not in meta


def test_articles_have_no_pages(app_module, client, device_headers):
    with app_module.app.app_context():
        aid = app_module.db.add_article('Article', HTML, ttl_days=30)['id']
    got = client.get(f'/api/kobo/articles/{aid}', headers=device_headers).get_json()
    assert 'pages' not in got
