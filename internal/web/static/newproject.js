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
  var idEdited = id.value !== "";
  var timer = 0, seq = 0;

  function show(el, state, msg) {
    el.className = "chk" + (state ? " " + state : "");
    el.textContent = msg || "";
    el.title = msg || "";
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
    fetch("/staff/projects/check?name=" + encodeURIComponent(n) + "&id=" + encodeURIComponent(i),
      { credentials: "same-origin", headers: { "Accept": "application/json" } })
      .then(function (r) { if (!r.ok) throw new Error(r.status); return r.json(); })
      .then(function (c) {
        if (mine !== seq) return; // a newer check is on its way
        if (!idEdited) id.value = c.suggested_id;
        show(nameChk, n ? (c.name.ok ? "ok" : "bad") : "", c.name.ok ? "free" : c.name.message);
        show(idChk, id.value ? (c.id.ok ? "ok" : "bad") : "", c.id.ok ? "free" : c.id.message);
      })
      .catch(function () {
        if (mine !== seq) return;
        show(nameChk, "", ""); show(idChk, "", "not checked: the server will check on submit");
      });
  }

  function later() { clearTimeout(timer); timer = setTimeout(check, 250); }
  name.addEventListener("input", later);
  id.addEventListener("input", function () { idEdited = id.value.trim() !== ""; later(); });
  if (name.value || id.value) check();
})();
