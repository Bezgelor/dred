// Serve only the explicitly selected proof packages to a disposable debug profile.
import { createHash, generateKeyPairSync, sign } from "node:crypto";
import { existsSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";

const [work, base, next] = process.argv.slice(2);
const { privateKey, publicKey } = generateKeyPairSync("ed25519");
const blobs = new Map();

function offer(path, version) {
  const file = statSync(path);
  if (!file.isFile() || !file.size || file.size > 256 * 1024 * 1024) {
    throw new Error("Expected a Linux Local Server proof package up to 256 MiB");
  }
  const bytes = readFileSync(path);
  const hash = createHash("sha256").update(bytes).digest("hex");
  if (blobs.has(hash)) throw new Error("Choose two different builds");
  blobs.set(hash, bytes);
  const manifest = Buffer.from(JSON.stringify({
    protocol: 1, target: "linux-x86_64", version, min_dred: "0.2.0",
    client_build: 16042, helper_sha256: hash, helper_size: bytes.length,
  }));
  return new Map([["manifest.json", manifest], ["manifest.sig", sign(null, manifest, privateKey)]]);
}

const current = offer(base, "0.1.0");
const update = next && offer(next, "0.1.1");
const server = createServer((req, res) => {
  const manifest = update && existsSync(work + "/update") ? update : current;
  const name = /^\/linux-x86_64\/([^/]+)$/.exec(req.url)?.[1];
  const body = manifest.get(name) ?? blobs.get(name);
  if (!body || req.method !== "GET") return res.writeHead(404).end();
  res.writeHead(200, { "Content-Length": body.length, "Cache-Control": "no-store" });
  res.end(body);
});
server.listen(0, "127.0.0.1", () => {
  const key = publicKey.export({ type: "spki", format: "der" }).subarray(-32);
  writeFileSync(work + "/public", key.toString("base64"));
  writeFileSync(work + "/url", "http://127.0.0.1:" + server.address().port);
});
