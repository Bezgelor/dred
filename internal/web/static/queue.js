// Each decision has its own request and progress indicator.
(function () {
  "use strict";
  const waiting = document.querySelector("[data-waiting]");
  const badge = document.querySelector(".queue-count");
  for (const form of document.querySelectorAll("form.decide")) {
    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      if (!event.submitter) return;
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
        "Scanning again, then signing and publishing…" : "Signing and publishing…";
      let error = "Couldn’t confirm this decision. Refresh the queue to check its status.";
      try {
        // The two buttons named "action" shadow the form.action property.
        const response = await fetch(form.getAttribute("action"), {method: "POST", body, keepalive: true, redirect: "error"});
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

  // Preview only read-only DRED pages. Keep the queue (including any
  // requests in flight) mounted, and never frame third-party content.
  const preview = document.querySelector(".review-preview");
  if (!preview?.showModal) return;
  const content = preview.querySelector(".review-content");
  const fullPage = preview.querySelector(".review-bar a");
  let request;
  function closePreview() {
    request?.abort();
    content.replaceChildren();
    preview.close();
  }
  function back() {
    if (history.state?.reviewPreview) history.back();
    else closePreview();
  }
  preview.querySelectorAll(".review-bar button").forEach(button => button.addEventListener("click", back));
  preview.addEventListener("cancel", event => {
    event.preventDefault();
    back();
  });
  addEventListener("popstate", () => {
    if (preview.open) closePreview();
  });

  for (const link of document.querySelectorAll("main a[href]")) {
    if (link.getAttribute("href").startsWith("#")) continue;
    if (link.origin !== location.origin || !/^\/(p\/[^/]+(\/v\/[^/]+)?|u\/\d+)$/.test(link.pathname)) {
      link.target = "_blank";
      link.relList.add("noopener");
      continue;
    }
    link.addEventListener("click", async event => {
      if (event.button || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
      event.preventDefault();
      history.pushState({reviewPreview: true}, "", location.href);
      fullPage.href = link.href;
      content.textContent = "Loading preview…";
      preview.showModal();
      request = new AbortController();
      const {signal} = request;
      try {
        const response = await fetch(link.href, {signal, redirect: "error"});
        if (!response.ok) throw new Error();
        const page = new DOMParser().parseFromString(await response.text(), "text/html");
        const main = page.querySelector("main");
        if (!main) throw new Error();
        if (signal.aborted) return;
        main.querySelectorAll("script, form, button, dialog, .act").forEach(node => node.remove());
        for (const a of main.querySelectorAll("a[href]")) {
          if (a.getAttribute("href").startsWith("#")) {
            a.addEventListener("click", e => {
              e.preventDefault();
              content.querySelector("#" + CSS.escape(a.hash.slice(1)))?.scrollIntoView();
            });
          } else {
            a.target = "_blank";
            a.relList.add("noopener");
          }
        }
        content.replaceChildren(...main.childNodes);
        content.scrollTop = 0;
      } catch {
        if (!signal.aborted) content.textContent = "Preview unavailable. Open the page in a new tab to try again.";
      }
    });
  }
})();
