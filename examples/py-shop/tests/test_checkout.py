from shop.checkout import checkout


def test_checkout():
    assert checkout([(500, 2)], 50) == 600
