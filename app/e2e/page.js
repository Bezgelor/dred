// What the walks use to press the app's own buttons, from inside its window.
export const all = (q) => [...document.querySelectorAll(q)];
export const byId = (id) => document.getElementById(id);
export const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
export const check = (ok, what) => {
  if (!ok) throw new Error(what);
};
export async function until(what, f, seconds = 20) {
  for (const end = Date.now() + seconds * 1000; Date.now() < end; await sleep(100)) {
    const v = f();
    if (v) return v;
  }
  throw new Error(`timed out: ${what}. The app's log: ${byId("log").textContent.slice(0, 600)}`);
}
export const button = (root, text) => all(`${root} button`).find((b) => b.textContent === text);
export const within = (row, text) => [...row.querySelectorAll("button")].find((b) => b.textContent === text);
export const line = (root, name) => all(`${root} tbody tr`).find((r) => (r.querySelector(".nm .name") ?? r.querySelector(".nm"))?.textContent === name);
export const go = (view) => document.querySelector(`.tabs [data-view=${view}]`).click();
export const said = (text) => byId("log").textContent.includes(text);
export const set = (el, value, event) => {
  el.value = value;
  el.dispatchEvent(new Event(event));
};
export async function menu(row, text) {
  row.querySelector(".dots").click();
  (await until(`menu: ${text}`, () => button(".menu", text))).click();
}
