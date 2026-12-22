// Keep a rolling day across launches, independently of the short list on screen.
export type Entry = { at: number; kind: "" | "ok" | "err"; text: string };
const day = 24 * 60 * 60 * 1000;
const key = "activity-v1";

export function recentEntries(entries: Entry[], now: number): Entry[] {
  return entries.filter((e) => e && Number.isFinite(e.at) && e.at >= now - day && e.at <= now &&
    ["", "ok", "err"].includes(e.kind) && typeof e.text === "string");
}

export function loadActivity(): Entry[] {
  try {
    return recentEntries(JSON.parse(localStorage.getItem(key) ?? "[]"), Date.now());
  } catch {
    return [];
  }
}

export function saveActivity(entries: Entry[]): void {
  try {
    localStorage.setItem(key, JSON.stringify(entries));
  } catch {
    // A full or unavailable store must not stop an action or hide its result.
    console.warn("DRED could not save Activity across restarts.");
  }
}

export function activityText(entries: Entry[], now: number): string {
  const lines = recentEntries(entries, now).map(({ at, kind, text }) => {
    const level = kind === "err" ? "ERROR" : kind === "ok" ? "OK" : "INFO";
    return `${new Date(at).toISOString()} [${level}] ${text.replace(/\r\n?|\n/g, "\n    ")}`;
  });
  return [`Last 24 hours through ${new Date(now).toISOString()} (UTC)`, "", ...lines, ""].join("\n");
}
