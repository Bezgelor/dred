// A small server that answers as DRED's API does, with made-up addons signed by a throwaway key.
import fs from "node:fs";
import crypto from "node:crypto";
import http from "node:http";
import zlib from "node:zlib";

const sha256 = (b) => crypto.createHash("sha256").update(b).digest("hex");

// One stored (not deflated) file in a zip.
function zip(name, body) {
  const n = Buffer.from(name), b = Buffer.from(body), crc = zlib.crc32(b);
  const local = Buffer.alloc(30), dir = Buffer.alloc(46), end = Buffer.alloc(22);
  local.writeUInt32LE(0x04034b50, 0);
  local.writeUInt16LE(20, 4);
  local.writeUInt32LE(crc, 14);
  local.writeUInt32LE(b.length, 18);
  local.writeUInt32LE(b.length, 22);
  local.writeUInt16LE(n.length, 26);
  dir.writeUInt32LE(0x02014b50, 0);
  dir.writeUInt16LE(20, 4);
  dir.writeUInt16LE(20, 6);
  dir.writeUInt32LE(crc, 16);
  dir.writeUInt32LE(b.length, 20);
  dir.writeUInt32LE(b.length, 24);
  dir.writeUInt16LE(n.length, 28);
  end.writeUInt32LE(0x06054b50, 0);
  end.writeUInt16LE(1, 8);
  end.writeUInt16LE(1, 10);
  end.writeUInt32LE(46 + n.length, 12);
  end.writeUInt32LE(30 + n.length + b.length, 16);
  return Buffer.concat([local, n, b, dir, n, end]);
}

// A PNG as a data address; at(x, y) gives the pixel's [r, g, b, a].
function png(w, h, at) {
  const raw = Buffer.alloc(h * (1 + w * 4));
  for (let y = 0; y < h; y++) for (let x = 0; x < w; x++) raw.set(at(x, y), y * (1 + w * 4) + 1 + x * 4);
  const chunk = (type, data) => {
    const body = Buffer.concat([Buffer.from(type), data]), len = Buffer.alloc(4), crc = Buffer.alloc(4);
    len.writeUInt32BE(data.length);
    crc.writeUInt32BE(zlib.crc32(body));
    return Buffer.concat([len, body, crc]);
  };
  const head = Buffer.alloc(13);
  head.writeUInt32BE(w, 0);
  head.writeUInt32BE(h, 4);
  head.set([8, 6, 0, 0, 0], 8);
  const file = Buffer.concat([Buffer.from("\x89PNG\r\n\x1a\n", "latin1"), chunk("IHDR", head), chunk("IDAT", zlib.deflateSync(raw)), chunk("IEND", Buffer.alloc(0))]);
  return "data:image/png;base64," + file.toString("base64");
}

/** The toc.xml of Quest Log Plus 0.9.0, which a player may have put in by hand, and its folder's fingerprint. */
const toc = "<Addon Name='QuestLog' Version='0.9.0'/>";
export const QUEST_LOG = { toc, sum: sha256(`QuestLog/toc.xml\t${sha256(toc)}\n`) };

/** Starts the server. `told` hears the walk's messages: the searches that start with "e2e ". */
export async function serve(told) {
  const { publicKey, privateKey } = crypto.generateKeyPairSync("ed25519");
  const key = "k1:" + publicKey.export({ type: "spki", format: "der" }).subarray(-32).toString("base64");
  const files = {}, releases = {};
  let base = "", broken = false, offlineKit = false;

  function add(project, version, channel, at, body, name, extra) {
    const sum = sha256(body), path = `/files/${project}-${version}`;
    files[path] = body;
    const record = JSON.stringify({ channel, project, published_at: at, sha256: sum, version });
    (releases[project] ??= []).push({
      project, version, channel, state: "published", api_versions: [], dependencies: [], changelog: "", published_at: at, downloads: 1,
      file: { name, size: body.length, sha256: sum, url: path },
      signed: { key_id: "k1", signature: crypto.sign(null, Buffer.from(record), privateKey).toString("base64") },
      ...extra,
    });
  }
  const addon = (project, folder, version, channel, at, changelog, extra = {}) =>
    add(project, version, channel, at, zip(`${folder}/toc.xml`, `<Addon Name='${folder}' Version='${version}'/>`), `${project}.zip`, { api_versions: [16], files: [{ name: `${folder}/toc.xml` }], changelog, ...extra });

  const needs = { dependencies: [{ id: "carbine-lib", version: "1.0.0", type: "required" }] };
  addon("ledger", "Ledger", "2.5.0", "beta", "2026-12-18T10:00:00Z", [
    "## New in Ledger",
    "- Try the **guild bank** view with `/ledger`.",
    "- Read the [guide](https://example.org/ledger).",
    "",
    "[Unsafe](javascript:void) ![Preview](https://example.org/preview.png) <img src=x>",
  ].join("\n"), needs);
  addon("ledger", "Ledger", "2.4.0", "release", "2026-12-10T10:00:00Z", "Counts materials in the bank as well as the bag.\nFixes the total for stacked items.", { ...needs, build: { tag: "v2.4.0", commit: "abc" } });
  addon("ledger", "Ledger", "2.3.5", "release", "2026-12-05T10:00:00Z", "The bank view.", { api_versions: [12] });
  addon("ledger", "Ledger", "2.3.0", "release", "2026-12-01T10:00:00Z", "", { state: "withdrawn", withdrawn_reason: "Lost saved totals on log-out.", file: undefined });
  addon("field-kit", "FieldKit", "1.0.5", "release", "2026-12-02T10:00:00Z", "Reports include the client version.");
  addon("field-kit", "FieldKit", "1.1.0", "release", "2026-12-09T10:00:00Z", "Shows the server status.\nFixes a lost report after a reload.");
  addon("carbine-lib", "CarbineLib", "1.0.0", "beta", "2026-11-20T10:00:00Z", "First release on DRED.");
  addon("quest-log", "QuestLog", "0.9.0", "beta", "2026-11-21T10:00:00Z", "");
  const dll = "x".repeat(420000);
  add("soft-light", "0.9.1", "release", "2026-12-12T10:00:00Z", zip("version.dll", dll), "soft-light.zip", {
    changelog: "Softer lamps.", client_build: 16042, files: [{ name: "version.dll", sha256: sha256(dll), size: dll.length }],
    build: { tag: "v0.9.1", commit: "51d0e7a9c3", commit_url: "https://example.org/c", log_url: "" },
  });

  const rules = { windows: true, linux: true, conflicts: ["extras/render.dll"], linux_note: "Check your existing renderer." };
  const render = { id: "render-test", state: "listed", name: "Render Test", kind: "native", component: rules, latest: { release: "1.0.0" } };
  add(render.id, "1.0.0", "release", "2026-12-12T10:00:00Z", zip("render.dll", dll), "render.zip", {
    client_build: 16042, files: [{ name: "render.dll", sha256: sha256(dll), size: dll.length }],
    upstream_package: { repository: "Tester/Render", release_url: "https://github.com/Tester/Render/releases/tag/v1.0.0", archive_sha256: sha256(dll) },
  });

  const manifest = fs.readFileSync(new URL("../../scripts/plugins/bezgelor-server.json", import.meta.url));
  // Exercise a package-only UI change, without recompiling the host.
  const panel = JSON.parse(manifest);
  panel.views.push({id:"guide",label:"Handbook",scope:"personal",body:[{type:"text",label:"A page supplied by the package."}]});
  add("bezgelor-server", panel.version, "beta", "2026-12-24T10:00:00Z", zip("plugin.json", JSON.stringify(panel)), "bezgelor-server.zip", {min_dred: panel.minDred});

  const nexus = JSON.parse(fs.readFileSync(new URL("../../scripts/plugins/nexus-forever.json", import.meta.url)));
  add(nexus.project, nexus.version, "beta", "2026-12-26T10:00:00Z", zip("plugin.json", JSON.stringify(nexus)), "nexus.zip", {min_dred:nexus.minDred});

  const demoKeys = crypto.generateKeyPairSync("ed25519");
  const demo = {...JSON.parse(JSON.stringify(nexus).replaceAll("NexusForever", "Demo")),
    project:"demo-world", name:"Demo Server", id:"org.example.demo", service:"org.example.local", minDred:"0.2.4",
    permissions:nexus.permissions,
    runtime:{feed:"https://dred.bezgelor.com/runtimes/demo-world", executable:"demo-local", clientOnPlay:true,
      publicKey:demoKeys.publicKey.export({type:"spki",format:"der"}).subarray(-32).toString("base64")}};
  demo.views[0].body.push({type:"button",label:"Check updates",op:"check_updates"});
  add(demo.project, demo.version, "beta", "2026-12-26T10:00:00Z", zip("plugin.json", JSON.stringify(demo)), "demo.zip", {min_dred:demo.minDred});

  const picture = png(640, 360, (x, y) => [224 - y / 2, 118 - y / 5, 44, 255]);
  const red = png(64, 64, (x, y) => [180 - y * 2, 40, 40, 255]);
  const ring = png(64, 64, (x, y) => [102, 204, 255, Math.abs(Math.hypot(x - 32, y - 32) - 22) < 4 ? 255 : 0]);
  const project = "expanded-race-class-choices";
  const recipe = JSON.parse(fs.readFileSync(new URL("fixtures/expanded-race-class-choices.json", import.meta.url)));
  const version = "1.0.0";
  add(project, version, "beta", "2026-12-27T10:00:00Z", zip("client-data.json", JSON.stringify({project, version, recipe})),
    "choices.zip", { min_dred: "0.2.4", client_build: recipe.build });
  const projects = [
    { id: project, name: "Expanded Race & Class Choices", kind: "client-data", summary: "Create a Chua Stalker or Draken Engineer on compatible servers.", downloads: 2, latest: { beta: version } },
    { id: "bezgelor-server", name: "Bezgelor Server", kind: "plugin", summary: "A private world.", downloads: 3, latest: { beta: panel.version } },
    {id:demo.project, name:demo.name, kind:"plugin", summary:demo.description, downloads:1, latest:{beta:demo.version}},
    {id:nexus.project, name:nexus.name, kind:"plugin", summary:nexus.description, downloads:1, latest:{beta:nexus.version}},
    { id: "field-kit", name: "Field Kit", icon: ring, summary: "Report bugs and check the server's status from inside the game.", downloads: 4200, latest: { release: "1.1.0" } },
    {
      id: "ledger", name: "Treasure Ledger", icon: red, license: "MIT", categories: ["Crafting", "Inventory"], summary: "Track tradeskill materials and bank contents across your characters.", downloads: 129, latest: { release: "2.4.0", beta: "2.5.0" },
      description: "# Getting started\n\nOpen it with **`/ledger`**.\nTreasure Ledger remembers what each of your characters carries and banks.\n\n- [Guide](https://example.org/guide)\n- ![Bag](https://example.org/bag.png)\n- [Unsafe](file:///example)\n\n<img src=x onerror=alert(1)>",
      links: { source: "https://example.org/treasure-ledger", discord: "https://discord.example/ledger" }, screenshots: [{ url: picture, caption: "Sample picture one" }, { url: picture, caption: "Sample picture two" }],
    },
    { id: "carbine-lib", name: "Carbine Lib", summary: "Shared code other addons use.", downloads: 900, latest: { beta: "1.0.0" } },
    { id: "old-timers", name: "Old Raid Timers", author: "Someone else", summary: "A listing that links to its original page.", downloads: 0, latest: {}, discovery: true },
    { id: "raid-frames", name: "Raid Frames Plus", icon: ring, categories: ["Raid and party"], summary: "Compact raid and party frames with debuff tracking.", downloads: 31000, latest: { release: "3.1.0" } },
    { id: "mini-map", name: "Mini Map Pro", icon: "data:image/png;base64,AAAA", author: "Someone else", categories: ["Map and travel"], summary: "Zoom, pins and a cleaner ring.", downloads: 9400, latest: { release: "1.4.0" } },
    { id: "nameplates", name: "Nameplates", categories: ["Raid and party"], summary: "Readable names and casts over targets.", downloads: 5200, latest: { release: "2.0.1" } },
    { id: "quest-log", name: "Quest Log Plus", author: "Someone else", categories: ["Map and travel"], summary: "Sorts quests by zone.", downloads: 700, latest: { beta: "0.9.0" } },
    { id: "soft-light", upstream: ["0.9.1", "0.9.2"].map((version) => ({ version, name: "version.dll", sha256: sha256("github " + version), size: 12, client_build: 16042 })), kind: "native", name: "Soft Light", license: "MIT", links: { source: "https://example.org/soft-light" }, summary: "Optional lighting for the game client.", downloads: 31, latest: { release: "0.9.1" } },
  ].map((p) => ({ kind: "addon", author: "Test author", categories: [], updated_at: `2026-12-1${p.name.length % 9}T10:00:00Z`, ...p }));

  function list(q) {
    const kind = q.get("kind"), category = q.get("category");
    const found = projects.filter((p) => (!kind || p.kind === kind) && (!category || p.categories.includes(category)) && (q.get("api") !== "16" || !p.discovery));
    if (q.get("sort") === "name") found.sort((a, b) => a.name.localeCompare(b.name));
    if (q.get("sort") === "downloads") found.sort((a, b) => b.downloads - a.downloads);
    return { projects: found.map(({ description, screenshots, ...p }) => p), total: found.length, page: 1, per_page: 50 };
  }

  const whole = (r) => r && (r.file ? { ...r, file: { ...r.file, url: base + r.file.url } } : r);
  async function answer(url) {
    const path = url.pathname, said = url.searchParams.get("q") ?? "";
    if (said.startsWith("e2e ")) {
      await told(said.slice(4));
      return { projects: [], total: 0, page: 1, per_page: 50 };
    }
    if (path === "/api/v1/fingerprints") return { matches: [{ folder_sha256: QUEST_LOG.sum, project: "quest-log", version: "0.9.0", url: "" }] };
    if (path === "/api/v1/projects") return list(url.searchParams);
    const [, id, all, version] = path.match(/^\/api\/v1\/projects\/([^/]+)(\/releases)?(?:\/([^/]+))?$/) ?? [];
    if (version) return whole(releases[id]?.find((r) => r.version === version));
    if (all) return { releases: (releases[id] ?? []).map(whole) };
    if (id === render.id) return render;
    const project = projects.find((p) => p.id === id);
    if (id === "soft-light") return { ...project, components: [
      { id: render.id, name: render.name, rules, description: "Optional renderer.", preselected: true },
      { id: "unsupported", name: "Unsupported", rules: {}, description: "Should never appear.", preselected: true },
    ] };
    return project;
  }

  const server = http.createServer(async (req, res) => {
    const url = new URL(req.url, base);
    if (offlineKit && url.pathname === "/api/v1/projects/field-kit") {
      res.writeHead(503);
      return res.end("temporarily unavailable");
    }
    if (files[url.pathname]) return res.end(broken ? "broken" : files[url.pathname]);
    const body = await answer(url);
    res.writeHead(body ? 200 : 404, { "content-type": "application/json" });
    res.end(JSON.stringify(body ?? { error: "not found" }));
  });
  await new Promise((r) => server.listen(0, "127.0.0.1", r));
  base = `http://127.0.0.1:${server.address().port}`;
  return {
    base, key, demoKey:demoKeys.privateKey,
    runtime: (target, parts, feed = "runtime") => {
      for (const [name, data] of Object.entries(parts)) files["/" + feed + "/" + target + "/" + name] = data;
    },
    updateComponent: () => {
      render.latest.release = "1.0.1";
      const next = "y".repeat(420000);
      add(render.id, "1.0.1", "release", "2026-12-14T10:00:00Z", zip("render.dll", next), "render.zip", {
        changelog: "Improved **lighting**.",
        client_build: 16042, files: [{ name: "render.dll", sha256: sha256(next), size: next.length }],
        upstream_package: { repository: "Tester/Render", release_url: "https://github.com/Tester/Render/releases/tag/v1.0.1", archive_sha256: sha256(next) },
      });
    },
    withdraw: () => Object.assign(releases["soft-light"][0], { state: "withdrawn", withdrawn_reason: "It crashed on log-in." }),
    offlineKit: (b) => void (offlineKit = b),
    breakFiles: (b) => void (broken = b),
    close: () => server.close(),
  };
}
