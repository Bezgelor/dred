// Local Server contributes a typed service, with a separate disposable world for contributors.
import { el, button, chip, call, log, size, state, refresh as refreshApp, show, type Child } from "./main.js";
import { consent, type Manifest } from "./plugins.js";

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
let active = "";
export function resetLocal(): void {
  personal = test = undefined;
  active = report = "";
  fields.clear();
}

const numberField = (label: string, value: number, set: (n: number) => void, min = 0, max = 4294967295) => {
  const input = el("input") as HTMLInputElement;
  input.type = "number";
  input.min = String(min);
  input.max = String(max);
  input.value = String(value);
  input.oninput = () => set(input.valueAsNumber);
  return el("label", "", label, input);
};

export interface View {
  id: string; label: string; scope: "personal" | "test"; body: Control[];
}
interface Control {
  type: string; label: string; button: string; op: string; when: string; key: string;
  min?: number; max?: number; limit?: number; primary: boolean; all: boolean;
  confirm: string; options: string[]; children: Control[];
}

const fields = new Map<string,number>();
const note = (s: string) => el("p", "note text", s);
const line = (...children: Child[]) => el("div", "line", ...children);

// Layout, text and action placement come from the verified package. Never
// interpret markup or pass an arbitrary command name to the native bridge.
export function pluginView(m: Manifest, view: View, render: () => void): HTMLElement {
  const project = m.project;
  const runtime = state.runtimes[project];
  if (active !== project) resetLocal();
  active = project;
  const dev = view.scope === "test";
  const status = dev ? test : personal;
  const box = el("div", "local");
  const supports = (op: string) => !!status?.capabilities.includes(op);
  const matches = (key: string) => {
    switch (key) {
      case "ready": return !!runtime?.ready;
      case "missing": return !runtime?.ready;
      case "unchecked": return !status;
      case "offered": return !!runtime?.offered;
      case "unavailable": return !runtime?.offered;
      case "digest": return !!status?.digest;
      case "points": return !!status?.points.length;
      case "previewReady": return status?.preview != null;
      case "reportReady": return !!report;
      default: return supports(key);
    }
  };
  const value = (key: string) => fields.get(key) ?? 0;
  const args = (c: Control, point?: number) => {
    switch (c.op) {
      case "seed": return {pair:c.all ? null : value("pair")};
      case "preview": return {pair:value("pair"), level:value("level"), equipment:value("equipment"),
        location:value("location"), quest:value("quest"), stage:value("stage")};
      case "apply": return {id:status?.preview};
      case "restore": case "reset": case "compare": return {id:point};
      case "field_kit": return {id:value("case")};
      case "run_build": return {digest:status?.digest};
      default: return {};
    }
  };
  async function send(c: Control, point?: number): Promise<void> {
    if (working || !box.isConnected) return;
    const op = c.op;
    switch (op) {
      case "show_account": await call("show_account", {project}); return;
      case "settings": show("settings"); return;
      case "install_runtime": return installHelper(m);
      case "check_updates": await checkServer(m, true); await refreshApp(); return;
      case "export_report": await call("export_report", {project}); return;
    }
    const detail = op === "apply" ? status?.message : op === "run_build" ? status?.digest : "";
    if (c.confirm && !await consent(c.label + "?", c.label, c.confirm, detail)) return;
    if (!box.isConnected || working) return;
    working = true;
    try {
      const reply = await call<Reply>("local_action", {project, action:{op, ...args(c, point)}});
      if (!box.isConnected && active !== project) return;
      if (dev) { test = reply.status; report = reply.report ?? ""; }
      else personal = reply.status;
      log(m.name + " · " + (c.button || c.label) + " · " + reply.status.stage, "ok");
    } catch (error) {
      if (dev) test = undefined;
      else personal = undefined;
      throw error;
    } finally {
      working = false;
      render();
    }
  }
  function draw(c: Control, point?: number): Child {
    if (c.when && !c.when.split("|").some(matches)) return null;
    const kids = () => c.children.map(child => draw(child, point));
    switch (c.type) {
      case "panel": return el("section", "card local-card", el("h2", "", c.label), ...kids());
      case "text": return note(c.label);
      case "client": return note(state.client_dir ?? c.label);
      case "row": return line(...kids());
      case "fields": return el("div", "scenario", ...kids());
      case "button": {
        const b = button(c.label, c.primary ? "btn" : "btn ghost", () => send(c,point));
        b.disabled = working || (!["status","test_status","settings","show_account","install_runtime","check_updates","export_report"].includes(c.op) && !supports(c.op));
        if (b.disabled) b.title = "Unavailable in the current state";
        return b;
      }
      case "status": {
        const refresh = button(c.button, "btn ghost", () => send(c));
        refresh.disabled = working;
        if (status && ["busy", "starting", "stopping"].includes(status.stage)) {
          setTimeout(() => {
            if (box.isConnected && !box.closest("[hidden]") && !working) refresh.click();
          }, 2000);
        }
        return el("div", "", line(chip(status?.stage ?? "Not checked", status?.stage === "running" ? "t-ok" : ""),
          status && m.name + " " + status.version, el("span","grow"), refresh),
          note(status?.message || c.label),
          status && line(status.players !== null && status.players + " online", status.uptime !== null && status.uptime + " seconds up",
            status.memory !== null && size(status.memory) + " memory"));
      }
      case "events": return status?.events.length ? el("div", "", ...status.events.slice(-(c.limit || status.events.length)).map(note)) : note(c.label);
      case "points": return status?.points.length ? el("div", "", ...status.points.map(p => line(
        el("time", "", new Date(p.time * 1000).toLocaleString()), p.size > 0 && size(p.size), el("span","grow"),
        ...c.children.map(child => draw(child,p.id))))) : c.label && note(c.label);
      case "digest": return status?.digest && note(c.label + " · " + status.digest);
      case "select": {
        const select = el("select") as HTMLSelectElement;
        c.options.forEach((name,i) => select.add(new Option(name,String(i),false,i===value(c.key))));
        select.setAttribute("aria-label",c.label);
        select.onchange = () => { fields.set(c.key,Number(select.value)); };
        return select;
      }
      case "number":
        if (!fields.has(c.key)) fields.set(c.key,c.min ?? 0);
        return numberField(c.label,value(c.key),n => fields.set(c.key,n),c.min ?? 0,c.max ?? 4294967295);
      case "results": return el("div","", ...(status?.results ?? []).map(r =>
        line(r.step, chip(r.outcome, r.outcome === "pass" ? "t-ok" : "t-warn"), r.ms + " ms")));
      case "report": return report && el("pre","text",report);
      default: return null;
    }
  }
  for (const control of view.body) {
    const item = draw(control);
    if (item) box.append(item);
  }
  return box;
}

async function installHelper({project, name}: Manifest): Promise<void> {
  const reviewed = await call<{version:string; target:string; helper_size:number}>("runtime_offer", {project});
  if (!await consent(`${name} helper ${reviewed.version}`, "Install helper",
      note(`${reviewed.target} · ${size(reviewed.helper_size)} · Signed server package`),
      "This program manages local worlds with your account’s rights. After installation, use Check status to prepare your world from the game files.")) return;
  await call("install_runtime", {project,reviewed});
  log(`Installed ${name} helper ${reviewed.version}.`, "ok");
  await refreshApp();
}

interface Upgrade { current: string; package: { version: string; helper_size: number } }
const updates = new Map<string, Upgrade>();
export const forgetUpdate = (project: string) => updates.delete(project);
export const hasUpdate = (m: Manifest) => updates.has(m.project);
export function canUpdate(m: Manifest): boolean {
  const r = state.runtimes[m.project];
  const offers = (c: Control): boolean => c.op === "check_updates" || c.children.some(offers);
  return !!r?.ready && r.offered && m.views.some(v => v.body.some(offers));
}

export async function checkServer(m: Manifest, manual = false): Promise<void> {
  const project = m.project;
  try {
    const offer = await call<Upgrade | null>("check_server_update", {project});
    if (!state.plugins.some(p => p.enabled && p.manifest.project === project && p.manifest.version === m.version)) return;
    if (offer) updates.set(project, offer);
    else {
      forgetUpdate(project);
      if (manual) log(m.name + " is up to date.", "ok");
    }
  } catch (e) {
    if (manual) throw e;
    log("Could not check " + m.name + " for updates. " + String(e), "err");
  }
}

export function serverNotice(m: Manifest): HTMLElement | null {
  const offer = updates.get(m.project);
  if (!offer) return null;
  const {current, package: next} = offer;
  return el("div", "line", chip("Server update", "t-ok"),
    el("span", "", `${m.name} ${current} → ${next.version}`), el("span", "grow"),
    button("Update server", "btn", () => updateServer(m)));
}

export async function updateServer(m: Manifest): Promise<void> {
  const project = m.project;
  const reviewed = updates.get(project);
  if (!reviewed) return;
  const next = reviewed.package;
  if (!await consent("Update " + m.name + " to " + next.version + "?", "Back up and update",
    note(`Installed ${reviewed.current} · Signed download · ${size(next.helper_size)}`),
    "Stop your server and any test world first. DRED will update a copy of your world and keep the previous server and saves. Make sure you have room for both copies.",
    "If preparation fails, the current version stays selected.")) return;
  if (updates.get(project) !== reviewed) return;
  log("Preparing a copy of your local world for version " + next.version + "…");
  await call("update_server", {project,reviewed});
  forgetUpdate(project);
  if (active === project) resetLocal();
  log("Updated " + m.name + " to " + next.version + ". The previous world is saved.", "ok");
  await refreshApp();
}
