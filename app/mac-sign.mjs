// Run on the release Mac. Developer ID and notarization credentials stay in Keychain.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { createInterface } from "node:readline/promises";
import { fileURLToPath } from "node:url";
import { developerIds, packageApp } from "./mac-package.mjs";

process.chdir(path.dirname(fileURLToPath(import.meta.url)));
const run = (cmd, ...args) => execFileSync(cmd, args, { stdio: "inherit" });
const get = (cmd, ...args) => execFileSync(cmd, args, { encoding: "utf8" }).trim();
const profile = "DRED-notary";

async function identity() {
  const ids = developerIds(get("security", "find-identity", "-v", "-p", "codesigning"));
  assert(ids.length, "Install a Developer ID Application certificate and private key in Keychain.");
  if (ids.length === 1) return ids[0];
  const rl = createInterface({ input: process.stdin, output: process.stdout });
  try {
    ids.forEach((name, i) => console.log(i + 1, name));
    const id = ids[Number(await rl.question("Select the Developer ID Application number: ")) - 1];
    assert(id, "Invalid identity number");
    return id;
  } finally {
    rl.close();
  }
}

async function main() {
  assert(process.platform === "darwin" && process.arch === "arm64", "Use native Node on an Apple silicon Mac");
  assert(!process.env.CI, "Run from your Mac, outside CI");
  assert.equal(get("git", "status", "--porcelain"), "", "Use a clean checkout");
  for (const key of Object.keys(process.env)) {
    if (/^(APPLE_|TAURI_SIGNING_|CARGO_TARGET_DIR|DRED_)/.test(key)) delete process.env[key];
  }
  process.env.RUSTUP_TOOLCHAIN = "1.95.0"; // as in the workflows
  const version = JSON.parse(fs.readFileSync("package.json")).version;
  assert(get("git", "show", "HEAD:app/Cargo.toml").includes('version = "' + version + '"'));
  const rev = get("git", "rev-parse", "HEAD");
  const id = await identity();
  console.log("DRED", version, rev);
  try {
    get("xcrun", "notarytool", "history", "--keychain-profile", profile, "--output-format", "json");
  } catch {
    console.log([
      "Set up DRED-notary in Keychain. For Apple Account sign-in, leave the API key path blank.",
      "Enter your Apple Account email and the Team ID from Membership details at developer.apple.com/account.",
      "At https://account.apple.com go to Sign-In and Security → App-Specific Passwords.",
      "Generate a password named DRED-notary. Paste it only into Apple’s Terminal prompt and press Return.",
      "It stays hidden as you paste. Your regular Apple Account password won’t work here."
    ].join("\n"));
    run("xcrun", "notarytool", "store-credentials", profile);
  }

  run("npm", "ci", "--no-audit", "--no-fund");
  const config = JSON.stringify({ bundle: { macOS: { signingIdentity: id } } });
  run(process.execPath, "node_modules/@tauri-apps/cli/tauri.js", "build", "--bundles", "app", "--config", config, "--", "--locked");
  assert.equal(get("git", "status", "--porcelain"), "", "Build changed tracked files");
  const bundle = path.resolve("target/release/bundle");
  const work = fs.mkdtempSync(path.join(bundle, "signed-"));
  packageApp({ app: path.join(bundle, "macos/DRED.app"), id, version, out: work, notary: ["--keychain-profile", profile] });
  console.log("Signed and notarized. Nothing published.");
  run("open", work);
}

await main();
