//! Totals over the items of an order.

use crate::pricing;

/// One line of an order. Price is in cents.
pub struct Item {
    pub price: i64,
    pub qty: i64,
}

/// Returns the price of all items, tax included.
pub fn total(items: &[Item]) -> i64 {
    let sum: i64 = items.iter().map(|it| it.price * it.qty).sum();
    sum + pricing::tax(sum)
}

/// Returns the number of units in the order.
pub fn count(items: &[Item]) -> i64 {
    items.iter().map(|it| it.qty).sum()
}
