// New project form: make the id from the name and check both are free as they
// are typed. The server checks again on submit; without this script the form
// still works and an empty id is made from the name there.
(function () {
  "use strict";
  var form = document.getElementById("new-project");
  if (!form || !window.fetch) return;
  var name = document.getElementById("name"), id = document.getElementById("id");
  var nameChk = document.getElementById("name-chk"), idChk = document.getElementById("id-chk");
  // The id follows the name until someone edits it; clearing it hands it back.
  var idEdited = id.value !== "" && !document.getElementById("prefilled");
  var timer = 0, seq = 0;

  function show(el, state, msg) {
    el.className = "chk" + (state ? " " + state : "");
    el.textContent = msg || "";
    el.title = msg || "";
  }

  // Only links already rendered for this owner can appear in a match.
  var drafts = document.querySelectorAll("[data-draft-id]");
  var match = document.getElementById("draft-match");
  function key(s) { return s.trim().replace(/\s+/g, " ").toLowerCase(); }
  function findDraft(n, i) {
    var own = {name: false, id: false};
    match.replaceChildren();
    drafts.forEach(function (link) {
      var sameID = link.dataset.draftId === i, sameName = key(link.textContent) === key(n);
      if (!sameID && !sameName) return;
      own.name = own.name || sameName;
      own.id = own.id || sameID;
      var note = document.createElement("p"), resume = document.createElement("a");
      note.className = "banner";
      resume.href = link.href;
      resume.textContent = "Open " + link.textContent;
      note.append("You already have this draft. ", resume);
      match.append(note);
    });
    return own;
  }

  function check() {
    var n = name.value.trim(), i = idEdited ? id.value.trim() : "";
    var mine = ++seq;
    if (n === "" && i === "") {
      show(nameChk, "", ""); show(idChk, "", "");
      if (!idEdited) id.value = "";
      return;
    }
    show(nameChk, n ? "busy" : "", ""); show(idChk, "busy", "");
    fetch("/projects/check?name=" + encodeURIComponent(n) + "&id=" + encodeURIComponent(i),
      { credentials: "same-origin", headers: { "Accept": "application/json" } })
      .then(function (r) { if (!r.ok) throw new Error(r.status); return r.json(); })
      .then(function (c) {
        if (mine !== seq) return; // a newer check is on its way
        if (!idEdited) id.value = c.suggested_id;
        var own = findDraft(n, id.value.trim());
        preview();
        if (own.name) show(nameChk, "", "Your draft");
        else show(nameChk, n ? (c.name.ok ? "ok" : "bad") : "", c.name.ok ? "free" : c.name.message);
        if (own.id) show(idChk, "", "Your draft");
        else show(idChk, id.value ? (c.id.ok ? "ok" : "bad") : "", c.id.ok ? "free" : c.id.message);
      })
      .catch(function () {
        if (mine !== seq) return;
        show(nameChk, "", ""); show(idChk, "", "not checked: the server will check on submit");
      });
  }

  function later() {
    ++seq;
    findDraft(name.value, idEdited ? id.value.trim() : "");
    clearTimeout(timer);
    timer = setTimeout(check, 250);
  }
  name.addEventListener("input", later);
  id.addEventListener("input", function () { idEdited = id.value.trim() !== ""; later(); });
  if (name.value || id.value) {
    findDraft(name.value, id.value.trim());
    check();
  }

  // Native mods alone have a page elsewhere to link to.
  var native = document.getElementById("native-fields"), page = document.getElementById("external_url");
  function kind() {
    var on = form.elements.kind.value === "native", forge = form.elements.host && form.elements.host.value === "forge";
    native.hidden = !on;
    page.required = on && !forge;
  }

  // How the project's card will look, as it is filled in.
  var box = document.getElementById("preview");
  function put(what, text, empty) {
    var el = box.querySelector("[data-p=" + what + "]");
    el.textContent = text || empty;
    el.classList.toggle("unset", !text);
  }
  function preview() {
    var n = name.value.trim(), author = document.getElementById("author");
    put("letter", n.slice(0, 1).toUpperCase(), "?");
    put("name", n, "Your project's name");
    put("author", author.value.trim() || author.placeholder, "");
    put("summary", document.getElementById("summary").value.trim(), "Your one-line summary");
    var chips = box.querySelector("[data-p=categories]");
    chips.replaceChildren.apply(chips, document.getElementById("categories").value.split(",").map(function (c) { return c.trim(); }).filter(Boolean).map(function (c) {
      var s = document.createElement("span"); s.className = "chip"; s.textContent = c; return s;
    }));
    document.getElementById("id-echo").textContent = id.value || "your-id";
    form.querySelectorAll(".count").forEach(function (c) {
      var f = document.getElementById(c.dataset.for);
      c.textContent = f.value.length ? f.value.length + " of " + f.maxLength : "";
    });
  }
  form.addEventListener("input", function () { kind(); preview(); });
  form.addEventListener("change", function () { kind(); preview(); });
  box.hidden = false;
  kind(); preview();
})();
