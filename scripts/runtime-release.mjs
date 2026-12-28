// Offline staging only. Never publish files or load a key on the download host.
import { createHash, createPrivateKey, createPublicKey, sign, verify } from "node:crypto";
import { lstatSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { pathToFileURL } from "node:url";

function check(condition, message) {
  if (!condition) throw new Error(message);
}

function manifest(target, version, bytes, service, plugin) {
  check(["linux-x86_64", "windows-x86_64"].includes(target), "Unknown runtime target");
  const number = "(0|[1-9][0-9]{0,8})";
  check(
    new RegExp("^" + [number, number, number].join("[.]") + "$").test(version),
    "Expected major.minor.patch",
  );
  check(bytes.length > 0 && bytes.length <= 256 * 1024 ** 2, "Bad package size");
  if (target === "linux-x86_64" && (service === "nexus-forever" || (plugin && bytes[0] === 35))) {
    const header = Buffer.from("#!/usr/bin/python3 -I\nPK\x03\x04");
    check(bytes.subarray(0, header.length).equals(header), "Expected Linux Python zipapp");
  } else if (target === "linux-x86_64") {
    check(
      bytes.length >= 20 &&
        bytes.subarray(0, 5).toString("hex") === "7f454c4602" &&
        bytes[5] === 1 &&
        bytes.readUInt16LE(18) === 62,
      "Expected Linux x86-64 ELF",
    );
  } else {
    check(bytes.length >= 64, "Truncated Windows package");
    const offset = bytes.readUInt32LE(60);
    check(
      offset >= 64 &&
        offset <= bytes.length - 6 &&
        bytes.toString("hex", 0, 2) === "4d5a" &&
        bytes.readUInt32LE(offset) === 0x4550 &&
        bytes.readUInt16LE(offset + 4) === 0x8664,
      "Expected Windows x86-64 PE",
    );
  }
  return {
    ...(plugin && !["bezgelor-server","nexus-forever"].includes(service) ? {project:service} : {}),
    protocol: 1,
    target,
    version,
    min_dred: plugin?.minDred ?? (service === "nexus-forever" ? "0.2.3" : "0.2.0"),
    client_build: 16042,
    helper_sha256: createHash("sha256").update(bytes).digest("hex"),
    helper_size: bytes.length,
  };
}

export function stage(key, pin, version, linux, windows, out, service = "bezgelor", plugin) {
  if (plugin) {
    const slug = /^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$/;
    const feed = service === "bezgelor-server" ? "bezgelor" : service;
    const spec = plugin.runtime;
    check(service === plugin.project && service !== "bezgelor" && slug.test(service) &&
      plugin.kind === "plugin" && plugin.hostApi === 2 && plugin.protocol === 1 &&
      spec?.feed === "https://dred.bezgelor.com/runtimes/" + feed && spec.publicKey === pin &&
      plugin.permissions?.includes("runtime.manage") && typeof spec.clientOnPlay === "boolean" &&
      typeof spec.executable === "string" && slug.test(spec.executable) &&
      !/^(con|prn|aux|nul|com[0-9]|lpt[0-9])$/.test(spec.executable), "Invalid runtime declaration");
    const match = /^(0|[1-9][0-9]{0,8})[.](0|[1-9][0-9]{0,8})[.](0|[1-9][0-9]{0,8})$/.exec(plugin.minDred);
    check(match && (+match[1] > 0 || +match[2] > 2 || (+match[2] === 2 && +match[3] >= 4)), "Invalid minimum DRED version");
  } else check(["bezgelor", "nexus-forever"].includes(service), "Unknown service");
  check(key.asymmetricKeyType === "ed25519", "Expected an Ed25519 key");
  const pub = createPublicKey(key);
  check(
    Buffer.from(pub.export({ format: "jwk" }).x, "base64url").toString("base64") === pin,
    "Wrong runtime key",
  );
  const files = [
    ...(service === "nexus-forever" && linux === "-" ? [] : [["linux-x86_64", linux]]),
    ["windows-x86_64", windows],
  ];
  const offers = files.map(([target, file]) => {
    const info = lstatSync(file);
    check(info.isFile() && info.size <= 256 * 1024 ** 2, "Expected a regular package up to 256 MiB");
    const bytes = readFileSync(file);
    const offer = manifest(target, version, bytes, service, plugin);
    const json = Buffer.from(JSON.stringify(offer));
    const signature = sign(null, json, key);
    check(verify(null, json, pub, signature), "Runtime signature did not verify");
    return { offer, bytes, json, signature };
  });
  // A fresh destination prevents accidental replacement of a previous release.
  mkdirSync(out);
  for (const { offer, bytes, json, signature } of offers) {
    const dir = join(out, offer.target);
    mkdirSync(dir);
    mkdirSync(join(dir, "active"));
    writeFileSync(join(dir, offer.helper_sha256), bytes, { flag: "wx" });
    writeFileSync(join(dir, "active", "manifest.json"), json, { flag: "wx" });
    writeFileSync(join(dir, "active", "manifest.sig"), signature, { flag: "wx" });
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const [keyPath, version, linux, windows, out] = process.argv.slice(2);
  const path = process.env.DRED_RUNTIME_PLUGIN;
  const plugin = path ? JSON.parse(readFileSync(path, "utf8")) : undefined;
  if (path) check(plugin?.runtime && plugin.project && !process.env.DRED_RUNTIME_SERVICE, "Choose one plugin manifest");
  const service = plugin?.project ?? process.env.DRED_RUNTIME_SERVICE ?? "bezgelor";
  const pin = service === "nexus-forever" ? process.env.DRED_NEXUS_PUBLIC_KEY : process.env.DRED_RUNTIME_PUBLIC_KEY;
  if (service === "nexus-forever") {
    check(pin && pin !== process.env.DRED_RUNTIME_PUBLIC_KEY, "Set a dedicated DRED_NEXUS_PUBLIC_KEY");
  }
  check(
    out && pin,
    "Set the runtime public key and pass key.pem version linux.bin windows.exe NEW_DIRECTORY",
  );
  const pem = readFileSync(keyPath);
  check(pem.toString().startsWith("-----BEGIN ENCRYPTED PRIVATE KEY-----"), "Use an encrypted PKCS#8 key");
  check(!process.stdin.isTTY, "Pipe the passphrase from a secret manager");
  const passphrase = readFileSync(0, "utf8").replace(/\r?\n$/, "");
  stage(createPrivateKey({ key: pem, passphrase }), pin, version, linux, windows, out, service, plugin);
}
