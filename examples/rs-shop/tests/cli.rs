use std::process::Command;

#[test]
fn test_cli_prints_footer() {
    let out = Command::new(env!("CARGO_BIN_EXE_rs-shop")).output().unwrap();
    assert!(String::from_utf8_lossy(&out.stdout).contains("Thank you"));
}
