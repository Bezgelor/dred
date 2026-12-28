// Client Data is installed from the local game, never from an addon ZIP.
import { $, el, button, chip, call, log, show, refresh, state, pickCategory } from "./main.js";
import { consent } from "./plugins.js";

export interface Info {
  status: "absent" | "enabled" | "disabled" | "interrupted" | "blocked";
  update: boolean;
}

const title = "Expanded Race & Class Choices";
const summary = "Create a Chua Stalker or Draken Engineer on servers that support these combinations.";
const compatibility = "Check with your server before creating a character. DRED can restore the game files, but a character you create may still need this change to play.";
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

export function matches(q: string): boolean {
  const terms = (title + " " + summary + " client data").toLowerCase();
  return q.trim().toLowerCase().split(/\s+/).every(word => terms.includes(word));
}

async function change(action: Action): Promise<void> {
  const client = state.client_dir;
  if (!client) { show("settings"); return; }
  const enable = action === "install" || action === "enable" || action === "update";
  const restore = action === "remove" && state.client_data.status === "disabled"
    ? "The game is already restored. This removes the local backup."
    : "DRED will restore your original game files." + (action === "remove" ? " This also removes the local backup." : "");
  const ok = await consent(labels[action] + " " + title + "?", action === "install" ? "Back up and install" : labels[action],
    el("div", "card", el("b", "", "WildStar client"), el("span", "text", client)),
    el("p", "", "Close WildStar and its launcher first. This affects every launch from this folder, including launches outside DRED."),
    el("p", "", enable ? "DRED checks build 16042 and keeps a backup in the game’s Patch folder before changing character creation." : restore),
    el("p", "note", compatibility));
  if (!ok) return;
  try {
    await call("change_client_data", { action, expectedClient: client });
    const result = { install: "Installed", enable: "Enabled", disable: "Disabled", remove: "Removed", recover: "Restored original files for", update: "Updated" };
    log(result[action] + " " + title + ".", "ok");
  } finally {
    await refresh();
  }
}

export function card(): HTMLElement {
  const { status, update } = state.client_data;
  const act = (a: Action, primary = false) => button(labels[a], primary ? "btn" : "btn ghost", () => change(a));
  const installed = status === "enabled" || status === "disabled";
  return el("div", "card plugin-row client-data",
    el("div", "line", el("b", "nm", title), chip("Client Data"), chip("Beta", "t-warn"),
      installed && chip(status === "enabled" ? "Enabled" : "Disabled", status === "enabled" ? "t-ok" : ""),
      el("span", "grow"),
      status === "absent" && (state.client_dir ? act("install", true) : button("Choose game folder", "btn", async () => show("settings"))),
      status === "interrupted" && act("recover", true),
      installed && update && act("update", true),
      installed && act(status === "enabled" ? "disable" : "enable"), installed && act("remove")),
    el("div", "by", summary + " Requires WildStar 16042."),
    status === "interrupted" && el("div", "banner", "A change was interrupted. Restore the original files before playing."),
    status === "blocked" && el("div", "banner", "DRED can’t read the Client Data backup. Keep the files in Patch and check the game folder in Settings."));
}

export function installedRows(): void {
  const box = $("installed-data");
  box.hidden = state.client_data.status === "absent" || !matches(($("mine-q") as HTMLInputElement).value);
  box.replaceChildren();
  if (!box.hidden) box.append(el("h2", "", "Client Data"), card());
}
