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

Use a reviewed x64 source build of DXVK. Map only the built D3D11 and DXGI DLLs to `d3d11.dll` and `dxgi.dll` directly in Client64. Verify the source tag, build inputs, licence and output files before enabling the offer. No DXVK binaries or release credentials are included here.

| DXVK setting | Value |
|---|---|
| Offer only through other projects | Yes |
| Supported systems | Windows and Linux |
| Windows note | Requires a Vulkan-capable graphics card and driver. |
| Linux note | Wine or Proton may already provide DXVK. This copy is for WildStar only. DRED leaves your Wine and Proton settings alone. |
| Other DLLs to check for | `wsmod/mods/d3d11.dll` and `wsmod/mods/dxgi.dll`, on separate lines |

In WSMod's settings, enable the DXVK offer for Windows and Linux and check it by default. Suggested recommendation for the author to review:

> DXVK lets WildStar use Vulkan. With WSMod, it can improve sunlight effects, extend draw distance and reduce stuttering.

Test on both platforms with a clean game folder, a manual installation and an existing DRED-managed WSMod installation. Verify both DLLs load in the game and removal leaves WSMod usable. The automated desktop walk uses a synthetic signed renderer to test the installer and updater without running third-party code.
