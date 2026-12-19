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
interface Listing { project: string; author: string; icon: string; latest: string | null }
interface Checked { updates: Update[]; listings: Listing[] }
interface Project { id: string; kind: string; name: string; author: string; icon: string; summary: string; description: string; license: string; categories: string[]; downloads: number; latest: Record<string, string>; discovery: boolean; external_url: string; updated_at: string; links: { page: string; source: string; issues: string; discord: string }; screenshots: { url: string; caption: string }[] }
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

const chip = (text: string, cls = ""): HTMLElement => el("span", `chip ${cls}`.trim(), text);

function log(text: string, kind: "" | "ok" | "err" = ""): void {
  const box = $("log");
  box.querySelector(".dim")?.remove();
  box.prepend(el("div", kind, text));
  $("last").textContent = text;
  $("last").className = `last ${kind}`.trim();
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
let listings: Listing[] = []; // what the server lists for the installed addons
let folders: Folder[] = []; // as the last scan found them
let page = 1;
let category = ""; // the category Browse is narrowed to
let found: ProjectList | null = null; // the page of search results on show
let popular: Project[] = []; // what Discover draws from: the most downloaded,
let recent: Project[] = []; // and the last updated
let details: Details | null = null; // the addon page on show
let wanted = ""; // the addon page last asked for
let from = "installed"; // the screen it was opened from
let tab = "Overview"; // the part of the addon page on show
let slide = 0; // the addon in Discover's banner

async function refresh(): Promise<void> {
  state = await call<Overview>("overview");
  $("app-version").textContent = `App ${state.version}`;
  $("server").textContent = state.server;
  $("self-update").hidden = state.self_update;
  $("addons-dir").textContent = state.addons_dir ?? "not chosen";
  render();
}

function render(): void {
  renderCount();
  renderInstalled();
  renderDiscover();
  renderBrowse();
  renderPage();
}

// How many updates wait: the badge and the button.
function renderCount(): void {
  const n = updates.length;
  const badge = $("update-count");
  badge.textContent = String(n);
  badge.hidden = n === 0;
  $("update-all").hidden = n === 0;
}

const short = new Intl.NumberFormat("en", { notation: "compact", maximumFractionDigits: 1 });
const day = (at: string): string => (at ? new Date(at).toLocaleDateString() : "");
const size = (bytes: number): string => (bytes < 1 << 20 ? `${Math.max(1, Math.round(bytes / 1024))} KB` : `${(bytes / (1 << 20)).toFixed(1)} MB`);

// An addon's picture. Its first letter, on a colour that stays its own, stands
// in when it has none, while it loads, and when it cannot be loaded.
function tile(id: string, name: string, icon: string | undefined, cls = ""): HTMLElement {
  let n = 0;
  for (const c of id) n = (n * 31 + c.charCodeAt(0)) % 9973;
  const t = el("div", `tile t${n % 6} ${cls}`.trim(), name.trim().charAt(0).toUpperCase());
  t.setAttribute("aria-hidden", "true");
  if (icon) {
    const img = el("img") as HTMLImageElement;
    img.alt = "";
    img.addEventListener("load", () => {
      t.classList.add("pic");
      t.replaceChildren(img);
    });
    img.src = icon;
  }
  return t;
}

const row = (...cells: HTMLElement[]): HTMLElement => el("tr", "", ...cells);

// A table with named columns; a width of "" shares what is left.
function table(columns: [string, string][], rows: HTMLElement[]): HTMLElement {
  const group = el("colgroup");
  for (const [, width] of columns) {
    const c = el("col");
    if (width) c.style.width = width;
    group.append(c);
  }
  return el("table", "", group, el("thead", "", row(...columns.map(([name]) => el("th", "", name)))), el("tbody", "", ...rows));
}

interface Item { label: string; run: () => Promise<unknown>; ask?: string }

let closeMenu = (): void => {};

// The "⋮" button and its menu. An item with `ask` wants a second click.
function dots(name: string, items: (Item | null | undefined | false)[]): HTMLElement {
  const b = el("button", "dots", "⋮") as HTMLButtonElement;
  b.type = "button";
  b.title = `More for ${name}`;
  b.setAttribute("aria-label", b.title);
  b.setAttribute("aria-haspopup", "menu");
  b.addEventListener("click", (e) => {
    e.stopPropagation();
    const again = document.querySelector(".menu")?.getAttribute("aria-label") === b.title;
    closeMenu();
    if (again) return;
    const menu = el("div", "menu");
    menu.setAttribute("role", "menu");
    menu.setAttribute("aria-label", b.title);
    for (const i of items) {
      if (!i) continue;
      const it = el("button", i.ask ? "last" : "", i.label) as HTMLButtonElement;
      it.type = "button";
      it.setAttribute("role", "menuitem");
      it.addEventListener("click", (ev) => {
        ev.stopPropagation();
        if (i.ask && it.textContent !== i.ask) {
          it.textContent = i.ask;
          return;
        }
        closeMenu();
        void busy(null, i.run);
      });
      menu.append(it);
    }
    document.body.append(menu);
    const at = b.getBoundingClientRect();
    menu.style.left = `${Math.max(8, at.right - menu.offsetWidth)}px`;
    menu.style.top = `${at.bottom + menu.offsetHeight + 8 > window.innerHeight ? Math.max(8, at.top - menu.offsetHeight - 4) : at.bottom + 4}px`;
    closeMenu = () => {
      menu.remove();
      closeMenu = () => {};
    };
    menu.querySelector("button")?.focus();
  });
  return b;
}

const openLink = (url: string): Promise<void> => call("open_link", { url });

// What can be done with an installed addon beside updating it.
function moreFor(i: Installed, p?: Project): HTMLElement {
  const b = i.backups.at(-1);
  return dots(i.name, [
    !p && { label: "Open its page", run: () => openPage(i.project) },
    { label: "Open its folder", run: () => call("open_folder", { id: i.project }) },
    i.held && { label: "Get updates again", run: () => letGo(i) },
    p?.links.discord ? { label: "Ask on Discord", run: () => openLink(p.links.discord) } : null,
    p?.links.issues ? { label: "Report a problem", run: () => openLink(p.links.issues) } : null,
    p?.links.page ? { label: "See it on the DRED site", run: () => openLink(p.links.page) } : null,
    // Saved settings go back too, over the ones made since: that is asked for twice.
    b && { label: `Roll back to ${b.version}`, ask: b.settings ? "Sure? Settings go back too; close WildStar first" : undefined, run: () => rollback(i) },
    { label: "Remove", ask: "Sure? Remove it", run: () => remove(i) },
  ]);
}

function renderInstalled(): void {
  closeMenu();
  const box = $("installed-rows");
  if (!state.addons_dir) {
    box.replaceChildren(el("div", "banner offer", "Choose WildStar's addons folder first.", button("Choose the folder", "btn", async () => show("settings"))));
    return;
  }
  const q = ($("mine-q") as HTMLInputElement).value.trim().toLowerCase();
  const asked = (...words: string[]): boolean => words.some((w) => w.toLowerCase().includes(q));
  const rows: HTMLElement[] = [];
  // Those with an update first, then by name.
  const waits = (i: Installed): number => (updates.some((u) => u.project === i.project) ? 0 : 1);
  for (const i of [...state.installed].sort((a, b) => waits(a) - waits(b) || a.name.localeCompare(b.name))) {
    const l = listings.find((x) => x.project === i.project);
    if (!asked(i.name, l?.author ?? "", ...i.folders)) continue;
    const u = updates.find((x) => x.project === i.project);
    const marks = [i.how === "adopted" && chip("Adopted", "t-ok"), i.held && chip("Kept at this version", "t-warn"), ...outOfDate(i.folders)].filter((m) => m);
    const act = u ? button("Update", "btn", () => install(i.project, i.channel)) : el("span", "", i.held ? "Kept" : "Up to date");
    const notes = u && whatChanged(u);
    const main = row(
      el("td", "", el("div", "who", tile(i.project, i.name, l?.icon), el("div", "", el("div", "nm", named(i.project, i.name)), el("small", "", i.version), marks.length > 0 && el("div", "chips", ...marks)))),
      el("td", "", act),
      el("td", "", u ? u.to : (l?.latest ?? "–")),
      el("td", "", channelPick(i)),
      el("td", "", l?.author || "–"),
      el("td", "more", moreFor(i)),
    );
    rows.push(main);
    if (notes) {
      main.className = "over";
      const cell = el("td", "notes", notes) as HTMLTableCellElement;
      cell.colSpan = 6;
      rows.push(row(cell));
    }
  }
  const owned = new Set(state.installed.flatMap((i) => i.folders.map((f) => f.toLowerCase())));
  for (const f of folders.filter((f) => f.how === "unmanaged" && !owned.has(f.name.toLowerCase()) && asked(f.name))) {
    rows.push(row(el("td", "", el("div", "who", tile(f.name, f.name, undefined), el("div", "", el("div", "nm", f.name), el("div", "chips", chip("Not from DRED", "t-warn"), ...outOfDate([f.name]))))), el("td", "", "Left as it is"), el("td", "", "–"), el("td", "", "–"), el("td", "", "–"), el("td", "more")));
  }
  if (rows.length) box.replaceChildren(table([["Name", ""], ["Action", "142px"], ["Latest version", "110px"], ["Channel", "118px"], ["Author", "130px"], ["", "44px"]], rows));
  else box.replaceChildren(el("p", "note", q ? "None of your addons match." : "Nothing installed yet. Discover and Browse have addons to try."));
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
  ({ updates, listings } = await call<Checked>("updates"));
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

// The one button an addon gets in a list or on a card, or why it gets none.
function action(p: Project, cls = "btn ghost"): HTMLElement {
  const have = state.installed.find((i) => i.project === p.id);
  if (p.discovery) return el("span", "", "On its own page only");
  if (p.kind !== "addon") return el("span", "", "Comes in a later version");
  if (have) return updates.some((u) => u.project === p.id) ? button("Update", "btn", () => install(p.id, have.channel)) : el("span", "", "Installed");
  const c = ["release", "beta", "alpha"].find((c) => p.latest[c]);
  if (!c) return el("span", "", "No release yet");
  return button(c === "release" ? "Install" : `Install ${c}`, cls, () => install(p.id, c));
}

// The same on the addon's page, where the channel can be picked too.
function offer(p: Project): HTMLElement {
  const have = state.installed.find((i) => i.project === p.id);
  const channels = ["release", "beta", "alpha"].filter((c) => p.latest[c]);
  const act = el("div", "act");
  if (have) act.append(moreFor(have, p), channelPick(have), action(p, "btn"));
  else if (p.kind === "addon" && !p.discovery && channels.length > 1) {
    const pick = el("select") as HTMLSelectElement;
    pick.setAttribute("aria-label", "Channel");
    for (const c of channels) pick.append(new Option(`${c} ${p.latest[c]}`, c));
    act.append(pick, button("Install", "btn", () => install(p.id, pick.value)));
  } else act.append(action(p, "btn"));
  return act;
}

// Narrows Browse to a category, or with "" widens it again.
function pickCategory(c: string): Promise<void> {
  category = c;
  page = 1;
  found ??= { projects: [], total: 0, page: 1, per_page: 1 }; // searched below, not by show()
  show("browse");
  return search();
}

const categoryChip = (c: string): HTMLElement => button(c, "chip pick", () => pickCategory(c));

const named = (id: string, name: string): HTMLElement => button(name, "name", () => openPage(id));

const nativeMark = (p: Project): Child => p.kind !== "addon" && chip("Native mod", "t-nat");

function projectRow(p: Project): HTMLElement {
  return row(
    el("td", "", el("div", "who", tile(p.id, p.name, p.icon), el("div", "", el("div", "nm", named(p.id, p.name), nativeMark(p)), el("small", "", p.summary)))),
    el("td", "", action(p)),
    el("td", "", short.format(p.downloads)),
    el("td", "", day(p.updated_at)),
    el("td", "", el("div", "chips", ...p.categories.slice(0, 2).map(categoryChip))),
    el("td", "", p.author || "–"),
  );
}

// Discover (spec 6.5): addons made for the player's game version.
async function discover(): Promise<void> {
  const top = (sort: string): Promise<ProjectList> => call("search", { search: { sort, fits_client: true, page: 1 } });
  const [a, b] = await Promise.all([top("downloads"), top("updated")]);
  popular = a.projects;
  recent = b.projects;
  renderDiscover();
  setOnline(true);
}

function card(p: Project): HTMLElement {
  return el("div", "tcard", tile(p.id, p.name, p.icon, "card-art"), el("div", "in", el("div", "nm", named(p.id, p.name)), el("div", "by", p.author ? `by ${p.author}` : "\u00a0"), el("div", "num", `⇩ ${short.format(p.downloads)}`), el("span", "grow"), action(p)));
}

function arrow(label: string, title: string, run: () => void): HTMLElement {
  const b = el("button", "arrow", label) as HTMLButtonElement;
  b.type = "button";
  b.title = title;
  b.addEventListener("click", run);
  return b;
}

// A row of cards that scrolls sideways.
function shelf(title: string, sort: string, list: Project[]): HTMLElement {
  const cards = el("div", "cards", ...list.slice(0, 12).map(card));
  const move = (by: number): void => cards.scrollBy({ left: by * cards.clientWidth * 0.9 });
  const all = button("View all", "btn ghost", () => {
    ($("search-q") as HTMLInputElement).value = "";
    ($("search-sort") as HTMLSelectElement).value = sort;
    return pickCategory("");
  });
  return el("div", "", el("div", "shelf", el("h3", "", title), all, el("span", "grow"), arrow("‹", `${title}: back`, () => move(-1)), arrow("›", `${title}: more`, () => move(1))), cards);
}

// A slim banner of popular addons the player does not have, one at a time.
function banner(list: Project[]): HTMLElement {
  slide = (slide + list.length) % list.length;
  const p = list[slide]!;
  const turn = (to: number): void => {
    slide = to;
    renderDiscover();
  };
  const marks = el("div", "marks", ...list.map((x, n) => {
    const d = arrow("", `Show ${x.name}`, () => turn(n));
    d.className = n === slide ? "mark on" : "mark";
    return d;
  }));
  return el("div", "hero", arrow("‹", "Previous addon", () => turn(slide - 1)), tile(p.id, p.name, p.icon, "mid"), el("div", "about", el("div", "nm big", named(p.id, p.name)), el("div", "by", "Popular, and not in your folder yet"), el("div", "desc", p.summary), marks), button("View", "btn ghost", () => openPage(p.id)), action(p, "btn"), arrow("›", "Next addon", () => turn(slide + 1)));
}

function renderDiscover(): void {
  const ready = (p: Project): boolean => Object.keys(p.latest).length > 0;
  const most = popular.filter(ready);
  const latest = recent.filter(ready);
  const fresh = most.filter((p) => !state.installed.some((i) => i.project === p.id)).slice(0, 6);
  // The categories these lists hold, the fullest first.
  const count = new Map<string, number>();
  for (const p of new Map([...popular, ...recent].map((p) => [p.id, p])).values()) for (const c of p.categories) count.set(c, (count.get(c) ?? 0) + 1);
  const categories = [...count].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0])).slice(0, 12);
  const body = $("discover-body");
  body.replaceChildren();
  if (fresh.length) body.append(banner(fresh));
  if (latest.length) body.append(shelf("Latest addons", "updated", latest));
  if (most.length) body.append(shelf("Popular addons", "downloads", most));
  if (categories.length) body.append(el("div", "shelf", el("h3", "", "Categories")), el("div", "chips", ...categories.map(([c]) => categoryChip(c))));
  if (!most.length) body.append(el("p", "note", "Nothing for your game version right now."));
}

function renderBrowse(): void {
  const list = found;
  if (!list) return;
  const box = $("browse-rows");
  $("browse-count").textContent = `${list.total.toLocaleString("en")} ${list.total === 1 ? "addon" : "addons"} found`;
  $("category").hidden = !category;
  $("category").replaceChildren(button(`${category} ✕`, "chip pick", () => pickCategory("")));
  if (list.projects.length) box.replaceChildren(table([["Name", ""], ["Action", "142px"], ["Downloads", "96px"], ["Updated", "100px"], ["Category", "140px"], ["Author", "120px"]], list.projects.map(projectRow)));
  else box.replaceChildren(el("p", "note", ($("search-fits") as HTMLInputElement).checked ? "Nothing found for your game version. Untick the box above to see everything." : "Nothing found."));
  const pages = Math.max(1, Math.ceil(list.total / Math.max(1, list.per_page)));
  $("page-info").textContent = pages > 1 ? `Page ${list.page} of ${pages}` : "";
  $("prev").hidden = list.page <= 1;
  $("next").hidden = list.page >= pages;
}

// Opens an addon's page over the screen it was asked from.
async function openPage(id: string): Promise<void> {
  details = null;
  wanted = id;
  tab = "Overview";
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
  // The newest on the player's channel, or on the steadiest one there is.
  const on = have?.channel ?? ["release", "beta", "alpha"].find((c) => p.latest[c]);
  const newest = releases.find((r) => r.state === "published" && r.version === p.latest[on ?? ""]) ?? releases.find((r) => r.state === "published");
  const facts = [`⇩ ${short.format(p.downloads)}`, newest && day(newest.published_at), newest?.file && size(newest.file.size), p.license].filter((x) => x).join("  ·  ");
  body.replaceChildren(
    el("div", "head", tile(p.id, p.name, p.icon, "mid"), el("div", "",
      el("div", "line", el("span", "nm big", p.name), p.author && el("span", "by", `by ${p.author}`), nativeMark(p), el("span", "grow"), offer(p)),
      el("div", "by", have ? `Installed: ${have.version}${have.held ? ", kept at this version" : ""}` : newest ? `Newest: ${newest.version}${newest.channel === "release" ? "" : ` (${newest.channel})`}` : "No version published yet"),
      el("div", "line under", el("div", "chips", ...p.categories.map(categoryChip)), el("span", "grow"), el("span", "num", facts)))),
  );
  const mine = releases.find((r) => r.version === have?.version);
  if (mine && mine.state !== "published") body.append(el("div", "banner", `The version you have, ${mine.version}, was withdrawn${mine.withdrawn_reason ? `: ${mine.withdrawn_reason}` : "."}`));
  const parts: Record<string, () => Child[]> = {
    Overview: () => overview(p),
    Changelog: () => changelog(releases),
    ...(p.screenshots.length ? { Gallery: () => [gallery(p)] } : {}),
    Versions: () => [releases.length ? table([["Type", "98px"], ["Version", ""], ["Released", "100px"], ["Game API", "90px"], ["Size", "80px"], ["Action", "142px"]], releases.map((r) => versionRow(p, r, have))) : el("p", "note", "No version published yet.")],
  };
  if (!parts[tab]) tab = "Overview";
  const tabs = el("nav", "tabs");
  tabs.setAttribute("aria-label", "About this addon");
  for (const name of Object.keys(parts)) {
    const b = el("button", name === tab ? "on" : "", name) as HTMLButtonElement;
    b.type = "button";
    b.addEventListener("click", () => {
      tab = name;
      renderPage();
    });
    tabs.append(b);
  }
  body.append(tabs, el("div", "part", ...(parts[tab]?.() ?? [])));
}

function overview(p: Project): Child[] {
  const to: [string, string][] = [["Its own page", p.external_url], ["Ask on Discord", p.links.discord], ["Source", p.links.source], ["Report a problem", p.links.issues], ["On the DRED site", p.links.page]];
  const links = to.filter(([, url]) => url).map(([label, url]) => {
    const b = button(`${label} ↗`, "btn ghost", () => openLink(url));
    b.title = url;
    return b;
  });
  return [links.length > 0 && el("div", "links", ...links), el("p", "text", p.description || p.summary || "No description.")];
}

function changelog(releases: Release[]): Child[] {
  const told = releases.filter((r) => r.state === "published" && r.changelog.trim());
  if (!told.length) return [el("p", "note", "No release says what it changed.")];
  return told.map((r) => el("div", "told", el("div", "nm", r.version, el("span", "by", ` ${r.channel}, ${day(r.published_at)}`)), el("div", "desc text", r.changelog)));
}

function gallery(p: Project): HTMLElement {
  const strip = el("div", "shots");
  for (const s of p.screenshots) {
    const img = el("img") as HTMLImageElement;
    img.src = s.url;
    img.alt = s.caption;
    strip.append(el("figure", "", img, s.caption));
  }
  return strip;
}

function versionRow(p: Project, r: Release, have: Installed | undefined): HTMLElement {
  const gone = r.state !== "published";
  const marks = el("div", "chips");
  if (gone) marks.append(chip(`Withdrawn${r.withdrawn_reason ? `: ${r.withdrawn_reason}` : ""}`, "t-warn"));
  else marks.append(r.trusted ? chip("Signed by DRED", "t-ok") : chip("Signature not trusted by this app", "t-warn"));
  if (r.build) marks.append(chip(`Built from ${r.build.tag}`));
  const api = r.api_versions.find((v) => v !== state.client_api);
  if (api !== undefined) marks.append(apiChip(api));
  if (r.bezgelor) marks.append(chip(`Bezgelor ${r.bezgelor}`));
  for (const d of r.dependencies) {
    const label: Record<string, string> = { required: "Needs", optional: "Works with", embedded: "Includes", incompatible: "Does not work with" };
    marks.append(chip(`${label[d.type] ?? d.type} ${d.id}`, d.type === "incompatible" ? "t-warn" : ""));
  }
  let act: Child = null;
  if (r.version === have?.version) act = "Installed";
  else if (!gone && r.trusted && r.file && p.kind === "addon" && !p.discovery) act = button("Install", "btn ghost", () => installVersion(p, r.version));
  return row(el("td", "", chip(r.channel, r.channel === "release" ? "t-ok" : "t-warn")), el("td", "", el("div", "nm", r.version), marks), el("td", "", day(r.published_at)), el("td", "", r.api_versions.join(", ") || "–"), el("td", "", r.file ? size(r.file.size) : "–"), el("td", "", act));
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

const addonViews = ["installed", "discover", "browse"];

function show(view: string): void {
  closeMenu();
  if (view !== "page") {
    from = view;
    wanted = "";
    details = null;
  }
  for (const b of document.querySelectorAll<HTMLButtonElement>("#top .tabs button")) b.classList.toggle("on", b.dataset.view === from);
  for (const b of document.querySelectorAll<HTMLButtonElement>(".rail .ri")) b.classList.toggle("on", b.dataset.rail === (addonViews.includes(from) ? "addons" : from));
  for (const v of document.querySelectorAll<HTMLElement>(".view")) v.hidden = v.id !== `view-${view}`;
  $("top").hidden = !addonViews.includes(from);
  ($("back") as HTMLButtonElement).disabled = view !== "page";
  $("scroll").scrollTop = 0;
  if (view === "settings") void busy(null, showFolders);
  if (view === "discover") void busy(null, discover);
  if (view === "browse" && !found) void busy(null, search);
}

function wire(): void {
  for (const b of document.querySelectorAll<HTMLButtonElement>("#top .tabs button")) b.addEventListener("click", () => show(b.dataset.view ?? "installed"));
  for (const b of document.querySelectorAll<HTMLButtonElement>(".rail .ri")) b.addEventListener("click", () => show(b.dataset.rail === "addons" ? "installed" : (b.dataset.rail ?? "installed")));
  $("last").addEventListener("click", () => show("activity"));
  $("maker").addEventListener("click", () => void busy(null, () => openLink("https://bezgelor.com")));
  $("mine-q").addEventListener("input", renderInstalled);
  document.addEventListener("click", () => closeMenu());
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape") closeMenu();
  });
  $("scroll").addEventListener("scroll", () => closeMenu());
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
  // The search on top looks through everything, in Browse.
  $("search-form").addEventListener("submit", (e) => {
    e.preventDefault();
    void busy(null, () => pickCategory(""));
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
