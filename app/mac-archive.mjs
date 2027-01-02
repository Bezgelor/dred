// Packs the built DRED.app for Praeco, which replaces the installed one with it. Run it on a Mac, after
//   npx tauri build --bundles app,dmg
// The archive goes beside the disk image. Tauri can make one too, but only with the update key at hand.
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { pack } from "./mac-package.mjs";

const here = path.dirname(fileURLToPath(import.meta.url)), bundle = path.join(here, "target/release/bundle");
const version = JSON.parse(fs.readFileSync(path.join(here, "package.json"), "utf8")).version;
const out = path.join(bundle, "dmg", `DRED_${version}_aarch64.app.tar.gz`);
pack(path.join(bundle, "macos/DRED.app"), out);
console.log(out);
