// Walks every screen of the app against e2e/server.mjs. run.mjs adds it to a copy of the UI.
import { activityText, loadActivity, saveActivity } from "./activity.js";
import { all, button, byId, check, go, line, menu, said, set, sleep, until, within } from "./page.js";

const call = window.__TAURI__.core.invoke;
// The page may only talk to the app, so a search carries its messages to run.mjs.
const tell = (message) => call("search", { search: { q: `e2e ${message}`, page: 1 } });
const picture = async (name) => {
  await sleep(1200);
  await tell(`picture ${name}`);
};
const installed = (name) => line("#installed-rows", name);
const browsed = (name) => line("#browse-rows", name);

async function dismissError(text) {
  const box = await until("error popup", () => document.querySelector("dialog[open][role=alertdialog]"));
  const ok = within(box, "OK");
  check(ok && document.activeElement === ok && box.querySelectorAll("button").length === 1, "expected only a focused OK");
  check(box.textContent.includes(text) && said(text), "expected the error in both the popup and Activity");
  ok.click();
  await until("error dismissed", () => !box.isConnected);
}

async function firstStart() {
  if (!(await call("overview")).addons_dir) {
    await until("intro", () => byId("view-setup") && !byId("view-setup").hidden);
    const next = byId("setup-next");
    await picture("intro");
    next.click();
    check(next.disabled, "setup skipped the Addons folder");
    await until("both folders detected", () => button("#folder-rows", "Use") && button("#client-rows", "Use"));
    await picture("found-folders");
    set(byId("folder-path"), "relative", "input");
    byId("folder-form").requestSubmit();
    await until("bad path", () => byId("addons-warning").textContent.includes("full folder path"));
    await dismissError("full folder path");
    check(byId("pick").textContent !== byId("pick-client").textContent, "folder pickers look the same");
    const game = (await call("find_clients"))[0].path;
    set(byId("folder-path"), game, "input");
    byId("folder-form").requestSubmit();
    await until("game picked for addons", () => byId("addons-warning").textContent.includes("game folder"));
    await dismissError("game folder");
    check(next.disabled && !(await call("overview")).addons_dir, "accepted the client for addons");
    await picture("wrong-folder");
    (await until("addons folder found", () => button("#folder-rows", "Use"))).click();
    await until("optional client", () => !next.disabled && !byId("setup-error").textContent);
    button("#client-rows", "Use").click();
    await until("client", () => byId("client-dir").textContent.endsWith("Client64"));
    check(byId("client-warning").hidden && byId("wsmod-settings").hidden, "writable client should not need approval");
    await tell("link");
    check(!byId("view-setup").hidden && byId("view-page").hidden, "a link interrupted setup");
    await picture("folders");
    next.click();
    const interval = () => document.querySelector("#prefs-updates select");
    const auto = () => document.querySelector("#prefs-updates .toggle");
    check(!auto().checked, "automatic installation should be opt-in");
    set(interval(), "6", "change");
    await until("saved frequency", () => !byId("view-setup").inert && interval().value === "6");
    check((await call("overview")).prefs.check_hours === 6, "frequency was not saved");
    auto().click();
    await until("saved auto updates", () => !all("#prefs-updates .toggle")[1].disabled);
    await picture("updates");
    next.click();
    check(byId("setup-title").textContent.includes("ready"), "no final page");
    byId("setup-back").click();
    check(interval().value === "6" && auto().checked, "Back lost the settings");
    next.click();
    await picture("ready");
    next.click();
    await until("pending link after setup", () => !byId("view-page").hidden && byId("page-body").textContent.includes("Report bugs"));
    check(!(await call("overview")).installed.length, "a pending link installed something");
    go("discover");
  }
  await until("welcome", () => !byId("view-discover").hidden && all("#discover-body .tcard").length > 4);
  await picture("first-start");
}

function checkChangelog(root) {
  check(root?.querySelector("h4")?.textContent === "New in Ledger", "changelog heading");
  check(root.querySelector("li strong")?.textContent === "guild bank" && root.querySelector("li code")?.textContent === "/ledger", "changelog formatting");
  check(root.querySelectorAll("button").length === 1 && root.querySelector("button").title === "https://example.org/ledger", "changelog web links");
  check(!root.querySelector("a,img,script") && root.textContent.includes("Unsafe") && root.textContent.includes("Preview"), "unsafe changelog content");
}

async function link() {
  await until("updates", () => !byId("update-count").hidden);
  await until("the page of the link that started the app", () => document.querySelector("#page-body .nm")?.textContent === "Treasure Ledger");
  await until("picture", () => document.querySelector("#page-body .head .tile.pic img"));
  check(button("#page-body", "Ask on Discord ↗"), "no Discord button");
  const overview = document.querySelector("#page-body .overview");
  check(overview?.querySelector("h3")?.textContent === "Getting started" && overview.querySelector("strong code")?.textContent === "/ledger", "overview Markdown");
  check(overview.querySelector("br") && overview.querySelectorAll("li").length === 3, "overview wraps and lists");
  check(overview.querySelectorAll("button").length === 1 && overview.querySelector("button").title === "https://example.org/guide", "only web links should be actionable");
  check(!overview.querySelector("a,img,script") && overview.textContent.includes("Bag") && overview.textContent.includes("Unsafe"), "keep labels without loading external content");
  check(all(".logo img").every((i) => i.naturalWidth), "the logo has a missing part");
  check(all("#page-body .tabs button").map((b) => b.textContent).join(",") === "Overview,Gallery,Changelog,Versions", "Gallery should follow Overview");
  await picture("project");
  button("#page-body .tabs", "Versions").click();
  await picture("versions");
  button("#page-body .tabs", "Changelog").click();
  checkChangelog(document.querySelector("#page-body .told"));
  await picture("changelog");
  button("#page-body .tabs", "Gallery").click();
  const thumbs = all("#page-body .shots button");
  check(thumbs.length === 2, "missing gallery buttons");
  thumbs[1].focus();
  thumbs[1].click();
  const viewer = document.querySelector("dialog.viewer[open]");
  check(viewer && viewer.textContent.includes("Sample picture two"), "wrong screenshot");
  viewer.querySelector('[aria-label="Previous screenshot"]').click();
  check(viewer.textContent.includes("Sample picture one"), "previous screenshot");
  viewer.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight" }));
  check(viewer.textContent.includes("Sample picture two"), "next screenshot");
  viewer.querySelector('[aria-label="Close screenshot"]').click();
  check(!viewer.open && document.activeElement === thumbs[1], "close and return focus");
  thumbs[0].click();
  document.querySelector("dialog.viewer[open]").dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
  check(!document.querySelector("dialog.viewer[open]"), "Escape should close the gallery");
  byId("maker").click();
  byId("back").click();
  check(!byId("view-installed").hidden && !byId("back").getClientRects().length, "back does not go back");
}

async function discover() {
  go("discover");
  await until("discover", () => all("#discover-body .tcard").length > 8);
  const hero = () => document.querySelector(".hero .nm").textContent, first = hero();
  check(first === "Raid Frames Plus", `the banner starts at ${first}`);
  check(document.querySelector(".hero").offsetHeight <= 140, "the banner is too tall");
  const art = (name) => all("#discover-body .tcard").find((c) => c.querySelector(".nm").textContent === name).querySelector(".tile");
  await until("art", () => art("Treasure Ledger").querySelector("img"));
  await until("a letter for a picture that does not load", () => art("Mini Map Pro").textContent === "M");
  check(art("Nameplates").textContent === "N", "no letter without a picture");
  await picture("discover");
  document.querySelector(".hero [title='Next addon']").click();
  check(hero() !== first, "the banner does not turn");
}

async function browse() {
  button("#discover-body", "View all").click();
  await until("browse", () => !byId("view-browse").hidden && browsed("Treasure Ledger"));
  check(browsed("Soft Light")?.querySelector(".t-nat"), "compatible native mod missing or unlabelled");
  await picture("browse");
  set(byId("search-kind"), "client-data", "change");
  await until("unconfigured client", () => button("#browse-rows tr[data-kind=client-data]", "Choose game folder"));
  check(browsed("Expanded Race & Class Choices")?.querySelector(".t-nat")?.textContent === "Client Data", "Client Data needs the native mod badge style and its own label");
  check(byId("verify-client").hidden, "offered verification before choosing a game folder");
  set(byId("search-kind"), "", "change");
  await until("all kinds", () => browsed("Treasure Ledger"));
  const fits = byId("search-fits");
  fits.click();
  await until("everything", () => browsed("Old Raid Timers"));
  fits.click();
  await until("only what fits", () => !browsed("Old Raid Timers"));
}

async function install() {
  browsed("Treasure Ledger").querySelector(".name").click();
  (await until("Install", () => button("#page-body", "Install"))).click();
  const accept = () => until("takeover", () => button("dialog", "Back up and install"));
  await accept();
  const dialog = document.querySelector("dialog");
  check(dialog.querySelector(".card div").textContent === "Ledger", "the folder is missing");
  check(dialog.scrollWidth <= dialog.clientWidth, "a long Addons path overflows");
  check(document.activeElement === button("dialog", "Cancel"), "Cancel should have focus");
  await picture("takeover");
  button("dialog", "Cancel").click();
  await until("cancel", () => said("Installation cancelled") && !document.querySelector("dialog"));
  await tell("cancelled");
  button("#page-body", "Install").click();
  (await accept()).click();
  await until("installed with what it needs", () => said("Installed Carbine Lib 1.0.0, Treasure Ledger 2.4.0"));
  go("installed");
  await menu(installed("Treasure Ledger"), "Restore my original copy");
  await until("restored", () => installed("Ledger") && !installed("Treasure Ledger"));
  await tell("restored");
  go("browse");
  browsed("Treasure Ledger").querySelector(".name").click();
  (await until("versions", () => button("#page-body .tabs", "Versions"))).click();
  within(line("#page-body", "2.3.5"), "Install").click();
  (await accept()).click();
  await until("an older version", () => said("Installed Treasure Ledger 2.3.5. It stays"));
  await picture("older-version");
  go("installed");
  check(installed("Treasure Ledger").textContent.includes("Test author"), "no author for an addon just installed");
  await menu(installed("Treasure Ledger"), "Get updates again");
  (await until("an update", () => within(installed("Treasure Ledger"), "Update"))).click();
  await until("manual update completed", () => installed("Treasure Ledger").cells[1].textContent === "Updated" && installed("Treasure Ledger").textContent.includes("2.4.0"));
}

async function mine() {
  const tab = document.querySelector('#top [data-view="installed"]');
  const { left, top } = tab.getBoundingClientRect();
  check(left === byId("installed-rows").getBoundingClientRect().left, "My Addons is offset from the table");
  check(tab.contains(document.elementFromPoint(left + 4, top + 4)), "the logo blocks clicks on My Addons");
  set(all("#installed-rows select").find((s) => s.ariaLabel === "Channel for Treasure Ledger"), "beta", "change");
  await until("the beta", () => installed("Treasure Ledger").textContent.includes("2.5.0"));
  const notes = all("#installed-rows details"), text = notes.map((d) => d.textContent).join("|");
  check(notes.length === 2 && ["1.1.0Shows the server", "1.0.5Reports", "guild bank"].every((s) => text.includes(s)) && !text.includes("bag"), `what changed: ${text}`);
  const ledger = notes.find(d => d.textContent.includes("guild bank"));
  ledger.open = true;
  checkChangelog(ledger);
  await picture("what-changed");
  installed("Carbine Lib").querySelector(".dots").click();
  await until("menu", () => document.querySelector(".menu"));
  await picture("my-addons");
  document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
  check(!document.querySelector(".menu"), "Escape leaves the menu open");
  set(byId("mine-q"), "carb", "input");
  check(all("#installed-rows tbody tr").length === 1, "the filter does not filter");
  set(byId("mine-q"), "", "input");
  await menu(installed("Carbine Lib"), "Open its folder");
  await menu(installed("ManualKit"), "Open its folder");
  await menu(installed("ManualKit"), "Remove");
  const confirm = button(".menu", "Move to backup?");
  check(confirm && installed("ManualKit"), "removing a manual addon did not ask first");
  await picture("manual-remove");
  confirm.click();
  await until("manual folder moved", () => !installed("ManualKit") && said("Removed ManualKit. Backup saved in "));
  check(!byId("last"), "activity messages in footer");
  const version = document.querySelector("footer #app-version");
  check(version?.textContent === `App ${(await call("overview")).version}`, "missing app version in the footer");
  const footer = version.parentElement;
  const repo = footer.querySelector("#github");
  check(repo?.querySelector('img[alt="DRED on GitHub"]')?.naturalWidth, "missing GitHub footer logo");
  const gap = version.getBoundingClientRect().left - repo.getBoundingClientRect().right;
  check(gap >= 0 && gap <= 20, "GitHub logo should sit beside the version");
  repo.click();
  const edge = footer.getBoundingClientRect().right - parseFloat(getComputedStyle(footer).paddingRight);
  check(Math.abs(version.getBoundingClientRect().right - edge) < 1 && version.scrollWidth <= version.clientWidth, "status message displaced the app version");
  installed("Treasure Ledger").querySelector(".dots").click();
  button(".menu", "Remove").click();
  check(button(".menu", "Sure? Remove it") && installed("Treasure Ledger"), "Remove does not ask first");
  document.body.click();
}

async function foundInPlace() {
  const pick = all("#installed-rows select").find((s) => s.ariaLabel === "Channel for Quest Log Plus");
  check(installed("Quest Log Plus").textContent.includes("Adopted") && pick.value === "beta", "a beta found in place does not get betas");
  check(installed("Quest Log Plus").textContent.includes("0.9.0"), "no latest version for an addon found in place");
}

async function secondLink() {
  await tell("link"); // run.mjs starts the app again with a link
  await until("the link's page in this window", () => byId("page-body").textContent.includes("Report bugs"));
  check(!document.querySelector("#log > div > span").textContent.startsWith("Installing"), "a link installed something by itself");
  const refused = await call("open_link", { url: "file:///etc/passwd" }).then(() => false, () => true);
  check(refused, "a link to a file was opened");
}

async function sortAndUpdate() {
  go("browse");
  browsed("Treasure Ledger").querySelector(".name").click();
  (await until("Source", () => button("#page-body", "Source ↗"))).click();
  await sleep(1000);
  go("browse");
  for (const [label, key, direction] of [["Downloads", "downloads", "descending"], ["Author", "author", "ascending"], ["Updated", "updated", "descending"], ["Name", "name", "ascending"]]) {
    button("#browse-rows thead", label).click();
    await until("sort by " + label, () => byId("search-sort").value === key &&
      document.querySelector("#browse-rows th[aria-sort=" + direction + "]")?.textContent === label);
  }
  await until("by name", () => {
    const names = all("#browse-rows .nm .name").map(node => node.textContent);
    return names.includes("Carbine Lib") && names.includes("Bezgelor Server") &&
      names.every((name, i) => !i || names[i - 1].localeCompare(name) <= 0);
  });
  byId("scroll").scrollTop = 80;
  const distance = byId("scroll").scrollTop;
  browsed("Treasure Ledger").querySelector(".name").click();
  byId("back").click();
  check(byId("scroll").scrollTop === distance, "Back lost the position in Browse");
  byId("scroll").scrollTop = 0;
  for (const b of all("#browse-rows td .btn")) {
    check(b.getBoundingClientRect().right <= b.closest("td").getBoundingClientRect().right + 1, "button overflows its cell");
  }
  await picture("browse-sort");
  within(browsed("Treasure Ledger"), "Update").click();
  await until("one update left", () => byId("update-count").textContent === "1");
  button("#browse-rows", "Crafting").click();
  await until("one category", () => all("#browse-rows tbody tr").length === 1);
  go("installed");
  await menu(installed("Carbine Lib"), "Open its page");
  await until("its page", () => byId("page-body").textContent.includes("Carbine Lib"));
}

async function nativeMod() {
  const mod = () => installed("Soft Light");
  go("discover");
  const card = () => all(".tcard").find((c) => c.querySelector(".name")?.textContent === "Soft Light");
  await until("labelled native mod on Discover", () => card()?.querySelector(".t-nat"));
  within(card(), "Install").click();
  await until("asks for the client folder first", () => said("client folder first") && button("#client-rows", "Use"));
  await dismissError("client folder first");
  button("#client-rows", "Use").click();
  await until("client folder", () => byId("client-dir").textContent.endsWith("Client64"));
  await tell("unknown mod");
  go("browse");
  button("#category", "Crafting ✕").click();
  const offer = await until("native mod in Browse", () => browsed("Soft Light"));
  within(offer, "Install").click();
  const close = await until("manual conflict", () => button(".consent", "OK"));
  const warning = document.querySelector(".consent .banner").textContent;
  check(warning.includes("version.dll") && warning.includes("0.9.1") && !button(".consent", "Install"), warning);
  await picture("mod-conflict");
  close.click();
  await until("manual conflict dismissed", () => !close.isConnected);
  await tell("newer github");
  within(offer, "Install").click();
  const newer = await until("newer GitHub release", () => button(".consent", "OK"));
  check(document.querySelector(".consent").textContent.includes("GitHub build of Soft Light 0.9.2"), "newer release not recognised");
  await picture("github-newer");
  newer.click();
  await until("newer release dismissed", () => !newer.isConnected);
  await tell("current github");
  within(offer, "Install").click();
  const adopt = await until("GitHub consent", () => button(".consent", "Verify and manage"));
  check(adopt.disabled && document.querySelector(".consent").textContent.includes("no DRED signature"), "mislabelled GitHub copy");
  await picture("github-match");
  document.querySelector(".consent input").click();
  adopt.click();
  await until("GitHub copy managed", () => said("Managing Soft Light 0.9.1"));
  await tell("github managed");
  go("installed");
  await menu(mod(), "Remove");
  (await until("remove GitHub copy", () => button(".menu", "Sure? Remove it"))).click();
  await until("GitHub copy removed", () => !mod());
  await tell("matching mod");
  go("browse");
  browsed("Soft Light").querySelector(".name").click();
  (await until("recognised local copy", () => button("#page-body", "Manage"))).click();
  const manage = await until("native adoption", () => button(".consent", "Verify and manage"));
  check(manage.disabled && !button(".consent", "Install"), "consent missing for takeover");
  await picture("mod-match");
  document.querySelector(".consent input").click();
  manage.click();
  await until("managed in place", () => byId("page-body").textContent.includes("Installed: 0.9.1"));
  await tell("mod adopted");
  await menu(byId("page-body"), "Remove");
  (await until("confirm mod removal", () => button(".menu", "Sure? Remove it"))).click();
  await until("ready for fresh install", () => button("#page-body", "Install"));
  (await until("native versions", () => button("#page-body .tabs", "Versions"))).click();
  check(!button("#page-body .tabs", "Gallery"), "empty Gallery tab");
  check(byId("page-body").textContent.includes("Client build") && byId("page-body").textContent.includes("16042"), "native build not shown");
  byId("back").click();
  within(browsed("Soft Light"), "Install").click();
  const box = await until("consent", () => document.querySelector("dialog.consent[open]"));
  check(button(".consent", "Install").disabled, "Install works without the tick");
  check(box.textContent.includes("version.dll") && box.textContent.includes("v0.9.1 · 51d0e7a"), `consent says: ${box.textContent}`);
  const extra = box.querySelector(".component input");
  check(!box.textContent.includes("Unsupported") && !browsed("Render Test"), "component leaked into unsupported systems or browse");
  const supported = !(await call("overview")).mac;
  check(supported ? extra?.checked && box.textContent.includes("render.dll") : !extra, "wrong optional component default");
  if (supported) check(box.querySelector(".component").textContent.includes("Tester/Render") && button(".component", "Original release ↗"), "missing upstream provenance");
  await picture("consent");
  // Both lists and the footer should fit for the standard one-component offer.
  for (const section of [box, ...box.querySelectorAll(".review-files, .card")]) {
    check(section.scrollWidth <= section.clientWidth + 1, `horizontal clipping in ${section.className}`);
    if (innerHeight >= 600 && innerWidth >= 900) {
      check(section.scrollHeight <= section.clientHeight + 1, `clipped ${section.className} at ${innerWidth}×${innerHeight}: ${section.scrollHeight}/${section.clientHeight}`);
    }
  }
  const footer = button(".consent", "Install").getBoundingClientRect();
  check(footer.bottom <= Math.min(innerHeight, box.getBoundingClientRect().bottom), "consent buttons cut off");
  if (supported) {
    box.querySelector(".consent > label input").click();
    extra.click();
    check(button(".consent", "Install").disabled, "changed selection reused trust");
    extra.click();
  }
  box.querySelector(".consent > label input").click();
  button(".consent", "Install").click();
  await until("mod installed", () => said("Installed Soft Light 0.9.1"));
  check(!document.querySelector(".consent"), "consent stays open");
  go("installed");
  check(mod().textContent.includes("Test author") && !mod().textContent.includes("–"), `the installed mod's row: ${mod().textContent}`);
  await tell("mod on");
  await picture("native-mods");
  if (supported) {
    await until("component installed alongside", () => installed("Render Test"));
    await tell("component present");
    // Preserve the outstanding addon update for removeAndBringBack.
    await call("set_held", { id: "field-kit", held: true });
    await tell("component update");
    const { prefs } = await call("overview");
    await call("set_prefs", { prefs: { ...prefs, auto_update: true, auto_native: false } });
    byId("check").click();
    const notes = await until("native update notes", () => !byId("check").disabled && installed("Render Test")?.nextElementSibling?.querySelector("td.notes"));
    check(notes.colSpan === installed("Render Test").cells.length && notes.querySelector("strong")?.textContent === "lighting", "full-width native Markdown");
    check((await call("overview")).mods.find(m => m.project === "render-test").version === "1.0.0", "native auto-update disabled");
    await call("set_prefs", { prefs: { ...prefs, auto_update: true, auto_native: true } });
    const updated = await call("update_all", { auto: true });
    check(updated.done.includes("Render Test 1.0.1"), JSON.stringify(updated));
    await tell("component updated");
    await tell("mod on");
    await call("set_prefs", { prefs });
    await call("set_held", { id: "field-kit", held: false });
    mod().querySelector(".name").click();
    function checkComponent(status) {
      const panel = document.querySelector(".component-detail");
      check(panel.querySelector(".component-status")?.textContent === status, "component status");
      check(panel.scrollWidth <= panel.clientWidth, "component fits the page");
      for (const b of panel.querySelectorAll("button")) {
        if (!b.closest("[hidden]")) check(b.clientWidth && b.scrollHeight <= b.clientHeight, "component action fits");
      }
    }
    (await until("manage component", () => button(".components", "Disable"))).click();
    const enable = await until("re-enable component", () => button(".components", "Enable"));
    checkComponent("Disabled");
    enable.click();
    await until("component enabled", () => button(".components", "Disable"));
    checkComponent("Enabled");
    button(".components", "Remove").click();
    checkComponent("Enabled");
    button(".components", "Cancel").click();
    check(!button(".components", "Remove Render Test") && button(".components", "Remove").offsetWidth, "cancel restores actions");
    await picture("components");
    async function removeExtra() {
      button(".components", "Remove").click();
      button(".components", "Remove Render Test").click();
      await until("component removed", () => button(".components", "Add Render Test"));
      checkComponent(undefined);
      await tell("component absent");
      await tell("mod on");
    }
    await removeExtra();
    button(".components", "Add Render Test").click();
    const install = await until("extra consent", () => button(".consent", "Install"));
    check(install.disabled, "add later skipped native consent");
    const proof = document.querySelector(".consent").textContent;
    check(proof.includes("Tester/Render") && proof.includes("Original archive SHA-256") && !proof.includes("DRED, from source"), proof);
    document.querySelector(".consent input").click();
    install.click();
    await until("added separately", () => button(".components", "Disable"));
    await tell("component present");
    await removeExtra();
    byId("back").click();
  }
  await menu(mod(), "Switch off");
  await until("off", () => mod().textContent.includes("Off"));
  await tell("mod off");
  await menu(mod(), "Switch on");
  await until("main mod enabled", () => !mod().textContent.includes("Off") && said("Soft Light is on again"));
  await tell("mod on");
  await tell("withdraw");
  go("installed");
  byId("check").click();
  await until("withdrawn", () => byId("mods-count").textContent === "1" && !byId("mods-count").hidden);
  await picture("withdrawn");
  button("#withdrawn .banner", "Remove").click();
  await until("mod removed", () => !mod() && said("Removed Soft Light"));
}

// The walk has a Client64 folder but no game archive. Both entry points
// must provide the same shareable result without copying to the real clipboard.
async function checkDiagnostics(manual) {
  const box = await until("diagnostics ready", () => {
    const dialog = document.querySelector("dialog[open]");
    const copy = dialog && within(dialog, "Copy diagnostics");
    return copy && !copy.disabled && dialog;
  });
  const ok = within(box, "OK");
  check(ok && document.activeElement === ok, "diagnostics stole focus from OK");
  if (manual) check(box.getAttribute("aria-label") === "Verify installation", "wrong verification dialog");
  else check(box.getAttribute("role") === "alertdialog" && box.textContent.includes("16042") && said("16042"), "missing install failure");
  const report = box.querySelector("textarea");
  const root = byId("client-dir").textContent.replace(/[\\/]Client64$/, "");
  check(root && report?.readOnly && report.value.includes("16042") && report.value.includes("FAIL · ") && !report.value.includes(root), "invalid or private diagnostics");
  let copied;
  const previous = Object.getOwnPropertyDescriptor(navigator, "clipboard");
  try {
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: async text => { copied = text; } } });
    within(box, "Copy diagnostics").click();
    await until("copied report", () => box.textContent.includes("Diagnostics copied"));
    check(copied === report.value, "copied more than the report");
  } finally {
    if (previous) Object.defineProperty(navigator, "clipboard", previous);
    else delete navigator.clipboard;
  }
  ok.click();
  await until("diagnostics dismissed", () => !box.isConnected);
  return copied;
}

async function clientData() {
  go("browse");
  set(byId("search-kind"), "client-data", "change");
  const data = "#browse-rows tr[data-kind=client-data]";
  await until("filtered Client Data", () => browsed("Expanded Race & Class Choices") && !browsed("Treasure Ledger"));
  check(all(data).length === 1, "duplicate or missing catalogue project");
  (await until("catalogue recipe", () => button(data, "Install"))).click();
  const confirm = () => until("client consent", () => button("dialog", "Back up and install"));
  await confirm();
  const box = document.querySelector("dialog");
  check(box.textContent.includes("Client64") && box.textContent.includes("server"), "missing folder or compatibility notice");
  check(document.activeElement === button("dialog", "Cancel"), "client changes should default to Cancel");
  await picture("client-data");
  button("dialog", "Cancel").click();
  await until("cancelled client change", () => !box.isConnected && !button(data, "Install").disabled);
  check((await call("overview")).client_data.status === "absent", "cancel wrote client data");
  button(data, "Install").click();
  (await confirm()).click();
  const report = await checkDiagnostics(false);
  const failure = loadActivity().at(-1);
  const folder = byId("client-dir").textContent.replace(/[\\/]Client64$/, "");
  check(folder && failure?.text.includes("16042") && !failure.text.includes(folder), "Client Data error exposed the game folder");
  check((await call("overview")).client_data.status === "absent", "incomplete game accepted");
  document.querySelector("[data-rail=settings]").click();
  check(!byId("verify-client").hidden, "missing installation check");
  byId("verify-client").click();
  check(await checkDiagnostics(true) === report, "Settings and failure checks disagree");
  go("browse");
  set(byId("search-kind"), "", "change");
  await until("all kinds", () => browsed("Treasure Ledger"));
}

// What a check found does not outlive the addon it was found for.
async function removeAndBringBack() {
  go("installed");
  check(byId("update-count").textContent === "1", "Field Kit has no update waiting");
  installed("Field Kit").querySelector(".dots").click();
  button(".menu", "Remove").click();
  button(".menu", "Sure? Remove it").click();
  await until("removed", () => said("Removed Field Kit") && !installed("Field Kit"));
  check(byId("update-count").hidden, "an addon that is gone still has an update");
  go("browse");
  const row = await until("Field Kit in Browse", () => browsed("Field Kit"));
  check(within(row, "Install"), "Browse offers an update for an addon that is gone");
  row.querySelector(".name").click();
  (await until("Versions", () => button("#page-body .tabs", "Versions"))).click();
  within(line("#page-body", "1.0.5"), "Install").click();
  await until("the older version", () => said("Installed Field Kit 1.0.5. It stays"));
  go("installed");
  await menu(installed("Field Kit"), "Get updates again");
  await until("its update", () => byId("update-count").textContent === "1");
  const kitRow = () => installed("Field Kit");
  const time = () => kitRow().querySelector(".last-check time");
  const prior = time()?.dateTime;
  await tell("kit offline");
  byId("check").click();
  check(kitRow().cells[1].textContent === "Checking…" && byId("check").disabled, "check did not show its progress");
  await until("check failure", () => !byId("check").disabled && kitRow().cells[1].textContent === "Check failed");
  check(time()?.dateTime === prior, "failed check advanced Last checked");
  check(all("#installed-rows .last-check time").some(t => t.textContent === "Just now" && t.title), "other checks did not finish");
  await tell("kit online");
  byId("check").click();
  await until("retry after check failed", () => !byId("check").disabled && within(kitRow(),"Update"));
  await tell("break files");
  within(installed("Field Kit"), "Update").click();
  await until("single update failed", () => byId("log").firstElementChild.classList.contains("err"));
  await dismissError(document.querySelector("#log > div > span").textContent);
  byId("update-all").click();
  await until("a failed update said as one", () => [...byId("log").querySelectorAll(".err > span")].some((e) => e.textContent.startsWith("Could not update Field Kit")));
  await dismissError("Field Kit");
  check(byId("update-count").textContent === "1", "a failed update no longer waits");
  check(kitRow().cells[1].textContent.includes("Update failed") && within(kitRow(),"Retry"), "no failed action or retry");
  check(time().dateTime !== prior && time().textContent === "Just now", "missing successful check time");
  await tell("mend files");
}

// A row of cards stays where it was scrolled, whatever is drawn again.
async function shelves() {
  go("discover");
  const cards = () => document.querySelector("#discover-body .cards");
  await until("cards", () => cards()?.scrollWidth > cards()?.clientWidth);
  cards().scrollTo({ left: 150, behavior: "instant" });
  const at = cards().scrollLeft;
  check(at > 0, "the cards do not scroll");
  const rows = all("#discover-body .cards");
  check(rows.length === 2, "expected both shelves");
  const originals = rows.map((row) => row.querySelector(".tcard .tile"));
  const top = rows.map((row) => row.offsetTop);
  const next = document.querySelector(".hero [title='Next addon']");
  next.focus();
  next.click();
  check(document.activeElement === next, "lost focus on the next arrow");
  check(rows.every((row, i) => row.offsetTop === top[i]), "turning the banner moved a shelf");
  document.querySelector(".hero [title='Previous addon']").click();
  document.querySelector(".hero .mark:not(.on)").click();
  check(rows.every((r, i) => r.isConnected && r.querySelector(".tcard .tile") === originals[i]), "turning the banner rebuilt a shelf");
  await sleep(100);
  check(cards().scrollLeft === at, `the cards went from ${at} to ${cards().scrollLeft}`);
}

function checkExport() {
  const actual = loadActivity();
  const now = Date.now();
  const cutoff = now - 24 * 60 * 60 * 1000;
  const entry = (at, text) => ({ at, text, kind: "err" });
  const rows = [entry(cutoff - 1, "expired"), entry(cutoff, "boundary"), entry(cutoff + 10000, "restart")];
  for (let i = 0; i < 50; i++) rows.push(entry(now - 100 + i, "attempt " + i));
  const detail = `Client Data check: ClientData.index (12435112 bytes), stock index, actual SHA-256 ${"a".repeat(64)}, expected SHA-256 ${"b".repeat(64)}`;
  rows.push(entry(now, "See Activity for details.\n" + detail));
  const report = activityText(rows, now);
  check(!report.includes("expired") && report.includes("boundary"), "24-hour cutoff");
  check(report.includes("[ERROR] attempt 0") && report.includes("attempt 49"), "log truncated at screen limit");
  try {
    saveActivity(rows);
    const restored = loadActivity();
    check(restored.at(-1)?.text.endsWith(detail) && activityText(restored, now).includes("\n    " + detail), "lost Client Data checksums");
    check(!restored.some((r) => r.text === "expired") && restored.some((r) => r.text === "restart"), "activity across launches");
  } finally {
    saveActivity(actual);
  }
}

async function settings() {
  check(!document.querySelector(".title #back"), "stray back arrow in the title bar");
  const flag = document.querySelector(".title .beta-flag");
  check(flag?.textContent === "BETA" && flag.getBoundingClientRect().left > document.querySelector(".logo").getBoundingClientRect().right, "missing beta flag beside the logo");
  document.querySelector("[data-rail=activity]").click();
  check(document.querySelector("#view-activity h1")?.textContent === "Activity", "missing Activity heading");
  const entries = all("#log > div");
  check(getComputedStyle(entries[0].firstChild).borderBottomWidth === "0px", "activity row dividers");
  check(entries.length && entries.every((e) => e.firstChild.matches("time") && Date.parse(e.firstChild.dateTime) && e.firstChild.textContent), "activity timestamps");
  check(button("#view-activity", "Export log"), "missing Activity export");
  checkExport();
  await picture("activity");
  const toggles = () => all("#prefs-updates .toggle");
  document.querySelector("[data-rail=settings]").click();
  check(document.querySelector("#view-settings h1")?.textContent === "Settings", "missing Settings heading");
  check(!(await call("overview")).sync_connected && !byId("sync-pair").hidden && byId("sync-now").hidden, "addon sync must be opt-in");
  const code = byId("sync-code");
  code.value = "invalid";
  byId("sync-pair").requestSubmit();
  await dismissError("pairing code");
  check(!code.value && !(await call("overview")).sync_connected, "failed pairing must clear the code without connecting");
  const tray = () => document.querySelector("#prefs-window .toggle");
  check(!tray().checked, "minimize to tray must start off");
  tray().click();
  await until("tray enabled", () => !byId("view-settings").inert && tray().checked);
  check((await call("overview")).prefs.minimize_to_tray, "tray preference was not saved");
  tray().click();
  await until("tray disabled", () => !byId("view-settings").inert && !tray().checked);
  check(toggles()[1].disabled, "mods can update on their own while addons do not");
  toggles()[0].click();
  await until("saved", () => toggles()[0].checked && !toggles()[1].disabled && said("Settings saved"));
  go("installed");
  const kitRow = () => installed("Field Kit");
  const time = () => kitRow().querySelector(".last-check time");
  const prior = time()?.dateTime;
  await tell("kit offline");
  byId("check").click();
  check(kitRow().cells[1].textContent === "Checking…" && byId("check").disabled, "check did not show its progress");
  await until("check failure", () => !byId("check").disabled && kitRow().cells[1].textContent === "Check failed");
  check(time()?.dateTime === prior, "failed check advanced Last checked");
  check(all("#installed-rows .last-check time").some(t => t.textContent === "Just now" && t.title), "other checks did not finish");
  await tell("kit online");
  await tell("break files");
  const failures = () => all("#log .err").filter((e) => e.textContent.includes("Could not update Field Kit")).length;
  const old = failures();
  byId("check").click();
  await until("automatic failure logged", () => failures() > old && !byId("check").disabled);
  check(activityText(loadActivity(), Date.now()).includes("[ERROR] Could not update Field Kit"), "missing failed update in export");
  check(!document.querySelector("dialog[open]") && !byId("update-count").hidden, "automatic error interrupted play or discarded the update");
  check(kitRow().cells[1].textContent.includes("Update failed") && within(kitRow(),"Retry"), "no failed action or retry");
  check(time().dateTime !== prior && time().textContent === "Just now", "missing successful check time");
  await tell("mend files");
  byId("check").click();
  await until("updated on its own", () => said("Updated on its own: ") && byId("update-count").hidden && !byId("check").disabled);
  check(kitRow().cells[1].textContent === "Updated", "missing automatic success");
  check(Date.parse(time().dateTime) === JSON.parse(localStorage.getItem("addon-checks"))["field-kit"].time, "last check did not persist");
  await picture("checked-addons");
  document.querySelector("[data-rail=settings]").click();
  await picture("settings");
  byId("licences").click();
  await until("licences", () => !byId("view-licences").hidden && byId("licence-text").textContent.includes("Microsoft Corporation"));
  await picture("licences");
}

async function plugins() {
  const rail = () => document.querySelector("[data-plugin=bezgelor-server]");
  check(!rail(), "plugin enabled on a clean profile");
  document.querySelector("[data-rail=settings]").click();
  button("#plugin-options", "Browse DRED Plugins").click();
  const listing = () => browsed("Bezgelor Server");
  await until("plugin filter", () => listing() && !browsed("Treasure Ledger"));
  const hasNexus = !!browsed("NexusForever Server");
  const request = () => within(listing(), "Install beta").click();
  request();
  (await until("permission review", () => button("dialog", "Cancel"))).click();
  check(!rail() && !(await call("overview")).plugins.length, "Cancel activated a plugin");
  await until("review closed", () => !document.querySelector("dialog"));
  request();
  (await until("plugin consent", () => button("dialog", "Install and enable"))).click();
  const view = text => button("#view-plugin", text);
  const launch = async () => {
    const tab = document.querySelector(".rail .ri.on");
    check(tab?.dataset.plugin && tab.getBoundingClientRect().right === document.querySelector(".main").getBoundingClientRect().left,
      "selected plugin tab detached from content");
    (await until("launch available", () => view("Launch WildStar") && !view("Launch WildStar").disabled && view("Launch WildStar"))).click();
    await until("local game launch", () => byId("view-plugin").textContent.includes("play acknowledged"));
  };
  await until("plugin installed", () => rail() && view("Overview"));
  await until("package icon", () => rail()?.querySelector("img")?.naturalWidth > 0);
  view("Handbook").click();
  check(byId("view-plugin").textContent.includes("A page supplied by the package."), "signed screen missing");
  check(await call("local_action", {project:"other-plugin",action:{op:"status"}}).then(() => false, () => true), "another project could use this service");
  check(view("Developer"), "Developer tab missing on first install");
  const denied = () => call("local_action", { project:"bezgelor-server", action: {op:"create_test"} }).then(() => false, () => true);
  view("Developer").click();
  check(view("Create test world").disabled && await denied(), "opening Developer activated test tools");
  view("Overview").click();
  const runtime = (await call("overview")).runtimes["bezgelor-server"].offered;
  check(runtime, "signed test runtime is missing");
  if (runtime) {
    view("Get server helper").click();
    (await until("confirm helper", () => button("dialog","Install helper"))).click();
    await until("verified installation", () => view("Check status"));
  }
  if (runtime) {
    view("Check status").click();
    (await until("verified helper", () => view("Start server"))).click();
    await until("running world", () => view("Stop server"));
    await launch();
    view("Stop server").click();
    (await until("stop confirmation", () => button("dialog", "Stop server"))).click();
    await until("stopped world", () => view("Start server"));
    check(!view("Launch WildStar"), "launch offered while stopped");
    await tell("new server");
    byId("check").click();
    (await until("server update discovered", () => view("Update server"))).click();
    (await until("decline upgrade", () => button("dialog","Cancel"))).click();
    await until("cancelled", () => !document.querySelector("dialog"));
    check((await call("local_action",{project:"bezgelor-server",action:{op:"status"}})).status.version === "1.2.9", "cancel changed servers");
    view("Update server").click();
    (await until("reviewed server update", () => button("dialog","Back up and update"))).click();
    await until("activated", () => !view("Update server") && view("Check status"));
    view("Check status").click();
    await until("updated server", () => view("Start server") && byId("view-plugin").textContent.includes("1.2.10"));
  }
  view("Settings").click();
  check(!document.querySelector("#view-plugin .toggle"), "developer switch still present");
  (await until("developer tab", () => view("Developer"))).click();
  const badge = document.querySelector(".plugin-heading .chip").getBoundingClientRect();
  const version = document.querySelector(".plugin-heading small").getBoundingClientRect();
  check(version.left - badge.right >= 8, "plugin badge touches version");
  await picture("plugin-developer");
  if (runtime) {
    view("Check status").click();
    await until("test tools", () => !view("Create test world").disabled);
    const run = async (name, op) => {
      view(name).click();
      await until(name, () => byId("view-plugin").textContent.includes(op + " acknowledged"));
    };
    view("Create test world").click();
    (await until("cancel test creation", () => button("dialog", "Cancel"))).click();
    await until("cancelled test", () => !document.querySelector("dialog"));
    check(!byId("view-plugin").textContent.includes("create_test acknowledged"), "created a test world after cancel");
    view("Create test world").click();
    (await until("confirm test creation", () => button("dialog", "Create test world"))).click();
    await until("test world created", () => byId("view-plugin").textContent.includes("create_test acknowledged"));
    await run("Create all 12", "seed");
    await run("Preview scenario", "preview");
    check(view("Apply preview"), "no scenario confirmation");
    await run("Save snapshot", "snapshot");
    await run("Compare builds", "compare");
    await run("Check local services", "smoke");
    await run("Preview report", "report");
    const report = byId("view-plugin").querySelector("pre").textContent;
    check(report.includes("Blocked") && !report.includes("private"), "unsafe or misleading test report");
  }
  document.querySelector("[data-rail=settings]").click();
  if (hasNexus) {
    button("#plugin-options", "Browse DRED Plugins").click();
    const entry = await until("NexusForever listing", () => browsed("NexusForever Server"));
    within(entry, "Install beta").click();
    (await until("NexusForever consent", () => button("dialog", "Install and enable"))).click();
    (await until("separate server installation", () => view("Get NexusForever"))).click();
    (await until("confirm NexusForever", () => button("dialog","Install helper"))).click();
    (await until("NexusForever installed", () => view("Check status"))).click();
    await until("NexusForever ready", () => view("Start server"));
    check(!view("Developer"), "NexusForever inherited developer controls");
    view("Back up now").click();
    (await until("NexusForever backup listed", () => view("Restore"))).click();
    (await until("cancel restore", () => button("dialog", "Cancel"))).click();
    await until("cancelled restore", () => !document.querySelector("dialog"));
    check(!byId("view-plugin").textContent.includes("restore acknowledged"), "restored despite cancellation");
    view("Restore").click();
    (await until("confirm restore", () => button("dialog", "Restore"))).click();
    await until("NexusForever safety copy", () => byId("view-plugin").textContent.includes("restore acknowledged")
      && byId("view-plugin").querySelectorAll("time").length === 2);
    const nf = op => call("local_action", {project:"nexus-forever",action:{op}});
    check(await nf("create_test").then(() => false, () => true), "NexusForever acquired developer access");
    check(await nf("play").then(() => false, () => true), "launched for a stopped server");
    view("Start server").click();
    await until("running NexusForever", () => view("Stop server"));
    await launch();
    check((await nf("status")).status.version === "1.2.9", "wrong NexusForever release");
    const bez = await call("local_action", {project:"bezgelor-server",action:{op:"status"}});
    check(bez.status.version === "1.2.10" && bez.status.stage === "stopped", "server state leaked");
    await nf("stop");
    view("Settings").click();
    view("Remove").click();
    (await until("remove NexusForever", () => button("dialog","Remove"))).click();
    await until("only Bezgelor remains", () => rail() && !document.querySelector("[data-plugin=nexus-forever]"));
    document.querySelector("[data-rail=settings]").click();
  }
  button("#plugin-options","Browse DRED Plugins").click();
  const demo = await until("third server listed", () => browsed("Demo Server"));
  within(demo, "Install beta").click();
  (await until("demo consent", () => button("dialog","Install and enable"))).click();
  (await until("demo feed", () => view("Get Demo"))).click();
  (await until("demo helper", () => button("dialog","Install helper"))).click();
  (await until("demo installed", () => view("Check status"))).click();
  (await until("demo ready", () => view("Start server"))).click();
  await until("demo running", () => view("Stop server"));
  await launch();
  const action = (project,op) => call("local_action",{project,action:{op}});
  check((await action("demo-world","status")).status.version === "1.2.9","wrong demo runtime");
  check((await action("bezgelor-server","status")).status.version === "1.2.10","wrong original runtime");
  check(await action("demo-world","create_test").then(() => false, () => true),"undeclared developer action");
  await action("demo-world","stop");
  await tell("new demo");
  byId("check").click();
  (await until("demo update discovered", () => view("Update server"))).click();
  const approveDemo = await until("review demo update", () => button("dialog","Back up and update"));
  check(approveDemo.closest("dialog").textContent.includes("Demo Server"),"wrong server named in review");
  approveDemo.click();
  await until("demo update applied", () => !view("Update server") && view("Check status"));
  check((await action("demo-world","status")).status.version === "1.2.10","demo update failed");
  view("Settings").click();
  view("Remove").click();
  (await until("remove demo", () => button("dialog","Remove"))).click();
  await until("demo removed", () => rail() && !document.querySelector("[data-plugin=demo-world]"));
  document.querySelector("[data-rail=settings]").click();
  check(!document.querySelector("#plugin-options .toggle"), "unexpected global developer switch");
  button("#plugin-options","Disable").click();
  await until("rail removed", () => !rail());
  check(await denied(), "disabled plugin retained developer access");
  button("#plugin-options","Enable").click();
  await until("rail restored", rail);
  button("#plugin-options","Remove").click();
  (await until("remove confirmation", () => button("dialog","Remove"))).click();
  await until("plugin removed", () => !rail() && !button("#plugin-options", "Remove"));
}

async function returning() {
  await until("startup checks", () => installed("Field Kit")?.cells[1].textContent === "Updated" && !byId("check").disabled);
  check(!byId("view-installed").hidden, "normal startup did not open My Addons");
  check(installed("Field Kit").textContent.includes("1.1.0") && byId("check-result").textContent.includes("1 updated"), "no visible update result on startup");
  await picture("startup-update");
}

try {
  const initial = await call("overview");
  const fresh = !initial.installed.length;
  for (const step of fresh ? [firstStart] : initial.prefs.auto_update ? [returning] : [link, discover, browse, install, mine, foundInPlace, secondLink, sortAndUpdate, nativeMod, clientData, removeAndBringBack, shelves, settings, plugins]) {
    await step();
    await tell(`passed ${step.name}`);
  }
  await tell("done");
} catch (e) {
  await tell(`failed ${e.message}`);
}
