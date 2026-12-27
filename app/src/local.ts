// Local Server contributes a typed service, with a separate disposable world for contributors.
import { el, button, chip, call, log, size, state, refresh as refreshApp, show, type Child } from "./main.js";
import { consent } from "./plugins.js";

interface Status {
  stage: string; version: string; message: string; players: number | null;
  uptime: number | null; memory: number | null; capabilities: string[];
  points: {id: number; time: number; size: number}[]; events: string[];
  digest: string | null; preview: number | null;
  results: {step: string; outcome: string; ms: number}[];
}
interface Reply { status: Status; report: string | null }
let personal: Status | undefined;
let test: Status | undefined;
let report = "";
let working = false;
let scenario = { pair: 0, level: 1, equipment: 0, location: 0, quest: 0, stage: 0 };

export function resetLocal(): void {
  personal = test = undefined;
  report = "";
}

const pairs = ["Exile", "Dominion"].flatMap(f => ["Warrior", "Engineer", "Esper", "Medic", "Stalker", "Spellslinger"].map(c => f + " " + c));
const section = (label: string, ...body: Child[]) => el("section", "card local-card", el("h2", "", label), ...body);
const line = (...children: Child[]) => el("div", "line", ...children);
const note = (s: string) => el("p", "note text", s);
const numberField = (label: string, value: number, set: (n: number) => void, min = 0, max = 4294967295) => {
  const input = el("input") as HTMLInputElement;
  input.type = "number";
  input.min = String(min);
  input.max = String(max);
  input.value = String(value);
  input.oninput = () => set(input.valueAsNumber);
  return el("label", "", label, input);
};

export function localView(tab: string, render: () => void): HTMLElement {
  const dev = tab === "developer";
  const status = dev ? test : personal;
  const box = el("div", "local");
  const supports = (op: string) => !!status?.capabilities.includes(op);
  async function send(op: string, args: Record<string, unknown> = {}): Promise<void> {
    if (working) return;
    working = true;
    try {
      const reply = await call<Reply>("local_action", { action: {op, ...args} });
      if (dev) { test = reply.status; report = reply.report ?? ""; }
      else personal = reply.status;
      log(`Bezgelor Server · ${op.replaceAll("_", " ")} · ${reply.status.stage}`, "ok");
    } catch (error) {
      // A failed poll must not keep the old busy state on a two-second timer.
      if (dev) test = undefined;
      else personal = undefined;
      throw error;
    } finally {
      working = false;
      render();
    }
  }
  const act = (label: string, op: string, args: () => Record<string, unknown> = () => ({}), ask = "", primary = false) => {
    const b = button(label, primary ? "btn" : "btn ghost", async () => {
      if (ask && !await consent(label + "?", label, ask)) return;
      await send(op, args());
    });
    b.disabled = working || (!["status","test_status"].includes(op) && !supports(op));
    if (b.disabled) b.title = "Unavailable in the current server state";
    return b;
  };
  const refresh = act("Check status", dev ? "test_status" : "status");
  const heading = dev ? "Disposable test world" : "Personal world";
  if (status && ["busy", "starting", "stopping"].includes(status.stage)) {
    setTimeout(() => {
      if (box.isConnected && !box.closest("[hidden]") && !working) refresh.click();
    }, 2000);
  }
  if (tab === "settings" && state.runtime_ready) {
    box.append(section("Server files", note("Connections are limited to this computer. Your personal world and backups are separate from the runtime."),
      note(state.client_dir ?? "Choose the WildStar client folder in Settings."),
      line(refresh, state.runtime_offered && button("Check for server updates", "btn ghost", async () => {
        await checkServer(true);
        await refreshApp();
      }),
      supports("uninstall") && act("Remove runtime", "uninstall", undefined, "Remove the server software and keep saved worlds and backups?"))));
    return box;
  }
  if (!state.runtime_ready) {
    box.append(section(heading, chip("Package required", "t-warn"),
      note("Bezgelor Server needs the signed Bezgelor package for this computer and a copy of WildStar build 16042. No server has started."),
      note(state.client_dir ?? "Select your game client in Settings before setup."),
      line(!dev && state.runtime_offered && button("Get server helper", "btn", installHelper), button("Open Settings", "btn ghost", async () => show("settings")))));
    if (!dev) return box;
  } else {
    box.append(section(heading, line(chip(status?.stage ?? "Not checked", status?.stage === "running" ? "t-ok" : ""),
      status && "Bezgelor " + status.version, el("span", "grow"), refresh),
      note(status?.message ?? "Check status to contact the signed helper. This won’t start a world."),
      status && line(status.players !== null && `${status.players} online`, status.uptime !== null && `${status.uptime} seconds up`,
        status.memory !== null && size(status.memory) + " memory")));
  }
  const points = (status?.points ?? []).map(p => line(
    el("time", "", new Date(p.time * 1000).toLocaleString()), p.size > 0 && size(p.size), el("span","grow"),
    dev && supports("compare") && act("Compare builds", "compare", () => ({id:p.id})),
    act(dev ? "Reset to snapshot" : "Restore", dev ? "reset" : "restore", () => ({id:p.id}),
      dev ? "Replace the disposable world with this snapshot?" : "Back up the current world and restore this copy?")));
  if (tab === "backups") box.append(section("World backups", act("Back up now", "backup"), ...points,
    !points.length && note("Check status to see available backups.")));
  if (tab === "logs") box.append(section("Local activity", act("Refresh logs", "logs"), ...(status?.events ?? []).map(note)));
  if (tab === "overview") {
    box.append(section("Local play", note(state.client_dir ?? "Choose the WildStar client folder in Settings."),
      line(supports("setup") && act("Install local server", "setup", undefined, "Prepare local server data from your game files? The helper runs with your account’s rights.", true),
        supports("create_account") && act("Create local account", "create_account", undefined,
          "Open the private setup page for this world? Use a new password. Characters and logins on public servers are separate."),
        supports("start") && act("Start server", "start", undefined, "", true),
        supports("stop") && act("Stop server", "stop", undefined, "Save the world and disconnect any players?"),
        act("Play", "play"), act("Admin portal", "portal"), act("Back up now", "backup"))),
      section("Recent activity", ...(status?.events ?? []).slice(-5).map(note),
        !status?.events.length && note("No recent events.")));
  }
  if (!dev) return box;
  box.append(section("Test workspace",
    note("Start with Check status. Your test world uses its own characters, database and login. Only one world can run at a time."),
    line((!status || supports("create_test")) && act("Create test world", "create_test", undefined,
        "Prepare a separate database and extract data from your selected WildStar client? This can take several minutes.", true),
      supports("test_account") && act("Create test login", "test_account", undefined, "Open the private sign-up page for the test world?"),
      supports("start_test") && act("Start test world", "start_test", undefined, "", true),
      supports("play_test") && act("Play in test world", "play_test"),
      supports("end_test") && act("Stop test", "end_test", undefined, "Save and disconnect the test world?"))));
  if (!status) return box;
  const pair = el("select") as HTMLSelectElement;
  pairs.forEach((name, i) => pair.add(new Option(name, String(i), false, i === scenario.pair)));
  pair.onchange = () => { scenario.pair = Number(pair.value); };
  const digest = status?.digest;
  const preview = status?.preview;
  let caseId = 1;
  if (supports("inspect_build") || digest) box.append(section("Custom builds", act("Select my build", "inspect_build"),
      digest && note("Build SHA-256 · " + digest),
      digest && act("Run my build", "run_build", () => ({digest}), "This build can run code with your account’s rights. Run only a build you trust. SHA-256 " + digest)));
  if (supports("seed") || supports("preview")) box.append(section("Test characters & scenario", line(pair, act("Create character", "seed", () => ({pair:scenario.pair})),
      act("Create all 12", "seed", () => ({pair:null}))),
      el("div", "scenario", numberField("Level", scenario.level, n => scenario.level = n, 1, 50),
        ...(["equipment","location","quest","stage"] as const).map(k => numberField(k === "stage" ? "Quest stage" : k + " ID", scenario[k], n => scenario[k] = n))),
      line(act("Preview scenario", "preview", () => ({...scenario})),
        preview != null && act("Apply preview", "apply", () => ({id:preview}), status!.message))));
  if (supports("snapshot") || points.length) box.append(section("Snapshots", act("Save snapshot", "snapshot"), ...points));
  if (supports("smoke") || supports("report") || supports("field_kit")) box.append(section("Server checks", line(act("Check local services", "smoke"), supports("cancel") && act("Cancel checks", "cancel")),
      supports("field_kit") && (state.installed.some(p => p.project === "bezgelor-field-kit") ?
        line(numberField("Case ID", caseId, n => caseId = n, 1), act("Open Field Kit case", "field_kit", () => ({id:caseId}))) :
        note("Install Bezgelor Field Kit to run in-game test cases. Headless checks work independently.")),
      ...(status?.results ?? []).map(r => line(r.step, chip(r.outcome, r.outcome === "pass" ? "t-ok" : "t-warn"), `${r.ms} ms`)),
      act("Preview report", "report"), report && el("pre", "text", report), report && button("Save report", "btn", async () => {
        await call("export_report");
      })));
  return box;
}

async function installHelper(): Promise<void> {
  const reviewed = await call<{version:string; target:string; helper_size:number}>("runtime_offer");
  if (!await consent(`Bezgelor helper ${reviewed.version}`, "Install helper",
      note(`${reviewed.target} · ${size(reviewed.helper_size)} · Signed by Bezgelor`),
      "This program manages local worlds with your account’s rights. The server and game data are installed separately.")) return;
  await call("install_runtime", {reviewed});
  log(`Installed the Bezgelor helper ${reviewed.version}.`, "ok");
  await refreshApp();
}

interface Upgrade { current: string; package: { version: string; helper_size: number } }
export let serverUpdate: Upgrade | null = null;

export async function checkServer(manual = false): Promise<void> {
  try {
    serverUpdate = await call<Upgrade | null>("check_server_update");
    if (manual && !serverUpdate) log("Your local server is up to date.", "ok");
  } catch (e) {
    if (manual) throw e;
    log("Could not check for server updates. " + String(e), "err");
  }
}

export function serverNotice(): HTMLElement | null {
  if (!serverUpdate) return null;
  const {current, package: next} = serverUpdate;
  return el("div", "line", chip("Server update", "t-ok"),
    el("span", "", `Bezgelor ${current} → ${next.version}`), el("span", "grow"),
    button("Update server", "btn", updateServer));
}

export async function updateServer(): Promise<void> {
  const reviewed = serverUpdate;
  if (!reviewed) return;
  const next = reviewed.package;
  if (!await consent("Update Bezgelor to " + next.version + "?", "Back up and update",
    note(`Installed ${reviewed.current} · Signed download · ${size(next.helper_size)}`),
    "Stop your server and any test world first. DRED will update a copy of your world and keep the previous server and saves. Make sure you have room for both copies.",
    "If preparation fails, the current version stays selected.")) return;
  log("Preparing a copy of your local world for Bezgelor " + next.version + "…");
  await call("update_server", {reviewed});
  serverUpdate = null;
  resetLocal();
  log("Updated Bezgelor to " + next.version + ". The previous world is saved.", "ok");
  await refreshApp();
}
