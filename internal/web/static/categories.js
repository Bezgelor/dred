// The category field: type to find one, Enter or a click adds it, then type
// the next. What is sent is still the comma separated field the page came with,
// so without this script that field is simply shown. It also explains the
// licence chosen in the field beside it.
(function () {
  "use strict";
  const box = document.getElementById("category-picker");
  const field = document.getElementById("categories"); // what is sent
  if (box && field) picker(box, field);

  const licence = document.getElementById("license"), about = document.getElementById("license-about");
  if (licence && about) {
    const usual = [...about.childNodes];
    const explain = () => {
      const o = [...document.querySelectorAll("#licences option")].find((x) => x.value === licence.value.trim());
      if (o) about.textContent = o.value + ": " + o.textContent; else about.replaceChildren(...usual);
    };
    licence.addEventListener("input", explain);
    explain();
  }

  function picker(box, field) {
    const max = Number(box.dataset.max);
    const known = [...document.getElementById("known-categories").content.querySelectorAll("i")].map((i) => ({ name: i.textContent, n: Number(i.dataset.n) }));
    const tidy = (s) => s.toLowerCase().trim().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 32);
    let chosen = [...new Set(field.value.split(",").map(tidy).filter(Boolean))];
    let options = [], at = -1;

    const chips = document.createElement("span");
    chips.className = "picked";
    const input = document.createElement("input");
    input.id = "category-find";
    input.autocomplete = "off";
    for (const [k, v] of [["role", "combobox"], ["aria-expanded", "false"], ["aria-controls", "category-list"], ["aria-autocomplete", "list"], ["aria-describedby", "categories-hint"]]) input.setAttribute(k, v);
    const list = document.createElement("ul");
    list.id = "category-list";
    list.setAttribute("role", "listbox");
    list.setAttribute("aria-label", "Categories");
    list.hidden = true;
    const said = document.createElement("span");
    said.className = "sr";
    said.setAttribute("role", "status");
    field.type = "hidden";
    box.classList.add("live");
    box.append(chips, input, list, said);
    document.querySelector("label[for=categories]").htmlFor = input.id;

    function draw() {
      field.value = chosen.join(", ");
      field.dispatchEvent(new Event("change", { bubbles: true }));
      chips.replaceChildren(...chosen.map((c) => {
        const b = document.createElement("button");
        b.type = "button";
        b.className = "chip";
        b.textContent = c + " ×";
        b.setAttribute("aria-label", "Remove " + c);
        b.addEventListener("click", () => { remove(c); input.focus(); });
        return b;
      }));
      const full = chosen.length >= max;
      input.disabled = full;
      input.placeholder = full ? "That is all five" : chosen.length ? "Add another" : "Type to find one, such as quests";
    }

    function remove(c) { chosen = chosen.filter((x) => x !== c); said.textContent = c + " removed"; draw(); }

    function add(c) {
      if (c && !chosen.includes(c) && chosen.length < max) { chosen.push(c); said.textContent = c + " added"; }
      input.value = "";
      draw();
      if (chosen.length < max) { input.focus(); suggest(); } else close();
    }

    function close() { list.hidden = true; at = -1; input.setAttribute("aria-expanded", "false"); input.removeAttribute("aria-activedescendant"); }

    function suggest() {
      const t = tidy(input.value);
      const left = known.filter((k) => !chosen.includes(k.name));
      options = left.filter((k) => k.name.startsWith(t)).concat(left.filter((k) => !k.name.startsWith(t) && k.name.includes(t))).slice(0, 8);
      if (t && !known.some((k) => k.name === t) && !chosen.includes(t)) options.push({ name: t, fresh: true });
      at = t && options.length ? 0 : -1;
      list.replaceChildren(...options.map((o, i) => {
        const li = document.createElement("li");
        li.id = "category-opt-" + i;
        li.setAttribute("role", "option");
        li.append(o.fresh ? "Add “" + o.name + "” as a new category" : o.name);
        if (o.n) { const s = document.createElement("small"); s.textContent = o.n + (o.n === 1 ? " project" : " projects"); li.append(s); }
        li.addEventListener("mousedown", (e) => { e.preventDefault(); add(o.name); });
        return li;
      }));
      list.hidden = !options.length;
      input.setAttribute("aria-expanded", String(!list.hidden));
      mark();
    }

    function mark() {
      [...list.children].forEach((li, i) => li.setAttribute("aria-selected", String(i === at)));
      if (at >= 0) { input.setAttribute("aria-activedescendant", "category-opt-" + at); list.children[at].scrollIntoView({ block: "nearest" }); }
      else input.removeAttribute("aria-activedescendant");
    }

    input.addEventListener("focus", suggest);
    input.addEventListener("input", () => {
      const parts = input.value.split(","); // pasted or typed with commas
      if (parts.length > 1) { const rest = parts.pop(); parts.map(tidy).forEach(add); input.value = rest.trimStart(); }
      if (!input.disabled) suggest();
    });
    input.addEventListener("blur", close);
    input.addEventListener("keydown", (e) => {
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault();
        if (list.hidden) { suggest(); return; }
        const n = options.length;
        at = e.key === "ArrowDown" ? (at + 1) % n : (at <= 0 ? n : at) - 1;
        mark();
      } else if (e.key === "Enter") {
        // Never sends the form from here: it would be sent half filled in.
        e.preventDefault();
        if (at >= 0 && !list.hidden) add(options[at].name);
      } else if (e.key === "Escape") close();
      else if (e.key === "Backspace" && input.value === "" && chosen.length) { remove(chosen[chosen.length - 1]); suggest(); }
    });
    // Typed but not added: take it along rather than lose it.
    field.form.addEventListener("submit", () => { const t = tidy(input.value); if (t && !chosen.includes(t) && chosen.length < max) { chosen.push(t); field.value = chosen.join(", "); } });
    draw();
  }
})();
