// Signs a built AppImage and writes the files DRED serves as the app's update feed
// (docs/SIGNING.md, "The app's own updates"). Run it on the computer that holds the
// update key; the AppImage can be built elsewhere.
//
//   node release.mjs APPIMAGE NOTES.txt OUT_DIR
//
// The key comes from TAURI_SIGNING_PRIVATE_KEY_PATH and TAURI_SIGNING_PRIVATE_KEY_PASSWORD.
// The signature is checked against the key built into the app before anything is
// written to OUT_DIR, so a wrong key is found here and not by every player's app.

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

const [file, notesFile, out] = process.argv.slice(2);
if (!out) stop("usage: node release.mjs APPIMAGE NOTES.txt OUT_DIR");

const source = fs.readFileSync(path.join(here, "src-tauri/src/update.rs"), "utf8");
const key = constant(source, "KEY");
const feed = constant(source, "FEED");
if (!key) stop("the app has no update key yet, so no copy of it would take this update");
const version = fs.readFileSync(path.join(here, "Cargo.toml"), "utf8").match(/^version = "([^"]+)"/m)?.[1] ?? stop("no version in Cargo.toml");
const name = path.basename(file);
if (name !== `DRED_${version}_amd64.AppImage`) stop(`${name} is not the AppImage of version ${version}, which this checkout is`);

const notes = fs.readFileSync(notesFile, "utf8").trim();
execFileSync("npx", ["tauri", "signer", "sign", "--app-version", version, path.resolve(file)], { cwd: here, stdio: ["inherit", "ignore", "inherit"] });
const data = fs.readFileSync(file);
const signature = fs.readFileSync(`${file}.sig`, "utf8").trim();
const comment = verify(key, signature, data);
if (!comment.split("\t").includes(`version:${version}`)) stop("the signature does not name the version");

// The feed goes last, so it never names a file that is not there.
fs.mkdirSync(out, { recursive: true });
fs.writeFileSync(path.join(out, name), data);
const latest = { version, notes, pub_date: new Date().toISOString(), platforms: { "linux-x86_64": { signature, url: new URL(name, feed).href } } };
fs.writeFileSync(path.join(out, "latest.json.new"), `${JSON.stringify(latest, null, 2)}\n`);
fs.renameSync(path.join(out, "latest.json.new"), path.join(out, "latest.json"));
console.log(`Signed DRED ${version}. Copy ${name} to <data_dir>/app/ on the DRED host first, then latest.json.`);
