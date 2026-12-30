// Only the disposable starter trusts the loopback feed and temporary test key.
// The offer is the unmodified release bundle from the previous build step.
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { setTimeout as wait } from "node:timers/promises";

export async function openUpgrade({ base, publicKey, tmp, cli, expected, hash }) {
  assert(process.platform === "darwin" && process.env.GITHUB_ACTIONS === "true");
  assert.match(base, /^http:\/\/127\.0\.0\.1:\d+$/);
  const app = path.join(tmp, "running", "DRED.app");
  const exe = path.join(app, "Contents/MacOS/dred-app");
  const api = "src-tauri/src/update.rs", ui = "src/main.ts";
  const source = fs.readFileSync(api, "utf8"), view = fs.readFileSync(ui, "utf8");
  const starter = source
    .replace("Source::github(REPO).ok()?", `Source::github_with_api_base(REPO, "${base}").ok()?`)
    .replace("key: KEY.into(), current: env!(\"CARGO_PKG_VERSION\")", `key: "${publicKey}".into(), current: "0.1.0"`);
  assert(starter.includes(base) && starter.includes(publicKey));
  const auto = view.replace(/(box\.replaceChildren\(.*go\);)/, "$1\n  setTimeout(() => go.click(), 1500);");
  assert.notEqual(view, auto);
  try {
    fs.writeFileSync(api, starter);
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
    fs.writeFileSync(ui, view);
    execFileSync("npm", ["run", "build"], { stdio: "inherit" });
  }
  assert.notEqual(hash(fs.readFileSync(exe)), expected);
  const child = spawn(exe, [], { stdio: "inherit" });
  try {
    // Tauri can exec in place. Check the inode of the mapped executable, not just
    // the process name or the bytes at its path, which can change under it.
    for (let i = 0; i < 90; i++) {
      await wait(1000);
      if (hash(fs.readFileSync(exe)) !== expected) continue;
      const inode = String(fs.statSync(exe).ino);
      const pids = execFileSync("ps", ["-axo", "pid=,comm="], { encoding: "utf8" })
        .split("\n").filter(line => line.endsWith("/DRED.app/Contents/MacOS/dred-app")).map(line => line.trim().split(/\s+/)[0]);
      if (pids.length !== 1) continue;
      const files = execFileSync("lsof", ["-a", "-p", pids[0], "-d", "txt", "-Fi"], { encoding: "utf8" });
      if (!files.split("\n").includes("i" + inode)) continue;
      execFileSync("codesign", ["--verify", "--deep", "--strict", app]);
      assert.deepEqual(fs.readdirSync(path.dirname(app)), ["DRED.app"]);
      console.log("Update and restart loaded the signed replacement in a single running DRED.");
      return;
    }
    assert.fail("The running Mac app did not restart into the verified update");
  } finally {
    child.kill();
  }
}
