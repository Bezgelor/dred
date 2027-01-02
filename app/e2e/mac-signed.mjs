// The "Mac release" workflow's update test: one Developer ID build replaces another in
// /Applications, as it will for players. Only on disposable GitHub runners.
//
//   node e2e/mac-signed.mjs prepare DIR                       from the source's app folder, after its bundle is built
//   node e2e/mac-signed.mjs check VERSION STARTER.app DIST DIR   DIST holds the notarized downloads
//
// DIR keeps the throwaway update key that the starter trusts. The starter also trusts only
// the loopback address below, so it must never be published, least of all once it is signed.
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import crypto from "node:crypto";
import { once } from "node:events";
import fs from "node:fs";
import http from "node:http";
import path from "node:path";
import { installerName } from "../installer-name.mjs";
import { EXE } from "../mac-package.mjs";
import { buildStarter, checkRestart } from "./mac-open.mjs";

assert(process.platform === "darwin" && process.env.GITHUB_ACTIONS === "true", "only run on a disposable CI machine");
const port = 47831, base = `http://127.0.0.1:${port}`;
const cli = path.resolve("node_modules/@tauri-apps/cli/tauri.js");
const run = (cmd, ...args) => execFileSync(cmd, args, { stdio: "inherit" });
const signer = (...args) => execFileSync(process.execPath, [cli, "signer", ...args], { stdio: ["ignore", "ignore", "inherit"] });
const hash = (data) => crypto.createHash("sha256").update(data).digest("hex");

function prepare(dir) {
  const key = path.join(dir, "test.key");
  signer("generate", "--ci", "-w", key);
  buildStarter({ base, publicKey: fs.readFileSync(`${key}.pub`, "utf8").trim(), cli, app: path.join(dir, "starter/DRED.app") });
}

// What Gatekeeper and a player's Mac would make of the app at this path.
function accepted(app) {
  run("codesign", "--verify", "--deep", "--strict", app);
  run("xcrun", "stapler", "validate", app);
  run("spctl", "--assess", "--type", "execute", "-vv", app);
}

async function check(version, starter, dist, dir) {
  const app = "/Applications/DRED.app";
  assert(!fs.existsSync(app), `${app} is already there`);
  const mount = fs.mkdtempSync(path.join(dir, "image-"));
  run("hdiutil", "attach", "-nobrowse", "-readonly", "-mountpoint", mount, path.join(dist, `DRED_${version}_aarch64.dmg`));
  let expected;
  try {
    accepted(path.join(mount, "DRED.app"));
    expected = hash(fs.readFileSync(path.join(mount, "DRED.app", EXE)));
  } finally {
    run("hdiutil", "detach", mount);
  }

  const name = installerName(version, "darwin-aarch64-update"), archive = path.join(dir, name);
  fs.copyFileSync(path.join(dist, `DRED_${version}_aarch64.app.tar.gz`), archive);
  process.env.TAURI_SIGNING_PRIVATE_KEY_PATH = path.join(dir, "test.key");
  process.env.TAURI_SIGNING_PRIVATE_KEY_PASSWORD = "";
  signer("sign", "--app-version", version, archive);
  const bytes = fs.readFileSync(archive);
  const files = { [name]: bytes, [`${name}.sig`]: fs.readFileSync(`${archive}.sig`), [`${name}.sha256`]: Buffer.from(hash(bytes)) };
  const url = `${base}/Bezgelor/dred/releases/download/v${version}/`;
  const assets = Object.keys(files).map((n) => ({ name: n, size: files[n].length, browser_download_url: url + n }));
  const server = http.createServer((req, res) => {
    if (req.url.startsWith("/repos/Bezgelor/dred/releases?")) res.end(JSON.stringify([{ tag_name: `v${version}`, body: "Update test", assets }]));
    else if (Object.hasOwn(files, path.basename(req.url))) res.end(files[path.basename(req.url)]);
    else res.writeHead(404).end();
  });
  server.listen(port, "127.0.0.1");
  await once(server, "listening");

  const log = path.join(dir, "starter.log");
  try {
    run("ditto", starter, app);
    assert.notEqual(hash(fs.readFileSync(path.join(app, EXE))), expected);
    run("open", "--stdout", log, "--stderr", log, app); // as from Finder
    await checkRestart({ app, expected, hash });
    accepted(app);
    console.log(`A Developer ID build of DRED updated itself to ${version} in /Applications.`);
  } finally {
    if (fs.existsSync(log)) console.log(fs.readFileSync(log, "utf8"));
    spawnSync("pkill", ["-x", "dred-app"]);
    server.close();
    server.closeAllConnections();
    fs.rmSync(app, { recursive: true, force: true });
  }
}

const [mode, ...args] = process.argv.slice(2);
if (mode === "prepare" && args.length === 1) prepare(path.resolve(args[0]));
else if (mode === "check" && args.length === 4) await check(args[0], ...args.slice(1).map((p) => path.resolve(p)));
else assert.fail("usage: mac-signed.mjs prepare DIR | check VERSION STARTER.app DIST DIR");
