// 0.1.1 looks for Tauri's original filenames, but only trusts the retired
// update key. Include the platform so it never offers an incompatible update.
export function installerName(version, platform) {
  switch (platform) {
    case "windows-x86_64": return `DRED_${version}_windows_x64-setup.exe`;
    case "linux-x86_64": return `DRED_${version}_linux_amd64.AppImage`;
    case "darwin-aarch64": return `DRED_${version}_macos_aarch64.dmg`;
    // What an installed Mac app updates from. Players download the disk image.
    case "darwin-aarch64-update": return `DRED_${version}_macos_aarch64.app.tar.gz`;
    default: throw new Error(`Unknown installer platform ${platform}`);
  }
}
