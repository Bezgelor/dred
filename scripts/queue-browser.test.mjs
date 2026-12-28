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
  const page = join(dir, "queue.html");
  writeFileSync(page, `<!doctype html><meta charset="utf-8">
    <span data-waiting>2 waiting</span>${row(43)}${row(44)}
    <script>
    const posts = [];
    window.fetch = async (url, {method, body}) => {
      posts.push([String(url), method, body.get("action"), body.get("reason"), body.get("csrf")]);
      return {status: 204};
    };
    ${read("static/queue.js")}
    const [a, b] = document.forms;
    a.querySelector('[value="approve"]').click();
    b.elements.reason.value = "Needs changes";
    b.querySelector('[value="reject"]').click();
    setTimeout(() => {
      const statuses = Array.from(document.querySelectorAll(".status"), node => node.textContent);
      document.body.textContent = JSON.stringify({posts, statuses});
    }, 0);
    </script>`);
  const output = execFileSync(process.env.CHROMIUM, [
    "--headless", "--disable-gpu", "--disable-background-networking", "--no-first-run",
    "--user-data-dir=" + join(dir, "profile"), "--dump-dom", "--virtual-time-budget=500",
    pathToFileURL(page).href + "?project=sample&version=1.3.0#held-43",
  ], {encoding: "utf8", timeout: 15000, stdio: ["ignore", "pipe", "pipe"]});
  const result = JSON.parse(output.match(/<body>(.*)<\/body>/s)[1]);
  assert.deepEqual(result.posts, [
    ["/staff/queue/43", "POST", "approve", "", "test"],
    ["/staff/queue/44", "POST", "reject", "Needs changes", "test"],
  ]);
  assert.deepEqual(result.statuses, ["Approved", "Rejected"]);
});
