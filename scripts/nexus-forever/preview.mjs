// Use a disposable profile, the test catalogue and an ephemeral runtime key.
// Only run this in a test session with no other copy of DRED running.
import { spawn } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { serve } from "../../app/e2e/server.mjs";

const [app, runtime, client] = process.argv.slice(2);
if (process.platform !== "linux" || process.getuid() === 0 || !app || !runtime || !client ||
    !fs.existsSync(path.join(client, "WildStar64.exe"))) {
  throw new Error("Run as an ordinary Linux user with paths to the debug app, nexus-local and Client64.");
}
process.umask(0o077);
const home = fs.mkdtempSync(path.join(os.homedir(), "dred-nexus-test-"));
const data = path.join(home, ".local/share/dred");
const addons = path.join(home, "Addons");
fs.mkdirSync(data, { recursive: true });
fs.mkdirSync(addons);
// Keep any simulated mod installs inside the test profile.
const selected = path.join(home, "Client64");
fs.mkdirSync(selected);
fs.symlinkSync(path.resolve(client, "WildStar64.exe"), path.join(selected, "WildStar64.exe"));
fs.symlinkSync(path.resolve(client, "../Patch"), path.join(home, "Patch"));
const helper = fs.readFileSync(runtime);
const target = "linux-x86_64";
const digest = crypto.createHash("sha256").update(helper).digest("hex");
const manifest = Buffer.from(JSON.stringify({
  target, protocol: 1, version: "0.1.0", min_dred: "0.2.3", client_build: 16042,
  helper_sha256: digest, helper_size: helper.length,
}));
const { privateKey, publicKey } = crypto.generateKeyPairSync("ed25519");
const server = await serve(() => {});
try {
  server.runtime(target, {
    "manifest.json": manifest, "manifest.sig": crypto.sign(null, manifest, privateKey), [digest]: helper,
  }, "nexus");
  fs.writeFileSync(path.join(data, "state.json"), JSON.stringify({
    server: server.base, addons_dir: addons, client_dir: selected,
  }));
  const env = { ...process.env };
  for (const k of Object.keys(env)) {
    if (k.startsWith("XDG_") && k !== "XDG_RUNTIME_DIR" || k.startsWith("DRED_")) delete env[k];
  }
  Object.assign(env, {
    HOME: home, DRED_APP_DEV_KEY: server.key, DRED_DEV_NEXUS_FEED: server.base + "/nexus",
    DRED_DEV_NEXUS_PUBLIC_KEY: publicKey.export({type:"spki",format:"der"}).subarray(-32).toString("base64"),
  });
  console.log("Private test profile (kept after exit):", home);
  console.log("Use Browse to install NexusForever Server. Ignore the simulated addons and mods.");
  const child = spawn(path.resolve(app), [], { env, stdio: "inherit" });
  await new Promise((resolve, reject) => {
    child.once("error", reject);
    child.once("exit", code => { process.exitCode = code ?? 1; resolve(); });
  });
} finally {
  server.close();
}
