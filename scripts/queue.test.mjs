import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { runInNewContext } from "node:vm";

test("two approvals finish in reverse order and one can retry independently", async () => {
  const posts = [];
  const waiting = { textContent: "2 waiting" };
  const forms = [1, 2].map(id => ({
    // The two buttons named "action" shadow HTMLFormElement.action.
    action: { toString: () => "[object RadioNodeList]" },
    getAttribute(name) { return name === "action" ? "/staff/queue/" + id : null; },
    dataset: {}, controls: [{}],
    status: { classList: { add() {}, remove() {} } },
    querySelector() { return this.status; },
    querySelectorAll() { return this.controls; },
    addEventListener(_, fn) { this.submit = fn; },
  }));
  runInNewContext(readFileSync(new URL("../internal/web/static/queue.js", import.meta.url), "utf8"), {
    document: { querySelectorAll: () => forms, querySelector: s => s === "[data-waiting]" ? waiting : null },
    addEventListener() {}, setTimeout, URLSearchParams,
    FormData: class { constructor() { return [["csrf", "token"]]; } },
    fetch: (url, opts) => new Promise(resolve => posts.push({ url, opts, resolve })),
  });
  function approve(form) {
    let prevented = false;
    const request = form.submit({ submitter: { value: "approve" }, preventDefault() { prevented = true; } });
    assert.ok(prevented, "must not navigate away from other pending approvals");
    return request;
  }
  const first = approve(forms[0]);
  const second = approve(forms[1]);
  await approve(forms[0]);
  assert.equal(posts.length, 2);
  for (const [i, {url, opts}] of posts.entries()) {
    assert.equal(String(url), "/staff/queue/" + (i + 1));
    assert.equal(opts.body.get("csrf"), "token");
    assert.equal(opts.body.get("action"), "approve");
    assert.equal(opts.body.get("inline"), "1");
    assert.equal(opts.keepalive, true);
  }
  posts[1].resolve({status: 204});
  await second;
  assert.match(forms[1].status.textContent, /Approved/);
  assert.equal(waiting.textContent, "1 waiting");
  posts[0].resolve({status: 503, text: async () => ""});
  await first;
  assert.equal(forms[0].controls[0].disabled, false);
  assert.equal(forms[1].controls[0].disabled, true);
  assert.equal(waiting.textContent, "1 waiting");
  const retry = approve(forms[0]);
  posts[2].resolve({status: 204});
  await retry;
  assert.equal(waiting.textContent, "0 waiting");
});
