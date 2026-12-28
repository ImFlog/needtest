mod common;

use common::item;
use rs_shop::cart::{count, total};

#[test]
fn test_total() {
    assert_eq!(total(&[item(400, 2), item(200, 1)]), 1200);
}

#[test]
fn test_count() {
    assert_eq!(count(&[item(400, 2), item(200, 1)]), 3, "wrong count");
}
