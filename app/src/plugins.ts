// Only the host supplies controls. A signed manifest contributes data, never HTML or code.
import { $, el, button, chip, call, busy, log, show, openPage, refresh, checkApp, state, pickCategory, type Project, type Child } from "./main.js";
import { pluginView, type View, canUpdate, resetLocal, checkServer, hasUpdate, forgetUpdate, updateServer, serverNotice } from "./local.js";

export interface Manifest {
  author:string; source:string; removal:string;
  id: string; project: string; name: string; version: string; minDred: string;
  description: string; icon: string; views: View[]; service: string;
  runtime?: {feed: string; publicKey: string; executable: string; clientOnPlay: boolean};
  permissions: string[]; optionalPermissions: string[];
}
export interface Installed {
  channel: string; manifest: Manifest; withdrawn: boolean; enabled: boolean; compact: boolean; previous: string | null;
}

const access: Record<string,string> = {
  "client.readSelected": "Read the game files you select to prepare server data.",
  "runtime.manage": "Install and run a verified server helper with your account’s rights.",
  "world.backup": "Create backups and restore your local world.",
  "account.reveal": "Show your local account file in its folder.",
  "launcher.local": "Launch WildStar on this computer to play on your local server.",
  "testWorld.manage": "Create and reset a separate test world.",
  "build.runSelected": "Inspect a build you choose. Running it requires another confirmation.",
  "report.export": "Preview and save a test report on this computer.",
};

export const available = new Map<string, string>();
export const find = (id: string): Installed | undefined => state.plugins.find(p => p.manifest.project === id);
let current = "";
let tab = "";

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
    el("p", "by", `${m.author} · DRED ${m.minDred}+ · Signed plugin`), el("p", "", m.description),
    el("div", "card", ...m.permissions.map(key => el("p", "", access[key]))),
    m.runtime && el("div", "note", el("p", "", "Server downloads · " + m.runtime.feed),
      el("p", "", "Verification key · " + m.runtime.publicKey)),
    el("p", "note", "Source · " + m.source),
    !!m.optionalPermissions.length && el("div", "note",
      "Developer tools run only when you use them. Installing this plugin starts no server.",
      ...m.optionalPermissions.map(key => el("p", "", access[key]))))) return;
  await call("activate_plugin", { manifest: m });
  log(`Installed ${m.name} ${version}.`, "ok");
  available.delete(id);
  forgetUpdate(id);
  if (id === current) { tab = ""; resetLocal(); }
  await refresh();
  if (!previous) open(id);
}

const servers = () => state.plugins.filter(p => p.enabled && canUpdate(p.manifest)).map(p => p.manifest);
export const updateCount = () => available.size + servers().filter(hasUpdate).length;

export async function checkUpdates(): Promise<void> {
  available.clear();
  for (const m of servers()) await checkServer(m);
  for (const {manifest: m, channel} of state.plugins) {
    try {
      const {project, releases} = await call<{project:Project; releases: {version:string; state:string}[]}>("details", { id:m.project });
      if (!find(m.project)?.withdrawn && releases.some(r => r.version === m.version && ["withdrawn", "deleted"].includes(r.state))) {
        log(`${m.name} ${m.version} was withdrawn. Choose another release.`, "err");
        await refresh();
      }
      const v = project.latest.release ?? (channel === "beta" ? project.latest.beta : undefined);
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
  for (const m of servers().filter(hasUpdate)) {
    try { await updateServer(m); }
    catch (e) { failed.push(m.name + " · " + String(e)); }
  }
}

function open(id: string, view = ""): void {
  if (id !== current) resetLocal();
  current = id;
  tab = view;
  show("plugin");
  render();
}

export function action(project: Project, cls: string): HTMLElement {
  const id = project.id;
  const p = find(id);
  const version = project.latest.release ?? (!p || p.channel === "beta" ? project.latest.beta : undefined);
  if (!p) return version ? button(project.latest.release ? "Install" : "Install beta", cls, () => install(id, version)) : el("span", "dim", "No release yet");
  if (version && version.localeCompare(p.manifest.version, "en", { numeric: true }) > 0)
    return button("Update", cls, () => install(id, version));
  if (p.withdrawn) return chip("Withdrawn", "t-warn");
  return p.enabled ? button("Open", cls, async () => open(id)) : button("Enable", cls, () => change(p, "enable"));
}

async function change(p: Installed, action: string): Promise<void> {
  const m = p.manifest;
  if (action === "remove" && !await consent(`Remove ${m.name}?`, "Remove", m.removal)) return;
  await call("change_plugin", {id: m.project, action});
  if (action === "remove") available.delete(m.project);
  if (action === "remove" || action === "disable") forgetUpdate(m.project);
  if (m.project === current) {
    if (action === "remove" || action === "disable") {
      if (!$("view-plugin").hidden) show("installed");
      current = "";
    }
    resetLocal();
  }
  log(`${m.name} · ${action.replaceAll("_", " ")}`, "ok");
  await refresh();
}

function options(p: Installed): HTMLElement {
  const on = p.compact;
  const toggle = el("input", "toggle") as HTMLInputElement;
  toggle.type = "checkbox";
  toggle.checked = on;
  toggle.disabled = !p.enabled;
  toggle.addEventListener("click", event => {
    event.preventDefault();
    void busy(null, () => change(p, on ? "expanded" : "compact"));
  });
  return el("div", "line", el("label", "line", toggle, "Compact view"));
}

function row(p: Installed, settings: boolean): HTMLElement {
  const m = p.manifest;
  const id = m.project;
  const v = available.get(id);
  return el("div", "card plugin-row",
    el("div", "line", button(m.name, "name", () => openPage(id)), p.channel === "beta" && chip("Beta", "t-warn"), el("small", "dim", m.version),
      chip(p.withdrawn ? "Withdrawn" : p.enabled ? "Enabled" : "Disabled", p.enabled ? "t-ok" : ""), el("span", "grow"),
      v && button("Update", "btn", () => install(id, v)),
      p.enabled && button(settings ? "Open" : "Settings", "btn ghost", async () => open(id, settings ? "" : "settings")),
      !p.withdrawn && button(p.enabled ? "Disable" : "Enable", "btn ghost", () => change(p, p.enabled ? "disable" : "enable")),
      p.previous && button(`Roll back to ${p.previous}`, "btn ghost", () => install(id, p.previous!)),
      button("Remove", "btn ghost", () => change(p, "remove"))),
    p.enabled && canUpdate(m) && serverNotice(m),
    settings && !m.service && options(p));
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
    const item = button(m.name.slice(0, 1), "ri", async () => open(m.project));
    if (m.icon) {
      const icon = new Image(30, 30);
      icon.alt = "";
      icon.onload = () => item.replaceChildren(icon);
      icon.src = m.icon;
    }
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
  const view = m.views.find(v => v.id === tab) ?? m.views[0];
  tab = view.id;
  const tabs = el("nav", "tabs", ...m.views.map(v => button(v.label, v.id === tab ? "on" : "", async () => { tab = v.id; render(); })));
  box.replaceChildren(el("div", "bar plugin-heading", el("h1", "", m.name), chip("DRED Plugin"), p.channel === "beta" && chip("Beta", "t-warn"), el("small", "dim", "v" + m.version)), tabs);
  if (tab === "settings") box.append(row(p, true));
  else if (p.enabled && canUpdate(m) && hasUpdate(m)) box.append(serverNotice(m)!);
  box.append(pluginView(m, view, render));
}
