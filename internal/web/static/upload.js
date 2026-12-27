// Keep the selected File in the browser through confirmation. No draft zip
// needs to live on the server. Without JS, the author can reselect the file.
(function () {
  "use strict";
  const form = document.getElementById("upload-release");
  form.addEventListener("submit", async event => {
    event.preventDefault();
    const button = form.querySelector("button");
    if (button.disabled) return;
    const data = new FormData(form);
    button.disabled = true;
    const status = form.querySelector(".status");
    status.textContent = "Checking your zip…";
    try {
      const response = await fetch(form.action, {method: "POST", body: data});
      if (response.redirected) {
        location.assign(response.url);
        return;
      }
      const page = new DOMParser().parseFromString(await response.text(), "text/html");
      const next = page.querySelector("#upload-release");
      if (response.ok && next?.querySelector("[data-reselect]")) {
        const file = form.querySelector("#file");
        next.querySelector("#file").replaceWith(file);
        file.hidden = true;
        next.querySelector('label[for="file"]').textContent = file.files[0].name;
        next.querySelector("[data-reselect]").remove();
        document.querySelector("main").replaceChildren(...page.querySelector("main").childNodes);
        next.querySelector("button").focus();
        return;
      }
      status.textContent = page.querySelector("main .banner.bad")?.textContent || "Couldn’t check this zip. Please try again.";
    } catch {
      status.textContent = "Couldn’t confirm the upload. Check your project’s versions before trying again.";
    }
    button.disabled = false;
  });
})();
