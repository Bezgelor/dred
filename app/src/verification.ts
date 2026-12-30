// Only the read-only report from the core is copied. Error text, Activity
// and the user's folder are never appended to the clipboard.
import { button, call, el, log } from "./main.js";

interface Verification { ok: boolean; text: string }

export async function addDiagnostics(box: HTMLDialogElement, actions: HTMLElement, client: string, manual: boolean): Promise<void> {
  const status = el("p", "note", "Checking WildStar’s Client Data files…");
  status.setAttribute("role", "status");
  box.insertBefore(status, actions);
  const copy = button("Copy diagnostics", "btn ghost", async () => {
    try {
      await navigator.clipboard.writeText(report.value);
      status.textContent = "Diagnostics copied. Paste them into your support thread.";
    } catch {
      // Some WebKit builds cannot grant clipboard access to a custom protocol.
      details.open = true;
      report.focus();
      report.select();
      status.textContent = "The report is selected. Use your keyboard’s copy shortcut to copy it.";
      try {
        if (document.execCommand("copy")) status.textContent = "Diagnostics copied. Paste them into your support thread.";
      } catch { /* Leave the report selected for manual copying. */ }
    }
  });
  copy.disabled = true;
  actions.prepend(copy);
  const details = el("details", "diagnostics", el("summary", "", "View diagnostics")) as HTMLDetailsElement;
  const report = el("textarea") as HTMLTextAreaElement;
  report.setAttribute("aria-label", "Client Data diagnostics");
  report.readOnly = true;
  report.rows = 9;
  report.spellcheck = false;
  details.append(report);
  let result: Verification;
  try {
    result = await call<Verification>("verify_installation", { expectedClient: client });
  } catch {
    copy.remove();
    status.textContent = "Couldn’t run the check. Confirm the game folder in Settings and try again.";
    log(status.textContent, "err");
    return;
  }
  const finding = result.text.split("\n").at(-1) ?? "";
  const summary = result.ok ? "Client Data checks passed." : "Client Data check failed. " + finding.replace(/^FAIL · /, "");
  if (manual) log(summary, result.ok ? "ok" : "err");
  if (!box.open) return;
  report.value = result.text;
  if (manual) {
    box.insertBefore(el("p", result.ok ? "note" : "banner", summary.split(", actual SHA-")[0]), status);
  }
  status.textContent = "This check only reads Client Data files. The report leaves out personal paths. Nothing is sent automatically.";
  box.insertBefore(details, actions);
  copy.disabled = false;
}

export async function verify(client: string): Promise<void> {
  const box = el("dialog", "consent") as HTMLDialogElement;
  box.setAttribute("aria-label", "Verify installation");
  const ok = button("OK", "btn", async () => box.close());
  ok.autofocus = true;
  const actions = el("div", "line end", ok);
  box.append(el("div", "nm big", "Verify installation"), actions);
  box.addEventListener("close", () => box.remove());
  document.body.append(box);
  box.showModal();
  await addDiagnostics(box, actions, client, true);
}
