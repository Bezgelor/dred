// Packs the built DRED.app for Praeco, which replaces the installed one with it. Run it on a Mac, after
//   npx tauri build --bundles app,dmg
// The archive goes beside the disk image. Tauri can make one too, but only with the update key at hand.
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url)), bundle = path.join(here, "target/release/bundle");
const version = JSON.parse(fs.readFileSync(path.join(here, "package.json"), "utf8")).version;
const out = path.join(bundle, "dmg", `DRED_${version}_aarch64.app.tar.gz`);
const run = (cmd, ...args) => execFileSync(cmd, args, { stdio: "inherit", env: { ...process.env, COPYFILE_DISABLE: "1" } });
const verify = (dir) => run("codesign", "--verify", "--deep", "--strict", path.join(dir, "DRED.app"));

verify(path.join(bundle, "macos"));
// Extended attributes would become files of their own, which break the signature.
run("tar", "--no-xattrs", "-czf", out, "-C", path.join(bundle, "macos"), "DRED.app");
const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "dred-archive-"));
try {
  run("tar", "-xzf", out, "-C", tmp);
  if (String(fs.readdirSync(tmp)) !== "DRED.app") throw new Error("the archive holds more than DRED.app");
  verify(tmp);
} finally {
  fs.rmSync(tmp, { recursive: true, force: true });
}
console.log(out);
