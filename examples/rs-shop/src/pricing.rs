//! Price arithmetic. Amounts are in cents.

/// The tax rate applied to every order.
pub const TAX_RATE_PERCENT: i64 = 20;

/// Returns price reduced by pct percent.
pub fn discount(price: i64, pct: i64) -> i64 {
    price - price * pct / 100
}

/// Returns the tax due on amount.
pub fn tax(amount: i64) -> i64 {
    amount * TAX_RATE_PERCENT / 100
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_discount() {
        assert_eq!(discount(1000, 10), 900);
    }

    #[test]
    fn test_tax() {
        assert_eq!(tax(1000), 200);
    }
}
