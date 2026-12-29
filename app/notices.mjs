// Writes src-tauri/licences.txt with the dependency licences for Windows, Linux and macOS that
// ask that their text goes with the program.
//   node notices.mjs           after a change to Cargo.lock or Marked
//   node notices.mjs --check   fails if the file is not up to date
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url)), file = path.join(here, "src-tauri", "licences.txt");

// The crates built into the app for one system: what its own crates need, and what those need.
function crates(target) {
  const m = JSON.parse(execFileSync("cargo", ["metadata", "--format-version", "1", "--locked", "--filter-platform", target], { cwd: here, maxBuffer: 1 << 28, stdio: ["ignore", "pipe", "inherit"] }));
  const packages = new Map(m.packages.map((p) => [p.id, p])), nodes = new Map(m.resolve.nodes.map((n) => [n.id, n]));
  const seen = new Set(), todo = [...m.workspace_members];
  while (todo.length) {
    const id = todo.pop();
    if (seen.has(id)) continue;
    seen.add(id);
    for (const d of nodes.get(id).deps) if (d.dep_kinds.some((k) => k.kind === null)) todo.push(d.pkg);
  }
  return [...seen].map((id) => packages.get(id)).filter((p) => p.source);
}

const mit = (who) => `MIT License

Copyright (c) ${who}

Permission is hereby granted, free of charge, to any person obtaining a copy of this software and associated documentation files (the "Software"), to deal in the Software without restriction, including without limitation the rights to use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of the Software, and to permit persons to whom the Software is furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.`;

// Crates packed without their licence, and one of the same licence and makers that has it.
const SAME_AS = { selectors: "cssparser", "alloc-stdlib": "alloc-no-stdlib" };

function texts(p, all) {
  const dir = path.dirname(p.manifest_path), offered = p.license ?? "";
  const names = fs.readdirSync(dir).filter((f) => /^(licen[sc]e|copying|notice|unlicense)/i.test(f) && fs.statSync(path.join(dir, f)).isFile()).sort();
  // Where MIT is one of the choices, it is the one taken.
  const choice = /\bMIT\b/.test(offered) && !/\bAND\b/.test(offered);
  const own = choice ? names.filter((f) => /mit/i.test(f)) : [];
  const take = own.length ? own : names;
  if (take.length) return take.map((f) => fs.readFileSync(path.join(dir, f), "utf8"));
  if (SAME_AS[p.name]) return texts(all.find((q) => q.name === SAME_AS[p.name]), all);
  if (offered === "Apache-2.0") return [fs.readFileSync(path.join(path.dirname(all.find((q) => q.name === "serde").manifest_path), "LICENSE-APACHE"), "utf8")];
  if (choice) return [mit(p.authors.join(", ") || `the ${p.name} authors`)];
  throw new Error(`${p.name} ${p.version} (${offered}) has no licence text`);
}

const all = [...new Map(["x86_64-pc-windows-msvc", "x86_64-unknown-linux-gnu", "aarch64-apple-darwin"].flatMap(crates).map((p) => [`${p.name} ${p.version}`, p])).values()];
const entries = all.flatMap((p) => texts(p, all).map((text) => [`${p.name} ${p.version} (${p.license})${p.repository ? `, ${p.repository}` : ""}`, text]));
entries.push(["The Rust standard library (MIT OR Apache-2.0), https://github.com/rust-lang/rust", mit("The Rust Project Contributors")]);
entries.push(["Microsoft Edge WebView2 loader, in the Windows app, https://aka.ms/webview2", fs.readFileSync(path.join(here, "webview2-licence.txt"), "utf8")]);

const markedDir = path.join(here, "node_modules", "marked");
const marked = JSON.parse(fs.readFileSync(path.join(markedDir, "package.json"), "utf8"));
entries.push([`marked ${marked.version} (${marked.license}), https://github.com/markedjs/marked`, fs.readFileSync(path.join(markedDir, "LICENSE"), "utf8")]);

const groups = new Map();
for (const [name, raw] of entries) {
  const text = raw.replace(/\r\n?/g, "\n").replace(/[ \t]+$/gm, "").trim();
  const key = text.replace(/\s+/g, " ");
  if (!groups.has(key)) groups.set(key, { text, names: new Set() });
  groups.get(key).names.add(name);
}
const order = (a, b) => (a < b ? -1 : a > b ? 1 : 0);
const parts = [...groups.values()].map(({ text, names }) => `${[...names].sort(order).join("\n")}\n\n${text}\n`).sort(order);
const out = ["DRED is built with the work of others. Their licences follow, each after what it covers.\nSee the address beside each name or https://crates.io for the source.\n", ...parts].join(`\n${"-".repeat(80)}\n\n`);

if (process.argv[2] === "--check") {
  if (!fs.existsSync(file) || fs.readFileSync(file, "utf8").replace(/\r\n/g, "\n") !== out) throw new Error("src-tauri/licences.txt is not up to date: run node notices.mjs");
  console.log("NOTICES_OK");
} else {
  fs.writeFileSync(file, out);
  console.log(`${all.length} crates, ${groups.size} texts, ${Math.round(out.length / 1024)} KB`);
}
