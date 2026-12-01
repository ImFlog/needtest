from shop.text import slugify


def test_slugify():
    assert slugify("The Quick Brown Fox") == "quick-brown-fox"
