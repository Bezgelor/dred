// Prepare a portable private profile. Throwaway keys never go to disk.
import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { serve } from "../../app/e2e/server.mjs";
import { stage } from "../runtime-release.mjs";

const [desktop, helper, out] = process.argv.slice(2);
if (!out || !fs.statSync(desktop).isFile()) throw new Error("Expected preview desktop, Windows runtime and a new directory");
fs.mkdirSync(out, { mode: 0o700 });
const profile = path.join(out, "profile");
const plugins = path.join(profile, "plugins");
const runtime = path.join(profile, "nexus-forever", "runtime");
fs.mkdirSync(plugins, { recursive:true });
fs.mkdirSync(runtime, { recursive:true });
const { privateKey, publicKey } = crypto.generateKeyPairSync("ed25519");
const key = publicKey.export({type:"spki",format:"der"}).subarray(-32).toString("base64");
const dir = path.join(out, "staging");
stage(privateKey, key, "0.1.1", "-", helper, dir, "nexus-forever");
const target = path.join(dir, "windows-x86_64");
const active = path.join(target, "active");
const signed = fs.readFileSync(path.join(active, "manifest.json"));
if (!crypto.verify(null, signed, publicKey, fs.readFileSync(path.join(active, "manifest.sig")))) throw new Error("Invalid runtime");
for (const name of ["manifest.sig", "manifest.json"]) fs.renameSync(path.join(active, name), path.join(runtime, name));
fs.renameSync(path.join(target, JSON.parse(signed).helper_sha256), path.join(runtime, "nexus-local.exe"));
fs.rmSync(dir, {recursive:true});

const server = await serve(() => {});
try {
  const result = await fetch(server.base + "/api/v1/projects/nexus-forever/releases");
  const [release] = (await result.json()).releases;
  const bytes = Buffer.from(await (await fetch(release.file.url)).arrayBuffer());
  if (release.project !== "nexus-forever" || crypto.createHash("sha256").update(bytes).digest("hex") !== release.file.sha256)
    throw new Error("Wrong preview package");
  release.file.url = "";
  const saved = {package:{release, bytes:bytes.toString("base64")}, enabled:true, compact:false, previous:null};
  fs.writeFileSync(path.join(plugins, "plugin-nexus-forever.json"), JSON.stringify(saved));
  fs.copyFileSync(desktop, path.join(out, "DRED Preview.exe"));
  fs.copyFileSync(new URL("./TEST-WINDOWS.md", import.meta.url), path.join(out, "Read me.txt"));
  const launch = [
    "@echo off", "setlocal", 'cd /d "%~dp0" || exit /b 1',
    'set "DRED_APP_DEV_KEY=' + server.key + '"',
    'set "DRED_DEV_NEXUS_PUBLIC_KEY=' + key + '"',
    'if not exist "profile\\Addons" mkdir "profile\\Addons"',
    'if not exist "profile\\state.json" powershell.exe -NoProfile -NonInteractive -Command "$dir = (Get-Item -LiteralPath ./profile/Addons).FullName; [IO.File]::WriteAllText((Join-Path $PWD profile/state.json), (@{addons_dir=$dir} | ConvertTo-Json))"',
    'if errorlevel 1 (pause & exit /b 1)',
    '"DRED Preview.exe"',
    "if errorlevel 1 pause",
  ];
  fs.writeFileSync(path.join(out, "Start NexusForever.cmd"), launch.join("\r\n") + "\r\n");
} finally {
  server.close();
}
