# Optional native components

Two independent projects share one installation of a component per game folder. Each has its own owners, versions and release reviews. Players can remove a component even if several projects recommend it. Removing a recommending project leaves the component available in My Addons.

## Component owner

1. Create a native project on the DRED forge. Keep it in draft until its build configuration is ready. Ask staff to configure a source build and its exact file list as for other native mods.
2. Under **Edit project → Optional components → Provide as a shared component**, select **Offer only through other projects**. Choose Windows, Linux or both. Add a note for each platform and optional extra DLL locations to check. All paths are relative to the game client folder. DRED checks the release destinations automatically.
3. Save before publishing. The component stays out of public search, Browse and standalone project pages. Its owners and staff can still use its edit page. Direct API access and signed package downloads support installation and updates.
4. Publish a stable release through the normal native build and moderation process. The app verifies the signature, package digest, client build and declared files. Turning off component mode clears recommendations. Re-registering requires authors to opt in again.

## Recommending project owner

In **Edit project → Optional components**, choose the component, the supported systems to offer it on, whether to check it by default and why players might want it. Save each recommendation separately. These settings can change without rebuilding the parent. A component cannot recommend another component.

On first installation, players review the files and confirm native code. Unchecking the component leaves it out. A manual copy in a destination or alternate location is left alone. If an optional install fails, the main install remains usable. Existing players can choose **My Addons → project name → Add**. Disable, enable and remove operate on the shared files.

Components follow stable releases independently. Automatic updates require both automatic addon updates and native updates to be enabled. New file names require fresh consent. Pinning, rollback, withdrawal warnings and file ownership checks follow the normal native mod rules.

## Example settings for DXVK and WSMod

Follow [WSMod’s DXVK installation guide](https://github.com/brittyazel/WSMod/blob/main/docs/DXVK.md#install) and use its recommended [dxvk-gplasync](https://gitlab.com/Ph42oN/dxvk-gplasync/-/releases) variant. Verify the source tag, build inputs, licence and x64 output before enabling the offer. No DXVK binaries or release credentials are included here.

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
