// Copy the canonical release URL even from a filtered list.
(function () {
  "use strict";
  async function copy(url) {
    if (navigator.clipboard && window.isSecureContext) {
      try {
        await navigator.clipboard.writeText(url);
        return true;
      } catch (_) { /* Try a temporary selection when clipboard access is blocked. */ }
    }
    var field = document.createElement("textarea"), previous = document.activeElement;
    field.className = "copy-field";
    field.value = url;
    field.readOnly = true;
    document.body.append(field);
    try {
      field.select();
      return document.execCommand("copy");
    } catch (_) {
      return false;
    } finally {
      field.remove();
      if (previous) previous.focus({preventScroll: true});
    }
  }
  document.querySelectorAll("[data-copy-link]").forEach(function (button) {
    var timer, feedback = button.querySelector("[role=status]");
    button.hidden = false;
    button.addEventListener("click", async function () {
      var ok = await copy(new URL(button.dataset.copyLink, window.location.href).href);
      clearTimeout(timer);
      button.dataset.copied = String(ok);
      feedback.textContent = ok ? "Copied" : "Copy failed";
      timer = setTimeout(function () {
        feedback.textContent = "";
        delete button.dataset.copied;
      }, 2000);
    });
  });
})();
