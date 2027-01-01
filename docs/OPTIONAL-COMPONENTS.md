# Optional native components

Two independent projects share one installation of a component per game folder. Each has its own owners, versions and release reviews. Players can remove a component even if several projects recommend it. Removing a recommending project leaves the component available in My Addons.

## Component owner

1. Create a native project on the DRED forge. Keep it in draft until its build configuration is ready. For a source build, ask staff to configure the recipe and exact file list. Staff can also import a reviewed upstream component using the procedure below.
2. Under **Edit project → Optional components → Provide as a shared component**, select **Offer only through other projects**. Choose Windows, Linux or both. Add a note for each platform and optional extra DLL locations to check. All paths are relative to the game client folder. DRED checks the release destinations automatically.
3. Save before publishing. The component stays out of public search, Browse and standalone project pages. Its owners and staff can still use its edit page. Direct API access and signed package downloads support installation and updates.
4. Submit a stable release for native moderation and signing. The app verifies the signature, package digest, client build and declared files. For source builds, turning off component mode clears recommendations. Once a project contains an upstream binary package, it must stay a component. Re-registering requires authors to opt in again.

## Recommending project owner

In **Edit project → Optional components**, choose the component, the supported systems to offer it on, whether to check it by default and why players might want it. Save each recommendation separately. These settings can change without rebuilding the parent. A component cannot recommend another component.

On first installation, players review the files and confirm native code. Unchecking the component leaves it out. A manual copy in a destination or alternate location is left alone. If an optional install fails, the main install remains usable. Existing players can choose **My Addons → project name → Add**. Disable, enable and remove operate on the shared files.

Components follow stable releases independently. Automatic updates require both automatic addon updates and native updates to be enabled. New file names require fresh consent. Pinning, rollback, withdrawal warnings and file ownership checks follow the normal native mod rules.

## Staff import from a public GitHub release

1. Verify the publisher, source, licence and redistribution terms. Check the release archive and each selected DLL independently. Keep the publisher's required notices. Decline the import if these conditions cannot be met.
2. On the registered component, open **Edit project → Optional components → Import an upstream binary release**. Enter the repository, stable tag, asset name, archive SHA-256, target client build and one checksum and path mapping per DLL.
3. DRED downloads the exact public GitHub release asset. It checks the digest against GitHub and the supplied value, validates each selected x64 DLL and creates a deterministic ZIP with those files alone. Limits are 32 MiB compressed, under 200 MiB expanded, at most 4,096 entries and the site's upload limit on selected files. This importer accepts only .tar.gz assets from the latest 30 releases.
4. In **Review queue**, check the upstream release, asset ID, archive checksum, mappings, file hashes and scan status. The checks establish file identity. They do not verify authorship or prove the code safe. Approve only after manual review. DRED signs its own package on approval.
5. Repeat the import and review for each new upstream release. A new GitHub tag alone cannot change what players receive. Approved versions follow the normal native update settings.

## Example settings for DXVK and WSMod

Use [standard DXVK 3.2.1](https://github.com/doitsujin/dxvk/releases/tag/v3.2.1) with [WSMod’s DXVK installation guide](https://github.com/brittyazel/WSMod/blob/main/docs/DXVK.md#install). Credit the DXVK project, preserve the [licence](https://github.com/doitsujin/dxvk/blob/v3.2.1/LICENSE) and identify DRED as the packager.

| Field | Value |
|---|---|
| Repository | `https://github.com/doitsujin/dxvk` |
| Tag | `v3.2.1` |
| Asset | `dxvk-3.2.1.tar.gz` (GitHub asset 850620422) |
| Archive SHA-256 | `18798917339c189a6b310f7f72a52fb85bbffc3b2c947b7934b5d271e522405c` |
| Client build | `16042` |

Use these two lines in **DLL checksums and paths**.

```text
6ddc278ea2cab3bc86ccbc82d3d71f38a8c9acc5f5068e3cce8b5ec0f7db761a dxvk-3.2.1/x64/d3d11.dll -> wsmod/mods/d3d11.dll
eeada6e931a810333c8888dc7eea7195c7ed735ec8f7cebbbbb9ff6eac26e401 dxvk-3.2.1/x64/dxgi.dll -> wsmod/mods/dxgi.dll
```

Install WSMod first. Keep its `version.dll` beside `WildStar64.exe` in `Client64`. Use the [addon installer location supported by WSMod 0.4.1](https://github.com/brittyazel/WSMod/blob/v0.4.1/src/platform/game/dxvk_load.c) for the two files in the signed component. Map the x64 build outputs to these destinations, relative to Client64.

| x64 output | Destination |
|---|---|
| `d3d11.dll` | `wsmod/mods/d3d11.dll` |
| `dxgi.dll` | `wsmod/mods/dxgi.dll` |

Keep the pair together. Leave out all other DLLs. WSMod also supports manual copies directly in Client64 and prefers those. Check both locations before installation. Using the subfolder means removing WSMod leaves the pair inactive. Preserve existing settings and leave Wine overrides alone. For Wine or Bottles the WSMod loader itself still needs the [version override](https://github.com/brittyazel/WSMod#install-into-a-client).

| DXVK setting | Value |
|---|---|
| Offer only through other projects | Yes |
| Supported systems | Windows and Linux |
| Windows note | Requires a Vulkan-capable graphics card and driver. |
| Linux note | Wine or Proton may already provide DXVK. This copy is for WildStar only. DRED leaves your Wine and Proton settings alone. |
| Other DLLs to check for | `d3d11.dll` and `dxgi.dll`, on separate lines |

In WSMod's settings, enable the DXVK offer for Windows and Linux and check it by default. Suggested recommendation for the author to review:

> DXVK lets WildStar use Vulkan. With WSMod, it can improve sunlight effects, extend draw distance and reduce stuttering.

Test on both platforms with a clean game folder, a manual installation and an existing DRED-managed WSMod installation. Check that WSMod can write its settings. Verify that `Client64/wsmod.log` records both DLLs loading from the subfolder and that DXVK writes both `WildStar64_dxgi.log` and `WildStar64_d3d11.log`. Confirm removal leaves WSMod usable. The automated desktop walk uses a synthetic signed renderer to test the installer and updater without running third-party code.
