// The DRED app's UI. Every file operation is the core's: this only asks it and
// shows the answers. Text from the server is always set as text, never as HTML.

interface TauriCore {
  invoke<T>(cmd: string, args?: Record<string, unknown>): Promise<T>;
}
interface TauriEvent {
  listen<T>(name: string, run: (e: { payload: T }) => void): Promise<() => void>;
}
declare global {
  interface Window {
    __TAURI__: { core: TauriCore; event: TauriEvent };
  }
}

interface Backup { version: string; settings: number; at: number }
interface Installed { project: string; name: string; version: string; channel: string; folders: string[]; how: string; at: number; held: boolean; backups: Backup[] }
interface Overview { server: string; addons_dir: string | null; installed: Installed[]; outdated: Outdated[]; client_api: number; version: string; self_update: boolean }
interface Outdated { folder: string; api: number }
interface NewApp { version: string; notes: string }
interface Candidate { path: string; source: string; exists: boolean }
interface Folder { name: string; project: string | null; version: string | null; how: string }
interface Update { project: string; name: string; from: string; to: string; channel: string; changes: { version: string; changelog: string }[] }
interface Project { id: string; kind: string; name: string; author: string; summary: string; description: string; license: string; categories: string[]; downloads: number; latest: Record<string, string>; discovery: boolean; external_url: string; links: { source: string }; screenshots: { url: string; caption: string }[] }
interface Release { version: string; channel: string; state: string; api_versions: number[]; changelog: string; withdrawn_reason: string; bezgelor: string; published_at: string; dependencies: { id: string; type: string }[]; file: { size: number } | null; build: { tag: string } | null; trusted: boolean }
interface Details { project: Project; releases: Release[] }
interface ProjectList { projects: Project[]; total: number; page: number; per_page: number }

const call = <T>(cmd: string, args?: Record<string, unknown>): Promise<T> => window.__TAURI__.core.invoke<T>(cmd, args);

function $(id: string): HTMLElement {
  const e = document.getElementById(id);
  if (!e) throw new Error(`no #${id}`);
  return e;
}

type Child = Node | string | null | undefined | false;

function el(tag: string, cls = "", ...kids: Child[]): HTMLElement {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  for (const k of kids) if (k) e.append(k);
  return e;
}

function button(label: string, cls: string, run: () => Promise<unknown>): HTMLButtonElement {
  const b = el("button", cls, label) as HTMLButtonElement;
  b.type = "button";
  b.addEventListener("click", () => void busy(b, run));
  return b;
}

// A button that asks once more before it runs: webviews do not all show confirm().
function sureButton(label: string, ask: string, run: () => Promise<unknown>): HTMLButtonElement {
  const b = el("button", "btn ghost", label) as HTMLButtonElement;
  b.type = "button";
  let armed = 0;
  b.addEventListener("click", () => {
    if (!armed) {
      b.textContent = ask;
      armed = window.setTimeout(() => {
        armed = 0;
        b.textContent = label;
      }, 4000);
      return;
    }
    window.clearTimeout(armed);
    armed = 0;
    b.textContent = label;
    void busy(b, run);
  });
  return b;
}

const chip = (text: string, cls = ""): HTMLElement => el("span", `chip ${cls}`.trim(), text);

function log(text: string, kind: "" | "ok" | "err" = ""): void {
  const box = $("log");
  box.querySelector(".dim")?.remove();
  box.prepend(el("div", kind, text));
  while (box.childElementCount > 40) box.lastElementChild?.remove();
}

// Runs one action with its button disabled, logging the outcome.
async function busy(b: HTMLButtonElement | null, run: () => Promise<unknown>): Promise<void> {
  if (b) b.disabled = true;
  try {
    await run();
  } catch (e) {
    log(String(e), "err");
  } finally {
    if (b) b.disabled = false;
  }
}

let state: Overview = { server: "", addons_dir: null, installed: [], outdated: [], client_api: 0, version: "", self_update: false };
let updates: Update[] = [];
let folders: Folder[] = []; // as the last scan found them
let page = 1;
let category = ""; // the category Browse is narrowed to
let found: ProjectList | null = null; // the page of search results on show
let popular: Project[] = []; // what Discover draws from: the most downloaded,
let recent: Project[] = []; // and the last updated
let details: Details | null = null; // the addon page on show
let wanted = ""; // the addon page last asked for
let from = "installed"; // the screen it was opened from

async function refresh(): Promise<void> {
  state = await call<Overview>("overview");
  $("app-version").textContent = `App ${state.version}`;
  $("server").textContent = state.server;
  $("self-update").hidden = state.self_update;
  $("addons-dir").textContent = state.addons_dir ?? "not chosen";
  $("managed-count").textContent = String(state.installed.length);
  render();
}

function render(): void {
  renderCount();
  renderInstalled();
  renderDiscover();
  renderBrowse();
  renderPage();
}

// How many updates wait: the badge, the banner and the button.
function renderCount(): void {
  const n = updates.length;
  const badge = $("update-count");
  badge.textContent = String(n);
  badge.hidden = n === 0;
  $("update-all").hidden = n === 0;
  const banner = $("updates-banner");
  banner.hidden = n === 0;
  banner.textContent = n === 1 ? "1 update ready." : `${n} updates ready.`;
}

function renderInstalled(): void {
  const rows = $("installed-rows");
  rows.replaceChildren();
  if (!state.addons_dir) {
    rows.append(el("div", "banner", "Choose WildStar's addons folder first."), button("Choose the folder", "btn", async () => show("settings")));
    return;
  }
  for (const i of state.installed) {
    const u = updates.find((x) => x.project === i.project);
    const act = el("div", "act");
    if (u) act.append(button("Update", "btn", () => install(i.project, i.channel)), el("small", "", `${u.from} → ${u.to}`));
    else if (i.held) act.append(button("Get updates again", "btn", () => letGo(i)));
    else act.append(el("small", "", "up to date"));
    const b = i.backups.at(-1);
    if (b) {
      const back = `Roll back to ${b.version}`;
      // Saved settings go back too, over the ones made since: that is asked for twice.
      act.append(b.settings ? sureButton(back, "Sure? Settings go back too", () => rollback(i)) : button(back, "btn ghost", () => rollback(i)));
      if (b.settings) act.append(el("small", "", "close WildStar first"));
    }
    act.append(sureButton("Remove", "Sure? Remove", () => remove(i)));
    const how = i.how === "adopted" ? chip("Adopted · matched to DRED", "t-ok") : chip("Signed · checked", "t-ok");
    rows.append(el("div", "row", el("div", "", el("div", "nm", named(i.project, i.name)), el("div", "desc", i.folders.join(", ")), el("div", "chips", how, channelPick(i), chip(i.version), i.held && chip("Kept at this version", "t-warn"), ...outOfDate(i.folders)), u && whatChanged(u)), act));
  }
  const owned = new Set(state.installed.flatMap((i) => i.folders.map((f) => f.toLowerCase())));
  for (const f of folders.filter((f) => f.how === "unmanaged" && !owned.has(f.name.toLowerCase()))) {
    rows.append(el("div", "row", el("div", "", el("div", "nm", f.name), el("div", "chips", chip("Not managed · no match on DRED", "t-warn"), ...outOfDate([f.name]))), el("div", "act", el("small", "", "left as it is"))));
  }
  if (!rows.childElementCount) rows.append(el("p", "note", "Nothing installed yet. Browse to find addons."));
}

// What a waiting update brings, folded away until it is asked for.
function whatChanged(u: Update): Child {
  if (!u.changes.length) return null;
  return el("details", "changes", el("summary", "", "What changed"), ...u.changes.map((c) => el("div", "", el("b", "", c.version), el("div", "desc text", c.changelog))));
}

// What the game does with an addon made for another version of its API.
function apiChip(api: number): HTMLElement {
  const c = chip(`Out of date · game API ${api}, not ${state.client_api}`, "t-warn");
  c.title = "WildStar loads it only if you allow out-of-date addons.";
  return c;
}

const outOfDate = (names: string[]): HTMLElement[] => state.outdated.filter((o) => names.some((n) => n.toLowerCase() === o.folder.toLowerCase())).map((o) => apiChip(o.api));

// Picks which releases an installed addon is updated to.
function channelPick(i: Installed): HTMLElement {
  const pick = el("select") as HTMLSelectElement;
  pick.setAttribute("aria-label", `Channel for ${i.name}`);
  pick.title = "Release: finished versions only. Beta adds test versions, alpha adds the earliest ones.";
  for (const c of ["release", "beta", "alpha"]) pick.append(new Option(c, c, c === i.channel, c === i.channel));
  pick.addEventListener("change", () => void busy(null, () => setChannel(i, pick.value)).then(render));
  return pick;
}

async function setChannel(i: Installed, channel: string): Promise<void> {
  await call("set_channel", { id: i.project, channel });
  log(`${i.name} now gets ${channel} versions.${i.held ? ` It is still kept at ${i.version}.` : ""}`, "ok");
  updates = updates.filter((u) => u.project !== i.project); // found on the other channel
  await refresh();
  await checkUpdates();
}

async function scan(): Promise<void> {
  folders = await call<Folder[]>("scan");
  await refresh();
  const adopted = folders.filter((f) => f.how === "adopted").length;
  log(`Scanned ${folders.length} folders; ${adopted} matched to DRED.`, "ok");
}

async function checkUpdates(): Promise<void> {
  updates = await call<Update[]>("updates");
  const n = updates.length;
  render();
  log(n ? `${n} update${n === 1 ? "" : "s"} found.` : "Everything is up to date.", "ok");
}

async function install(id: string, channel: string): Promise<void> {
  log(`Installing ${id}…`);
  const done = await call<string[]>("install", { id, channel });
  log(done.length ? `Installed ${done.join(", ")}.` : `${id} is up to date.`, "ok");
  updates = updates.filter((u) => u.project !== id);
  await refresh();
}

// Installs the version picked on an addon's page.
async function installVersion(p: Project, version: string): Promise<void> {
  log(`Installing ${p.name} ${version}…`);
  const done = await call<string[]>("install_version", { id: p.id, version });
  updates = updates.filter((u) => u.project !== p.id);
  await refresh();
  const held = state.installed.find((i) => i.project === p.id)?.held;
  log(`Installed ${done.join(", ")}.${held ? " It stays at this version until you ask for updates again." : ""}`, "ok");
}

async function letGo(i: Installed): Promise<void> {
  await call("set_held", { id: i.project, held: false });
  await refresh();
  await checkUpdates();
}

async function rollback(i: Installed): Promise<void> {
  const v = await call<string>("rollback", { id: i.project });
  updates = updates.filter((u) => u.project !== i.project);
  log(`${i.name} is back at ${v}, and stays there until you ask for updates again.`, "ok");
  await refresh();
}

async function remove(i: Installed): Promise<void> {
  await call("remove", { id: i.project });
  log(`Removed ${i.name}.`, "ok");
  await refresh();
}

async function search(): Promise<void> {
  const q = ($("search-q") as HTMLInputElement).value.trim();
  const sort = ($("search-sort") as HTMLSelectElement).value;
  const fits_client = ($("search-fits") as HTMLInputElement).checked;
  found = await call<ProjectList>("search", { search: { q, category, sort, fits_client, page } });
  renderBrowse();
  setOnline(true);
}

// What can be done with an addon: install it on a channel, or why not.
function offer(p: Project): HTMLElement {
  const have = state.installed.find((i) => i.project === p.id);
  const act = el("div", "act");
  if (p.discovery) act.append(el("small", "", "listed only, get it from its page"));
  else if (p.kind !== "addon") act.append(el("small", "", "native mods come in a later version"));
  else if (have) {
    const u = updates.find((x) => x.project === p.id);
    if (u) act.append(button(`Update to ${u.to}`, "btn", () => install(p.id, have.channel)));
    act.append(el("small", "", `installed ${have.version}`), channelPick(have));
  } else if (!Object.keys(p.latest).length) act.append(el("small", "", "no release yet"));
  else {
    const pick = el("select") as HTMLSelectElement;
    for (const c of ["release", "beta", "alpha"]) if (p.latest[c]) pick.append(new Option(`${c} ${p.latest[c]}`, c));
    act.append(button("Install", "btn", () => install(p.id, pick.value)), pick);
  }
  return act;
}

// Narrows Browse to a category, or with "" widens it again.
function pickCategory(c: string): Promise<void> {
  category = c;
  page = 1;
  show("browse");
  return search();
}

const categoryChip = (c: string): HTMLElement => button(c, "chip pick", () => pickCategory(c));

const named = (id: string, name: string): HTMLElement => button(name, "name", () => openPage(id));

function projectRow(p: Project): HTMLElement {
  const kind = p.kind === "addon" ? null : chip("Native mod", "t-nat");
  return el("div", "row", el("div", "", el("div", "nm", named(p.id, p.name), kind), el("div", "desc", p.summary), el("div", "chips", p.author && chip(`by ${p.author}`), ...p.categories.map(categoryChip), chip(`⇩ ${p.downloads}`))), offer(p));
}

// Discover (spec 6.5): addons the player does not have, made for their game version.
async function discover(): Promise<void> {
  const top = (sort: string): Promise<ProjectList> => call("search", { search: { sort, fits_client: true, page: 1 } });
  const [a, b] = await Promise.all([top("downloads"), top("updated")]);
  popular = a.projects;
  recent = b.projects;
  renderDiscover();
  setOnline(true);
}

function renderDiscover(): void {
  const fresh = (list: Project[], but: Project[] = []): Project[] =>
    list.filter((p) => Object.keys(p.latest).length && !state.installed.some((i) => i.project === p.id) && !but.some((x) => x.id === p.id)).slice(0, 4);
  const most = fresh(popular);
  const latest = fresh(recent, most);
  // The categories these lists hold, the fullest first.
  const count = new Map<string, number>();
  for (const p of new Map([...popular, ...recent].map((p) => [p.id, p])).values()) for (const c of p.categories) count.set(c, (count.get(c) ?? 0) + 1);
  const categories = [...count].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0])).slice(0, 12);
  const body = $("discover-body");
  body.replaceChildren();
  if (most.length) body.append(el("div", "sub", "Popular, and not in your folder yet"), ...most.map(projectRow));
  if (latest.length) body.append(el("div", "sub", "Just updated"), ...latest.map(projectRow));
  if (categories.length) body.append(el("div", "sub", "By category"), el("div", "chips", ...categories.map(([c]) => categoryChip(c))));
  if (!most.length && !latest.length) body.append(el("p", "note", "Nothing new for your game version right now."));
}

function renderBrowse(): void {
  const list = found;
  if (!list) return;
  const rows = $("browse-rows");
  rows.replaceChildren();
  $("category").hidden = !category;
  $("category").replaceChildren(el("span", "", "Category: ", el("b", "", category)), button("Show all", "btn ghost", () => pickCategory("")));
  rows.append(...list.projects.map(projectRow));
  if (!list.projects.length) rows.append(el("p", "note", ($("search-fits") as HTMLInputElement).checked ? "Nothing found for your game version. Untick the box above to see everything." : "Nothing found."));
  const pages = Math.max(1, Math.ceil(list.total / Math.max(1, list.per_page)));
  $("page-info").textContent = `Page ${list.page} of ${pages}`;
  $("prev").hidden = list.page <= 1;
  $("next").hidden = list.page >= pages;
}

// Opens an addon's page over the screen it was asked from.
async function openPage(id: string): Promise<void> {
  details = null;
  wanted = id;
  $("page-body").replaceChildren(el("p", "note", "Loading…"));
  show("page");
  try {
    const d = await call<Details>("details", { id });
    if (wanted !== id) return; // another was opened meanwhile
    details = d;
    renderPage();
  } catch (e) {
    if (wanted === id) $("page-body").replaceChildren(el("p", "note", "This addon's page could not be loaded. It may have been taken down."));
    throw e;
  }
}

function renderPage(): void {
  if (!details) return;
  const { project: p, releases } = details;
  const have = state.installed.find((i) => i.project === p.id);
  const body = $("page-body");
  body.replaceChildren(
    el("div", "row", el("div", "", el("div", "nm big", p.name), el("div", "desc", p.summary), el("div", "chips", p.author && chip(`by ${p.author}`), p.license && chip(p.license), ...p.categories.map(categoryChip), chip(`⇩ ${p.downloads}`))), offer(p)),
  );
  const mine = releases.find((r) => r.version === have?.version);
  if (mine && mine.state !== "published") body.append(el("div", "banner", `The version you have, ${mine.version}, was withdrawn${mine.withdrawn_reason ? `: ${mine.withdrawn_reason}` : "."}`));
  if (p.screenshots.length) {
    const strip = el("div", "shots");
    for (const s of p.screenshots) {
      const img = el("img") as HTMLImageElement;
      img.src = s.url;
      img.alt = s.caption;
      strip.append(el("figure", "", img, s.caption));
    }
    body.append(strip);
  }
  if (p.description) body.append(el("div", "card text", p.description));
  const source = p.links.source || p.external_url;
  if (source) {
    body.append(el("div", "card", el("div", "kv", p.links.source ? "Source" : "Its own page", el("b", "", source)), button("Open in browser", "btn ghost", () => call("open_link", { url: source }))));
  }
  body.append(el("div", "sub", "Versions"));
  for (const r of releases) body.append(versionRow(p, r, have));
  if (!releases.length) body.append(el("p", "note", "No version published yet."));
}

function versionRow(p: Project, r: Release, have: Installed | undefined): HTMLElement {
  const gone = r.state !== "published";
  const chips = el("div", "chips", chip(r.channel), chip(new Date(r.published_at).toLocaleDateString()));
  if (r.file) chips.append(chip(`${Math.max(1, Math.round(r.file.size / 1024))} KB`));
  if (gone) chips.append(chip("Withdrawn", "t-warn"));
  else chips.append(r.trusted ? chip("Signed by DRED", "t-ok") : chip("Signature not trusted by this app", "t-warn"));
  if (r.build) chips.append(chip(`Built from ${r.build.tag}`));
  const api = r.api_versions.find((v) => v !== state.client_api);
  if (api !== undefined) chips.append(apiChip(api));
  if (r.bezgelor) chips.append(chip(`Bezgelor ${r.bezgelor}`));
  for (const d of r.dependencies) {
    const label: Record<string, string> = { required: "Needs", optional: "Works with", embedded: "Includes", incompatible: "Does not work with" };
    chips.append(chip(`${label[d.type] ?? d.type} ${d.id}`, d.type === "incompatible" ? "t-warn" : ""));
  }
  const text = gone ? r.withdrawn_reason : r.changelog;
  let act: Child = null;
  if (r.version === have?.version) act = el("small", "", "installed");
  else if (!gone && r.trusted && r.file && p.kind === "addon" && !p.discovery) act = button("Install this one", "btn ghost", () => installVersion(p, r.version));
  return el("div", "row", el("div", "", el("div", "nm", r.version), text && el("div", "desc text", text), chips), el("div", "act", act));
}

async function showFolders(): Promise<void> {
  const rows = $("folder-rows");
  rows.replaceChildren();
  const found = await call<Candidate[]>("find_folders");
  for (const c of found) {
    const status = c.exists ? chip("found", "t-ok") : chip("WildStar found; the Addons folder will be made", "t-warn");
    const current = state.addons_dir === c.path;
    rows.append(el("div", "row", el("div", "", el("div", "nm", c.source), el("div", "desc", c.path), el("div", "chips", status)), el("div", "act", current ? el("small", "", "in use") : button("Use", "btn", () => useFolder(c.path)))));
  }
  if (!found.length) rows.append(el("p", "note", "No WildStar install found. Type the path of its Addons folder below."));
}

async function useFolder(path: string): Promise<void> {
  const first = !state.addons_dir;
  const leaving = state.addons_dir && state.addons_dir !== path && state.installed.length;
  await call("set_addons_dir", { path });
  if (state.addons_dir !== path) folders = [];
  log(leaving ? `Using ${path}. The addons in the old folder are no longer tracked; their files are untouched.` : `Using ${path}.`, "ok");
  await refresh();
  await showFolders();
  await scan();
  if (first) welcome();
  await openAsked();
}

// A player with nothing installed starts at Discover, not at an empty list.
function welcome(): void {
  if (!state.installed.length && !wanted) show("discover");
}

// Offers a newer version of the app itself. Addons work without it, so a failed check is only noted.
async function checkApp(): Promise<void> {
  const box = $("app-update");
  let found: NewApp | null = null;
  try {
    found = await call<NewApp | null>("app_update");
  } catch (e) {
    log(`Could not look for a new version of DRED: ${String(e)}`);
  }
  box.hidden = !found;
  if (!found) return;
  const { version, notes } = found;
  const go = button("Update and restart", "btn", async () => {
    log(`Downloading DRED ${version}…`);
    await call("install_app_update", { version });
  });
  box.replaceChildren(el("div", "", el("b", "", `DRED ${version} is ready.`), notes && el("div", "desc text", notes)), go);
}

function setOnline(ok: boolean): void {
  $("dot").className = ok ? "dot ok" : "dot bad";
}

function show(view: string): void {
  if (view !== "page") {
    from = view;
    wanted = "";
    details = null;
  }
  for (const b of document.querySelectorAll<HTMLButtonElement>(".rail .ri")) b.classList.toggle("on", b.dataset.view === from);
  for (const v of document.querySelectorAll<HTMLElement>(".view")) v.hidden = v.id !== `view-${view}`;
  if (view === "settings") void busy(null, showFolders);
  if (view === "discover") void busy(null, discover);
  if (view === "browse" && !$("browse-rows").childElementCount) void busy(null, search);
}

function wire(): void {
  for (const b of document.querySelectorAll<HTMLButtonElement>(".rail .ri")) b.addEventListener("click", () => show(b.dataset.view ?? "installed"));
  $("back").addEventListener("click", () => show(from));
  $("check").addEventListener("click", (e) => void busy(e.currentTarget as HTMLButtonElement, checkUpdates));
  $("update-all").addEventListener("click", (e) =>
    void busy(e.currentTarget as HTMLButtonElement, async () => {
      const done = await call<string[]>("update_all");
      log(done.length ? done.join("; ") : "Nothing to update.", "ok");
      updates = [];
      await refresh();
      await checkUpdates();
    }),
  );
  // A search from Discover looks through everything, in Browse.
  $("discover-form").addEventListener("submit", (e) => {
    e.preventDefault();
    const q = $("discover-q") as HTMLInputElement;
    ($("search-q") as HTMLInputElement).value = q.value;
    q.value = "";
    void busy(null, () => pickCategory(""));
  });
  $("search-form").addEventListener("submit", (e) => {
    e.preventDefault();
    page = 1;
    void busy(null, search);
  });
  for (const id of ["search-sort", "search-fits"]) {
    $(id).addEventListener("change", () => {
      page = 1;
      void busy(null, search);
    });
  }
  $("prev").addEventListener("click", () => {
    page = Math.max(1, page - 1);
    void busy(null, search);
  });
  $("next").addEventListener("click", () => {
    page += 1;
    void busy(null, search);
  });
  // The native folder picker (the dialog plugin); it only returns a path, the core checks it.
  $("pick").addEventListener("click", (e) =>
    void busy(e.currentTarget as HTMLButtonElement, async () => {
      const p = await call<string | null>("plugin:dialog|open", { options: { directory: true, multiple: false, title: "WildStar's Addons folder" } });
      if (p) await useFolder(p);
    }),
  );
  $("folder-form").addEventListener("submit", (e) => {
    e.preventDefault();
    const p = ($("folder-path") as HTMLInputElement).value.trim();
    if (p) void busy(null, () => useFolder(p));
  });
}

// The website's Install button: show that addon's page. Installing stays a click.
// A player with no addons folder yet chooses that first; the link waits.
async function openAsked(): Promise<void> {
  if (!state.addons_dir) return;
  const id = await call<string | null>("take_asked");
  if (id) await openPage(id);
}

window.addEventListener("DOMContentLoaded", () => {
  wire();
  void window.__TAURI__.event.listen("open-project", () => void busy(null, openAsked));
  void busy(null, async () => {
    await refresh();
    if (!state.addons_dir) {
      show("settings");
      return;
    }
    void busy(null, openAsked);
    await scan();
    if (from === "installed") welcome();
    setOnline(true);
    await checkUpdates();
  }).then(() => {
    if ($("log").querySelector(".err")) setOnline(false);
  });
  void checkApp();
});

export {};
