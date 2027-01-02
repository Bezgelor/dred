import assert from "node:assert/strict";
import { test } from "node:test";
import { checkSignature, developerIds, tagVersion } from "./mac-package.mjs";

const id = "Developer ID Application: Someone (ABCDE12345)";
const signed = ["Identifier=com.bezgelor.dred", "CodeDirectory v=20500 size=1 flags=0x10000(runtime) hashes=1+3 location=embedded",
  `Authority=${id}`, "Authority=Developer ID Certification Authority", "Authority=Apple Root CA", "Timestamp=2 Jan 2027 at 09:00:00", ""].join("\n");

test("a release tag must match the version in Cargo.toml", () => {
  const cargo = '[workspace.package]\nversion = "0.2.11"\n';
  assert.equal(tagVersion("v0.2.11", cargo), "0.2.11");
  for (const tag of ["v0.2.12", "0.2.11", "main", "v0.2.11; true", "v0.2.11\n", "v0.2.11-rc1", ""]) {
    assert.throws(() => tagVersion(tag, cargo), undefined, JSON.stringify(tag));
  }
});

test("only Developer ID Application identities are used, once each", () => {
  const found = `  1) AA "Apple Distribution: Someone (ABCDE12345)"\n  2) BB "${id}"\n  3) CC "${id}"\n`;
  assert.deepEqual(developerIds(found), [id]);
  assert.deepEqual(developerIds("  0 valid identities found"), []);
});

test("the signature needs the identity, chain, timestamp and hardened runtime", () => {
  assert.doesNotThrow(() => checkSignature(signed, id));
  for (const [from, to] of [[id, "Developer ID Application: Other (ZZZZZ99999)"], ["Authority=Apple Root CA\n", ""],
    ["Timestamp=", "Signed Time="], ["flags=0x10000(runtime)", "flags=0x2(adhoc)"]]) {
    assert.throws(() => checkSignature(signed.replace(from, to), id), undefined, from);
  }
});
