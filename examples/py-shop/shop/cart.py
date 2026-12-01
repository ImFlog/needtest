"""Totals over the items of an order. An item is a (price, quantity) pair."""

from shop import pricing


def total(items):
    """Return the price of all items, tax included."""
    subtotal = sum(price * qty for price, qty in items)
    return subtotal + pricing.tax(subtotal)


def count(items):
    """Return the number of units in the order."""
    return sum(qty for _, qty in items)
