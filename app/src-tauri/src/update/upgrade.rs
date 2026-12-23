//! Run only by e2e/upgrade.mjs on a disposable machine with 0.1.0 installed.
use super::*;
use tauri_plugin_updater::UpdaterExt;

#[test]
#[ignore = "installs the signed CI build over the previous installer"]
fn from_installed_version() {
    let var = |name| std::env::var(name).unwrap();
    let api = var("TEST_RELEASE_API");
    assert!(api.starts_with("http://127.0.0.1:"));
    let previous = "0.1.0";
    let key = var("TEST_RELEASE_KEY");
    let exe = PathBuf::from(var("TEST_INSTALLED_EXE"));
    let version = env!("CARGO_PKG_VERSION");
    if var("TEST_ENGINE") == "tauri" {
        // The same plugin, version guard and invocation as the shipped 0.1.0.
        let mut ctx = tauri::test::mock_context(tauri::test::noop_assets());
        ctx.config_mut().plugins.0.insert(
            "updater".into(),
            serde_json::json!({
                "pubkey": "", "endpoints": [], "requireSignedVersion": true
            }),
        );
        ctx.package_info_mut().version = previous.parse().unwrap();
        let app = tauri::test::mock_builder().plugin(tauri_plugin_updater::Builder::new().build()).build(ctx).unwrap();
        tauri::async_runtime::block_on(async {
            let up = app
                .handle()
                .updater_builder()
                .pubkey(key)
                .endpoints(vec![format!("{api}/latest.json").parse().unwrap()])
                .unwrap()
                .executable_path(exe)
                .build()
                .unwrap();
            let offer = up.check().await.unwrap().unwrap();
            assert_eq!(offer.version, version);
            let bytes = offer.download(|_, _| {}, || {}).await.unwrap();
            offer.install(bytes).unwrap();
        });
        return;
    }

    let source = Source::github_with_api_base(REPO, &api).unwrap();
    let mut env = Env::from_process();
    if !cfg!(windows) {
        env.appimage = Some(exe.clone());
        env.appdir = Some(exe.parent().unwrap().to_owned());
    }
    let client = Client { source, env, exe, key, current: previous };
    let offer = client.find().unwrap().unwrap();
    assert_eq!(offer.version, version);
    assert_eq!(offer.notes, "Upgrade test");
    assert!(client.install(previous).is_err());
    if var("TEST_ENGINE") == "reject" {
        let error = client.install(version).unwrap_err();
        assert!(error.contains("signature"), "{error}");
    } else {
        client.install(version).unwrap();
    }
}
