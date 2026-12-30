// Signs the app's built installers and writes the GitHub assets and website manifest
// (docs/SIGNING.md, "The app's own updates"). Run it on the computer that holds the
// update key; the installers can be built elsewhere. A Windows installer gets its
// Windows code signature first: that changes the file.
//
//   node release.mjs NOTES.txt OUT_DIR INSTALLER...
//
// The key comes from TAURI_SIGNING_PRIVATE_KEY_PATH and TAURI_SIGNING_PRIVATE_KEY_PASSWORD.
// The signature is checked against the key built into the app before anything is
// written to OUT_DIR, so a wrong key is found here and not by every player's app.

import { installerName } from "./installer-name.mjs";
import { checkReleaseSet } from "./release-files.mjs";
import os from "node:os";
import { execFileSync } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));

function stop(why) {
  console.error(`release: ${why}`);
  process.exit(1);
}

function constant(source, name) {
  const m = source.match(new RegExp(`^const ${name}: &str = "([^"]*)";`, "m"));
  return m ? m[1] : stop(`no ${name} in src-tauri/src/update.rs`);
}

// Checks a signature as the Tauri tools write it: minisign's file, in base64. Returns its trusted comment.
function verify(publicKey, signature, data) {
  const lines = (s) => Buffer.from(s, "base64").toString("utf8").split("\n");
  const key = Buffer.from(lines(publicKey)[1] ?? "", "base64"); // "Ed", key id (8), key (32)
  const [, sig64 = "", trusted = "", global64 = ""] = lines(signature);
  const sig = Buffer.from(sig64, "base64"); // "ED", key id (8), signature (64)
  const comment = trusted.replace(/^trusted comment: /, "");
  if (key.length !== 42 || sig.length !== 74 || sig.toString("latin1", 0, 2) !== "ED") stop("the key or the signature is not in the form Tauri writes");
  if (!key.subarray(2, 10).equals(sig.subarray(2, 10))) stop("signed with another key than the one built into the app");
  const pub = crypto.createPublicKey({ key: Buffer.concat([Buffer.from("302a300506032b6570032100", "hex"), key.subarray(10)]), format: "der", type: "spki" });
  const hash = crypto.createHash("blake2b512").update(data).digest();
  const whole = Buffer.concat([sig.subarray(10), Buffer.from(comment)]);
  if (!crypto.verify(null, hash, pub, sig.subarray(10)) || !crypto.verify(null, whole, pub, Buffer.from(global64, "base64"))) stop("the signature does not check against the key built into the app");
  return comment;
}

const [notesFile, out, ...files] = process.argv.slice(2);
if (!files.length) stop("usage: node release.mjs NOTES.txt OUT_DIR INSTALLER...");

const source = fs.readFileSync(path.join(here, "src-tauri/src/update.rs"), "utf8");
const key = constant(source, "KEY");
const feed = "https://dred.bezgelor.com/app/downloads.json";
if (!key) stop("the app has no update key yet, so no copy of it would take this update");
const version = fs.readFileSync(path.join(here, "Cargo.toml"), "utf8").match(/^version = "([^"]+)"/m)?.[1] ?? stop("no version in Cargo.toml");
// What each system's app updates from, by the name Tauri gives the file.
const systems = {
  [`DRED_${version}_amd64.AppImage`]: "linux-x86_64",
  [`DRED_${version}_x64-setup.exe`]: "windows-x86_64",
  [`DRED_${version}_aarch64.dmg`]: "darwin-aarch64",
  [`DRED_${version}_aarch64.app.tar.gz`]: "darwin-aarch64-update",
};
for (const f of files) if (!systems[path.basename(f)]) stop(`${path.basename(f)} is not an AppImage, a Windows installer or a Mac disk image or archive of version ${version}, which this checkout is`);
const given = files.map((f) => systems[path.basename(f)]);
if (given.includes("darwin-aarch64") !== given.includes("darwin-aarch64-update")) stop("the Mac disk image and .app.tar.gz go together: players download one, installed apps update from the other");

try {
  checkReleaseSet(files.map((f) => systems[path.basename(f)]));
} catch (err) {
  stop(err.message);
}

const notes = fs.readFileSync(notesFile, "utf8").trim();
const platforms = {};
const stage = fs.mkdtempSync(path.join(os.tmpdir(), "dred-sign-"));
process.on("exit", () => fs.rmSync(stage, { recursive: true, force: true }));
const signed = files.map((bundle) => {
  const system = systems[path.basename(bundle)];
  const name = installerName(version, system);
  const file = path.join(stage, name);
  fs.copyFileSync(bundle, file);
  execFileSync(process.execPath, [path.join(here, "node_modules/@tauri-apps/cli/tauri.js"), "signer", "sign", "--app-version", version, path.resolve(file)], { cwd: here, stdio: ["inherit", "ignore", "inherit"] });
  const data = fs.readFileSync(file);
  const signature = fs.readFileSync(`${file}.sig`, "utf8").trim();
  const comment = verify(key, signature, data);
  if (!comment.split("\t").includes(`version:${version}`)) stop("the signature does not name the version");
  // The website offers installers only.
  const site = !system.endsWith("-update");
  if (site) platforms[system] = { signature, url: new URL(name, feed).href };
  return { name, data, signature, site };
});

// The manifest goes last, so it never names a file that is not there.
fs.mkdirSync(out, { recursive: true });
for (const { name, data, signature } of signed) {
  fs.writeFileSync(path.join(out, name), data);
  fs.writeFileSync(path.join(out, `${name}.sig`), signature);
  fs.writeFileSync(path.join(out, `${name}.sha256`), crypto.createHash("sha256").update(data).digest("hex") + "\n");
}
const latest = { version, notes, pub_date: new Date().toISOString(), platforms };
fs.writeFileSync(path.join(out, "downloads.json.new"), `${JSON.stringify(latest, null, 2)}\n`);
fs.renameSync(path.join(out, "downloads.json.new"), path.join(out, "downloads.json"));
console.log(`Signed DRED ${version}. Copy ${signed.filter((f) => f.site).map((f) => f.name).join(" and ")} to <data_dir>/app/ on the DRED host first, then downloads.json.`);
