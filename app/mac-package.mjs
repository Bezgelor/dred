// Turns a signed DRED.app into the two notarized Mac downloads. Used by mac-sign.mjs
// on the release Mac and by mac-ci-sign.mjs in the "Mac release" workflow.
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

export const EXE = "Contents/MacOS/dred-app";
const run = (cmd, ...args) => execFileSync(cmd, args, { stdio: "inherit", env: { ...process.env, COPYFILE_DISABLE: "1" } });
const get = (cmd, ...args) => execFileSync(cmd, args, { encoding: "utf8" }).trim();

// The version a release tag stands for. The tag reaches shell commands and file names.
export function tagVersion(tag, cargoToml) {
  const version = tag.match(/^v(\d+\.\d+\.\d+)$/)?.[1];
  assert(version, `${tag} is not a release tag such as v1.2.3`);
  assert.equal(cargoToml.match(/^version = "([^"]+)"/m)?.[1], version, `app/Cargo.toml does not match ${tag}`);
  return version;
}

export function developerIds(found) {
  return [...new Set([...found.matchAll(/"(Developer ID Application: [^"]+)"/g)].map((m) => m[1]))];
}

// What `codesign --display --verbose=4` must say of a build Apple will notarize.
export function checkSignature(info, id) {
  const lines = info.split("\n");
  assert(lines.includes(`Authority=${id}`), "Wrong signing identity");
  assert(lines.includes("Authority=Apple Root CA"), "The signature lacks Apple's certificate chain");
  assert.match(info, /^Timestamp=.+/m, "Secure timestamp required");
  assert.match(info, /^CodeDirectory .*flags=\S*runtime/m, "Hardened runtime required");
}

export function signApp(app, id) {
  run("codesign", "--force", "--options", "runtime", "--timestamp", "--sign", id, app);
}

export function checkApp(app, id) {
  run("codesign", "--verify", "--deep", "--strict", "--verbose=2", app);
  const details = spawnSync("codesign", ["--display", "--verbose=4", app], { encoding: "utf8" });
  assert.equal(details.status, 0);
  checkSignature(details.stderr, id);
  assert.equal(get("lipo", "-archs", path.join(app, EXE)), "arm64");
}

// Packs DRED.app for Praeco, which replaces the installed one with it.
// Extended attributes would become files of their own, which break the signature.
export function pack(app, out, check = () => {}) {
  const verify = (dir) => run("codesign", "--verify", "--deep", "--strict", dir);
  verify(app);
  run("tar", "--no-xattrs", "-czf", out, "-C", path.dirname(app), path.basename(app));
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "dred-archive-"));
  try {
    run("tar", "-xzf", out, "-C", tmp);
    assert.deepEqual(fs.readdirSync(tmp), ["DRED.app"], "the archive must hold DRED.app alone");
    const restored = path.join(tmp, "DRED.app");
    verify(restored);
    run("cmp", path.join(app, EXE), path.join(restored, EXE));
    check(restored);
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
}

// `notary` is how notarytool signs in: a Keychain profile, or an API key.
function notarize(file, target, notary) {
  console.log("Waiting for Apple to check", path.basename(file));
  const result = JSON.parse(get("xcrun", "notarytool", "submit", file, ...notary, "--wait", "--output-format", "json"));
  console.log(result.id, result.status);
  if (result.status !== "Accepted") {
    spawnSync("xcrun", ["notarytool", "log", result.id, ...notary], { stdio: "inherit" });
    assert.fail("Apple did not accept the submission. Its log is above.");
  }
  run("xcrun", "stapler", "staple", target);
  run("xcrun", "stapler", "validate", target);
}

// Both downloads contain the very same stapled app.
export function packageApp({ app, id, version, out, notary }) {
  const name = `DRED_${version}_aarch64`;
  const image = path.join(out, `${name}.dmg`), archive = path.join(out, `${name}.app.tar.gz`);
  const work = fs.mkdtempSync(path.join(os.tmpdir(), "dred-package-"));
  try {
    assert.equal(get("plutil", "-extract", "CFBundleShortVersionString", "raw", path.join(app, "Contents/Info.plist")), version);
    checkApp(app, id);
    const zip = path.join(work, "app.zip");
    run("ditto", "-c", "-k", "--keepParent", app, zip);
    notarize(zip, app, notary);
    run("spctl", "--assess", "--type", "execute", "-vv", app);

    const root = path.join(work, "disk");
    fs.mkdirSync(root);
    run("ditto", app, path.join(root, "DRED.app"));
    fs.symlinkSync("/Applications", path.join(root, "Applications"));
    run("hdiutil", "create", "-volname", "DRED", "-srcfolder", root, "-format", "UDZO", image);
    run("codesign", "--timestamp", "--sign", id, image);
    notarize(image, image, notary);
    run("codesign", "--verify", "--strict", image);
    run("spctl", "--assess", "--type", "open", "--context", "context:primary-signature", "-vv", image);

    pack(app, archive, (restored) => {
      checkApp(restored, id);
      run("xcrun", "stapler", "validate", restored);
    });
  } finally {
    fs.rmSync(work, { recursive: true, force: true });
  }
  run("shasum", "-a", "256", image, archive);
  return { image, archive };
}
