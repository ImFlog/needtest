"""Price arithmetic. Amounts are in cents."""

TAX_RATE_PERCENT = 20


def discount(price, pct):
    """Return price reduced by pct percent."""
    return price - price * pct // 100


def tax(amount):
    """Return the tax due on amount."""
    return amount * TAX_RATE_PERCENT // 100


def round_to(amount, step):
    """Round amount down to a multiple of step."""
    return amount - amount % step
