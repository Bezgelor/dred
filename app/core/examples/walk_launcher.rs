//! Portable GUI substitute for the isolated desktop walkthrough.
fn main() {
    assert_eq!(std::env::args_os().count(), 1);
    std::fs::create_dir_all("data").unwrap();
    std::fs::write("data/started", b"ok").unwrap();
}
