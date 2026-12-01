from shop.pricing import discount, tax


def test_discount():
    assert discount(1000, 10) == 900


def test_tax():
    assert tax(1000) == 200
