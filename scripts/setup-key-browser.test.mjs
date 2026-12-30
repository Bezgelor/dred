// CHROMIUM=/path/to/chromium node --test scripts/setup-key-browser.test.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { pathToFileURL } from "node:url";

test("authenticator setup keeps groups intact and only copies on request", {skip: !process.env.CHROMIUM}, t => {
  const dir = mkdtempSync(join(tmpdir(), "dred-setup-"));
  t.after(() => rmSync(dir, {recursive: true, force: true}));
  const read = name => readFileSync(new URL("../internal/web/" + name, import.meta.url), "utf8");
  const key = "OIAB2345CDEF67GHIJKL2MNOPQRS3TUV";
  const template = read("templates/account_2fa.html").split('<div class="setup-key">')[1].split("<script")[0]
    .replace("{{.D.Secret}}", key)
    .replace(/{{range .D.Groups}}.*?{{end}}/, key.match(/.{4}/g).map(s => "<span>" + s + "</span>").join(""));
  const page = join(dir, "setup.html");
  writeFileSync(page, `<!doctype html><meta charset="utf-8"><style>${read("static/dred.css")}</style>
    <main><div class="setup-key">${template}</main>
    <script>
    const copies = [];
    Object.defineProperty(navigator, "clipboard", { value: {
      async writeText(text) { if (copies.length) throw Error("blocked"); copies.push(text); }
    } });
    ${read("static/setup-key.js")}
    const button = document.getElementById("copy-key");
    const groups = [...document.querySelectorAll(".secret span")];
    const fits = groups.every(g => g.scrollWidth <= g.clientWidth && g.textContent.length === 4);
    const before = copies.length;
    (async () => {
      button.click();
      await Promise.resolve();
      const message = button.textContent;
      button.click();
      await Promise.resolve();
      const selection = getSelection().toString();
      document.body.textContent = JSON.stringify({fits, before, copies, message, selection});
    })();
    </script>`);
  const output = execFileSync(process.env.CHROMIUM, [
    "--headless", "--disable-gpu", "--disable-background-networking", "--no-first-run",
    "--window-size=320,640", "--user-data-dir=" + join(dir, "profile"), "--dump-dom",
    pathToFileURL(page).href,
  ], {encoding: "utf8", timeout: 15000, stdio: ["ignore", "pipe", "pipe"]});
  const result = JSON.parse(output.match(/<body>(.*)<\/body>/s)[1]);
  assert.deepEqual(result, {fits: true, before: 0, copies: [key], message: "Copied", selection: key});
});
