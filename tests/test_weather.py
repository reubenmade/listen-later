import pytest

from conftest import make_agent


def test_weather_card_validates_and_falls_back():
    from pkm import cards
    from pkm.store import Invalid
    tok, p = make_agent('Weatherman', ['read', 'feed:write'])
    c = cards.upsert(p, 'weather', 'weather', 'Wellington', None, {
        'place': 'Wellington', 'now': {'temp': 14, 'condition': 'showers'},
        'today': {'high': 16, 'low': 9, 'rain_chance': 70, 'summary': 'Showers easing'},
        'hours': [{'time': '12', 'temp': 15, 'condition': 'showers'}],
        'days': [{'day': 'Wed', 'high': 17, 'low': 10, 'condition': 'partly_cloudy'}]}, 50, False, None, None, '12h', None)
    assert c['kind'] == 'weather' and c['body']['now']['temp'] == 14 and 'showers' in c['text'] and '9–16' in c['text']
    with pytest.raises(Invalid):
        cards.upsert(p, 'weather', 'weather', 'W', None, {'now': {'temp': 14, 'condition': 'meatballs'}},
                     50, False, None, None, None, None)
    with pytest.raises(Invalid):
        cards.upsert(p, 'weather', 'weather', 'W', None, {'today': {'high': 3}}, 50, False, None, None, None, None)
