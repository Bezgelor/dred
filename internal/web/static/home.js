// The landing page's shelves scroll sideways by themselves. This adds a pair of arrows to
// each shelf that has more than fits, and turns Featured into a carousel that moves on.
const still = matchMedia("(prefers-reduced-motion: reduce)").matches;

function button(sign, label, run) {
  const b = document.createElement("button");
  b.type = "button";
  b.textContent = sign;
  b.setAttribute("aria-label", label);
  b.addEventListener("click", run);
  return b;
}

function arrows(strip, back, on) {
  const box = document.createElement("div");
  box.className = "arrows";
  box.append(back, on);
  strip.append(box);
  return box;
}

function shelf(strip, track) {
  const go = (way) => track.scrollBy({ left: way * track.clientWidth, behavior: still ? "auto" : "smooth" });
  const back = button("\u2039", "Back", () => go(-1));
  const on = button("\u203a", "More", () => go(1));
  const box = arrows(strip, back, on);
  const show = () => {
    box.hidden = track.scrollWidth <= track.clientWidth + 1;
    back.disabled = track.scrollLeft <= 1;
    on.disabled = track.scrollLeft + track.clientWidth >= track.scrollWidth - 1;
  };
  track.addEventListener("scroll", show, { passive: true });
  new ResizeObserver(show).observe(track);
  show();
}

function carousel(strip, track) {
  const slides = [...track.children];
  const many = slides.length;
  let at = 0;
  let playing = !still;
  track.classList.add("stage");
  track.removeAttribute("tabindex");

  const dots = document.createElement("div");
  dots.className = "dots";
  const marks = slides.map((s, n) => {
    const d = button("", `Show ${s.querySelector(".nm").textContent}`, () => show(n));
    d.className = "dot";
    return d;
  });
  const show = (n) => {
    at = (n + many) % many;
    slides.forEach((s, i) => {
      const off = (i - at + many) % many;
      s.classList.toggle("on", off === 0);
      s.classList.toggle("next", off === 1);
      s.classList.toggle("prev", off === many - 1 && many > 2);
      s.inert = off !== 0;
      if (off === 0) marks[i].setAttribute("aria-current", "true");
      else marks[i].removeAttribute("aria-current");
    });
  };
  show(0);
  if (many < 2) return;

  // Something that moves by itself needs a way to stop it.
  const play = button("", "", () => {
    playing = !playing;
    label();
  });
  const label = () => {
    play.textContent = playing ? "\u275a\u275a" : "\u25b6";
    play.setAttribute("aria-label", playing ? "Stop moving on" : "Move on by itself");
  };
  label();
  dots.append(...marks, play);
  strip.append(dots);
  arrows(strip, button("\u2039", "Previous", () => show(at - 1)), button("\u203a", "Next", () => show(at + 1)));
  // A click on a dimmed neighbour brings it forward. It is inert, so the track gets the click.
  track.addEventListener("click", (e) => {
    if (slides[at].contains(e.target)) return;
    const box = track.getBoundingClientRect();
    show(at + (e.clientX < box.left + box.width / 2 ? -1 : 1));
  });
  // Waits while the mouse or the keyboard is on it, and counts from the last change.
  let waited = 0;
  setInterval(() => {
    const busy = !playing || document.hidden || strip.matches(":hover") || strip.querySelector(":focus-visible");
    waited = busy ? 0 : waited + 1;
    if (waited < 6) return;
    waited = 0;
    show(at + 1);
  }, 1000);
}

for (const strip of document.querySelectorAll(".strip")) {
  const track = strip.querySelector(".track");
  (track.classList.contains("gallery") ? carousel : shelf)(strip, track);
}
