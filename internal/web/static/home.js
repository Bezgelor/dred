// The landing page's shelves scroll sideways by themselves. This adds a pair of arrows to
// each shelf that has more than fits.
for (const strip of document.querySelectorAll(".strip")) {
  const track = strip.querySelector(".track");
  const arrow = (sign, label, way) => {
    const b = document.createElement("button");
    b.type = "button";
    b.textContent = sign;
    b.setAttribute("aria-label", label);
    b.addEventListener("click", () => track.scrollBy({ left: way * track.clientWidth, behavior: matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth" }));
    return b;
  };
  const box = document.createElement("div");
  const back = arrow("\u2039", "Back", -1);
  const on = arrow("\u203a", "More", 1);
  box.className = "arrows";
  box.append(back, on);
  strip.append(box);
  const show = () => {
    box.hidden = track.scrollWidth <= track.clientWidth + 1;
    back.disabled = track.scrollLeft <= 1;
    on.disabled = track.scrollLeft + track.clientWidth >= track.scrollWidth - 1;
  };
  track.addEventListener("scroll", show, { passive: true });
  new ResizeObserver(show).observe(track);
  show();
}
