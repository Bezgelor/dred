// Run with CHROMIUM=/path/to/chromium node --test scripts/queue-browser.test.mjs.
// Use the real controls in a disposable, offline page. Intercept every POST.
import { test } from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { pathToFileURL } from "node:url";

test("real review forms submit to separate release URLs", {skip: !process.env.CHROMIUM}, t => {
  const dir = mkdtempSync(join(tmpdir(), "dred-queue-"));
  t.after(() => rmSync(dir, {recursive: true, force: true}));
  const read = name => readFileSync(new URL("../internal/web/" + name, import.meta.url), "utf8");
  const template = read("templates/queue.html").match(/<form [^>]*class="inline decide".*?<\/form>/s)[0];
  const row = id => template.replace("{{.R.ID}}", id).replace("{{$.CSRF}}", "test")
    .replace("{{if $.D.Scans}}", "").replace("{{end}}", "");
  const dialog = read("templates/queue.html").match(/<dialog .*?<\/dialog>/s)[0];
  const page = join(dir, "queue.html");
  writeFileSync(page, `<!doctype html><meta charset="utf-8">
    <main><span data-waiting>2 waiting</span>${row(43)}${row(44)}
    <a href="/p/sample/v/1.3.0">Sample</a>${dialog}</main>
    <script>
    const posts = [];
    const finish = [];
    window.fetch = async (url, {method, body}) => {
      if (method !== "POST") return new Response("<main><h1>Sample release</h1><form></form></main>");
      posts.push([String(url), method, body.get("action"), body.get("reason"), body.get("csrf")]);
      return new Promise(resolve => finish.push(() => resolve({status: 204})));
    };
    ${read("static/queue.js")}
    const [a, b] = document.forms;
    a.querySelector('[value="approve"]').click();
    b.elements.reason.value = "Needs changes";
    b.querySelector('[value="reject"]').click();
    const pause = () => new Promise(resolve => setTimeout(resolve, 50));
    (async () => {
      const dialog = document.querySelector("dialog");
      const checks = [];
      for (const close of ["back", "escape", "x"]) {
        document.querySelector("main > a").click();
        await pause();
        checks.push(dialog.open && dialog.querySelector("h1")?.textContent === "Sample release" && !dialog.querySelector("form"));
        if (close === "back") history.back();
        if (close === "escape") dialog.dispatchEvent(new Event("cancel", {cancelable: true}));
        if (close === "x") dialog.querySelector('[aria-label="Close preview"]').click();
        await pause();
        checks.push(!dialog.open && document.querySelectorAll(".busy").length === 2);
      }
      finish[1]();
      await pause();
      checks.push(!!a.querySelector(".busy") && b.querySelector(".status").textContent === "Rejected");
      finish[0]();
      await pause();
      const statuses = Array.from(document.querySelectorAll(".status"), node => node.textContent);
      document.body.textContent = JSON.stringify({posts, statuses, checks});
    })();
    </script>`);
  const output = execFileSync(process.env.CHROMIUM, [
    "--headless", "--disable-gpu", "--disable-background-networking", "--no-first-run",
    "--user-data-dir=" + join(dir, "profile"), "--dump-dom", "--virtual-time-budget=2000",
    pathToFileURL(page).href + "?project=sample&version=1.3.0#held-43",
  ], {encoding: "utf8", timeout: 15000, stdio: ["ignore", "pipe", "pipe"]});
  const result = JSON.parse(output.match(/<body>(.*)<\/body>/s)[1]);
  assert.deepEqual(result.posts, [
    ["/staff/queue/43", "POST", "approve", "", "test"],
    ["/staff/queue/44", "POST", "reject", "Needs changes", "test"],
  ]);
  assert.deepEqual(result.checks, Array(7).fill(true));
  assert.deepEqual(result.statuses, ["Approved", "Rejected"]);
});
