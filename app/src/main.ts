import { relativeCheck } from "./check-time.js";
// The DRED app's UI. Every file operation is the core's: this only asks it and
// shows the answers. Text from the server is always set as text, never as HTML.

import { activityText, loadActivity, recentEntries, saveActivity, type Entry } from "./activity.js";

import { renderOverview } from "./overview.js";
import * as data from "./client-data.js";
import { addDiagnostics, verify } from "./verification.js";
import * as plugins from "./plugins.js";
export { $, el, button, chip, call, busy, log, show, openPage, refresh, checkApp, state, pickCategory, size, newest, channelFor, type Details, type Project, type Child };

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

interface Takeover { project: string; name: string; version: string; sha256: string; addons: string; folders: string[] }
type InstallResult = { Ask: Takeover[] } | { Done: string[] };
interface Backup { folders: string[]; version: string; settings: number; at: number }
interface Installed { project: string; name: string; version: string; channel: string; folders: string[]; how: string; at: number; held: boolean; backups: Backup[] }
interface ModFile { name: string; sha256: string; size: number }
interface Mod { component?: ComponentOffer["rules"]; upstream: boolean; project: string; name: string; version: string; channel: string; files: ModFile[]; disabled: boolean; at: number; held: boolean; backups: { version: string; at: number }[] }
interface Prefs { minimize_to_tray: boolean; check_hours: number; auto_update: boolean; auto_native: boolean; channel: string; keep_backups: number; delete_saves: boolean }
interface Trouble { project: string; missing: string[]; changed: string[] }
interface Withdrawn { project: string; name: string; version: string; reason: string }
interface Overview { sync_connected: boolean; client_data: data.Info; runtimes: Record<string, {ready:boolean; offered:boolean}>; plugins: plugins.Installed[]; server: string; addons_dir: string | null; addons_warning: string | null; client_dir: string | null; client_warning: string | null; wsmod_settings: boolean; mods: Mod[]; mod_trouble: Trouble[]; wine: boolean; mac: boolean; bezgelor_wine: string | null; prefs: Prefs; installed: Installed[]; outdated: Outdated[]; client_api: number; version: string; self_update: boolean }
interface Outdated { folder: string; api: number }
interface NewApp { version: string; notes: string }
interface Candidate { path: string; source: string; exists: boolean }
interface Folder { name: string; project: string | null; version: string | null; how: string }
interface Update { project: string; name: string; from: string; to: string; channel: string; changes: { version: string; changelog: string }[]; native: boolean; asks: boolean }
interface Listing { project: string; author: string; icon: string; latest: string | null }
interface Updated { done: string[]; failed: string[]; errors: string[]; checked: Checked; phases: Record<string, Phase> }
interface Checked { updates: Update[]; listings: Listing[]; withdrawn: Withdrawn[] }
interface Project { component?: ComponentOffer["rules"]; components?: ComponentOffer[]; id: string; kind: string; name: string; author: string; icon: string; summary: string; description: string; license: string; categories: string[]; downloads: number; latest: Record<string, string>; discovery: boolean; external_url: string; updated_at: string; links: { page: string; source: string; issues: string; discord: string }; screenshots: { url: string; caption: string }[] }
interface Release { upstream_package?: { repository: string; release_url: string; archive_sha256: string }; language_pack?: boolean; min_dred: string; version: string; channel: string; state: string; api_versions: number[]; client_build: number; changelog: string; withdrawn_reason: string; bezgelor: string; published_at: string; dependencies: { id: string; type: string }[]; file: { size: number } | null; build: { tag: string; commit: string; commit_url: string; log_url: string } | null; files: ModFile[]; trusted: boolean }
interface ModMatch { upstream: ModFile | null; project: string; client: string; version: string; sha256: string; files: string[] }
type LocalMod = { Match: ModMatch } | { Upstream: string } | { Conflict: string } | { Unavailable: string };
interface Details { project: Project; releases: Release[]; local: LocalMod | null }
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

const activityTime = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "medium" });

let activity = loadActivity();

function activityRow({ at, kind, text }: Entry): HTMLElement {
  const date = new Date(at);
  const stamp = el("time", "", activityTime.format(date));
  stamp.setAttribute("datetime", date.toISOString());
  return el("div", kind, stamp, el("span", "", text));
}

const visibleEntries = 40;

function renderActivity(): void {
  const rows = activity.slice(-visibleEntries).reverse().map(activityRow);
  $("log").replaceChildren(...(rows.length ? rows : [el("span", "dim", "Nothing yet.")]));
  ($("export-log") as HTMLButtonElement).disabled = !activity.length;
}

function log(text: string, kind: Entry["kind"] = ""): void {
  const entry = { at: Date.now(), text, kind };
  activity = recentEntries(activity, entry.at);
  activity.push(entry);
  saveActivity(activity);
  // Add just the new row so screen readers don't announce the whole list again.
  const box = $("log");
  box.querySelector(".dim")?.remove();
  box.prepend(activityRow(entry));
  while (box.childElementCount > Math.min(activity.length, visibleEntries)) box.lastElementChild?.remove();
  if (activity.length === 1) ($("export-log") as HTMLButtonElement).disabled = false;
}

async function exportLog(): Promise<void> {
  const saved = await call<boolean>("export_log", { contents: activityText(activity, Date.now()) });
  if (saved) log("Activity log exported.", "ok");
}

function errorDialog(title: string, message: string, client?: string): void {
  const box = el("dialog", "consent") as HTMLDialogElement;
  box.setAttribute("role", "alertdialog");
  box.setAttribute("aria-label", title);
  // Keep long checksums in Activity and its export. Preserve any recovery instructions above them.
  const description = el("div", "banner text", message.replace(/\nClient Data check: [^\n]*/g, ""));
  description.id = `error-${document.querySelectorAll("dialog[role=alertdialog]").length}`;
  box.setAttribute("aria-describedby", description.id);
  const ok = button("OK", "btn", async () => box.close());
  ok.autofocus = true;
  const actions = el("div", "line end", ok);
  box.append(el("div", "nm big text", title), description, actions);
  box.addEventListener("close", () => box.remove());
  document.body.append(box);
  box.showModal();
  if (client) void addDiagnostics(box, actions, client, false);
}

// A failed player action needs acknowledgement. Background work only records the failure.
async function busy(b: HTMLButtonElement | null, run: () => Promise<unknown>, quiet = false): Promise<void> {
  if (b) b.disabled = true;
  const inSetup = from === "setup";
  if (inSetup) $("view-setup").inert = true;
  try {
    await run();
  } catch (e) {
    log(String(e), "err");
    if (!quiet) errorDialog("Action failed", String(e), e instanceof data.ClientDataError ? e.client : undefined);
    if (!quiet && from === "setup") $("setup-error").textContent = String(e);
    if (String(e).includes("could not reach the server")) setOnline(false);
  } finally {
    if (inSetup) $("view-setup").inert = false;
    if (b) b.disabled = false;
  }
}

let state: Overview = { sync_connected: false, client_data: { status: "absent", items: [] }, runtimes: {}, plugins: [], server: "", addons_dir: null, addons_warning: null, client_dir: null, client_warning: null, wsmod_settings: false, mods: [], mod_trouble: [], wine: false, mac: false, bezgelor_wine: null, prefs: { minimize_to_tray: false, check_hours: 1, auto_update: false, auto_native: false, channel: "release", keep_backups: 3, delete_saves: false }, installed: [], outdated: [], client_api: 0, version: "", self_update: false };
let updates: Update[] = [];
let listings: Listing[] = []; // what the server lists for the installed addons
let withdrawn: Withdrawn[] = []; // installed native mods whose version DRED pulled
let folders: Folder[] = []; // as the last scan found them
let page = 1;
let category = ""; // the category Browse is narrowed to
let found: ProjectList | null = null; // the page of search results on show
let resultOrder = "";
let returnScroll = 0;
let searches = 0; // how many were asked for
let popular: Project[] = []; // what Discover draws from: the most downloaded,
let recent: Project[] = []; // and the last updated
let details: Details | null = null; // the addon page on show
let checked = 0; // when updates were last looked for
let wanted = ""; // the addon page last asked for
let from = "installed"; // the screen it was opened from
let tab = "Overview"; // the part of the addon page on show
let slide = 0; // the addon in Discover's banner

async function refresh(): Promise<void> {
  const previousProblem = state.client_data.problem;
  const prior = [...state.installed, ...state.mods];
  state = await call<Overview>("overview");
  for (const i of prior) {
    const next = haveOf(i.project);
    if (!next || next.channel !== i.channel || (next.at !== i.at && !checking && phases.get(i.project) !== "updating")) {
      phases.delete(i.project);
      times.delete(i.project);
    }
  }
  // A damaged backup blocks the Install action before it can log a failure.
  const problem = state.client_data.problem;
  if (problem && problem !== previousProblem) log(problem, "err");
  // Once taken over, a folder is no longer an unmanaged result of the last scan.
  const owned = new Set(state.installed.flatMap((i) => i.folders.map((f) => f.toLowerCase())));
  folders = folders.filter((f) => !owned.has(f.name.toLowerCase()));
  // What the last check found holds only for the versions it found them for.
  updates = updates.filter((u) => {
    const have = haveOf(u.project);
    return have?.version === u.from && !have.held;
  });
  withdrawn = withdrawn.filter((w) => modOf(w.project)?.version === w.version);
  $("sync-pair").hidden = state.sync_connected;
  $("sync-account").textContent = state.sync_connected ? "Manage sync…" : "Get pairing code…";
  $("sync-now").hidden = $("sync-stop").hidden = !state.sync_connected;
  if (!state.sync_connected) $("sync-status").textContent = "Off on this computer";
  $("app-version").textContent = `App ${state.version}`;
  $("server").textContent = state.server;
  $("self-update").hidden = state.self_update;
  $("client-dir").textContent = state.client_dir;
  $("verify-client").hidden = !state.client_dir;
  $("client-warning").textContent = state.client_warning;
  $("client-warning").hidden = !state.client_warning;
  $("wsmod-settings").hidden = !state.wsmod_settings;
  $("addons-dir").textContent = state.addons_warning ? "" : state.addons_dir;
  render();
}

function render(): void {
  renderCount();
  plugins.render();
  renderInstalled();
  renderWithdrawn();
  renderPrefs();
  renderDiscover();
  renderBrowse();
  renderPage();
}

// How many updates wait: the badge and the button.
function renderCount(): void {
  const n = updates.length + plugins.updateCount() + data.updateCount();
  const badge = $("update-count");
  badge.textContent = String(n);
  badge.hidden = n === 0;
  $("update-all").hidden = n === 0;
  const alarms = $("mods-count");
  alarms.textContent = String(withdrawn.length);
  alarms.hidden = withdrawn.length === 0;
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

// The addon or native mod the player has of a project.
const haveOf = (id: string): Installed | Mod | undefined => state.installed.find((i) => i.project === id) ?? state.mods.find((m) => m.project === id);
const modOf = (id: string): Mod | undefined => state.mods.find((m) => m.project === id);

const openLink = (url: string): Promise<void> => call("open_link", { url });

// What can be done with an installed addon beside updating it.
function moreFor(i: Installed | Mod, p?: Project): HTMLElement {
  const mod = modOf(i.project);
  const b = i.backups.at(-1);
  const settings = "folders" in i && i.backups.at(-1)?.settings;
  return dots(i.name, [
    !p && { label: "Open its page", run: () => openPage(i.project) },
    { label: "Open its folder", run: () => call("open_folder", { id: i.project }) },
    mod && { label: mod.disabled ? "Switch on" : "Switch off", run: () => switchMod(mod) },
    i.held && { label: "Get updates again", run: () => letGo(i) },
    p?.links.discord ? { label: "Ask on Discord", run: () => openLink(p.links.discord) } : null,
    p?.links.issues ? { label: "Report a problem", run: () => openLink(p.links.issues) } : null,
    p?.links.page ? { label: "See it on the DRED site", run: () => openLink(p.links.page) } : null,
    // Saved settings go back too, over the ones made since: that is asked for twice.
    b && { label: b.version === "manual" ? "Restore my original copy" : `Roll back to ${b.version}`, ask: settings ? "Sure? Settings go back too; close WildStar first" : undefined, run: () => rollback(i) },
    { label: "Remove", ask: !mod && state.prefs.delete_saves ? "Sure? Its saved settings go too" : "Sure? Remove it", run: () => (mod ? removeMod(mod) : remove(i)) },
  ]);
}

function moreForUnmanaged(f: Folder): HTMLElement {
  const args = { addons: state.addons_dir, name: f.name };
  return dots(f.name, [
    { label: "Open its folder", run: () => call("open_unmanaged", args) },
    { label: "Remove", ask: "Move to backup?", run: async () => {
      const saved = await call<string>("remove_unmanaged", args);
      folders = folders.filter((other) => other !== f);
      renderInstalled();
      log(`Removed ${f.name}. Backup saved in ${saved}`, "ok");
    } },
  ]);
}

function renderInstalled(): void {
  closeMenu();
  plugins.installedRows();
  data.installedRows();
  const box = $("installed-rows");
  if (!state.addons_dir) {
    box.replaceChildren(el("div", "banner offer", "Choose WildStar's addons folder first.", button("Choose the folder", "btn", async () => show("settings"))));
    return;
  }
  const q = ($("mine-q") as HTMLInputElement).value.trim().toLowerCase();
  const asked = (...words: string[]): boolean => words.some((w) => w.toLowerCase().includes(q));
  const rows: HTMLElement[] = [];
  // Those with an update first, then by name.
  const waits = (i: Installed | Mod): number => (updates.some((u) => u.project === i.project) ? 0 : 1);
  for (const i of [...state.installed, ...state.mods].sort((a, b) => waits(a) - waits(b) || a.name.localeCompare(b.name))) {
    const l = listed(i.project, i.channel);
    if ("files" in i) {
      if (asked(i.name, l?.author ?? "", "native mod", ...i.files.map((f) => f.name))) rows.push(modRow(i, l));
      continue;
    }
    if (!asked(i.name, l?.author ?? "", ...i.folders)) continue;
    const u = updates.find((x) => x.project === i.project);
    const marks = [i.how === "adopted" && chip("Adopted", "t-ok"), i.held && chip("Kept at this version", "t-warn"), ...outOfDate(i.folders)].filter((m) => m);
    const act = updateAction(i, u, el("span", "", i.held ? "Kept" : "Up to date"));
    const notes = u && whatChanged(u);
    const main = row(
      el("td", "", el("div", "who", tile(i.project, i.name, l?.icon), el("div", "", el("div", "nm", named(i.project, i.name)), el("small", "", i.version), marks.length > 0 && el("div", "chips", ...marks)))),
      el("td", "", act),
      el("td", "", u ? u.to : (l?.latest ?? "–")),
      checkedCell(i.project),
      el("td", "", channelPick(i)),
      el("td", "", l?.author || "–"),
      el("td", "more", moreFor(i)),
    );
    main.dataset.project = i.project;
    rows.push(main);
    if (notes) {
      main.className = "over";
      const cell = el("td", "notes", notes) as HTMLTableCellElement;
      cell.colSpan = 7;
      rows.push(row(cell));
    }
  }
  for (const f of folders.filter((f) => f.how === "unmanaged" && asked(f.name))) {
    rows.push(row(el("td", "", el("div", "who", tile(f.name, f.name, undefined), el("div", "", el("div", "nm", f.name), el("div", "chips", chip("Not from DRED", "t-warn"), ...outOfDate([f.name]))))), el("td", "", "Unmanaged"), el("td", "", "–"), el("td", "", "–"), el("td", "", "–"), el("td", "", "–"), el("td", "more", moreForUnmanaged(f))));
  }
  if (rows.length) box.replaceChildren(table([["Name", ""], ["Action", "142px"], ["Latest", "90px"], ["Last checked", "114px"], ["Channel", "110px"], ["Author", "110px"], ["", "44px"]], rows));
  else if (!$("installed-data").hidden || !$("installed-plugins").hidden) box.replaceChildren();
  else box.replaceChildren(el("p", "note", q ? "No matching addons or mods." : "Nothing installed yet. Discover and Browse have addons and mods to try."));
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
function channelPick(i: Installed | Mod): HTMLElement {
  const pick = el("select") as HTMLSelectElement;
  pick.setAttribute("aria-label", `Channel for ${i.name}`);
  pick.title = "Release: finished versions only. Beta adds test versions, alpha adds the earliest ones.";
  for (const c of ["release", "beta", "alpha"]) pick.append(new Option(c, c, c === i.channel, c === i.channel));
  pick.addEventListener("change", () => void busy(null, () => setChannel(i, pick.value)).then(render));
  return pick;
}

async function setChannel(i: Installed | Mod, channel: string): Promise<void> {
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

type Phase = "checking" | "queued" | "updating" | "current" | "available" | "updated" | "withdrawn" | "unlisted" | "check-failed" | "update-failed";
const phases = new Map<string, Phase>();
const times = new Map<string, number>();
let checkRun = 0;
let checking = false;

function loadTimes(): void {
  try {
    const saved = JSON.parse(localStorage.getItem("addon-checks") || "{}");
    for (const i of [...state.installed, ...state.mods]) {
      const stamp = saved?.[i.project];
      if (stamp?.installed === i.at && Number.isFinite(stamp.time) && stamp.time > 0 && stamp.time <= Date.now()) times.set(i.project, stamp.time);
    }
  } catch { /* A check still works without local history. */ }
}

function saveTimes(): void {
  const entries = [...state.installed, ...state.mods].map(i => [i.project, { installed: i.at, time: times.get(i.project) }]);
  try { localStorage.setItem("addon-checks", JSON.stringify(Object.fromEntries(entries))); } catch { /* session only */ }
}

function checkedCell(id: string): HTMLElement {
  const at = times.get(id);
  if (!at) return el("td", "last-check", "Not yet");
  const t = el("time", "", relativeCheck(at, Date.now()));
  t.setAttribute("datetime", new Date(at).toISOString());
  t.title = activityTime.format(at);
  return el("td", "last-check", t);
}

function progressLabel(i: Installed | Mod): HTMLElement | null {
  const phase = phases.get(i.project);
  if (!phase && !checked) return el("span", "", "Waiting");
  switch (phase) {
    case "checking": return el("span", "working", "Checking…");
    case "queued": return el("span", "", "Queued");
    case "updating": return el("span", "working", "Updating…");
    case "updated": return el("span", "checked-ok", "Updated");
    case "check-failed": return el("span", "checked-error", "Check failed");
    case "unlisted": return el("span", "", "No longer listed");
    case "withdrawn": return el("span", "checked-error", "Withdrawn");
    case "available": return checking ? el("span", "", "Update available") : null;
    default: return null;
  }
}

function updateAction(i: Installed | Mod, u: Update | undefined, fallback: HTMLElement): HTMLElement {
  const result = progressLabel(i);
  if (result && !(phases.get(i.project) === "updated" && fallback.tagName === "BUTTON")) return result;
  if (!u) return fallback;
  const retry = phases.get(i.project) === "update-failed";
  const b = button(retry ? "Retry" : "Update", "btn", () => update(u));
  return retry ? el("div", "", el("small", "checked-error", "Update failed"), b) : b;
}

// Update only the two status cells. Replacing the whole table here loses
// focus and makes the rows move while the player is reading them.
function progress(id: string, phase: Phase): void {
  phases.set(id, phase);
  const i = haveOf(id);
  if (!i) return;
  const tr = document.querySelector<HTMLTableRowElement>(`#installed-rows tr[data-project="${CSS.escape(id)}"]`);
  if (!tr) return;
  const label = progressLabel(i);
  if (label) tr.cells[1].replaceChildren(label);
  else if (phase === "current") tr.cells[1].textContent = i.held ? "Kept" : "Up to date";
  else if (phase === "update-failed") tr.cells[1].textContent = "Update failed";
  tr.querySelector(".last-check")?.replaceWith(checkedCell(id));
}

async function checkUpdates(): Promise<void> {
  return updateAll(true);
}

async function updateAll(auto: boolean): Promise<void> {
  if (checking) return;
  checking = true;
  const run = ++checkRun;
  checked = Date.now();
  const check = $("check") as HTMLButtonElement;
  const all = $("update-all") as HTMLButtonElement;
  check.disabled = all.disabled = true;
  check.textContent = "Checking…";
  $("check-result").textContent = "";
  phases.clear();
  for (const i of [...state.installed, ...state.mods]) progress(i.project, "checking");
  let stop: (() => void) | undefined;
  try {
    stop = await window.__TAURI__.event.listen<[number, string, Phase]>("addon-progress", ({payload: [n, id, phase]}) => {
      if (n !== run || !checking) return;
      if (phases.get(id) === "checking" && phase !== "check-failed") times.set(id, Date.now());
      progress(id, phase);
    });
    const result = await call<Updated>("update_all", { auto, run });
    stop();
    stop = undefined;
    const { done, failed, errors } = result;
    // An unavailable project must not lose its last known withdrawal warning.
    const unavailable = (i: { project: string }) => result.phases[i.project] === "check-failed";
    updates = result.checked.updates;
    listings = result.checked.listings.concat(listings.filter(unavailable));
    withdrawn = result.checked.withdrawn.concat(withdrawn.filter(unavailable));
    for (const [id, phase] of Object.entries(result.phases)) {
      if (phases.get(id) === "checking" && phase !== "check-failed") times.set(id, Date.now());
      phases.set(id, phase);
    }
    if (done.length) log(`${auto ? "Updated on its own" : "Updated"}: ${done.join(", ")}.`, "ok");
    for (const f of failed) log(`Could not update ${f}`, "err");
    for (const error of errors) log(error, "err");
    setOnline(!errors.some(e => e.includes("could not reach the server")));
    if (done.length) await refresh();
    saveTimes();
    await plugins.checkUpdates();
    await data.checkUpdates();
    if (!auto) {
      await plugins.updateAll(failed);
      const client = await data.updateAll(failed);
      if (failed.length) errorDialog("Could not update", failed.join("\n\n"), client);
      await refresh();
    }
    const n = updates.length + plugins.updateCount() + data.updateCount();
    if (!failed.length && !errors.length) log(n ? `${n} update${n === 1 ? "" : "s"} found.` : "Everything is up to date.", "ok");
    for (const w of result.checked.withdrawn) log(`${w.name} ${w.version} was withdrawn${w.reason ? `: ${w.reason}` : "."} See My Addons.`, "err");
  } finally {
    stop?.();
    checking = false;
    for (const [id, phase] of phases) {
      if (phase === "checking") phases.set(id, "check-failed");
      if (phase === "queued" || phase === "updating") phases.set(id, "update-failed");
    }
    check.disabled = all.disabled = false;
    check.textContent = "Check for updates";
    const results = [...phases.values()];
    const updated = results.filter(s => s === "updated").length;
    const problems = results.filter(s => s === "check-failed" || s === "update-failed").length;
    const checkedCount = results.filter(s => s !== "check-failed").length;
    $("check-result").textContent = [
      checkedCount && `${checkedCount} checked`, updated && `${updated} updated`, problems && `${problems} failed`,
    ].filter(Boolean).join(" · ");
    render();
  }
}

// Only a player's own install can ask. Closing the dialog never grants consent.
function askTakeover(offers: Takeover[]): Promise<boolean> {
  const box = el("dialog", "consent") as HTMLDialogElement;
  const title = offers.length === 1 ? `Let DRED manage ${offers[0].name}?` : "Let DRED manage these addons?";
  box.setAttribute("aria-label", title);
  const cancel = button("Cancel", "btn ghost", async () => box.close());
  cancel.autofocus = true;
  box.append(
    el("div", "nm big text", title),
    el("div", "", "Check the folders DRED will replace in this game installation.", el("div", "desc text", offers[0].addons)),
    ...offers.map((o) => el("div", "card text", el("b", "", `${o.name} ${o.version}`), ...o.folders.map((f) => el("div", "", f)))),
    el("div", "", el("b", "", "Close WildStar first. "), "DRED will back up your files and saved settings before installing."),
    el("div", "dim", "To undo this, choose “Restore my original copy” in the addon’s menu. Older backups expire at your backup limit. Removing an addon deletes its backups."),
    el("div", "line end", cancel, button("Back up and install", "btn", async () => box.close("install"))),
  );
  return new Promise((resolve) => {
    box.addEventListener("close", () => {
      box.remove();
      resolve(box.returnValue === "install");
    });
    document.body.append(box);
    box.showModal();
  });
}

interface ComponentOffer {
  id: string;
  name: string;
  description: string;
  preselected: boolean;
  rules: { windows_note: string; linux_note: string };
}
interface Choice { tick: HTMLInputElement; release: Release; project: Project }

// The core has already intersected the owner's choices with this operating system.
// Never let an optional download or an existing local file block the main install.
async function componentChoices(p: Project): Promise<{ cards: HTMLElement[]; choices: Choice[] }> {
  const choices: Choice[] = [];
  const cards: HTMLElement[] = [];
  for (const offer of p.components ?? []) {
    if (modOf(offer.id)) continue;
    const card = el("div", "card component", el("b", "", offer.name));
    cards.push(card);
    try {
      const { project, local, releases } = await call<Details>("details", { id: offer.id });
      const release = releases.find(r => r.version === project.latest.release && r.state === "published" && r.channel === "release");
      if (project.id !== offer.id || project.kind !== "native" || !project.component || !release?.trusted || !release.file || !release.files.length) {
        throw new Error("No verified release available.");
      }
      if (local) {
        const reason = "Conflict" in local ? `${local.Conflict} is already installed. DRED will leave it alone.` : localNotice(project, local);
        card.append(el("div", "dim", reason));
        continue;
      }
      const tick = el("input") as HTMLInputElement;
      tick.type = "checkbox";
      tick.checked = offer.preselected;
      choices.push({ tick, project, release });
      const upstream = release.upstream_package;
      const note = state.wine ? offer.rules.linux_note : offer.rules.windows_note;
      card.replaceChildren(
        el("label", "fits", tick, el("b", "", `Add ${project.name} ${release.version}`), chip("Optional", "t-nat")),
        el("div", "text", offer.description),
        el("div", "dim", [upstream ? upstream.repository : project.author, size(release.file.size), upstream ? "Packaged and signed by DRED" : "Signed native code"].filter(Boolean).join(" · ")),
        note && el("div", "dim", note),
        el("div", "dim", "Files in ", state.client_dir, ": ", release.files.map(f => f.name).join(", ")),
        upstream ? button("Original release ↗", "name", () => openLink(upstream.release_url)) : project.links.source && button("View source ↗", "name", () => openLink(project.links.source)),
      );
    } catch {
      card.append(el("div", "dim", "Unavailable. You can add it later from My Addons."));
    }
  }
  return { cards, choices };
}

async function addComponents(parent: string, choices: Choice[]): Promise<void> {
  for (const { tick, project, release } of choices) {
    if (!tick.checked) continue;
    try {
      await installMod(project.id, release.version, "release", release.files.map(f => f.name), parent);
    } catch (e) {
      modProblem(project.name, `The main installation is complete. ${String(e)}`);
    }
  }
}

// An ordinary Lua addon must never silently opt the player into running native code.
async function askExtras(id: string): Promise<Choice[] | null> {
  if (haveOf(id) || !state.client_dir || state.mac) return [];
  const info = await call<Details>("details", { id }).catch(() => null);
  if (!info || info.project.id !== id || !info.project.components?.length) return [];
  const { project } = info;
  const { cards, choices } = await componentChoices(project);
  if (!cards.length) return [];
  const box = el("dialog", "consent") as HTMLDialogElement;
  box.setAttribute("aria-label", "Optional components");
  const trust = el("input") as HTMLInputElement;
  trust.type = "checkbox";
  const consent = el("label", "fits", trust, "I trust the selected native components to run with my account’s permissions.");
  const go = button("Install", "btn", async () => box.close("install"));
  const update = () => {
    consent.hidden = !choices.some(c => c.tick.checked);
    go.disabled = !consent.hidden && !trust.checked;
  };
  box.addEventListener("change", e => {
    if (e.target !== trust) trust.checked = false;
    update();
  });
  box.append(el("div", "nm big", `Install ${project.name}?`), el("div", "review-files", ...cards), consent,
    el("div", "line end", button("Cancel", "btn ghost", async () => box.close()), go));
  update();
  return new Promise(resolve => {
    box.addEventListener("close", () => {
      box.remove();
      resolve(box.returnValue === "install" ? choices : null);
    });
    document.body.append(box);
    box.showModal();
  });
}

function componentPanel(p: Project): HTMLElement {
  const panel = el("section", "components", el("h2", "sub", "Optional components"));
  for (const c of p.components ?? []) {
    const m = modOf(c.id);
    const title = el("div", "line", el("h3", "", c.name));
    const copy = el("div", "component-copy", title, c.description && el("div", "text", c.description));
    const actions = el("div", "component-actions");
    const card = el("div", "component component-detail", el("span", "component-art"), copy, actions);
    if (m) {
      title.append(el("span", "component-version", m.version),
        el("span", m.disabled ? "component-status off" : "component-status", m.disabled ? "Disabled" : "Enabled"));
      const remove = button("Remove", "btn ghost", async () => {
        const confirm = button(`Remove ${m.name}`, "btn", () => removeMod(m));
        const cancel = button("Cancel", "btn ghost", async () => {
          prompt.remove();
          actions.hidden = false;
          remove.focus();
        });
        const prompt = el("div", "line component-confirm", el("span", "grow", "This removes it for all projects using this game folder."), cancel, confirm);
        actions.hidden = true;
        card.append(prompt);
        cancel.focus();
      });
      actions.append(button(m.disabled ? "Enable" : "Disable", "btn ghost", () => switchMod(m)), remove);
    } else {
      actions.append(button(`Add ${c.name}`, "btn component-add", () => askMod(c.id, null, "release", p.id)));
      const note = state.wine ? c.rules.linux_note : c.rules.windows_note;
      if (note) copy.append(el("div", "component-note", note));
    }
    panel.append(card);
  }
  return panel;
}

async function install(id: string, channel: string, version: string | null = null): Promise<void> {
  const choices = await askExtras(id);
  if (!choices) return;
  log(`Installing ${id}…`);
  let done: string[];
  try {
    const request = (agreed: Takeover[]) => call<InstallResult>("install", { id, channel, version, agreed });
    let result = await request([]);
    if ("Ask" in result) {
      if (!(await askTakeover(result.Ask))) {
        log("Installation cancelled. Your folders are unchanged.");
        return;
      }
      result = await request(result.Ask);
      if ("Ask" in result) throw new Error("The install changed. Please start again.");
    }
    done = result.Done;
  } finally {
    await refresh(); // an addon it needs may be in, even if it is not
  }
  await addComponents(id, choices);
  const held = version && haveOf(id)?.held;
  log(done.length ? `Installed ${done.join(", ")}.${held ? " It stays at this version until you ask for updates again." : ""}` : `${id} is up to date.`, "ok");
}

// Takes a waiting update. A native mod that places more files than before asks first.
async function update(u: Update): Promise<void> {
  if (u.asks) return askMod(u.project, u.to, u.channel);
  progress(u.project, "updating");
  try {
    if (u.native) await installMod(u.project, null, u.channel, null);
    else await install(u.project, u.channel);
    if (haveOf(u.project)?.version !== u.from) phases.set(u.project, "updated");
    else phases.delete(u.project);
  } catch (e) {
    phases.set(u.project, "update-failed");
    throw e;
  } finally {
    renderInstalled();
  }
}

async function installMod(id: string, version: string | null, channel: string, agreed: string[] | null, parent: string | null = null): Promise<void> {
  log(`Installing ${id}…`);
  const done = await call<string>("install_mod", { id, channel, version, agreed, parent });
  await refresh();
  if (id === "wsmod" && state.wsmod_settings) offerSettings();
  log(`Installed ${done}.${modOf(id)?.held ? " It stays at this version until you ask for updates again." : ""}`, "ok");
}

function offerSettings(): void {
  const box = el("dialog", "consent") as HTMLDialogElement;
  box.setAttribute("aria-label", "WSMod settings");
  box.append(
    el("div", "nm big", "Let WSMod save your settings?"),
    el("p", "", "WSMod needs to create settings and backup files when you play. Windows will ask for administrator approval to let your account create files directly in this folder:"),
    el("div", "card", el("b", "path", `${state.client_dir}\\wsmod`)),
    el("p", "", "This permission stays in place for your account. It does not apply to Client64 or any subfolders. You can also do this later in Settings."),
    el("div", "line end", button("Later", "btn ghost", async () => box.close()),
      button("Allow file creation", "btn", async () => {
        box.close();
        await call("allow_wsmod_settings");
        await refresh();
        log("WSMod can now save settings in its folder.", "ok");
      })),
  );
  box.addEventListener("close", () => box.remove());
  document.body.append(box);
  box.showModal();
}

async function switchMod(m: Mod): Promise<void> {
  await call("set_disabled", { id: m.project, disabled: !m.disabled });
  log(m.disabled ? `${m.name} is on again.` : `${m.name} is off: its files are renamed, so the game does not load them.`, "ok");
  await refresh();
}

async function removeMod(m: Mod): Promise<void> {
  const left = await call<string[]>("remove_mod", { id: m.project });
  log(`Removed ${m.name}.${left.length ? ` Left in place, as they were changed: ${left.join(", ")}.` : ""}`, "ok");
  await refresh();
}

// The settings a Wine or Proton player needs, or the game loads Wine's own file instead.
function wineHint(files: ModFile[]): { why: string; code: string } | null {
  const dlls = files.map((f) => f.name).filter((n) => !n.includes("/") && n.toLowerCase().endsWith(".dll")).map((n) => n.slice(0, -4));
  if (!state.wine || !dlls.length) return null;
  if (!state.mac) return { why: "The game runs under Wine or Proton here, which needs this setting to load the mod. In Steam, put it in the launch options before %command%.", code: `WINEDLLOVERRIDES="${dlls.join(",")}=n,b"` };
  // A Mac app does not see variables set in a terminal, so the setting goes in Wine's registry.
  const quote = (s: string): string => `'${s.replaceAll("'", "'\\''")}'`;
  const wine = state.bezgelor_wine;
  if (wine) return { why: "The game runs under Wine here, which needs this setting to load the mod. Paste it into Terminal once.", code: dlls.map((d) => `${quote(wine)} reg add 'HKCU\\Software\\Wine\\AppDefaults\\WildStar64.exe\\DllOverrides' /v ${quote(d)} /d native,builtin /f`).join(" && ") };
  return { why: "The game runs under Wine here, which needs a setting to load the mod. Open Wine Configuration for the bottle, and under Libraries set these to “native, then builtin”:", code: dlls.join(", ") };
}

const kv = (name: string, ...value: Child[]): HTMLElement => el("div", "kv", name, el("b", "", ...value));

function localNotice(p: Project, local: LocalMod): string {
  if ("Unavailable" in local) return local.Unavailable;
  if ("Upstream" in local) return `You have the GitHub build of ${p.name} ${local.Upstream}. DRED has no signed release available for this version and client. Your files are unchanged.`;
  if ("Match" in local && local.Match.upstream) return `Your DLL matches the GitHub release of ${p.name} ${local.Match.version}. DRED can manage it in place.`;
  if ("Match" in local) return `Your files match the listing for ${p.name} ${local.Match.version}. DRED can verify and manage this copy without replacing it.`;
  const latest = newest(p, channelFor(p) ?? "release");
  return `${local.Conflict} is already in your game folder. DRED can’t verify this copy. It could be newer than ${p.name}${latest ? ` ${latest}` : ""} or belong to another mod. DRED left your files alone. If you installed a newer version, check again when DRED lists it.`;
}

function modProblem(name: string, message: string): void {
  errorDialog(`Can’t install ${name}`, message);
  log(message, "err");
}

// The consent screen (spec 6.5): what a native mod is, how it was built and every
// file it places. Install waits for the tick.
async function askMod(id: string, version: string | null, channel: string, parent: string | null = null): Promise<void> {
  if (!state.client_dir) {
    show("settings");
    const message = "Choose WildStar’s client folder first. Native mods go next to WildStar64.exe.";
    folderWarning("client", message);
    return modProblem(id, message);
  }
  // Files may have changed since the player opened the page.
  let current: Details;
  try {
    current = await call<Details>("details", { id });
  } catch (e) {
    return modProblem(id, String(e));
  }
  const { project: p, releases, local } = current;
  if (details?.project.id === id) {
    details = current;
    renderPage();
  }
  if (local && !("Match" in local)) return modProblem(p.name, localNotice(p, local));
  if (p.id !== id || (!!p.component !== !!parent && !modOf(id))) return modProblem(p.name, "Open the main project to review its optional components.");
  const offer = local?.Match;
  const want = offer?.version ?? version ?? newest(p, channel);
  const r = releases.find((x) => x.version === want && x.state === "published");
  if (!r) return modProblem(p.name, `${p.name} ${want ?? ""} is not on offer.`);
  if (!r.trusted) return modProblem(p.name, `${p.name} ${r.version} is not signed by a key this app trusts.`);
  const box = el("dialog", "consent") as HTMLDialogElement;
  const { cards, choices } = !parent && !offer && !modOf(id) ? await componentChoices(p) : { cards: [], choices: [] };
  if (cards.length) box.classList.add("with-components");
  const title = offer ? `Manage ${p.name} ${r.version}?` : `Install ${p.name}?`;
  box.setAttribute("aria-label", title);
  const tick = el("input") as HTMLInputElement;
  tick.type = "checkbox";
  tick.autofocus = true;
  const go = button(offer ? "Verify and manage" : "Install", "btn", async () => {
    box.close();
    try {
      if (offer) {
        const managed = await call<string>("adopt_mod", { id, offer });
        if (details?.project.id === id) details.local = null;
        await refresh();
        if (id === "wsmod" && state.wsmod_settings) offerSettings();
        log(`Managing ${managed}. Your files are unchanged.`, "ok");
      } else {
        await installMod(id, r.version, channel, r.files.map((f) => f.name), parent);
        await addComponents(id, choices);
      }
    } catch (e) {
      modProblem(p.name, String(e));
    }
  });
  go.disabled = true;
  tick.addEventListener("change", () => (go.disabled = !tick.checked));
  for (const c of choices) c.tick.addEventListener("change", () => { tick.checked = false; go.disabled = true; });
  const b = r.build;
  const upstream = r.upstream_package;
  const github = offer?.upstream;
  const files = github ? [github] : r.files;
  const hint = p.component ? null : wineHint(files);
  const platformNote = state.wine ? p.component?.linux_note : p.component?.windows_note;
  const had = new Set(modOf(id)?.files.map((f) => f.name));
  const review = el("div", "review-files",
    el("div", "card hot", el("b", "", "This runs outside the game's sandbox. "), "Addons are limited game Lua. A native mod is a program file placed next to the game, and it runs with everything your user account may do. Install it only if you trust where it comes from."),
    github ? el("div", "card", kv("Your copy", "GitHub release"), kv("SHA-256", el("code", "", github.sha256)),
      el("div", "dim", "DRED verified the source version for its own build. The GitHub DLL has a separate checksum and carries no DRED signature.")) :
    upstream ? el("div", "card",
      kv("Built by", button(upstream.repository + " ↗", "name", () => openLink(upstream.release_url))),
      kv("Reviewed, packaged and signed by", "DRED"),
      el("div", "dim", "Original archive SHA-256"), el("code", "", upstream.archive_sha256)) :
    el("div", "pair",
      el("div", "card", kv("Built by", b ? "DRED, from source" : "No build record"), kv("Source", p.links.source ? button("read it ↗", "name", () => openLink(p.links.source)) : "–"), kv("Tag and commit", b ? button(`${b.tag} · ${b.commit.slice(0, 7)}`, "name", () => openLink(b.commit_url || p.links.source)) : "–")),
      el("div", "card", kv("Signature", "valid"), kv("Read by a person", "yes, every version"), kv("Licence", p.license || "–"))),
    el("div", "card", el("div", "dim", offer ? "Files to manage in " : "Files it places in ", el("b", "", offer?.client ?? state.client_dir), ":"), ...files.map((f) => kv(f.name, `${had.size && !had.has(f.name) ? "new · " : ""}${size(f.size)}`)), el("div", "dim", github ? "DRED will check its signed release and recheck your DLL without replacing it. Future updates use DRED builds. Removing the mod removes only the listed file." : offer ? "DRED will download the signed release to verify your files. It will keep this version in place. Future updates follow your settings. Removing the mod removes the listed files." : "If a file of that name is already there, DRED stops and changes nothing. Removing the mod takes these files away again.")),
    ...(state.client_warning ? [el("div", "card hot", state.client_warning,
      p.id === "wsmod" && !state.wine ? " You can separately allow your account to create files in Client64\\wsmod." : "")] : []),
    ...(hint ? [el("div", "card", el("div", "dim", hint.why), el("code", "", hint.code))] : []),
    platformNote && el("div", "card", platformNote),
  );
  const options = cards.length ? el("div", "review-files extras",
    el("div", "sub", "Optional components"), ...cards,
    el("div", "dim", "You can manage these separately in My Addons. They follow your native mod update settings.")) : null;
  box.append(
    el("div", "line", tile(p.id, p.name, p.icon), el("div", "", el("div", "nm big", title, chip("Native mod", "t-nat")), el("div", "by", [r.version, p.author && `by ${p.author}`, github ? size(github.size) : r.file && size(r.file.size)].filter((x) => x).join("  ·  ")))),
    options ? el("div", "review-columns", review, options) : review,
    el("label", "fits", tick, choices.length ? "I trust this mod and the selected components to run outside the sandbox." : "I understand this runs outside the sandbox, and I trust this mod"),
    el("div", "line end", button("Cancel", "btn ghost", async () => box.close()), go),
  );
  box.addEventListener("close", () => box.remove());
  document.body.append(box);
  box.showModal();
}

// Keep withdrawal notices visible even when the player filters My Addons.
function renderWithdrawn(): void {
  const body = $("withdrawn");
  body.replaceChildren();
  for (const w of withdrawn) {
    const m = modOf(w.project);
    if (!m) continue;
    const b = m.backups.at(-1);
    body.append(el("div", "banner offer", el("div", "", el("b", "", `${w.name} ${w.version} was withdrawn.`), ` ${w.reason}`), el("span", "grow"), !m.disabled && button("Switch off", "btn ghost", () => switchMod(m)), b && button(`Roll back to ${b.version}`, "btn ghost", () => rollback(m)), button("Remove", "btn", () => removeMod(m))));
  }
}

function modRow(m: Mod, l: Omit<Listing, "project"> | undefined): HTMLElement {
  const u = updates.find((x) => x.project === m.project);
  const t = state.mod_trouble.find((x) => x.project === m.project);
  const marks = [
    chip(m.component ? "Component" : "Native mod", "t-nat"),
    m.disabled ? chip("Off", "t-warn") : chip("On", "t-ok"),
    m.held && chip("Kept at this version", "t-warn"),
    withdrawn.some((w) => w.project === m.project) && chip("Withdrawn", "t-warn"),
    m.project === "wsmod" && state.wsmod_settings && button("Allow settings…", "btn ghost", async () => offerSettings()),
    t && t.missing.length > 0 && chip(`Missing: ${t.missing.join(", ")}. An antivirus may have taken it`, "t-warn"),
    t && t.changed.length > 0 && chip(`Not as DRED placed it: ${t.changed.join(", ")}`, "t-warn"),
  ];
  const act = updateAction(m, u, t?.missing.length ? button("Put it back", "btn", () => installMod(m.project, m.version, m.channel, null)) : el("span", "", m.held ? "Kept" : "Up to date"));
  const hint = m.component ? null : wineHint(m.files);
  const tr = row(
    el("td", "", el("div", "who", tile(m.project, m.name, l?.icon), el("div", "", el("div", "nm", named(m.project, m.name)), el("small", "", m.version), el("div", "chips", ...marks), u && whatChanged(u), hint && !m.disabled && el("div", "by", state.mac ? hint.why : "Under Wine:", " ", el("code", "", hint.code))))),
    el("td", "", act),
    el("td", "", u ? u.to : (l?.latest ?? "–")),
    checkedCell(m.project),
    el("td", "", m.component ? "Release" : channelPick(m)),
    el("td", "", l?.author || "–"),
    el("td", "more", moreFor(m)),
  );
  tr.dataset.project = m.project;
  return tr;
}

// Installs the version picked on an addon's page.
async function installVersion(p: Project, version: string): Promise<void> {
  return install(p.id, "", version);
}

async function letGo(i: Installed | Mod): Promise<void> {
  await call("set_held", { id: i.project, held: false });
  await refresh();
  await checkUpdates();
}

async function rollback(i: Installed | Mod): Promise<void> {
  const v = await call<string>("rollback", { id: i.project });
  if (v === "manual" && "folders" in i) {
    for (const name of i.backups.at(-1)!.folders) {
      folders.push({ name, project: null, version: null, how: "unmanaged" });
    }
    log(`Restored your original copy of ${i.name}. DRED no longer manages it.`, "ok");
  } else {
    log(`${i.name} is back at ${v}, and stays there until you ask for updates again.`, "ok");
  }
  await refresh();
}

async function remove(i: Installed | Mod): Promise<void> {
  await call("remove", { id: i.project });
  log(`Removed ${i.name}.`, "ok");
  await refresh();
}

async function search(): Promise<void> {
  const q = ($("search-q") as HTMLInputElement).value.trim();
  const order = $("search-sort") as HTMLSelectElement;
  order.querySelector<HTMLOptionElement>('[value="relevance"]')!.hidden = !q;
  if (!q && order.value === "relevance") order.value = "updated";
  const sort = order.value;
  const fits_client = ($("search-fits") as HTMLInputElement).checked;
  const kind = ($("search-kind") as HTMLSelectElement).value;
  const turn = ++searches;
  const list = await call<ProjectList>("search", { search: { q, category, sort, kind, fits_client, page } });
  if (turn !== searches) return; // another was asked for meanwhile
  resultOrder = sort;
  found = list;
  renderBrowse();
  setOnline(true);
}

const levels = ["release", "beta", "alpha"];
const gets = (channel: string): string[] => levels.slice(0, levels.indexOf(channel) + 1);

const newest = (p: Project, channel: string): string | undefined =>
  gets(channel).map((c) => p.latest[c]).filter((v) => v).sort((a, b) => b!.localeCompare(a!, "en", { numeric: true }))[0];

// What the server lists for something installed. The last check for updates says; what was
// installed since then is known from the screen it was found on.
function listed(id: string, channel: string): Omit<Listing, "project"> | undefined {
  const p = [details?.project, ...(found?.projects ?? []), ...recent, ...popular].find((x) => x?.id === id);
  return listings.find((x) => x.project === id) ?? (p && { author: p.author, icon: p.icon, latest: newest(p, channel) ?? null });
}

// The channel a new install takes: the player's, or the steadiest one that has a version.
function channelFor(p: Project): string | undefined {
  const mine = state.prefs.channel;
  return gets(mine).some((c) => p.latest[c]) ? mine : levels.find((c) => p.latest[c]);
}

// The one button an addon gets in a list or on a card, or why it gets none.
function action(p: Project, cls = "btn ghost"): HTMLElement {
  if (p.kind === "client-data") return data.action(p, cls);
  if (p.kind === "plugin") return plugins.action(p, cls);
  if (p.discovery) return el("span", "", "On its own page only");
  const u = updates.find((u) => u.project === p.id);
  if (u) return button("Update", "btn", () => update(u));
  if (haveOf(p.id)) return el("span", "", "Installed");
  const c = channelFor(p);
  if (!c) return el("span", "", "No release yet");
  return button(c === "release" || c === state.prefs.channel ? "Install" : `Install ${c}`, cls, () => start(p, c));
}

// Installs a project new to the player; a native mod asks first.
const start = (p: Project, channel: string): Promise<void> => (p.kind === "client-data" ? data.install(p, p.latest[channel]) : p.kind === "plugin" ? plugins.install(p.id, p.latest[channel]) : p.kind === "native" ? askMod(p.id, null, channel) : install(p.id, channel));

// The same on the addon's page, where the channel can be picked too.
function offer(p: Project): HTMLElement {
  const have = haveOf(p.id);
  const channels = ["release", "beta", "alpha"].filter((c) => p.latest[c]);
  const act = el("div", "act");
  const local = details?.local;
  if (have) act.append(moreFor(have, p), ...(p.component ? [] : [channelPick(have)]), action(p, "btn"));
  else if (local) act.append(button("Match" in local ? "Manage" : "Check files", "btn", () => askMod(p.id, null, channelFor(p) ?? "release")));
  else if (!p.discovery && channels.length > 1 && (p.kind !== "client-data" || (state.client_dir && !data.find(p.id) && ["absent", "enabled", "disabled"].includes(state.client_data.status)))) {
    const pick = el("select") as HTMLSelectElement;
    pick.setAttribute("aria-label", "Channel");
    const mine = channelFor(p);
    for (const c of channels) pick.append(new Option(`${c} ${p.latest[c]}`, c, c === mine, c === mine));
    act.append(pick, button("Install", "btn", () => start(p, pick.value)));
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

function projectMark(p: Project): Child {
  if (p.kind === "native" || p.kind === "client-data") {
    return chip(p.kind === "native" ? "Native mod" : "Client Data", "t-nat");
  }
  if (p.kind === "plugin") {
    return !p.latest.release && p.latest.beta ? chip("DRED Plugin · Beta", "t-warn") : chip("DRED Plugin", "t-ok");
  }
  return false;
}

function projectRow(p: Project): HTMLElement {
  const tr = row(
    el("td", "", el("div", "who", tile(p.id, p.name, p.icon), el("div", "", el("div", "nm", named(p.id, p.name), projectMark(p)), el("small", "", p.summary)))),
    el("td", "", action(p)),
    el("td", "", short.format(p.downloads)),
    el("td", "", day(p.updated_at)),
    el("td", "", el("div", "chips", ...p.categories.slice(0, 2).map(categoryChip))),
    el("td", "", p.author || "–"),
  );
  tr.dataset.kind = p.kind;
  return tr;
}

// Discover (spec 6.5): addons and mods made for the player's game version.
async function discover(): Promise<void> {
  const top = (sort: string): Promise<ProjectList> => call("search", { search: { sort, fits_client: true, page: 1 } });
  const [a, b] = await Promise.all([top("downloads"), top("updated")]);
  popular = a.projects;
  recent = b.projects;
  renderDiscover();
  setOnline(true);
}

function card(p: Project): HTMLElement {
  return el("div", "tcard", projectMark(p), tile(p.id, p.name, p.icon, "card-art"), el("div", "in", el("div", "nm", named(p.id, p.name)), el("div", "by", p.author ? `by ${p.author}` : "\u00a0"), el("div", "num", `⇩ ${short.format(p.downloads)}`), el("span", "grow"), action(p)));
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
    ($("search-kind") as HTMLSelectElement).value = "";
    ($("search-sort") as HTMLSelectElement).value = sort;
    return pickCategory("");
  });
  return el("div", "", el("div", "shelf", el("h3", "", title), all, el("span", "grow"), arrow("‹", `${title}: back`, () => move(-1)), arrow("›", `${title}: more`, () => move(1))), cards);
}

// A slim banner of popular addons the player does not have, one at a time.
function banner(list: Project[]): HTMLElement {
  const title = el("div", "nm big");
  const summary = el("div", "desc");
  const marks = el("div", "marks", ...list.map((p, n) => {
    const dot = arrow("", `Show ${p.name}`, () => turn(n));
    dot.className = "mark";
    return dot;
  }));
  const about = el("div", "about", title, el("div", "by", "Popular on DRED"), summary, marks);
  const view = button("View", "btn ghost", () => openPage(list[slide]!.id));
  let art = el("div"), installAction = el("div");
  const hero = el("div", "hero", arrow("‹", "Previous addon", () => turn(slide - 1)),
    art, about, view, installAction, arrow("›", "Next addon", () => turn(slide + 1)));

  // Keep the controls focused and both scrolling shelves mounted.
  function turn(to: number): void {
    slide = (to + list.length) % list.length;
    const p = list[slide]!;
    const picture = tile(p.id, p.name, p.icon, "mid");
    const control = action(p, "btn");
    art.replaceWith(picture);
    installAction.replaceWith(control);
    art = picture;
    installAction = control;
    title.replaceChildren(named(p.id, p.name));
    const mark = projectMark(p);
    if (mark) title.append(mark);
    summary.textContent = p.summary;
    [...marks.children].forEach((dot, n) => {
      dot.classList.toggle("on", n === slide);
      dot.setAttribute("aria-current", String(n === slide));
    });
  }
  turn(slide);
  return hero;
}

function renderDiscover(): void {
  const ready = (p: Project): boolean => Object.keys(p.latest).length > 0;
  const most = popular.filter(ready);
  const latest = recent.filter(ready);
  const fresh = most.filter((p) => !haveOf(p.id) && !plugins.find(p.id) && !data.find(p.id)).slice(0, 6);
  // The categories these lists hold, the fullest first.
  const count = new Map<string, number>();
  for (const p of new Map([...popular, ...recent].map((p) => [p.id, p])).values()) for (const c of p.categories) count.set(c, (count.get(c) ?? 0) + 1);
  const categories = [...count].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0])).slice(0, 12);
  const body = $("discover-body");
  const rows = (): HTMLElement[] => [...body.querySelectorAll<HTMLElement>(".cards")];
  const at = rows().map((r) => r.scrollLeft);
  body.replaceChildren();
  if (fresh.length) body.append(banner(fresh));
  if (latest.length) body.append(shelf("Recently updated", "updated", latest));
  if (most.length) body.append(shelf("Most downloaded", "downloads", most));
  body.append(el("div", "shelf", el("h3", "", "DRED Plugins"), button("Browse plugins", "arrow", plugins.browse)));
  body.append(el("div", "shelf", el("h3", "", "Client Data"), button("Browse client data", "arrow", data.browse)));
  if (categories.length) body.append(el("div", "shelf", el("h3", "", "Categories")), el("div", "chips", ...categories.map(([c]) => categoryChip(c))));
  if (!most.length) body.append(el("p", "note", "Nothing for your game version right now."));
  // The rows stay where the player scrolled them.
  rows().forEach((r, n) => r.scrollTo({ left: at[n] ?? 0, behavior: "instant" }));
}

function renderBrowse(): void {
  const list = found;
  if (!list) return;
  const box = $("browse-rows");
  const total = list.total;
  $("browse-count").textContent = `${total.toLocaleString("en")} ${total === 1 ? "result" : "results"} found`;
  $("category").hidden = !category;
  $("category").replaceChildren(button(`${category} ✕`, "chip pick", () => pickCategory("")));
  if (list.projects.length) {
    const grid = table([["Name", ""], ["Action", "165px"], ["Downloads", "112px"], ["Updated", "100px"], ["Category", "140px"], ["Author", "120px"]], list.projects.map(projectRow));
    // Use the catalogue order across all pages, like the website.
    for (const th of grid.querySelectorAll("th")) {
      const label = th.textContent!;
      const key = label.toLowerCase();
      if (!["name", "downloads", "updated", "author"].includes(key)) continue;
      const descending = key === "downloads" || key === "updated";
      if (resultOrder === key) th.setAttribute("aria-sort", descending ? "descending" : "ascending");
      const sort = button(label, "column-sort", async () => {
        ($("search-sort") as HTMLSelectElement).value = key;
        page = 1;
        await search();
      });
      sort.title = "Sort by " + label + (key === "updated" ? " (latest first)" : descending ? " (most first)" : " (A–Z)");
      th.replaceChildren(sort);
    }
    box.replaceChildren(grid);
  } else box.replaceChildren(el("p", "note", ($("search-fits") as HTMLInputElement).checked ? "Nothing found for your game version. Untick the box above to see everything." : "Nothing found."));
  const pages = Math.max(1, Math.ceil(list.total / Math.max(1, list.per_page)));
  $("page-info").textContent = pages > 1 ? `Page ${list.page} of ${pages}` : "";
  $("prev").hidden = list.page <= 1;
  $("next").hidden = list.page >= pages;
}

// Opens an addon's page over the screen it was asked from.
async function openPage(id: string): Promise<void> {
  if (!wanted) returnScroll = $("scroll").scrollTop;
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
  const have = haveOf(p.id);
  const body = $("page-body");
  // The newest on the player's channel, or on the steadiest one there is.
  const on = have?.channel ?? ["release", "beta", "alpha"].find((c) => p.latest[c]);
  const newest = releases.find((r) => r.state === "published" && r.version === p.latest[on ?? ""]) ?? releases.find((r) => r.state === "published");
  const facts = [`⇩ ${short.format(p.downloads)}`, newest && day(newest.published_at), newest?.file && size(newest.file.size), p.license].filter((x) => x).join("  ·  ");
  body.replaceChildren(
    el("div", "head", tile(p.id, p.name, p.icon, "mid"), el("div", "",
      el("div", "line", el("span", "nm big", p.name), p.author && el("span", "by", `by ${p.author}`), projectMark(p), el("span", "grow"), offer(p)),
      el("div", "by", have ? `Installed: ${have.version}${have.held ? ", kept at this version" : ""}` : newest ? `Newest: ${newest.version}${newest.channel === "release" ? "" : ` (${newest.channel})`}` : "No version published yet"),
      el("div", "line under", el("div", "chips", ...p.categories.map(categoryChip)), el("span", "grow"), el("span", "num", facts)))),
  );
  if (p.kind === "client-data" && newest) body.append(el("div", "note", `${newest.language_pack ? "Language Pack" : "Table Patch"} · Requires WildStar ${newest.client_build} and DRED ${newest.min_dred} or newer. ${newest.language_pack ? "Select English in WildStar. Disable the pack to restore the original text." : "Check that your server supports this change."}`));
  else if (newest?.min_dred) body.append(el("div", "note", `Requires DRED ${newest.min_dred} or newer. This plugin is installed in DRED.`));
  if (!have && details.local) body.append(el("div", "banner", localNotice(p, details.local)));
  if (modOf(p.id)?.upstream) body.append(el("div", "banner", "Managing your original GitHub DLL. Future updates use DRED builds."));
  if (have && p.components?.length) body.append(componentPanel(p));
  const mine = releases.find((r) => r.version === have?.version);
  if (mine && mine.state !== "published") body.append(el("div", "banner", `The version you have, ${mine.version}, was withdrawn${mine.withdrawn_reason ? `: ${mine.withdrawn_reason}` : "."}`));
  const parts: Record<string, () => Child[]> = {
    Overview: () => overview(p),
    ...(p.screenshots.length ? { Gallery: () => [gallery(p)] } : {}),
    Changelog: () => changelog(releases),
    Versions: () => [releases.length ? table([["Type", "98px"], ["Version", ""], ["Released", "100px"], [p.kind === "plugin" ? "DRED" : (p.kind === "native" || p.kind === "client-data") ? "Client build" : "Game API", "98px"], ["Size", "80px"], ["Action", "142px"]], releases.map((r) => versionRow(p, r, have))) : el("p", "note", "No version published yet.")],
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
  const description = p.description
    ? renderOverview(p.description, (url) => button("", "name", () => openLink(url)))
    : el("p", "text", p.summary || "No description.");
  return [links.length > 0 && el("div", "links", ...links), description];
}

function changelog(releases: Release[]): Child[] {
  const told = releases.filter((r) => r.state === "published" && r.changelog.trim());
  if (!told.length) return [el("p", "note", "No release says what it changed.")];
  return told.map((r) => el("div", "told", el("div", "nm", r.version, el("span", "by", ` ${r.channel}, ${day(r.published_at)}`)), el("div", "desc text", r.changelog)));
}

function gallery(p: Project): HTMLElement {
  const strip = el("div", "shots");
  p.screenshots.forEach((s, index) => {
    const img = el("img") as HTMLImageElement;
    img.src = s.url;
    img.alt = s.caption || `Screenshot of ${p.name}`;
    const thumb = el("button", "", img);
    thumb.setAttribute("aria-haspopup", "dialog");
    thumb.onclick = () => viewScreenshot(p, index);
    strip.append(el("figure", "", thumb, s.caption && el("figcaption", "", s.caption)));
  });
  return strip;
}

function viewScreenshot(p: Project, index: number): void {
  const viewer = document.createElement("dialog");
  viewer.className = "viewer";
  viewer.setAttribute("aria-label", `${p.name} screenshots`);
  const img = document.createElement("img");
  const caption = el("p");
  const count = el("span");
  count.setAttribute("aria-live", "polite");
  const total = p.screenshots.length;
  function change(step: number): void {
    index = (index + step + total) % total;
    const shot = p.screenshots[index];
    img.src = shot.url;
    img.alt = shot.caption || `Screenshot of ${p.name}`;
    count.textContent = `${index + 1} / ${total}`;
    caption.textContent = shot.caption;
  }
  function control(label: string, symbol: string, action: () => void): HTMLElement {
    const b = el("button", "", symbol);
    b.setAttribute("aria-label", label);
    b.onclick = action;
    return b;
  }
  const bar = el("div", "viewer-bar", control("Close screenshot", "×", () => viewer.close()), count);
  if (total > 1) bar.append(control("Previous screenshot", "‹", () => change(-1)), control("Next screenshot", "›", () => change(1)));
  viewer.append(bar, img, caption);
  viewer.onkeydown = (e) => {
    if (e.key === "ArrowLeft") change(-1);
    else if (e.key === "ArrowRight") change(1);
    else if (e.key === "Escape") viewer.close();
    else return;
    e.preventDefault();
  };
  viewer.onclose = () => viewer.remove();
  change(0);
  document.body.append(viewer);
  viewer.showModal();
}

function versionRow(p: Project, r: Release, have: Installed | Mod | undefined): HTMLElement {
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
  if (p.kind === "client-data") {
    if (!gone && r.trusted && r.file) act = data.action(p, "btn ghost", r.version);
  } else if (r.version === (have?.version ?? plugins.find(p.id)?.manifest.version)) act = "Installed";
  else if (!have && details?.local) {
    if ("Match" in details.local && details.local.Match.version === r.version) act = button("Manage", "btn ghost", () => askMod(p.id, r.version, r.channel));
  } else if (!gone && r.trusted && r.file && !p.discovery) act = button("Install", "btn ghost", () => (p.kind === "plugin" ? plugins.install(p.id, r.version) : p.kind === "native" ? askMod(p.id, r.version, r.channel) : installVersion(p, r.version)));
  return row(el("td", "", chip(r.channel, r.channel === "release" ? "t-ok" : "t-warn")), el("td", "", el("div", "nm", r.version), marks), el("td", "", day(r.published_at)), el("td", "", p.kind === "plugin" ? r.min_dred + "+" : (p.kind === "native" || p.kind === "client-data") ? String(r.client_build) : r.api_versions.join(", ") || "–"), el("td", "", r.file ? size(r.file.size) : "–"), el("td", "", act));
}

async function showFolders(): Promise<void> {
  const rows = $("folder-rows");
  rows.replaceChildren();
  const found = await call<Candidate[]>("find_folders");
  for (const c of found) {
    if (state.addons_dir === c.path) continue;
    const status = !c.exists && chip("DRED will create the Addons folder", "t-warn");
    rows.append(el("div", "row", el("div", "", el("div", "nm", c.source), el("div", "desc", c.path), status), el("div", "act", button("Use", "btn", () => useFolder(c.path)))));
  }
  if (!found.length && !state.addons_dir) rows.append(el("p", "note", "No WildStar install found. Choose your Addons folder or type its path below."));
}

// The Settings page's own choices. Each is saved as it is made.
function renderPrefs(): void {
  const p = state.prefs;
  const save = (change: Partial<Prefs>): void =>
    void busy(null, async () => {
      $("view-settings").inert = true;
      try {
        const prefs = { ...state.prefs, ...change };
        await call("set_prefs", { prefs });
        state.prefs = prefs;
        log("Settings saved.", "ok");
        $("setup-error").textContent = "";
      } finally {
        $("view-settings").inert = false;
        renderPrefs();
      }
    });
  const line = (label: string, about: string, control: HTMLElement): HTMLElement => el("label", "pref", el("span", "", el("b", "", label), el("small", "", about)), control);
  const toggle = (on: boolean, run: (on: boolean) => void, disabled = false): HTMLElement => {
    const t = el("input", "toggle") as HTMLInputElement;
    t.type = "checkbox";
    t.checked = on;
    t.disabled = disabled;
    t.addEventListener("change", () => run(t.checked));
    return t;
  };
  const choose = (options: [string, string][], now: string, run: (v: string) => void): HTMLElement => {
    const s = el("select") as HTMLSelectElement;
    for (const [v, label] of options) s.append(new Option(label, v, v === now, v === now));
    s.addEventListener("change", () => run(s.value));
    return s;
  };
  $("prefs-updates").replaceChildren(
    line("Check for updates", "While DRED is open. It always checks when it starts.", choose([["1", "Every hour"], ["6", "Every 6 hours"], ["24", "Once a day"], ["0", "Only when DRED starts"]], String(p.check_hours), (v) => save({ check_hours: Number(v) }))),
    line("Install addon updates automatically", "DRED keeps the previous version for rollback and skips addons you pinned to a version.", toggle(p.auto_update, (on) => save({ auto_update: on }))),
    line("Native mods too", state.mac ? "Still asks you first when an update adds a file." : "Includes optional native components. DRED asks you first when an update adds a file.", toggle(p.auto_update && p.auto_native, (on) => save({ auto_native: on }), !p.auto_update)),
  );
  // On a Mac the Dock does this.
  $("group-window").hidden = state.mac;
  $("prefs-window").replaceChildren(
    line("Minimize to tray", "Keep DRED running in the system tray when minimized. Open DRED again to restore it. Closing the window still quits.", toggle(p.minimize_to_tray, (on) => save({ minimize_to_tray: on }))),
  );
  $("prefs-addons").replaceChildren(
    line("Preferred versions", "For addons you install from now on. Each installed addon has its own choice under My Addons.", choose([["release", "Release (recommended)"], ["beta", "Beta"], ["alpha", "Alpha"]], p.channel, (v) => save({ channel: v }))),
    line("Earlier versions to keep", "For each addon, to roll back to.", choose([1, 2, 3, 5, 10].map((n) => [String(n), String(n)]), String(p.keep_backups), (v) => save({ keep_backups: Number(v) }))),
    line("Delete saved settings on removal", "When you remove an addon, its settings for all your characters go too.", toggle(p.delete_saves, (on) => save({ delete_saves: on }))),
  );
}

async function showClients(): Promise<void> {
  const rows = $("client-rows");
  rows.replaceChildren();
  const found = await call<Candidate[]>("find_clients");
  for (const c of found) {
    if (state.client_dir === c.path) continue;
    rows.append(el("div", "row", el("div", "", el("div", "nm", c.source), el("div", "desc", c.path)), el("div", "act", button("Use", "btn", () => useClient(c.path)))));
  }
  if (!found.length && !state.client_dir) rows.append(el("p", "note", "No WildStar client found. You can choose it later in Settings."));
}

function folderWarning(kind: "addons" | "client", message: string | null): void {
  const warning = $(`${kind}-warning`);
  warning.textContent = message;
  warning.hidden = !message;
  if (message) warning.scrollIntoView({ block: "nearest" });
}

async function chooseLocation(kind: "addons" | "client", path: string): Promise<void> {
  try {
    await call(`set_${kind}_dir`, { path });
    folderWarning(kind, null);
  } catch (e) {
    folderWarning(kind, String(e));
    throw e;
  }
}

async function useClient(path: string): Promise<void> {
  await chooseLocation("client", path);
  await refresh();
  log(`Game folder set to ${state.client_dir ?? path}.`, "ok");
  $("setup-error").textContent = "";
  await showClients();
}

async function useFolder(path: string): Promise<void> {
  const first = !state.addons_dir;
  const leaving = state.addons_dir && state.addons_dir !== path && state.installed.length;
  await chooseLocation("addons", path);
  if (state.addons_dir !== path) folders = [];
  log(leaving ? `Using ${path}. The addons in the old folder are no longer tracked; their files are untouched.` : `Using ${path}.`, "ok");
  await refresh();
  await showFolders();
  ($("folder-path") as HTMLInputElement).value = "";
  if (from === "setup") {
    $("setup-error").textContent = "";
    ($("setup-next") as HTMLButtonElement).disabled = false;
    return;
  }
  await scan();
  if (first) welcome();
  await openAsked();
  await checkUpdates();
}

// A player with nothing installed starts at Discover, not at an empty list.
function welcome(): void {
  if (!state.installed.length && !state.mods.length && !folders.length && !state.plugins.length && state.client_data.status === "absent" && !wanted) show("discover");
}

// Offers a newer version of the app itself. Addons work without it, so a failed check is only noted.
async function checkApp(): Promise<void> {
  const box = $("app-update");
  let found: NewApp | null = null;
  try {
    found = await call<NewApp | null>("app_update");
  } catch (e) {
    log(`Could not look for a new version of DRED: ${String(e)}`, "err");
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
  for (const b of document.querySelectorAll<HTMLButtonElement>(".rail .ri")) b.classList.toggle("on", b.dataset.rail === (addonViews.includes(from) ? "addons" : from === "licences" ? "settings" : from));
  for (const v of document.querySelectorAll<HTMLElement>(".view")) v.hidden = v.id !== `view-${view}`;
  $("top").hidden = !addonViews.includes(from);
  $("scroll").scrollTop = 0;
  if (view === "settings") void busy(null, () => Promise.all([showFolders(), showClients()]));
  if (view === "discover") void busy(null, discover);
  if (view === "browse" && !found) void busy(null, search);
}

// The wizard uses the same controls and saved choices as Settings. The marker
// lets a player who closed the window after choosing a folder finish setup.
const steps = ["Welcome to DRED", "Find your WildStar folders", "How should DRED handle updates?", "You’re ready to go"];
let step = 0;

function setup(at: number): void {
  step = at;
  if (from !== "setup") {
    show("setup");
    document.body.classList.add("setup");
    $("setup-options").append($("folders"), $("updates"));
  }
  $("setup-title").textContent = steps[step];
  $("setup-intro").hidden = step !== 0;
  $("setup-options").hidden = step !== 1 && step !== 2;
  $("folders").hidden = step !== 1;
  $("updates").hidden = step !== 2;
  $("setup-done").hidden = step !== 3;
  $("setup-error").textContent = "";
  $("setup-back").hidden = step === 0;
  const next = $("setup-next") as HTMLButtonElement;
  next.textContent = ["Get started", "Next", "Next", "Finish"][step];
  next.disabled = step === 1 && (!state.addons_dir || !!state.addons_warning);
  if (step === 1) folderWarning("addons", state.addons_warning);
  document.querySelectorAll(".steps li").forEach((item, i) => item.setAttribute("aria-current", i === step ? "step" : "false"));
  $("setup-title").focus();
  $("scroll").scrollTop = 0;
  if (step === 1) void busy(null, () => Promise.all([showFolders(), showClients()]));
}

async function finishSetup(): Promise<void> {
  localStorage.removeItem("setup-pending");
  $("settings-options").append($("folders"), $("updates"));
  $("folders").hidden = $("updates").hidden = false;
  document.body.classList.remove("setup");
  show("installed");
  await startSession();
}

async function startSession(): Promise<void> {
  // Each on its own: a start without the network must not stop the later checks.
  loadTimes();
  if (!wanted) show("installed");
  void busy(null, openAsked);
  await busy(null, scan, true);
  await busy(null, syncAddons, true);
  await busy(null, checkUpdates, true);
}

let syncing = false;
async function syncAddons(): Promise<void> {
  if (syncing || !state.sync_connected || from === "setup") return;
  syncing = true;
  $("sync-status").textContent = "Syncing addons…";
  try {
    const changes = await call<string[]>("sync_addons");
    for (const change of changes) log("Addon sync · " + change);
    if (changes.length) await refresh();
    $("sync-status").textContent = "Last synced " + new Date().toLocaleString();
  } catch (error) {
    $("sync-status").textContent = "Sync incomplete. See Activity for details.";
    await refresh();
    throw error;
  } finally {
    syncing = false;
  }
}

function wire(): void {
  $("sync-account").onclick = () => void busy(null, () => openLink(state.server.replace(/\/+$/, "") + "/account/sync"));
  $("sync-pair").onsubmit = (e) => {
    e.preventDefault();
    const field = $("sync-code") as HTMLInputElement;
    const code = field.value.trim();
    field.value = "";
    void busy(e.submitter as HTMLButtonElement, async () => {
      await call("connect_sync", {code});
      await refresh();
      await syncAddons();
    });
  };
  $("sync-now").onclick = (e) => void busy(e.currentTarget as HTMLButtonElement, syncAddons);
  $("sync-stop").onclick = (e) => void busy(e.currentTarget as HTMLButtonElement, async () => {
    await call("disconnect_sync");
    await refresh();
  });
  $("setup-back").addEventListener("click", () => setup(step - 1));
  $("setup-next").addEventListener("click", () => {
    if (step === 0) localStorage.setItem("setup-pending", "1");
    if (step < steps.length - 1) setup(step + 1);
    else void busy(null, finishSetup);
  });
  for (const b of document.querySelectorAll<HTMLButtonElement>("#top .tabs button")) b.addEventListener("click", () => show(b.dataset.view ?? "installed"));
  for (const b of document.querySelectorAll<HTMLButtonElement>(".rail .ri")) b.addEventListener("click", () => show(b.dataset.rail === "addons" ? "installed" : (b.dataset.rail ?? "installed")));
  $("export-log").addEventListener("click", (e) => void busy(e.currentTarget as HTMLButtonElement, exportLog));
  $("licences").addEventListener("click", () =>
    void busy(null, async () => {
      $("licence-text").textContent = await call<string>("licences");
      show("licences");
    }),
  );
  $("wsmod-settings").addEventListener("click", offerSettings);
  $("github").addEventListener("click", () => void busy(null, () => openLink("https://github.com/Bezgelor/dred")));
  $("maker").addEventListener("click", () => void busy(null, () => openLink("https://bezgelor.com")));
  $("mine-q").addEventListener("input", renderInstalled);
  document.addEventListener("click", () => closeMenu());
  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape") closeMenu();
  });
  $("scroll").addEventListener("scroll", () => closeMenu());
  $("back").addEventListener("click", () => {
    show(from);
    $("scroll").scrollTop = returnScroll;
  });
  $("check").addEventListener("click", (e) => void busy(e.currentTarget as HTMLButtonElement, checkUpdates));
  $("update-all").addEventListener("click", (e) => void busy(e.currentTarget as HTMLButtonElement, () => updateAll(false)));
  // The search on top looks through everything, in Browse.
  $("search-form").addEventListener("submit", (e) => {
    e.preventDefault();
    ($("search-sort") as HTMLSelectElement).value = ($("search-q") as HTMLInputElement).value.trim() ? "relevance" : "updated";
    void busy(null, () => pickCategory(""));
  });
  for (const id of ["search-sort", "search-fits", "search-kind"]) {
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
  $("verify-client").addEventListener("click", (e) => {
    const client = state.client_dir;
    if (client) void busy(e.currentTarget as HTMLButtonElement, () => verify(client));
  });
  $("pick-client").addEventListener("click", (e) =>
    void busy(e.currentTarget as HTMLButtonElement, async () => {
      const p = await call<string | null>("plugin:dialog|open", { options: { directory: true, multiple: false, title: "The folder that holds WildStar64.exe" } });
      if (p) await useClient(p);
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
  if (!state.addons_dir || from === "setup") return;
  const id = await call<string | null>("take_asked");
  if (id) await openPage(id);
}

window.addEventListener("DOMContentLoaded", () => {
  renderActivity();
  wire();
  void window.__TAURI__.event.listen<string>("local-busy", (event) => void busy(null, async () => {
    if (await plugins.consent("Local Server is busy", "Stop server and quit", event.payload,
      "Players will disconnect. DRED will stay open until it is safe to quit.")) await call("stop_and_quit");
  }));
  void window.__TAURI__.event.listen("open-project", () => void busy(null, openAsked));
  void busy(null, async () => {
    await refresh();
    if (state.addons_warning) setup(1);
    else if (!state.addons_dir) setup(0);
    else if (localStorage.getItem("setup-pending")) setup(1);
    else await startSession();
  });
  void checkApp();
  setInterval(() => {
    for (const t of document.querySelectorAll<HTMLTimeElement>(".last-check time")) t.textContent = relativeCheck(Date.parse(t.dateTime), Date.now());
    const recent = recentEntries(activity, Date.now());
    if (recent.length !== activity.length) {
      activity = recent;
      saveActivity(activity);
      renderActivity();
    }
    if (state.addons_dir && !state.addons_warning) void busy(null, syncAddons, true);
    const every = state.prefs.check_hours * 3_600_000;
    if (!every || !state.addons_dir || state.addons_warning || !checked || Date.now() - checked < every) return;
    void busy(null, checkUpdates, true);
    void checkApp();
  }, 60_000);
});

export {};
