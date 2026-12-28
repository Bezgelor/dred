// Keep each decision on its own row. A navigation would cancel other scans.
(function () {
  "use strict";
  const waiting = document.querySelector("[data-waiting]");
  const badge = document.querySelector(".queue-count");
  for (const form of document.querySelectorAll("form.decide")) {
    form.addEventListener("submit", async (event) => {
      if (!event.submitter) return;
      event.preventDefault();
      if (form.dataset.sent) return;
      const body = new URLSearchParams(new FormData(form));
      const action = event.submitter.value;
      body.set("action", action);
      body.set("inline", "1");
      form.dataset.sent = "1";
      const controls = form.querySelectorAll("button, input[name=reason]");
      controls.forEach(control => { control.disabled = true; });
      const say = form.querySelector(".status");
      say.classList.add("busy");
      say.textContent = action === "reject" ? "Rejecting…" : form.dataset.scans ?
        "Scanning the file again, then signing it. This takes up to a minute." : "Signing and publishing…";
      let error = "Couldn’t confirm this decision. Refresh the queue to check its status.";
      try {
        // The two buttons named "action" shadow the form.action property.
        const response = await fetch(form.getAttribute("action"), {method: "POST", body, redirect: "error"});
        if (response.status === 204) {
          say.textContent = action === "approve" ? "Approved" : "Rejected";
          const count = Math.max(0, parseInt(waiting.textContent, 10) - 1);
          waiting.textContent = count + " waiting";
          if (badge) {
            badge.textContent = String(count);
            badge.setAttribute("aria-label", count + " pending release reviews");
            if (!count) badge.remove();
          }
          return;
        }
        const page = new DOMParser().parseFromString(await response.text(), "text/html");
        error = page.querySelector("main .banner.bad")?.textContent || error;
      } catch {
        // The server may have committed the decision before the connection failed.
      } finally {
        say.classList.remove("busy");
      }
      say.textContent = error;
      delete form.dataset.sent;
      controls.forEach(control => { control.disabled = false; });
    });
  }
  addEventListener("pageshow", event => { if (event.persisted) location.reload(); });
})();
