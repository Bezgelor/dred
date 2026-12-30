// Only in a fresh CI machine. Installs the pinned previous public build and
// upgrades it twice, using the old Tauri client and then the new Praeco client.
// macOS has no such build, so there a stand-in for the previous version is upgraded once.
import { installerName } from "../installer-name.mjs";
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { once } from "node:events";
import { setTimeout as wait } from "node:timers/promises";

assert.equal(process.env.GITHUB_ACTIONS, "true", "only run on a disposable CI machine");
const win = process.platform === "win32", mac = process.platform === "darwin";
const version = JSON.parse(fs.readFileSync("package.json")).version;
const suffix = win ? "x64-setup.exe" : mac ? "aarch64.app.tar.gz" : "amd64.AppImage";
const platform = win ? "windows-x86_64" : mac ? "darwin-aarch64-update" : "linux-x86_64";
const bundle = `DRED_${version}_${suffix}`;
const name = installerName(version, platform);
assert.notEqual(name, bundle, "0.1.1 must not offer a new-key installer");
const old = `DRED_0.1.0_${suffix}`;
const pinned = win ? "ee113f6450b8740679e5cbaa18c42179f28b57132be6745b2f2f20c406660b06" :
  "d79b5466bbbc6bbdb1caca4b7b6735466a09b2f837b6a42652489890519a55d8";
const hash = data => crypto.createHash("sha256").update(data).digest("hex");
const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "dred-upgrade-"));
const installer = path.join(tmp, old);
const file = path.resolve("target/release/bundle", win ? "nsis" : mac ? "dmg" : "appimage", bundle);
const bytes = fs.readFileSync(file);
const program = "DRED.app/Contents/MacOS/dred-app";
const expected = win ? fs.readFileSync("target/installed.sha256", "ascii").trim() :
  mac ? hash(fs.readFileSync(path.resolve("target/release/bundle/macos", program))) : hash(bytes);
if (!mac) {
  execFileSync(win ? "curl.exe" : "curl", ["-fsSL", "--retry", "3", "-o", installer, "https://dred.bezgelor.com/app/" + old]);
  assert.equal(hash(fs.readFileSync(installer)), pinned);
}

// Use Tauri's real signing tool with a throwaway CI key. Nothing signed here
// leaves the temp directory or uses the production key.
const cli = path.resolve("node_modules/@tauri-apps/cli/tauri.js");
const signer = (...args) => execFileSync(process.execPath, [cli, "signer", ...args], { stdio: "ignore" });
const key = path.join(tmp, "test.key");
signer("generate", "--ci", "-w", key);
const copy = path.join(tmp, name);
fs.copyFileSync(file, copy);
process.env.TAURI_SIGNING_PRIVATE_KEY_PATH = key;
process.env.TAURI_SIGNING_PRIVATE_KEY_PASSWORD = "";
function sign(v) {
  signer("sign", "--app-version", v, copy);
  return fs.readFileSync(copy + ".sig", "utf8").trim();
}
const replay = sign("0.1.0");
const signature = sign(version);
let sig = signature;
const notes = "Upgrade test";
const server = http.createServer((req, res) => {
  const url = base + "/Bezgelor/dred/releases/download/v" + version + "/";
  const files = { [name]: bytes, [name + ".sig"]: sig, [name + ".sha256"]: hash(bytes) };
  const assets = Object.keys(files).map(n => ({ name: n, size: files[n].length, browser_download_url: url + n }));
  if (req.url === "/latest.json") {
    res.end(JSON.stringify({ version, notes, platforms: { [platform]: { url: url + name, signature } } }));
  } else if (req.url.startsWith("/repos/Bezgelor/dred/releases?")) {
    res.end(JSON.stringify([{ tag_name: "v" + version, body: notes, assets }]));
  } else if (Object.hasOwn(files, path.basename(req.url))) {
    res.end(files[path.basename(req.url)]);
  } else {
    res.writeHead(404).end();
  }
});
server.listen(0, "127.0.0.1");
await once(server, "listening");
const base = "http://127.0.0.1:" + server.address().port;
const ps = command => execFileSync("powershell.exe", ["-NoProfile", "-Command", command], { encoding: "utf8" }).trim();
async function upgrade(engine, exe) {
  const env = { ...process.env, TEST_RELEASE_API: base, TEST_ENGINE: engine, TEST_INSTALLED_EXE: exe,
    TEST_RELEASE_KEY: fs.readFileSync(key + ".pub", "utf8").trim() };
  const child = spawn("cargo", ["test", "--locked", "-p", "dred-app", "--lib",
    "update::upgrade::from_installed_version", "--", "--ignored", "--exact", "--nocapture"], { stdio: "inherit", env });
  assert.equal((await once(child, "exit"))[0], 0, engine);
}

try {
  for (const engine of mac ? ["praeco"] : ["tauri", "praeco"]) {
    let exe = path.join(tmp, "DRED.AppImage");
    if (win) {
      execFileSync(installer, ["/S"]);
      const dir = ps(String.raw`(Get-ItemProperty HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\DRED).InstallLocation.Trim('"')`);
      exe = path.join(dir, fs.readdirSync(dir).find(f => /\.exe$/i.test(f) && !/^uninstall/i.test(f)));
      assert.match(ps(`(Get-Item '${exe}').VersionInfo.ProductVersion`), /^0\.1\.0(?:\.0)?$/);
    } else if (mac) {
      execFileSync("tar", ["-xzf", file, "-C", tmp]);
      exe = path.join(tmp, program);
      fs.appendFileSync(exe, "previous");
    } else {
      fs.copyFileSync(installer, exe);
      fs.chmodSync(exe, 0o755);
    }
    const before = hash(fs.readFileSync(exe));
    assert.notEqual(before, expected);
    if (engine === "praeco") {
      sig = replay;
      await upgrade("reject", exe);
      assert.equal(hash(fs.readFileSync(exe)), before);
      sig = signature;
    }
    await upgrade(engine, exe);
    if (win) {
      ps(`$ErrorActionPreference = 'Stop'
        for ($i = 0; $i -lt 90; $i++) {
          Start-Sleep 1
          $app = Get-Process -Name '${path.basename(exe, ".exe")}' -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq '${exe}' -and $_.MainWindowTitle -eq 'DRED' }
          if ($app) { Stop-Process $app; Wait-Process -InputObject $app -ErrorAction SilentlyContinue; exit 0 }
        }
        throw 'The updated app did not relaunch'`);
    }
    assert.equal(hash(fs.readFileSync(exe)), expected);
    if (mac) execFileSync("codesign", ["--verify", "--deep", "--strict", path.join(tmp, "DRED.app")]);
    console.log(`${engine} upgraded DRED 0.1.0 to ${version} on ${platform}, verified SHA-256 ${expected}`);
    if (win) {
      execFileSync(path.join(path.dirname(exe), "uninstall.exe"), ["/S"]);
      await wait(5000);
      assert(!fs.existsSync(exe));
    }
  }
  if (mac) {
    const { openUpgrade } = await import("./mac-open.mjs");
    await openUpgrade({ base, publicKey: fs.readFileSync(key + ".pub", "utf8").trim(), tmp, cli, expected, hash });
  }
} finally {
  server.close();
  fs.rmSync(tmp, { recursive: true, force: true });
}
