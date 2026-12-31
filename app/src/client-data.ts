// A shared journal protects the installation. Each project has its own controls.
import { $, el, button, chip, call, log, show, refresh, state, pickCategory, openPage, newest, channelFor, type Project, type Details } from "./main.js";
import { consent } from "./plugins.js";

export interface Info {
  status: "absent" | "enabled" | "disabled" | "interrupted" | "blocked";
  items: Installed[];
  problem?: string;
}

interface Installed {
  enabled: boolean;
  table: string;
  project: string;
  name: string;
  version: string;
  channel: string;
}

const compatibility = "Language packs change the English text. For table patches, check server compatibility. Restoring game files won’t undo changes to saved characters.";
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

// Carry the installation that failed through the generic action handler.
export class ClientDataError extends Error {
  constructor(message: string, readonly client: string) { super(message); }
  override toString(): string { return this.message; }
}

async function change(action: Action, id: string, title: string, version: string): Promise<void> {
  const client = state.client_dir;
  if (!client) { show("settings"); return; }
  const enable = action === "install" || action === "enable" || action === "update";
  const restore = action === "recover" ? "Restore original files and disable all Client Data mods."
    : "Other enabled mods stay active. DRED restores the original files when the last mod is disabled or removed.";
  const ok = await consent(labels[action] + " " + title + " " + version + "?", action === "install" ? "Back up and install" : labels[action],
    el("div", "card", el("b", "", "WildStar client"), el("span", "text", client)),
    el("p", "", "Close WildStar and its launcher first. This affects every launch from this folder, including launches outside DRED."),
    el("p", "", enable ? "DRED verifies the signed release and build 16042. It keeps a backup in the game’s Patch folder before changing game data." : restore),
    el("p", "note", compatibility));
  if (!ok) return;
  try {
    await call("change_client_data", { action, expectedClient: client, id, version });
    const result = { install: "Installed", enable: "Enabled", disable: "Disabled", remove: "Removed", recover: "Restored original files for", update: "Updated" };
    log(result[action] + " " + title + " " + version + ".", "ok");
  } catch (e) {
    throw new ClientDataError(String(e), client);
  } finally {
    await refresh();
  }
}

export function install(p: Project, version: string): Promise<void> {
  return change(find(p.id) ? "update" : "install", p.id, p.name, version);
}

export function find(id: string): Installed | undefined {
  return state.client_data.items.find(m => m.project === id);
}

function newer(mine: Installed, version: string): boolean {
  return version.localeCompare(mine.version, "en", { numeric: true }) > 0;
}

export function action(p: Project, cls: string, selected?: string): HTMLElement {
  const mine = find(p.id);
  if (!state.client_dir) return button("Choose game folder", cls, async () => show("settings"));
  if (state.client_data.status === "interrupted" || state.client_data.status === "blocked")
    return button("Check My Addons", cls, async () => show("installed"));
  const channel = mine?.channel || channelFor(p);
  const version = selected || (channel && newest(p, channel));
  if (!version) return el("span", "note", "No release yet");
  if (mine && !newer(mine, version)) return chip(mine.version === version ? "Installed" : "Newer installed");
  return button(mine ? "Update" : "Install", cls, () => install(p, version));
}

const available = new Map<string, { from: string; version: string }>();
const withdrawn = new Set<string>();

function updateVersion(mine: Installed): string | undefined {
  const update = available.get(mine.project);
  return update?.from === mine.version ? update.version : undefined;
}

export const updateCount = () => state.client_data.items.filter(updateVersion).length;

export async function checkUpdates(): Promise<void> {
  available.clear();
  withdrawn.clear();
  if (state.client_data.status === "interrupted") return;
  for (const mine of state.client_data.items) {
    try {
      const {project, releases} = await call<Details>("details", { id: mine.project });
      if (project.kind !== "client-data" || project.id !== mine.project) continue;
      if (releases.some(r => r.version === mine.version && r.state !== "published")) withdrawn.add(mine.project);
      const version = newest(project, mine.channel);
      if (version && newer(mine, version) && releases.some(r => r.version === version && r.state === "published" && r.trusted && r.file))
        available.set(mine.project, { from: mine.version, version });
    } catch (e) {
      log("Could not check " + mine.name + " for updates. " + String(e), "err");
    }
  }
}

export async function updateAll(failed: string[]): Promise<string | undefined> {
  let failedClient: string | undefined;
  for (const mine of state.client_data.items) {
    const version = updateVersion(mine);
    if (!version) continue;
    try { await change("update", mine.project, mine.name, version); }
    catch (e) {
      const reason = mine.name + " · " + String(e);
      log(reason, "err");
      failed.push(reason);
      if (e instanceof ClientDataError) failedClient = e.client;
    }
  }
  return failedClient;
}

export function installedRows(): void {
  const box = $("installed-data");
  const { status, items } = state.client_data;
  const q = ($("mine-q") as HTMLInputElement).value.trim().toLowerCase();
  const rows = items.filter(m => [m.name, m.project, m.table, "Client Data"].join(" ").toLowerCase().includes(q));
  box.hidden = status !== "blocked" && status !== "interrupted" && !rows.length;
  box.replaceChildren();
  if (box.hidden) return;
  box.append(el("h2", "", "Client Data"));
  if (status === "blocked") {
    const hint = state.client_data.problem ? " See Activity for details." : "";
    box.append(el("div", "banner", "DRED can’t verify the Client Data backup. Keep the files in Patch and check the game folder in Settings." + hint));
    return;
  }
  if (status === "interrupted") {
    const first = items[0];
    box.append(el("div", "banner", "A change was interrupted. Restore the original files before playing.",
      button(labels.recover, "btn", () => change("recover", first.project, "all Client Data mods", first.version))));
    return;
  }
  for (const mine of rows) {
    const {project, name, version, channel, enabled, table} = mine;
    const act = (a: Action, v = version) => button(labels[a], a === "update" ? "btn" : "btn ghost", () => change(a, project, name, v));
    const update = updateVersion(mine);
    box.append(el("div", "card plugin-row client-data",
      el("div", "line", button(name, "name", () => openPage(project)), chip(version + " · " + channel),
        chip(enabled ? "Enabled" : "Disabled", enabled ? "t-ok" : ""), el("span", "grow"),
        update && act("update", update), enabled ? act("disable") : !withdrawn.has(project) && act("enable"), act("remove")),
      el("div", "note", table),
      withdrawn.has(project) && el("div", "banner", "This release has been withdrawn. Disable it before playing.")));
  }
}
