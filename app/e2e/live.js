// A new player's first visit to a real DRED: choose the folder, install an addon and a
// native mod, take both away. run.mjs looks at the disk whenever this tells it something.
import { all, button, byId, check, go, line, menu, said, sleep, until, within } from "./page.js";

const call = window.__TAURI__.core.invoke;

async function live(tell, installedWindows = false) {
  const picture = async (name) => {
    await sleep(2000); // until the screen is drawn and its pictures are in
    await tell(`picture ${name}`);
  };
  await until("setup", () => !byId("view-setup").hidden);
  await picture("live-intro");
  const next = byId("setup-next");
  next.click();
  (await until("an addons folder found", () => button("#folder-rows", "Use"))).click();
  await until("addons folder", () => !next.disabled && byId("addons-dir").textContent.endsWith("Addons"));
  (await until("a client folder found", () => button("#client-rows", "Use"))).click();
  await until("client folder", () => byId("client-dir").textContent.endsWith("Client64"));
  await picture("live-folders");
  next.click();
  next.click();
  next.click();
  await until("My Addons after setup", () => !byId("view-installed").hidden);
  go("discover");
  await until("addons on Discover", () => all("#discover-body .tcard").length > 4, 60);
  await until("their pictures", () => all("#discover-body .tcard .tile.pic img").some((i) => i.naturalWidth), 60);
  await picture("live-discover");
  if (installedWindows) {
    document.querySelector("[data-rail=settings]").click();
    const tray = () => document.querySelector("#prefs-window .toggle");
    check(!tray().checked, "tray should start off");
    await tell("taskbar");
    tray().click();
    await until("tray enabled", () => !byId("view-settings").inert && tray().checked);
    await tell("tray");
    tray().click();
    await until("tray disabled", () => !byId("view-settings").inert && !tray().checked);
  }

  go("browse");
  const open = await until("an addon with Install in Browse", () => all('#browse-rows tbody tr[data-kind="addon"]').find((r) => within(r, "Install") || within(r, "Install beta")), 60);
  const name = open.querySelector(".nm .name").textContent;
  await picture("live-browse");
  (within(open, "Install") ?? within(open, "Install beta")).click();
  // This smoke test installs just the two named projects. The isolated walk
  // tests accepting a component, updating it and managing it independently.
  const skipExtras = (box) => {
    for (const tick of box.querySelectorAll(".component input:checked")) tick.click();
  };
  const extras = await until("addon or component selection", () =>
    document.querySelector('dialog[open][aria-label="Optional components"]') || line("#installed-rows", name), 90);
  if (extras.matches("dialog")) {
    skipExtras(extras);
    within(extras, "Install").click();
  }
  await until(`installed ${name}`, () => said("Installed ") && line("#installed-rows", name), 90);
  const addon = (await call("overview")).installed.find((i) => i.name === name);
  await tell(`addon in ${JSON.stringify(addon.folders)}`);

  byId("search-q").value = "wsmod";
  byId("search-form").requestSubmit();
  const offer = await until("WSMod in default search", () => all("#browse-rows tbody tr").length === 1 && line("#browse-rows", "WSMod"), 60);
  check(offer.querySelector(".t-nat"), "WSMod is not labelled");
  within(offer, "Install").click();
  const box = await until("consent", () => document.querySelector("dialog.consent[open]"), 60);
  await picture("live-consent");
  skipExtras(box);
  box.querySelector(":scope > label input").click();
  button(".consent", "Install").click();
  await until("WSMod installed", () => said("Installed WSMod"), 90);
  await tell("mod in");
  go("installed");
  const mod = () => line("#installed-rows", "WSMod");
  await picture("live-mods");

  await menu(mod(), "Remove");
  (await until("sure?", () => button(".menu", "Sure? Remove it"))).click();
  await until("WSMod removed", () => said("Removed WSMod"));
  check(!(await call("overview")).mods.length, "a declined component was installed");
  await tell("mod out");
  go("installed");
  await menu(line("#installed-rows", name), "Remove");
  (await until("sure?", () => button(".menu", "Sure? Remove it"))).click();
  await until(`removed ${name}`, () => said(`Removed ${name}`));
  check(!(await call("overview")).installed.length, "the app still lists the addon");
  await tell(`addon out ${JSON.stringify(addon.folders)}`);
}
