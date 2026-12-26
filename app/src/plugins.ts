// Only the host supplies controls. A signed manifest contributes data, never HTML or code.
import { $, el, button, chip, call, busy, log, show, openPage, refresh, checkApp, state, pickCategory, type Project, type Child } from "./main.js";
import { localView, resetLocal, checkServer, serverUpdate, updateServer, serverNotice } from "./local.js";

interface Manifest {
  id: string; project: string; name: string; version: string; minDred: string;
  description: string; icon: string; views: string[]; service: string;
  permissions: string[]; optionalPermissions: string[];
}
export interface Installed {
  manifest: Manifest; withdrawn: boolean; enabled: boolean; developer: boolean; compact: boolean; previous: string | null;
}

const access: Record<string,string> = {
  "client.readSelected": "Read the game files you select to prepare server data.",
  "runtime.manage": "Install and run a verified server helper with your account’s rights.",
  "world.backup": "Create backups and restore your local world.",
  "launcher.local": "Open your launcher for local play.",
  "testWorld.manage": "Create and reset a separate test world.",
  "build.runSelected": "Inspect a build you choose. Running it requires another confirmation.",
  "report.export": "Preview and save a test report on this computer.",
};

export const available = new Map<string, string>();
export const find = (id: string): Installed | undefined => state.plugins.find(p => p.manifest.project === id);
let current = "";
let tab = "overview";

export async function browse(): Promise<void> {
  ($("search-kind") as HTMLSelectElement).value = "plugin";
  ($("search-q") as HTMLInputElement).value = "";
  await pickCategory("");
}

export function consent(title: string, label: string, ...body: Child[]): Promise<boolean> {
  const dialog = el("dialog", "consent") as HTMLDialogElement;
  const cancel = button("Cancel", "btn ghost", async () => dialog.close());
  cancel.autofocus = true;
  dialog.setAttribute("aria-label", title);
  dialog.append(el("div", "nm big text", title), el("div", "plugin-copy", ...body),
    el("div", "line end", cancel, button(label, "btn", async () => dialog.close("yes"))));
  document.body.append(dialog);
  return new Promise(resolve => {
    dialog.onclose = () => { dialog.remove(); resolve(dialog.returnValue === "yes"); };
    dialog.showModal();
  });
}

export async function install(id: string, version: string): Promise<void> {
  let m: Manifest;
  try {
    m = await call<Manifest>("review_plugin", { id, version });
  } catch (error) {
    if (!String(error).includes("needs DRED")) throw error;
    if (await consent("Update DRED first", "Update DRED", String(error))) {
      await checkApp();
      if ($("app-update").hidden) await call("open_link", { url: state.server + "/get" });
      $("scroll").scrollTop = 0;
    }
    return;
  }
  const previous = find(id);
  const label = previous ? "Install version" : "Install and enable";
  if (!await consent(`${m.name} ${version}`, label,
    el("p", "by", `Bezgelor · DRED ${m.minDred}+ · Signed plugin`), el("p", "", m.description),
    el("div", "card", ...m.permissions.map(key => el("p", "", access[key]))),
    el("p", "note", "Source · github.com/Bezgelor/dred"),
    !!m.optionalPermissions.length && el("p", "note", "Developer mode will be off. Installing this plugin starts no server."))) return;
  await call("activate_plugin", { manifest: m });
  log(`Installed ${m.name} ${version}.`, "ok");
  available.delete(id);
  if (id === current) { tab = "overview"; resetLocal(); }
  await refresh();
  if (!previous) open(id);
}

const localEnabled = () => !!find("local-server")?.enabled && state.runtime_ready && state.runtime_offered;
export const updateCount = () => available.size + Number(localEnabled() && !!serverUpdate);

export async function checkUpdates(): Promise<void> {
  available.clear();
  if (localEnabled()) await checkServer();
  for (const {manifest: m} of state.plugins) {
    try {
      const {project, releases} = await call<{project:Project; releases: {version:string; state:string}[]}>("details", { id:m.project });
      if (!find(m.project)?.withdrawn && releases.some(r => r.version === m.version && ["withdrawn", "deleted"].includes(r.state))) {
        log(`${m.name} ${m.version} was withdrawn. Choose another release.`, "err");
        await refresh();
      }
      const v = project.latest.release;
      if (v && v.localeCompare(m.version, "en", { numeric: true }) > 0) available.set(m.project, v);
    } catch (error) {
      log(`Could not check ${m.name}. ${String(error)}`, "err");
    }
  }
}

export async function updateAll(failed: string[]): Promise<void> {
  for (const [id, version] of [...available]) {
    try { await install(id, version); }
    catch (e) { failed.push(`${id} · ${String(e)}`); }
  }
  if (localEnabled() && serverUpdate) {
    try { await updateServer(); }
    catch (e) { failed.push("Local Server · " + String(e)); }
  }
}

function open(id: string, view = "overview"): void {
  if (id !== current) resetLocal();
  current = id;
  tab = view;
  show("plugin");
  render();
}

export function action(project: Project, cls: string): HTMLElement {
  const id = project.id;
  const p = find(id);
  const version = project.latest.release;
  if (!p) return version ? button("Install", cls, () => install(id, version)) : el("span", "dim", "No release yet");
  if (version && version.localeCompare(p.manifest.version, "en", { numeric: true }) > 0)
    return button("Update", cls, () => install(id, version));
  if (p.withdrawn) return chip("Withdrawn", "t-warn");
  return p.enabled ? button("Open", cls, async () => open(id)) : button("Enable", cls, () => change(p, "enable"));
}

async function change(p: Installed, action: string): Promise<void> {
  const m = p.manifest;
  if (action === "developer_on" && !await consent("Enable developer mode?", "Enable developer mode",
    ...m.optionalPermissions.map(key => el("p", "", access[key])))) return;
  if (action === "remove" && !await consent(`Remove ${m.name}?`, "Remove", "Worlds and backups will stay on this computer.")) return;
  await call("change_plugin", {id: m.project, action});
  if (action === "remove") available.delete(m.project);
  if (m.project === current) {
    if (action === "remove" || action === "disable") {
      if (!$("view-plugin").hidden) show("installed");
      current = "";
    }
    if (action === "developer_off") tab = "overview";
    resetLocal();
  }
  log(`${m.name} · ${action.replaceAll("_", " ")}`, "ok");
  await refresh();
}

function options(p: Installed): HTMLElement {
  const m = p.manifest;
  const dev = m.optionalPermissions.length > 0;
  const on = dev ? p.developer : p.compact;
  const toggle = el("input", "toggle") as HTMLInputElement;
  toggle.type = "checkbox";
  toggle.checked = on;
  toggle.disabled = !p.enabled;
  toggle.addEventListener("click", event => {
    event.preventDefault();
    void busy(null, () => change(p, dev ? on ? "developer_off" : "developer_on" : on ? "expanded" : "compact"));
  });
  return el("div", "line", el("label", "line", toggle, dev ? "Developer mode" : "Compact view"),
    dev && el("span", "note", "Use a separate test world for builds, scenarios and checks."));
}

function row(p: Installed, settings: boolean): HTMLElement {
  const m = p.manifest;
  const id = m.project;
  const v = available.get(id);
  return el("div", "card plugin-row",
    el("div", "line", button(m.name, "name", () => openPage(id)), el("small", "dim", m.version),
      chip(p.withdrawn ? "Withdrawn" : p.enabled ? "Enabled" : "Disabled", p.enabled ? "t-ok" : ""), el("span", "grow"),
      v && button("Update", "btn", () => install(id, v)),
      p.enabled && button(settings ? "Open" : "Settings", "btn ghost", async () => open(id, settings ? "overview" : "settings")),
      !p.withdrawn && button(p.enabled ? "Disable" : "Enable", "btn ghost", () => change(p, p.enabled ? "disable" : "enable")),
      p.previous && button(`Roll back to ${p.previous}`, "btn ghost", () => install(id, p.previous!)),
      button("Remove", "btn ghost", () => change(p, "remove"))),
    m.service === "com.bezgelor.local" && localEnabled() && serverNotice(),
    settings && options(p));
}

export function installedRows(): void {
  const query = ($("mine-q") as HTMLInputElement).value.trim().toLowerCase();
  const list = state.plugins.filter(p => p.manifest.name.toLowerCase().includes(query));
  const box = $("installed-plugins");
  box.hidden = !list.length;
  box.replaceChildren(el("h2", "", "DRED Plugins"), ...list.map(p => row(p, false)));
}

export function render(): void {
  $("plugin-options").replaceChildren(...state.plugins.map(p => row(p, true)), button("Browse DRED Plugins", "btn ghost", browse));
  document.querySelectorAll("[data-plugin]").forEach(node => node.remove());
  let anchor = document.querySelector("[data-rail=addons]")!;
  for (const p of state.plugins.filter(p => p.enabled)) {
    const m = p.manifest;
    const item = button(m.icon === "server" ? "▤" : m.name.slice(0, 1), "ri", async () => open(m.project));
    item.dataset.rail = "plugin";
    item.dataset.plugin = m.project;
    item.title = m.name;
    item.setAttribute("aria-label", m.name);
    item.classList.toggle("on", !$("view-plugin").hidden && current === m.project);
    anchor.after(item);
    anchor = item;
  }
  const p = find(current);
  const box = $("view-plugin");
  if (!p?.enabled) { box.replaceChildren(); if (!box.hidden) show("installed"); return; }
  const m = p.manifest;
  const views = [...m.views];
  if (p.developer) views.splice(1, 0, "developer");
  if (!views.includes(tab)) tab = "overview";
  const title = (v: string) => v[0].toUpperCase() + v.slice(1);
  const tabs = el("nav", "tabs", ...views.map(v => button(title(v), v === tab ? "on" : "", async () => { tab = v; render(); })));
  box.replaceChildren(el("div", "bar plugin-heading", el("h1", "", m.name), chip("DRED Plugin"), el("small", "dim", "v" + m.version)), tabs);
  if (tab === "settings") box.append(row(p, true));
  else if (m.service === "com.bezgelor.local" && localEnabled() && serverUpdate) box.append(serverNotice()!);
  if (m.service === "com.bezgelor.local") box.append(localView(tab, render));
  else if (tab === "overview") box.append(el("p", p.compact ? "note" : "card", m.description));
}
