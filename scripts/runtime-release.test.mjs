import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { test } from "node:test";
import assert from "node:assert/strict";
import { generateKeyPairSync, verify, createHash } from "node:crypto";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { stage } from "./runtime-release.mjs";

test("both runtime offers pin their exact platform, version, bytes and signer", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "dred-release-"));
  t.after(() => rmSync(dir, { force: true, recursive: true }));
  const { privateKey, publicKey } = generateKeyPairSync("ed25519");
  const pin = Buffer.from(publicKey.export({ format: "jwk" }).x, "base64url").toString("base64");
  const linux = join(dir, "linux"),
    windows = join(dir, "windows"),
    out = join(dir, "release");
  const elf = Buffer.alloc(80),
    pe = Buffer.alloc(80);
  elf.write("7f454c460201", "hex");
  elf.writeUInt16LE(62, 18);
  pe.write("MZ");
  pe.writeUInt32LE(64, 60);
  pe.writeUInt32LE(0x4550, 64);
  pe.writeUInt16LE(0x8664, 68);
  writeFileSync(linux, elf);
  writeFileSync(windows, pe);
  assert.throws(() => stage(privateKey, "wrong", "1.2.3", linux, windows, out), /Wrong runtime key/);
  assert.throws(() => stage(privateKey, pin, "1.2.3", windows, linux, out), /Linux/);
  assert.throws(() => stage(privateKey, pin, "1.2.03", linux, windows, out), /major/);
  const plugin = {project:"demo",kind:"plugin",hostApi:2,protocol:1,minDred:"0.2.4",permissions:["runtime.manage"],
    runtime:{publicKey:pin,feed:"https://dred.bezgelor.com/runtimes/demo",executable:"demo-local",clientOnPlay:false}};
  const generic = join(dir,"demo");
  const prepare = m => stage(privateKey,pin,"2.0.0",linux,windows,generic,"demo",m);
  assert.throws(() => prepare({...plugin,project:"other"}), /runtime declaration/);
  assert.throws(() => prepare({...plugin,minDred:"0.2.3"}), /minimum/);
  assert.throws(() => prepare({...plugin,runtime:{...plugin.runtime,publicKey:"wrong"}}), /runtime declaration/);
  prepare(plugin);
  for (const os of ["windows","linux"]) {
    const active = join(generic, os + "-x86_64", "active");
    const bytes = readFileSync(join(active,"manifest.json"));
    assert.equal(JSON.parse(bytes).project, "demo");
    assert.equal(JSON.parse(bytes).min_dred, "0.2.4");
    assert.ok(verify(null,bytes,publicKey,readFileSync(join(active,"manifest.sig"))));
  }
  const keyPath = join(dir, "test.pem");
  const passphrase = "temporary test key";
  writeFileSync(
    keyPath,
    privateKey.export({ type: "pkcs8", format: "pem", cipher: "aes-256-cbc", passphrase }),
    { mode: 0o600 },
  );
  const cli = fileURLToPath(new URL("./runtime-release.mjs", import.meta.url));
  const run = (input) =>
    spawnSync(process.execPath, [cli, keyPath, "1.2.3", linux, windows, out], {
      input,
      encoding: "utf8",
      env: { ...process.env, DRED_RUNTIME_PUBLIC_KEY: pin },
    });
  assert.notEqual(run("mistyped").status, 0);
  const result = run(passphrase + "\n");
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stdout, "");
  const release = () => stage(privateKey, pin, "1.2.3", linux, windows, out);
  assert.throws(release, /EEXIST/);
  for (const [target, bytes] of [
    ["linux-x86_64", elf],
    ["windows-x86_64", pe],
  ]) {
    const read = (name) => readFileSync(join(out, target, name));
    const sig = read("active/manifest.sig"),
      json = read("active/manifest.json");
    assert.equal(sig.length, 64);
    assert.ok(verify(null, json, publicKey, sig));
    assert.ok(!verify(null, Buffer.concat([json, Buffer.from(" ")]), publicKey, sig));
    const digest = createHash("sha256").update(bytes).digest("hex");
    assert.deepEqual(JSON.parse(json), {
      protocol: 1,
      target,
      version: "1.2.3",
      min_dred: "0.2.0",
      client_build: 16042,
      helper_size: 80,
      helper_sha256: digest,
    });
    assert.deepEqual(read(digest), bytes);
  }
});

test("a NexusForever Windows preview can be staged independently of Bezgelor and Linux", (t) => {
  const dir = mkdtempSync(join(tmpdir(), "dred-nexus-"));
  t.after(() => rmSync(dir, { force: true, recursive: true }));
  const { privateKey, publicKey } = generateKeyPairSync("ed25519");
  const pin = publicKey.export({ type: "spki", format: "der" }).subarray(-32).toString("base64");
  const windows = join(dir, "nexus-local.exe");
  const pe = Buffer.alloc(80);
  pe.write("MZ");
  pe.writeUInt32LE(64, 60);
  pe.writeUInt32LE(0x4550, 64);
  pe.writeUInt16LE(0x8664, 68);
  writeFileSync(windows, pe);
  const linux = join(dir, "nexus-local");
  const both = join(dir, "both");
  writeFileSync(linux, "#!/usr/bin/python3 -I\\nPK\\x03\\x04");
  assert.throws(() => stage(privateKey, pin, "0.1.1", linux, windows, both, "nexus-forever"), /Linux/);
  const zip = Buffer.from("#!/usr/bin/python3 -I\nPK\x03\x04");
  writeFileSync(linux, zip);
  assert.throws(() => stage(privateKey, pin, "0.1.1", linux, windows, both), /ELF/);
  stage(privateKey, pin, "0.1.1", linux, windows, both, "nexus-forever");
  const offer = JSON.parse(readFileSync(join(both, "linux-x86_64/active/manifest.json")));
  assert.equal(offer.helper_sha256, createHash("sha256").update(zip).digest("hex"));
  assert.equal(offer.min_dred, "0.2.3");
  const out = join(dir, "windows-only");
  assert.throws(() => stage(privateKey, pin, "0.1.0", "-", windows, out, "other"), /Unknown service/);
  stage(privateKey, pin, "0.1.0", "-", windows, out, "nexus-forever");
  const manifest = readFileSync(join(out, "windows-x86_64/active/manifest.json"));
  assert.equal(JSON.parse(manifest).min_dred, "0.2.3");
  assert.ok(verify(null, manifest, publicKey, readFileSync(join(out, "windows-x86_64/active/manifest.sig"))));
  assert.throws(() => readFileSync(join(out, "linux-x86_64/active/manifest.json")), /ENOENT/);
});
