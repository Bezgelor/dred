// Review queue: approving scans the file again first, which takes a while. Say
// so, and take the decision once. Without this script the form still works.
(function () {
  "use strict";
  for (const form of document.querySelectorAll("form.decide")) {
    form.addEventListener("submit", (e) => {
      if (form.dataset.sent) { e.preventDefault(); return; }
      form.dataset.sent = "1";
      const approving = e.submitter && e.submitter.value === "approve";
      const say = form.querySelector(".status");
      say.classList.add("busy");
      say.textContent = !approving ? "Rejecting…" : form.dataset.scans ?
        "Scanning the file again, then signing it. This takes up to a minute." : "Signing and publishing…";
      // After the form has gone: a disabled button's value is not sent.
      setTimeout(() => form.querySelectorAll("button").forEach((b) => { b.disabled = true; }), 0);
    });
  }
  // Back to this page from the browser's cache: the buttons work again.
  addEventListener("pageshow", (e) => { if (e.persisted) location.reload(); });
})();
