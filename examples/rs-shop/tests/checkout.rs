mod common;

use common::item;
use rs_shop::checkout::checkout;

#[test]
fn test_checkout() {
    assert_eq!(checkout(&[item(500, 2)], 50), 600);
}
