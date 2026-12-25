use dred_core::plugins::check_version;

#[test]
fn check_before_downloading() {
    for bad in ["", "0.1.2", "0.2", "0.2.0-rc1", "00.2.0"] {
        assert!(check_version(bad, "0.2.0").is_err());
        assert!(check_version("0.2.0", if bad == "0.1.2" { "0.3.0" } else { bad }).is_err());
    }
    for ok in ["0.2.0", "0.10.0", "1.0.0"] {
        check_version(ok, "0.2.0").unwrap();
    }
}
