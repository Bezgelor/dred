import assert from "node:assert/strict";
import { test } from "node:test";
import { checkReleaseSet } from "./release-files.mjs";

const win = "windows-x86_64", linux = "linux-x86_64";
const mac = "darwin-aarch64", update = "darwin-aarch64-update";

test("a release keeps both installer links, in either order", () => {
  for (const platforms of [[win, linux], [linux, win], [mac, linux, update, win]]) {
    assert.doesNotThrow(() => checkReleaseSet(platforms));
  }
});

test("incomplete sets and duplicate installers are refused", () => {
  for (const platforms of [[], [win], [linux], [mac, update], [win, mac, update], [linux, mac, update],
    [win, linux, mac], [win, linux, update], [win, linux, linux], [win, linux, mac, mac, update]]) {
    assert.throws(() => checkReleaseSet(platforms), /missing|duplicate/i, platforms.join(", "));
  }
});
