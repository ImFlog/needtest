#[test]
fn test_usage_names_the_binary() {
    let usage = std::fs::read_to_string("docs/usage.md").unwrap();
    assert!(usage.contains("rs-shop"));
}
