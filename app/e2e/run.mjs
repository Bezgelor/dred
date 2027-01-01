// Presses the real app's buttons and looks at the files it leaves (README.md).
//   node e2e/run.mjs                  every screen, against a stand-in server
//   node e2e/run.mjs --live           a first visit to dred.bezgelor.com
//   node e2e/run.mjs --installed EXE  the same with an installed app, as players get it (Windows)
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { fileURLToPath } from "node:url";
import { QUEST_LOG, serve } from "./server.mjs";

const LIVE = "https://dred.bezgelor.com";
const windows = process.platform === "win32";
const here = path.dirname(fileURLToPath(import.meta.url)), app = path.dirname(here);
const [mode, given] = process.argv.slice(2);
const work = path.join(app, "target", "e2e", mode ? "live" : "walk"), shots = path.join(work, "shots");
if (![undefined, "--live", "--installed"].includes(mode) || (mode === "--installed" && !(windows && given))) throw new Error("usage: run.mjs [--live | --installed EXE]");
// Windows has no home folder to swap for an empty one: this replaces the app's own data there.
if (windows && !process.env.CI) throw new Error("on Windows this overwrites DRED's data and an Addons folder: run it on a build machine, with CI set");

fs.rmSync(work, { recursive: true, force: true });
fs.mkdirSync(shots, { recursive: true });

// An empty player's computer.
const home = windows ? null : fs.mkdtempSync(path.join(os.tmpdir(), "dred-e2e-"));
const data = windows ? path.join(process.env.APPDATA, "dred") : path.join(home, ".local/share/dred");
const roaming = windows ? process.env.APPDATA : path.join(home, ".local/share/bezgelor/prefix/drive_c/users/steamuser/AppData/Roaming");
const addons = path.join(roaming, "NCSOFT", "WildStar", "Addons");
const game = windows ? "C:\\Games\\WildStar" : path.join(home, "game");
const client = path.join(game, "Client64"), opened = home && path.join(home, "opened");
const env = { ...process.env };
if (home) {
  for (const k of Object.keys(env)) if (k.startsWith("XDG_") && k !== "XDG_RUNTIME_DIR") delete env[k];
  Object.assign(env, { HOME: home, PATH: `${path.join(home, "bin")}:${env.PATH}` });
}
const write = (file, text, mode) => {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, text, { mode });
};
function computer() {
  for (const d of [data, addons, game]) fs.rmSync(d, { recursive: true, force: true });
  write(path.join(client, "WildStar64.exe"), "game");
  write(path.join(addons, "HandMade", "toc.xml"), "<Addon Name='HandMade' APIVersion='12'/>");
  if (!home) return;
  write(path.join(home, ".config/bezgelor/linux.conf"), `CLIENT_DIR="${game}"\n`);
  write(path.join(home, "bin/xdg-open"), `#!/bin/sh\necho "$@" >>"${opened}"\n`, 0o755);
}
const state = (server, more) => write(path.join(data, "state.json"), JSON.stringify({ server, ...more }));

// A debug app, whose UI also runs one of the walks.
function build(script) {
  const ui = path.join(work, "ui");
  execFileSync("npm", ["run", "build"], { cwd: app, stdio: "inherit", shell: windows });
  fs.cpSync(path.join(app, "ui"), ui, { recursive: true });
  for (const f of ["page.js", script]) fs.copyFileSync(path.join(here, f), path.join(ui, "js", f));
  if (script === "live.js") fs.appendFileSync(path.join(ui, "js", script), `const tell = (m) => call("search", { search: { q: "e2e " + m, page: 1 } });\nlive(tell).then(() => tell("done"), (e) => tell("failed " + e.message));\n`);
  const main = `<script type="module" src="js/main.js"></script>`, page = path.join(ui, "index.html"), html = fs.readFileSync(page, "utf8");
  assert(html.includes(main), "the page no longer loads js/main.js this way");
  fs.writeFileSync(page, html.replace(main, `${main}\n<script type="module" src="js/${script}"></script>`));
  const now = new Date();
  fs.utimesSync(path.join(app, "src-tauri/src/lib.rs"), now, now); // the UI is built into the program
  execFileSync("cargo", ["build", "--locked", "--features", "custom-protocol", "-p", "dred-app"], {
    cwd: app, stdio: "inherit", env: { ...process.env, TAURI_CONFIG: JSON.stringify({ build: { frontendDist: path.relative(path.join(app, "src-tauri"), path.join(work, "ui")).replaceAll("\\", "/") } }) },
  });
  return path.join(process.env.CARGO_TARGET_DIR ?? path.join(app, "target"), "debug", windows ? "dred-app.exe" : "dred-app");
}

// Chromium's debugging connection into the app's window; Windows only, as WebKit has none.
const PORT = 9333;
// A build machine runs everything as administrator, and WebView2 then takes the flag from a
// machine-wide setting only: not from WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS.
function debuggable(exe) {
  const flags = `--remote-debugging-port=${PORT} --disable-backgrounding-occluded-windows --disable-renderer-backgrounding`;
  execFileSync("reg", ["add", "HKLM\\Software\\Policies\\Microsoft\\Edge\\WebView2\\AdditionalBrowserArguments", "/v", path.basename(exe), "/t", "REG_SZ", "/d", flags, "/f"]);
}
async function debug() {
  for (let i = 0; i < 60; i++, await sleep(500)) {
    const page = await fetch(`http://127.0.0.1:${PORT}/json`).then((r) => r.json()).then((l) => l.find((t) => t.type === "page"), () => null);
    if (!page) continue;
    const ws = new WebSocket(page.webSocketDebuggerUrl), waiting = new Map(), heard = {};
    await new Promise((ok, no) => Object.assign(ws, { onopen: ok, onerror: () => no(new Error("no debugging connection")) }));
    let n = 0;
    ws.onmessage = ({ data }) => {
      const m = JSON.parse(data);
      if (m.method) return heard[m.method]?.(m.params);
      const { ok, no } = waiting.get(m.id);
      if (m.error) no(new Error(m.error.message));
      else ok(m.result);
    };
    const send = (method, params = {}) => new Promise((ok, no) => {
      waiting.set(++n, { ok, no });
      ws.send(JSON.stringify({ id: n, method, params }));
    });
    return { send, heard, close: () => ws.close() };
  }
  const browsers = execFileSync("powershell", ["-NoProfile", "-Command", "Get-CimInstance Win32_Process -Filter \"Name='msedgewebview2.exe'\" | ForEach-Object { $_.CommandLine }"], { encoding: "utf8" });
  throw new Error(`nothing answers on the debugging port. WebView2 runs as:\n${browsers.slice(0, 3000) || "nothing"}`);
}

let window_; // the debugging connection of the app that runs
async function picture(name) {
  const file = path.join(shots, `${name}.png`);
  if (!windows) {
    // WebKit can answer the walk before Xvfb has painted the first frame.
    // Keep the current page open until the capture contains more than the
    // blank window and desktop. A window that stays blank fails the walk.
    const start = Date.now();
    for (;;) {
      execFileSync("import", ["-window", "root", file]);
      if (name === "failed") return;
      const colors = Number(execFileSync("identify", ["-format", "%k", file], { encoding: "utf8" }));
      if (colors > 2) return;
      if (Date.now() - start >= 5000) throw new Error(`${name} screenshot stayed blank for five seconds`);
      console.log(`  ${name}: blank frame after ${Date.now() - start} ms, waiting for paint`);
      await sleep(200);
    }
  }
  window_ ??= await debug();
  fs.writeFileSync(file, Buffer.from((await window_.send("Page.captureScreenshot")).data, "base64"));
}

// Starts the app, gives every message of the walk to `on`, and stops the app at the last one.
async function play(exe, args, key, start, on) {
  if (windows) debuggable(exe);
  const log = fs.openSync(path.join(work, "app.log"), "a");
  const p = spawn(exe, args, {
    stdio: ["ignore", log, log],
    env: { ...env, DRED_APP_DEV_KEY: key },
  });
  const gone = new Promise((_, no) => {
    p.on("error", no);
    p.on("exit", (code) => no(new Error(`the app stopped with ${code}`)));
  });
  gone.catch(() => {});
  const late = AbortSignal.timeout(6 * 60_000);
  const slow = new Promise((_, no) => late.addEventListener("abort", () => no(new Error("the walk did not finish in 6 minutes"))));
  slow.catch(() => {});
  let tell;
  const done = new Promise((ok, no) => {
    tell = async (m) => {
      try {
        if (m === "done") return ok();
        if (m.startsWith("failed ")) throw new Error(m.slice(7));
        if (m.startsWith("picture ")) return await picture(m.slice(8));
        if (m.startsWith("passed ")) return void console.log(`  ${m}`);
        await on(m, exe, p.pid);
        console.log(`  checked: ${m}`);
      } catch (e) {
        no(e);
      }
    };
  });
  done.catch(() => {});
  try {
    await Promise.race([start(tell), gone, slow]);
    await Promise.race([done, gone, slow]);
  } catch (e) {
    await picture("failed").catch((x) => console.error(`no picture: ${x.message}`));
    throw e;
  } finally {
    window_?.close();
    window_ = undefined;
    const ended = p.exitCode === null && p.signalCode === null ? new Promise((r) => p.once("exit", r)) : null;
    p.kill();
    await ended;
  }
}

const hash = (file) => crypto.createHash("sha256").update(fs.readFileSync(file)).digest("hex");
const has = (...parts) => fs.existsSync(path.join(...parts));
const untouched = () => {
  assert.equal(fs.readFileSync(path.join(client, "WildStar64.exe"), "utf8"), "game");
  assert(has(addons, "HandMade", "toc.xml"), "a folder that is not DRED's is gone");
};

async function walk() {
  const exe = build("walk.js");
  const manual = path.join(client, "version.dll");
  let modified;
  let tell;
  let publishServer, publishDemo;
  const server = await serve((m) => tell(m));
  const start = async (t) => void (tell = t);
  const on = async (m, exe) => {
    if (m === "cancelled" || m === "restored") {
      assert.equal(fs.readFileSync(path.join(addons, "Ledger", "mine.lua"), "utf8"), "custom");
      if (m === "cancelled") assert(!has(addons, "CarbineLib"), "cancel installed a dependency");
      return;
    }
    if (m === "unknown mod") return write(manual, "my newer copy");
    if (m === "newer github") {
      assert.equal(fs.readFileSync(manual, "utf8"), "my newer copy");
      return write(manual, "github 0.9.2");
    }
    if (m === "current github") {
      assert.equal(fs.readFileSync(manual, "utf8"), "github 0.9.2");
      return write(manual, "github 0.9.1");
    }
    if (m === "github managed") return assert.equal(fs.readFileSync(manual, "utf8"), "github 0.9.1");
    if (m === "matching mod") {
      assert(!fs.existsSync(manual));
      write(manual, "x".repeat(420000));
      fs.utimesSync(manual, 1000000000, 1000000000);
      modified = fs.statSync(manual).mtimeMs;
      return;
    }
    if (m === "mod adopted") return assert.equal(fs.statSync(manual).mtimeMs, modified, "adoption replaced the DLL");
    if (m === "component update") return server.updateComponent();
    if (m === "component updated") return assert.equal(fs.readFileSync(path.join(client, "render.dll"), "utf8")[0], "y");
    if (m === "component present") return assert.equal(fs.statSync(path.join(client, "render.dll")).size, 420000);
    if (m === "component absent") return assert(!has(client, "render.dll"));
    if (m === "mod on") return assert.equal(fs.statSync(path.join(client, "version.dll")).size, 420000);
    if (m === "mod off") return assert(!has(client, "version.dll"), "a mod that is off is still in place");
    if (m === "new demo") return publishDemo("1.2.10");
    if (m === "new server") return publishServer("1.2.10");
    if (m === "withdraw") return server.withdraw();
    if (m === "kit offline" || m === "kit online") return server.offlineKit(m === "kit offline");
    if (m === "break files" || m === "mend files") return server.breakFiles(m === "break files");
    assert.equal(m, "link");
    const second = spawn(exe, ["dred://install/field-kit"], { stdio: "ignore", env });
    const code = await Promise.race([new Promise((r) => second.on("exit", r)), sleep(30_000, "still running", { ref: false })]);
    assert.equal(code, 0, "a second start does not hand its link over and stop");
  };

  console.log("Every screen");
  computer();
  const target = windows ? "windows-x86_64" : "linux-x86_64";
  const {publicKey, privateKey} = crypto.generateKeyPairSync("ed25519");
  env.DRED_DEV_RUNTIME_PUBLIC_KEY = publicKey.export({type:"spki",format:"der"}).subarray(-32).toString("base64");
  env.DRED_DEV_RUNTIME_FEED = server.base + "/runtime";
  const helpers = new Map();
  for (const version of ["1.2.9", "1.2.10"]) {
    execFileSync("cargo", ["build", "--locked", "-p", "dred-core", "--example", "walk_server"], {
      cwd: app, stdio: "inherit", env: { ...process.env, DRED_WALK_VERSION: version },
    });
    helpers.set(version, fs.readFileSync(path.join(path.dirname(exe), "examples", windows ? "walk_server.exe" : "walk_server")));
  }
  publishServer = version => {
    const helper = helpers.get(version);
    const sum = crypto.createHash("sha256").update(helper).digest("hex");
    const manifest = Buffer.from(JSON.stringify({target, protocol:1, version, min_dred:"0.2.0",
      client_build:16042, helper_sha256:sum, helper_size:helper.length}));
    server.runtime(target, { "manifest.json":manifest, "manifest.sig":crypto.sign(null,manifest,privateKey), [sum]:helper });
  };
  publishServer("1.2.9");
  env.DRED_DEV_RUNTIME_BASE = server.base;
  publishDemo = version => {
    const helper = helpers.get(version);
    const sum = crypto.createHash("sha256").update(helper).digest("hex");
    const manifest = Buffer.from(JSON.stringify({project:"demo-world", target, protocol:1, version, min_dred:"0.2.4",
      client_build:16042, helper_sha256:sum, helper_size:helper.length}));
    server.runtime(target, {"manifest.json":manifest, "manifest.sig":crypto.sign(null,manifest,server.demoKey), [sum]:helper}, "demo-world");
  };
  publishDemo("1.2.9");
  {
    const nexus = crypto.generateKeyPairSync("ed25519");
    env.DRED_DEV_NEXUS_PUBLIC_KEY = nexus.publicKey.export({type:"spki",format:"der"}).subarray(-32).toString("base64");
    env.DRED_DEV_NEXUS_FEED = server.base + "/nexus";
    const helper = helpers.get("1.2.9");
    const sum = crypto.createHash("sha256").update(helper).digest("hex");
    const manifest = Buffer.from(JSON.stringify({target, protocol:1, version:"1.2.9", min_dred:"0.2.3",
      client_build:16042, helper_sha256:sum, helper_size:helper.length}));
    server.runtime(target, {"manifest.json":manifest, "manifest.sig":crypto.sign(null,manifest,nexus.privateKey), [sum]:helper}, "nexus");
  }
  write(path.join(addons, "FieldKit", "toc.xml"), "x");
  write(path.join(addons, "Ledger", "mine.lua"), "custom");
  write(path.join(addons, "ManualKit", "mine.lua"), "keep this");
  write(path.join(addons, "QuestLog", "toc.xml"), QUEST_LOG.toc);
  state(server.base, { addons_dir: addons, installed: [{ project: "field-kit", name: "Field Kit", version: "1.0.0", channel: "release", folders: ["FieldKit"], how: "installed", at: 1, backups: [] }] });
  await play(exe, ["dred://install/ledger"], server.key, start, on);
  assert(!has(addons, "ManualKit"), "the removed folder is still in Addons");
  const parent = path.dirname(addons);
  const backup = fs.readdirSync(parent).find((dir) => dir.startsWith("DRED-Removed-") && has(parent, dir, "ManualKit", "mine.lua"));
  assert(backup, "no backup of the manual addon");
  assert.equal(fs.readFileSync(path.join(parent, backup, "ManualKit", "mine.lua"), "utf8"), "keep this");
  for (const [folder, version] of [["Ledger", "2.5.0"], ["FieldKit", "1.1.0"], ["CarbineLib", "1.0.0"]]) {
    assert.match(fs.readFileSync(path.join(addons, folder, "toc.xml"), "utf8"), new RegExp(`Version='${version}'`));
  }
  assert.deepEqual(fs.readdirSync(client), ["WildStar64.exe"], "the removed mod left files");
  untouched();
  if (opened) {
    assert.deepEqual(fs.readFileSync(opened, "utf8").trim().split("\n"), ["https://bezgelor.com", path.join(addons, "CarbineLib"), path.join(addons, "ManualKit"), "https://github.com/Bezgelor/dred", "https://example.org/treasure-ledger"], "what the app opened");
    assert(has(home, ".local/share/applications/dred-app-handler.desktop"), "dred:// links are not claimed");
  }

  console.log("First start");
  computer();
  state(server.base, { installed: [] });
  await play(exe, [], server.key, start, on);
  const saved = JSON.parse(fs.readFileSync(path.join(data, "state.json"), "utf8"));
  assert.equal(saved.addons_dir, addons);
  assert.equal(saved.client_dir, client);
  assert.equal(saved.prefs.check_hours, 6);
  assert(saved.prefs.auto_update && !saved.prefs.auto_native);
  untouched();
  console.log("Returning player");
  const kit = { project: "field-kit", name: "Field Kit", version: "1.0.0", channel: "release", folders: ["FieldKit"], how: "installed", at: 1, backups: [] };
  state(server.base, { ...saved, installed: [kit] });
  write(path.join(addons, "FieldKit", "toc.xml"), "x");
  await play(exe, [], server.key, start, on);
  assert.match(fs.readFileSync(path.join(addons, "FieldKit", "toc.xml"), "utf8"), /Version='1\.1\.0'/);
  server.close();
}

async function live() {
  const on = async (m, exe, pid) => {
    if (mode === "--installed" && (m === "tray" || m === "taskbar")) {
      execFileSync("powershell.exe", ["-NoProfile", "-ExecutionPolicy", "Bypass", "-File", path.join(here, "tray.ps1"), pid.toString(), exe, m === "tray" ? "1" : "0"], { timeout: 30000 });
      return;
    }
    const folders = m.match(/^addon (in|out) (.*)$/);
    if (folders) {
      const list = JSON.parse(folders[2]);
      assert(list.length, "the addon has no folders");
      for (const f of list) assert.equal(has(addons, f, "toc.xml"), folders[1] === "in", `${f} on disk`);
    } else if (m === "mod in") {
      const { releases } = await (await fetch(`${LIVE}/api/v1/projects/wsmod/releases`)).json();
      const r = releases.find((r) => r.state === "published");
      for (const f of r.files) assert.equal(hash(path.join(client, f.name)), f.sha256, `${f.name} is not the one DRED lists`);
      console.log(`  WSMod ${r.version}: ${r.files.map((f) => f.name).join(", ")}`);
    } else {
      assert.equal(m, "mod out");
      assert(!has(client, "version.dll"), "version.dll is still there");
    }
    untouched();
  };
  computer();
  if (mode === "--installed") {
    console.log(`A first visit to ${LIVE}, with ${given}`);
    const strip = (f) => fs.readFileSync(path.join(here, f), "utf8").replace(/^import .*$/gm, "").replace(/^export /gm, "");
    return play(given, [], "", async (tell) => {
      window_ = await debug();
      const { send, heard } = window_;
      heard["Runtime.bindingCalled"] = async ({ payload }) => {
        await tell(payload);
        await send("Runtime.evaluate", { expression: "heard()" }).catch(() => {}); // the app may be gone
      };
      await send("Runtime.enable");
      await send("Runtime.addBinding", { name: "tellRun" });
      const r = await send("Runtime.evaluate", {
        expression: `(() => { ${strip("page.js")}\n${strip("live.js")}
          const tell = (m) => new Promise((r) => { window.heard = r; window.tellRun(m); });
          live(tell, true).then(() => tell("done"), (e) => tell("failed " + e.message)); })()`,
      });
      if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description ?? r.exceptionDetails.text);
    }, on);
  }

  // The debug app has no other way to talk to this script, so its requests pass through here.
  const exe = build("live.js");
  console.log(`A first visit to ${LIVE}`);
  let tell, base;
  const proxy = http.createServer(async (req, res) => {
    try {
      const url = new URL(req.url, LIVE), said = url.searchParams.get("q") ?? "";
      if (said.startsWith("e2e ")) {
        await tell(said.slice(4));
        return res.end(JSON.stringify({ projects: [], total: 0, page: 1, per_page: 50 }));
      }
      const body = req.method === "POST" ? Buffer.concat(await req.toArray()) : undefined;
      const r = await fetch(url, { method: req.method, body, headers: body && { "content-type": "application/json" } });
      const type = r.headers.get("content-type") ?? "", bytes = Buffer.from(await r.arrayBuffer());
      res.writeHead(r.status, { "content-type": type });
      res.end(type.includes("json") ? bytes.toString().replaceAll(`"url": "${LIVE}`, `"url": "${base}`) : bytes);
    } catch (e) {
      console.error(`${req.url}: ${e.cause ?? e}`);
      res.writeHead(502).end();
    }
  });
  await new Promise((r) => proxy.listen(0, "127.0.0.1", r));
  base = `http://127.0.0.1:${proxy.address().port}`;
  state(base, { installed: [] });
  await play(exe, [], "", async (t) => void (tell = t), on);
  proxy.close();
}

try {
  await (mode ? live() : walk());
} catch (e) {
  console.error(e);
  const log = path.join(work, "app.log");
  if (fs.existsSync(log)) console.error(`The app's output:\n${fs.readFileSync(log, "utf8").slice(-3000)}`);
  process.exitCode = 1;
} finally {
  // A WebKit helper can finish writing its cache after the app exits.
  // Retry the entire directory walk if a late entry appears during removal.
  if (home) await fs.promises.rm(home, { recursive: true, force: true, maxRetries: 6, retryDelay: 150 });
}
if (!process.exitCode) console.log("APP E2E PASS");
process.exit();
