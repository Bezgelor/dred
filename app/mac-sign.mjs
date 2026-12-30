// Run on the release Mac. Developer ID and notarization credentials stay in Keychain.
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { createInterface } from "node:readline/promises";
import { fileURLToPath } from "node:url";

process.chdir(path.dirname(fileURLToPath(import.meta.url)));
const run = (cmd, ...args) => execFileSync(cmd, args, { stdio: "inherit" });
const get = (cmd, ...args) => execFileSync(cmd, args, { encoding: "utf8" }).trim();
const profile = "DRED-notary";

async function identity() {
  const found = get("security", "find-identity", "-v", "-p", "codesigning");
  const ids = [...found.matchAll(/"(Developer ID Application: [^"]+)"/g)].map(m => m[1]);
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

function notarize(file, target) {
  console.log("Waiting for Apple to check", file);
  const result = JSON.parse(get("xcrun", "notarytool", "submit", file,
    "--keychain-profile", profile, "--wait", "--output-format", "json"));
  console.log(result.id, result.status);
  assert.equal(result.status, "Accepted", "Check Apple's submission log before continuing");
  run("xcrun", "stapler", "staple", target);
  run("xcrun", "stapler", "validate", target);
}

async function main() {
  assert(process.platform === "darwin" && process.arch === "arm64", "Use native Node on an Apple silicon Mac");
  assert(!process.env.CI, "Run from your Mac, outside CI");
  assert.equal(get("git", "status", "--porcelain"), "", "Use a clean checkout");
  for (const key of Object.keys(process.env)) {
    if (/^(APPLE_|TAURI_SIGNING_|CARGO_TARGET_DIR|DRED_)/.test(key)) delete process.env[key];
  }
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
  const app = path.join(bundle, "macos/DRED.app");
  const name = "DRED_" + version + "_aarch64";
  const work = fs.mkdtempSync(path.join(bundle, "signed-"));
  const image = path.join(work, name + ".dmg");
  const archive = path.join(work, name + ".app.tar.gz");
  const zip = path.join(work, "app.zip");
  const root = path.join(work, "disk");
  const exe = "Contents/MacOS/dred-app";
  const checkApp = (dir) => {
    run("codesign", "--verify", "--deep", "--strict", "--verbose=2", dir);
    const details = spawnSync("codesign", ["--display", "--verbose=4", dir], { encoding: "utf8" });
    assert.equal(details.status, 0);
    const info = details.stderr;
    assert(info.includes("Authority=" + id + "\n"), "Wrong signing identity");
    assert.match(info, /^Timestamp=.+/m);
    assert.match(info, /^CodeDirectory .*flags=.*runtime/m, "Hardened runtime required");
    assert.equal(get("lipo", "-archs", path.join(dir, exe)), "arm64");
  };
  checkApp(app);
  run("ditto", "-c", "-k", "--keepParent", app, zip);
  notarize(zip, app);
  fs.unlinkSync(zip);
  run("spctl", "--assess", "--type", "execute", "-vv", app);

  // Both distributions contain the very same stapled app.
  fs.mkdirSync(root);
  run("ditto", app, path.join(root, "DRED.app"));
  fs.symlinkSync("/Applications", path.join(root, "Applications"));
  run("hdiutil", "create", "-volname", "DRED", "-srcfolder", root, "-format", "UDZO", image);
  run("codesign", "--timestamp", "--sign", id, image);
  notarize(image, image);
  run("codesign", "--verify", "--strict", image);
  run("spctl", "--assess", "--type", "open", "--context", "context:primary-signature", "-vv", image);
  fs.rmSync(root, {recursive:true});
  fs.mkdirSync(path.join(bundle, "dmg"), {recursive:true});
  run(process.execPath, "mac-archive.mjs");
  fs.copyFileSync(path.join(bundle, "dmg", path.basename(archive)), archive);
  const verify = fs.mkdtempSync(path.join(work, "verify-"));
  run("tar", "-xzf", archive, "-C", verify);
  const restored = path.join(verify, "DRED.app");
  checkApp(restored);
  run("xcrun", "stapler", "validate", restored);
  run("cmp", path.join(app, exe), path.join(restored, exe));
  fs.rmSync(verify, {recursive:true});
  console.log("Signed and notarized. Nothing published.");
  run("shasum", "-a", "256", image, archive);
  run("open", work);
}

await main();
