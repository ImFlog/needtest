"""Pricing of a whole order."""

from shop.cart import total
from shop.pricing import discount


def checkout(items, discount_pct):
    """Return the amount to pay for items after a discount."""
    return discount(total(items), discount_pct)
