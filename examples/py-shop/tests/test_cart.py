from shop import cart

ITEMS = [(400, 2), (200, 1)]


def test_total():
    assert cart.total(ITEMS) == 1200


def test_count():
    assert cart.count(ITEMS) == 3
    assert cart.count([]) == 0
