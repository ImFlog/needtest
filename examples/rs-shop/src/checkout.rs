//! Pricing of a whole order.

use crate::cart::{total, Item};
use crate::pricing::discount;

/// Returns the amount to pay for items after a discount.
pub fn checkout(items: &[Item], discount_pct: i64) -> i64 {
    discount(total(items), discount_pct)
}
