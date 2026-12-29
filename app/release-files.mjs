// Each run replaces downloads.json. Check every input before the signer reads a key.
export function checkReleaseSet(platforms) {
  const seen = new Set();
  for (const platform of platforms) {
    if (seen.has(platform)) throw new Error(`duplicate installer for ${platform}`);
    seen.add(platform);
  }
  const required = ["windows-x86_64", "linux-x86_64"];
  const mac = ["darwin-aarch64", "darwin-aarch64-update"];
  if (mac.some((p) => seen.has(p))) required.push(...mac);
  const missing = required.filter((p) => !seen.has(p));
  if (missing.length) throw new Error(`missing release files for ${missing.join(", ")}`);
}
