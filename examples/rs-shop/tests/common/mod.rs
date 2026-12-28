//! Helpers shared by the integration tests.

use rs_shop::cart::Item;

pub fn item(price: i64, qty: i64) -> Item {
    Item { price, qty }
}
