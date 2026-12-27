# Testing the WS Launcher plugin

This test branch wraps [chaosfox26’s WS Launcher v0.1](https://github.com/chaosfox26/ws-launcher/tree/8a39ab77f6c859c6a352d6acb5b44d9d7f572153). Development stays upstream. DRED provides a signed, optional plugin with an **Open WS Launcher** button. The upstream window handles the game install, accounts and server selection.

## Prepare a private catalogue

1. Download the [pinned source archive](https://codeload.github.com/chaosfox26/ws-launcher/tar.gz/8a39ab77f6c859c6a352d6acb5b44d9d7f572153) as `source.tgz`. Verify its SHA-256 against the [test manifest](../scripts/plugins/ws-launcher.json). Build it in an isolated Linux environment using upstream’s `launcher-rs/build.sh`. Run the Linux executable with `--self-check` and verify the embedded Windows game starter.
2. Place the original archive alongside `WSLauncher`, `WSLauncher.exe`, `LICENSE` and `THIRD-PARTY-NOTICES.txt` from the build output. Run `python3 scripts/plugins/stage-launcher.py BUILD_DIRECTORY NEW_DIRECTORY` with Python 3.11 or newer. It checks every file, including the complete corresponding source. A different toolchain can change the binary hashes. Review any new build, update its digests and sizes and bump the plugin version before signing.
3. Serve the verified files by digest under the private catalogue’s `<data_dir>/runtimes/launcher/`. Keep previous versions available for rollback. Publish the reviewed manifest with the [test signer](PLUGIN-HOST.md) and a test owner. The new launch capability requires the 0.2.2 test app.
4. Choose **Install beta** and read the access request. Verify that installation starts nothing. Open the sidebar tab and select **Open WS Launcher**. This downloads the local platform binary, licence, notices and source. Check that a second launch works offline. Close the launcher before updating or removing it. Removing the plugin preserves the portable `data` folder.

The DRED walkthrough uses a small native test program and disposable keys. It tests the host’s download, launch, disable and removal behaviour without signing or distributing an upstream executable. The Windows CI job separately builds the pinned upstream project and runs its own self-check. Neither test signs into a live server.

## Server choice

DRED starts the unmodified window with no arguments. Use the gear menu in WS Launcher to choose **Server** and **Look** independently. A logo alone does not identify the selected server. The walkthrough seeds a custom hostname and a different look, then verifies that both settings survive launch and removal.
