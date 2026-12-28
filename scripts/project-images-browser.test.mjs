// Run with CHROMIUM=/path/to/chromium node --test scripts/project-images-browser.test.mjs.
// Use the real controls in a disposable, offline page. Intercept every POST.
import { test } from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { pathToFileURL } from "node:url";

test("real image forms preserve edits and recover from errors", {skip: !process.env.CHROMIUM}, t => {
  const dir = mkdtempSync(join(tmpdir(), "dred-images-"));
  t.after(() => rmSync(dir, {recursive: true, force: true}));
  const read = name => readFileSync(new URL("../internal/web/" + name, import.meta.url), "utf8");
  const template = read("templates/project_edit.html");
  const status = template.split('{{define "image-status"}}')[1].split("{{end}}")[0];
  const section = id => template.match(new RegExp('<section id="' + id + '".*?</section>', "s"))[0]
    .replace(/{{if .D.Shots}}.*?{{template "screenshot-viewer" .D.Shots}}{{end}}/s, "")
    .replace(/{{if .D.P.Icon}}<form.*?{{end}}/s, "")
    .replace('{{template "image-status"}}', status)
    .replaceAll("{{.D.P.ID}}", "sample").replaceAll("{{.CSRF}}", "test").replaceAll(/{{.*?}}/g, "");
  const page = join(dir, "edit.html");
  writeFileSync(page, `<!doctype html><meta charset="utf-8">
    <form id="edit-project"><input name="name" value="Unsaved"><button type="submit">Save</button></form>
    ${section("picture")}${section("screenshots")}
    <script>
    const $ = selector => document.querySelector(selector);
    const original = document.body.innerHTML.split("<script>")[0];
    const posts = [], replies = [];
    window.fetch = (url, {method, body}) => new Promise(resolve => {
      posts.push([url, method, body.get("csrf"), body.get("file")?.name, body.get("caption")]);
      replies.push((ok, html) => resolve({ok, redirected: ok, text: async () => html}));
    });
    ${read("static/gallery.js")}
    ${read("static/project-images.js")}
    function choose(id) {
      const input = $(id);
      const transfer = new DataTransfer();
      transfer.items.add(new File(["mock"], "test.png", {type:"image/png"}));
      input.files = transfer.files;
      input.dispatchEvent(new Event("change", {bubbles:true}));
    }
    const tick = () => new Promise(resolve => setTimeout(resolve, 0));
    (async () => {
      $("#shot-caption").value = "Example";
      choose("#picture-file");
      choose("#shot-file");
      const save = $("#edit-project button");
      const busy = save.disabled;
      await new Promise(resolve => {
        const preview = $("#picture .image-preview");
        if (!preview.hidden) resolve();
        else new MutationObserver(resolve).observe(preview, {attributeFilter:["hidden"]});
      });
      const previewed = $("#picture .image-preview").src.startsWith("data:image/png");
      replies[1](false, '<section id="screenshots"><div class="image-controls"><p class="banner bad">Invalid PNG</p></div></section>');
      await tick();
      const error = $("#screenshots .status").textContent;
      const locked = save.disabled;
      choose("#shot-file");
      replies[0](true, original);
      await tick();
      const gallery = '<div class="shots"><figure><a href="#shot"><img alt="Example"></a></figure></div>' +
        '<dialog class="viewer"><button>Close</button><span></span><img><p></p></dialog>';
      replies[2](true, original.replace('<form method="post" action="/p/sample/screenshots"', gallery + '<form method="post" action="/p/sample/screenshots"'));
      await tick();
      $(".shots a").click();
      document.body.textContent = JSON.stringify({posts, busy, locked, error, previewed,
        saved: [$("#picture .status").textContent, $("#screenshots .status").textContent],
        enabled: !save.disabled, name: $("#edit-project input").value, opened: $("dialog").open});
    })().catch(error => document.body.textContent = JSON.stringify(String(error)));
    </script>`);
  const output = execFileSync(process.env.CHROMIUM, [
    "--headless", "--disable-gpu", "--disable-background-networking", "--no-first-run",
    "--user-data-dir=" + join(dir, "profile"), "--dump-dom", "--virtual-time-budget=500",
    pathToFileURL(page).href,
  ], {encoding:"utf8", timeout:15000, stdio:["ignore","pipe","pipe"]});
  const result = JSON.parse(output.match(/<body>(.*)<\/body>/s)[1]);
  const shot = ["/p/sample/screenshots", "POST", "test", "test.png", "Example"];
  assert.deepEqual(result, {
    posts: [["/p/sample/picture", "POST", "test", "test.png", null], shot, shot],
    busy:true, locked:true, previewed:true, error:"Screenshot upload failed. Invalid PNG",
    saved:["Project picture saved.", "Screenshot saved."], enabled:true, name:"Unsaved", opened:true,
  });
});
