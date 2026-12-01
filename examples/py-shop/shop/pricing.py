"""Price arithmetic. Amounts are in cents."""

TAX_RATE_PERCENT = 20


def discount(price, pct):
    """Return price reduced by pct percent."""
    return price - price * pct // 100


def tax(amount):
    """Return the tax due on amount."""
    # Integer division: the result is rounded down.

    return amount * TAX_RATE_PERCENT // 100
