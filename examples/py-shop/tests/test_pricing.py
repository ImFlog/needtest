from shop.pricing import discount, round_to, tax


def test_discount():
    assert discount(1000, 10) == 900


def test_tax():
    assert tax(1000) == 200


def test_round_to():
    assert round_to(1234, 100) == 1200
