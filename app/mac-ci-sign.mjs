// The signing step of the "Mac release" workflow, in its protected environment. It is the only
// code that sees the Apple credentials, and it builds nothing and loads no packages.
//
//   node mac-ci-sign.mjs VERSION DRED.app STARTER.app OUT_DIR
//
// The starter is an older-looking DRED for the update test. It is signed but never published.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { checkApp, developerIds, packageApp, signApp } from "./mac-package.mjs";

assert.equal(process.env.GITHUB_ACTIONS, "true", "On your own Mac, use mac-sign.mjs");
const names = ["MAC_CERTIFICATE_P12", "MAC_CERTIFICATE_PASSWORD", "NOTARY_KEY", "NOTARY_KEY_ID", "NOTARY_ISSUER_ID"];
const secret = {};
for (const name of names) {
  secret[name] = process.env[name]?.trim();
  delete process.env[name]; // no child process inherits them
}
const missing = names.filter((name) => !secret[name]);
assert(!missing.length, `Add these secrets to the mac-release environment: ${missing.join(", ")}`);

const [version, app, starter, out] = process.argv.slice(2);
assert(out, "usage: node mac-ci-sign.mjs VERSION DRED.app STARTER.app OUT_DIR");
// Arguments can hold a password, so a failure names only the command.
const security = (...args) => {
  try {
    return execFileSync("security", args, { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });
  } catch (err) {
    throw new Error(`security ${args[0]} failed: ${String(err.stderr).trim()}`);
  }
};

const dir = fs.mkdtempSync(path.join(os.tmpdir(), "dred-credentials-")); // mode 700
const keychain = path.join(dir, "sign.keychain-db"), p12 = path.join(dir, "certificate.p12"), key = path.join(dir, "notary.p8");
const searched = [...security("list-keychains", "-d", "user").matchAll(/"([^"]+)"/g)].map((m) => m[1]);
try {
  const password = crypto.randomBytes(24).toString("hex");
  security("create-keychain", "-p", password, keychain);
  security("set-keychain-settings", keychain); // stays unlocked while Apple checks the app
  security("unlock-keychain", "-p", password, keychain);
  fs.writeFileSync(p12, Buffer.from(secret.MAC_CERTIFICATE_P12, "base64"), { mode: 0o600 });
  security("import", p12, "-k", keychain, "-f", "pkcs12", "-P", secret.MAC_CERTIFICATE_PASSWORD, "-T", "/usr/bin/codesign");
  fs.unlinkSync(p12);
  security("set-key-partition-list", "-S", "apple-tool:,apple:", "-s", "-k", password, keychain);
  security("list-keychains", "-d", "user", "-s", keychain, ...searched);
  const ids = developerIds(security("find-identity", "-v", "-p", "codesigning", keychain));
  assert.equal(ids.length, 1, "The .p12 must hold one valid Developer ID Application certificate with its private key");

  fs.writeFileSync(key, `${secret.NOTARY_KEY}\n`, { mode: 0o600 });
  const notary = ["--key", key, "--key-id", secret.NOTARY_KEY_ID, "--issuer", secret.NOTARY_ISSUER_ID];
  // Find wrong credentials before doing any work.
  execFileSync("xcrun", ["notarytool", "history", ...notary, "--output-format", "json"], { stdio: ["ignore", "ignore", "inherit"] });

  for (const bundle of [starter, app]) {
    signApp(bundle, ids[0]);
    checkApp(bundle, ids[0]);
  }
  fs.mkdirSync(out, { recursive: true });
  packageApp({ app, id: ids[0], version, out, notary });
} finally {
  security("list-keychains", "-d", "user", "-s", ...searched);
  if (fs.existsSync(keychain)) security("delete-keychain", keychain);
  fs.rmSync(dir, { recursive: true, force: true });
}
