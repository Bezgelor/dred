// A new player's first visit to a real DRED: choose the folder, install an addon and a
// native mod, take both away. run.mjs looks at the disk whenever this tells it something.
import { all, button, byId, check, go, line, menu, said, sleep, until, within } from "./page.js";

const call = window.__TAURI__.core.invoke;

async function live(tell, installedWindows = false) {
  const picture = async (name) => {
    await sleep(500); // until the screen is drawn and its pictures are in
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
  await until("catalog loaded", () => all("#discover-body .tcard").length > 4, 60);
  go("browse");
  byId("search-q").value = "wsmod";
  byId("search-form").requestSubmit();
  const offer = await until("WSMod in default search", () => all("#browse-rows tbody tr").length === 1 && line("#browse-rows", "WSMod"), 60);
  check(offer.querySelector(".t-nat"), "WSMod is not labelled");
  within(offer, "Install").click();
  const box = await until("consent", () => document.querySelector("dialog.consent[open]"), 60);
  check(box.textContent.includes("Ph42oN/dxvk-gplasync"),"missing upstream build");
  await picture("live-consent");
  check(button(".consent","Install").getBoundingClientRect().bottom <= Math.min(innerHeight,box.getBoundingClientRect().bottom),"cropped buttons");

  check(box.querySelector(".component input")?.checked && ["dxgi.dll","d3d11.dll"].every(f=>box.textContent.includes(f)),box.textContent);
  box.querySelector(".consent > label input").click();
  button(".consent","Install").click();
  const mod = () => line("#installed-rows","WSMod");
  await until("installed",()=>mod() && line("#installed-rows","DXVK-gplasync"),40);
  await tell("both");
  go("installed");
  mod().querySelector(".name").click();
  (await until("disable",()=>button(".components","Disable"))).click();
  (await until("enable",()=>button(".components","Enable")));
  await tell("disabled");
  await picture("disabled");
  button(".components","Enable").click();
  await until("enabled",()=>button(".components","Disable"));
  await tell("both");
  await picture("installed");
  button(".components","Remove").click();
  await picture("remove");
  button(".components","Cancel").click();
  check(!button(".components","Remove DXVK-gplasync") && button(".components","Disable").getBoundingClientRect().width>0,"cancel controls");
  async function remove(){
    button(".components","Remove").click();
    button(".components","Remove DXVK-gplasync").click();
    await until("removed dxvk",()=>button(".components","Add DXVK-gplasync"));
    await tell("only parent");
  }
  await remove();
  await picture("existing-wsmod");
  button(".components","Add DXVK-gplasync").click();
  const install=await until("add later",()=>button(".consent","Install"));
  check(install.disabled,"consent required");
  document.querySelector(".consent input").click();
  install.click();
  await until("added",()=>button(".components","Disable"));
  await tell("both");
  await remove();
  byId("back").click();
  await menu(mod(),"Remove");
  (await until("confirm",()=>button(".menu","Sure? Remove it"))).click();
  await until("uninstalled",()=>said("Removed WSMod"));
  await tell("removed");
}
