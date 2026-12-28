// One reviewed project owns the character-creation table in each installation.
import { $, el, button, chip, call, log, show, refresh, state, pickCategory, openPage, newest, channelFor, type Project, type Details } from "./main.js";
import { consent } from "./plugins.js";

export interface Info {
  status: "absent" | "enabled" | "disabled" | "interrupted" | "blocked";
  project: string;
  name: string;
  version: string;
  channel: string;
}

const compatibility = "Your server must support the same character templates. DRED can restore the game files, but a character you create may still need this change to play.";
const labels = {
  install: "Install", enable: "Enable", disable: "Disable", remove: "Remove",
  recover: "Restore original", update: "Update",
};
type Action = keyof typeof labels;

export async function browse(): Promise<void> {
  ($("search-kind") as HTMLSelectElement).value = "client-data";
  ($("search-q") as HTMLInputElement).value = "";
  await pickCategory("");
}

async function change(action: Action, id: string, title: string, version: string): Promise<void> {
  const client = state.client_dir;
  if (!client) { show("settings"); return; }
  const enable = action === "install" || action === "enable" || action === "update";
  const restore = action === "remove" && state.client_data.status === "disabled"
    ? "The game is already restored. This removes the local backup."
    : "DRED will restore your original game files." + (action === "remove" ? " This also removes the local backup." : "");
  const ok = await consent(labels[action] + " " + title + " " + version + "?", action === "install" ? "Back up and install" : labels[action],
    el("div", "card", el("b", "", "WildStar client"), el("span", "text", client)),
    el("p", "", "Close WildStar and its launcher first. This affects every launch from this folder, including launches outside DRED."),
    el("p", "", enable ? "DRED verifies the signed release and build 16042. It keeps a backup in the game’s Patch folder before changing character creation." : restore),
    el("p", "note", compatibility));
  if (!ok) return;
  try {
    await call("change_client_data", { action, expectedClient: client, id, version });
    const result = { install: "Installed", enable: "Enabled", disable: "Disabled", remove: "Removed", recover: "Restored original files for", update: "Updated" };
    log(result[action] + " " + title + " " + version + ".", "ok");
  } finally {
    await refresh();
  }
}

export function install(p: Project, version: string): Promise<void> {
  return change(state.client_data.project === p.id ? "update" : "install", p.id, p.name, version);
}

function newer(version: string): boolean {
  return version.localeCompare(state.client_data.version, "en", { numeric: true }) > 0;
}

export function action(p: Project, cls: string, selected?: string): HTMLElement {
  const mine = state.client_data;
  if (!state.client_dir) return button("Choose game folder", cls, async () => show("settings"));
  if (mine.status === "interrupted" || mine.status === "blocked")
    return button("Check My Addons", cls, async () => show("installed"));
  if (mine.project && mine.project !== p.id) return el("span", "note", "In use by " + mine.name);
  const channel = mine.channel || channelFor(p);
  const version = selected || (channel && newest(p, channel));
  if (!version) return el("span", "note", "No release yet");
  if (mine.project && !newer(version)) return chip(mine.version === version ? "Installed" : "Newer installed");
  return button(mine.project ? "Update" : "Install", cls, () => install(p, version));
}

let available: { id: string; from: string; version: string } | undefined;
let withdrawn = "";

function updateVersion(): string | undefined {
  const mine = state.client_data;
  return available && available.id === mine.project && available.from === mine.version ? available.version : undefined;
}

export const updateCount = () => updateVersion() ? 1 : 0;

export async function checkUpdates(): Promise<void> {
  available = undefined;
  withdrawn = "";
  const mine = state.client_data;
  if (!mine.project || mine.status === "interrupted") return;
  try {
    const {project, releases} = await call<Details>("details", { id: mine.project });
    if (project.kind !== "client-data" || project.id !== mine.project) return;
    if (releases.some(r => r.version === mine.version && r.state !== "published")) withdrawn = mine.project;
    const version = newest(project, mine.channel);
    if (version && newer(version) && releases.some(r => r.version === version && r.state === "published" && r.trusted && r.file))
      available = { id: mine.project, from: mine.version, version };
  } catch (e) {
    log("Could not check " + mine.name + " for updates. " + String(e), "err");
  }
}

export async function updateAll(failed: string[]): Promise<void> {
  const mine = state.client_data;
  const version = updateVersion();
  if (!version) return;
  try { await change("update", mine.project, mine.name, version); }
  catch (e) { failed.push(mine.name + " · " + String(e)); }
}

export function installedRows(): void {
  const box = $("installed-data");
  const { status, project, name, version, channel } = state.client_data;
  const q = ($("mine-q") as HTMLInputElement).value.trim().toLowerCase();
  box.hidden = status === "absent" || ![name, project, "Client Data"].join(" ").toLowerCase().includes(q);
  box.replaceChildren();
  if (box.hidden) return;
  const act = (a: Action, v = version) => button(labels[a], a === "update" || a === "recover" ? "btn" : "btn ghost", () => change(a, project, name, v));
  const installed = status === "enabled" || status === "disabled";
  const update = updateVersion();
  box.append(el("h2", "", "Client Data"), el("div", "card plugin-row client-data",
    el("div", "line", project && button(name, "name", () => openPage(project)), project && chip(version + " · " + channel),
      installed && chip(status === "enabled" ? "Enabled" : "Disabled", status === "enabled" ? "t-ok" : ""),
      el("span", "grow"),
      status === "interrupted" && act("recover"),
      installed && update && act("update", update),
      installed && (status === "enabled" ? act("disable") : withdrawn !== project && act("enable")), installed && act("remove")),
    project && withdrawn === project && el("div", "banner", "This release has been withdrawn. Disable it before playing."),
    status === "interrupted" && el("div", "banner", "A change was interrupted. Restore the original files before playing."),
    status === "blocked" && el("div", "banner", "DRED can’t verify the Client Data backup. Keep the files in Patch and check the game folder in Settings.")));
}
