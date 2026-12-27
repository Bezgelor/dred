// 0.1.1 looks for Tauri's original filenames, but only trusts the retired
// update key. Include the platform so it never offers an incompatible update.
export function installerName(version, platform) {
  switch (platform) {
    case "windows-x86_64": return `DRED_${version}_windows_x64-setup.exe`;
    case "linux-x86_64": return `DRED_${version}_linux_amd64.AppImage`;
    default: throw new Error(`Unknown installer platform ${platform}`);
  }
}
