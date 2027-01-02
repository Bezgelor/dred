// Only the disposable starter trusts the loopback feed and temporary test key.
// The offer is the unmodified release bundle from the previous build step.
import assert from "node:assert/strict";
import { execFileSync, spawn, spawnSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { setTimeout as wait } from "node:timers/promises";

const program = "Contents/MacOS/dred-app";

// Writes an older-looking DRED to `app`, signed ad hoc. Run from the app folder of the
// source, after its release bundle is built.
export function buildStarter({ base, publicKey, cli, app }) {
  assert(process.platform === "darwin" && process.env.GITHUB_ACTIONS === "true");
  assert.match(base, /^http:\/\/127\.0\.0\.1:\d+$/);
  const exe = path.join(app, program);
  const api = "src-tauri/src/update.rs", ui = "src/main.ts", lib = "src-tauri/src/lib.rs";
  const commands = fs.readFileSync(lib, "utf8");
  const source = fs.readFileSync(api, "utf8"), view = fs.readFileSync(ui, "utf8");
  const starter = source
    .replace("Source::github(REPO).ok()?", `Source::github_with_api_base(REPO, "${base}").ok()?`)
    .replace("key: KEY.into(), current: env!(\"CARGO_PKG_VERSION\")", `key: "${publicKey}".into(), current: "0.1.0"`);
  assert(starter.includes(base) && starter.includes(publicKey));
  const auto = view.replace(/(box\.replaceChildren\(.*go\);)/, "$1\n  setTimeout(() => go.click(), 1500);");
  assert.notEqual(view, auto);
  try {
    fs.writeFileSync(api, starter);
    fs.writeFileSync(lib, commands
      .replace("spawn_blocking(update::find)", 'spawn_blocking(|| { let result = update::find(); eprintln!("Test update check: {:?}", result.as_ref().map(|x| x.is_some())); result })')
      .replace("spawn_blocking(move || update::install(&version))", 'spawn_blocking(move || { let result = update::install(&version); eprintln!("Test install: {:?}", result); result })')
      .replace("handle.restart()", 'eprintln!("Restarting after update"); handle.restart()'));
    fs.writeFileSync(ui, auto);
    // Reuse compiled dependencies but never repack the release image.
    const env = { ...process.env };
    delete env.TAURI_SIGNING_PRIVATE_KEY_PATH;
    delete env.TAURI_SIGNING_PRIVATE_KEY_PASSWORD;
    execFileSync(process.execPath, [cli, "build", "--no-bundle"], {
      stdio: "inherit", env
    });
    execFileSync("ditto", ["target/release/bundle/macos/DRED.app", app]);
    fs.copyFileSync("target/release/dred-app", exe);
    execFileSync("codesign", ["--force", "--sign", "-", app]);
  } finally {
    fs.writeFileSync(api, source);
    fs.writeFileSync(lib, commands);
    fs.writeFileSync(ui, view);
    execFileSync("npm", ["run", "build"], { stdio: "inherit" });
  }
}

// Waits for the one running DRED to be the release whose executable hashes to `expected`.
export async function checkRestart({ app, expected, hash }) {
  const exe = path.join(app, program);
  let stage = "waiting for replacement on disk";
  // Tauri can exec in place. Check the inode of the mapped executable, not just
  // the process name or the bytes at its path, which can change under it.
  for (let i = 0; i < 90; i++) {
    await wait(1000);
    if (hash(fs.readFileSync(exe)) !== expected) continue;
    const inode = String(fs.statSync(exe, { bigint: true }).ino);
    // macOS ps can shorten the command name. Check the actual executable
    // mapping of the only DRED process using the native file identifier.
    const processes = spawnSync("pgrep", ["-x", "dred-app"], { encoding: "utf8" });
    const pids = processes.stdout.trim().split(/\s+/).filter(Boolean);
    stage = "waiting for one DRED process, found " + pids.length;
    if (pids.length !== 1) continue;
    const files = spawnSync("lsof", ["-a", "-p", pids[0], "-d", "txt", "-Fin"], { encoding: "utf8" });
    stage = "waiting for mapped inode " + inode + " in PID " + pids[0] + " (lsof status " + files.status + ")";
    if (files.status !== 0 || !files.stdout.split("\n").includes("i" + inode)) continue;
    execFileSync("codesign", ["--verify", "--deep", "--strict", app]);
    assert(!fs.readdirSync(path.dirname(app)).some((f) => f.startsWith(".praeco-")), "The update left files behind");
    console.log("Update and restart loaded the signed replacement in a single running DRED.");
    return;
  }
  assert.fail("The running Mac app did not restart into the verified update: " + stage);
}

export async function openUpgrade({ base, publicKey, tmp, cli, expected, hash }) {
  const app = path.join(fs.realpathSync(tmp), "running", "DRED.app");
  const exe = path.join(app, program);
  buildStarter({ base, publicKey, cli, app });
  assert.notEqual(hash(fs.readFileSync(exe)), expected);
  const child = spawn(exe, [], { stdio: "inherit" });
  child.on("exit", (code, signal) => console.log("Starter exited", code, signal));
  try {
    await checkRestart({ app, expected, hash });
    assert.deepEqual(fs.readdirSync(path.dirname(app)), ["DRED.app"]);
  } finally {
    child.kill();
  }
}
