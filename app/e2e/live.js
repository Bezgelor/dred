// A new player's first visit to a real DRED: choose the folder, install an addon and a
// native mod, take both away. run.mjs looks at the disk whenever this tells it something.
import { all, button, byId, check, go, line, menu, said, sleep, until, within } from "./page.js";

const call = window.__TAURI__.core.invoke;

async function live(tell) {
  const picture = async (name) => {
    await sleep(2000); // until the screen is drawn and its pictures are in
    await tell(`picture ${name}`);
  };
  // On a first start the app asks for the addons folder, unless it has settled on one.
  await until("ready", () => byId("addons-dir").textContent !== "" && (button("#folder-rows", "Use") || !byId("view-discover").hidden || !byId("view-installed").hidden));
  if (!(await call("overview")).addons_dir) {
    (await until("an addons folder found", () => button("#folder-rows", "Use"))).click();
    await until("addons folder", () => byId("addons-dir").textContent.endsWith("Addons"));
  }
  go("discover");
  await until("addons on Discover", () => all("#discover-body .tcard").length > 4, 60);
  await until("their pictures", () => all("#discover-body .tcard .tile.pic img").some((i) => i.naturalWidth), 60);
  await picture("live-discover");

  go("browse");
  const open = await until("an addon with Install in Browse", () => all("#browse-rows tbody tr").find((r) => within(r, "Install") || within(r, "Install beta")), 60);
  const name = open.querySelector(".nm .name").textContent;
  await picture("live-browse");
  (within(open, "Install") ?? within(open, "Install beta")).click();
  await until(`installed ${name}`, () => said("Installed ") && line("#installed-rows", name), 90);
  const addon = (await call("overview")).installed.find((i) => i.name === name);
  await tell(`addon in ${JSON.stringify(addon.folders)}`);

  go("mods");
  const mod = () => line("#mods-body", "WSMod");
  (await until("WSMod on offer", () => mod() && within(mod(), "Install"), 60)).click();
  (await until("a client folder found", () => button("#client-rows", "Use"))).click();
  await until("client folder", () => byId("client-dir").textContent.endsWith("Client64"));
  go("mods");
  within(mod(), "Install").click();
  const box = await until("consent", () => document.querySelector("dialog.consent[open]"), 60);
  await picture("live-consent");
  box.querySelector("input").click();
  button(".consent", "Install").click();
  await until("WSMod installed", () => said("Installed WSMod"), 90);
  await tell("mod in");
  await picture("live-mods");

  await menu(mod(), "Remove");
  (await until("sure?", () => button(".menu", "Sure? Remove it"))).click();
  await until("WSMod removed", () => said("Removed WSMod"));
  await tell("mod out");
  go("installed");
  await menu(line("#installed-rows", name), "Remove");
  (await until("sure?", () => button(".menu", "Sure? Remove it"))).click();
  await until(`removed ${name}`, () => said(`Removed ${name}`));
  check(!(await call("overview")).installed.length, "the app still lists the addon");
  await tell(`addon out ${JSON.stringify(addon.folders)}`);
}
