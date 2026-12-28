// Leave the ordinary forms intact on browsers without automatic upload support.
(() => {
  if (!window.fetch || !window.FileReader || !HTMLFormElement.prototype.requestSubmit) return;
  const save = document.querySelector("#edit-project button[type=submit]");
  let pending = 0;

  for (const section of document.querySelectorAll(".image-editor")) {
    const label = section.id === "picture" ? "Project picture" : "Screenshot";
    const status = section.querySelector(".status");
    const preview = section.querySelector(".image-preview");
    function enableUploads() {
      for (const hint of section.querySelectorAll(".image-auto")) hint.hidden = false;
      for (const button of section.querySelectorAll("form[enctype] button[type=submit]")) {
        button.parentElement.hidden = true;
      }
    }
    enableUploads();
    section.addEventListener("change", event => {
      if (event.target.type === "file" && event.target.files.length) event.target.form.requestSubmit();
    });

    section.addEventListener("submit", async event => {
      event.preventDefault();
      if (section.hasAttribute("aria-busy")) return;
      const form = event.target;
      const data = new FormData(form);
      const file = data.get("file");
      const controls = section.querySelector(".image-controls");
      const reader = new FileReader();
      controls.querySelector(".banner.bad")?.remove();
      status.className = "status busy";
      status.textContent = file ? "Uploading…" : "Removing…";
      section.setAttribute("aria-busy", "true");
      pending++;
      save.disabled = true;
      for (const element of controls.querySelectorAll("button,input")) element.disabled = true;
      try {
        if (file && file.size > 5 * 1024 * 1024) {
          throw new Error("Choose an image up to 5 MB.");
        }
        if (file && ["image/png", "image/jpeg"].includes(file.type)) {
          reader.onload = () => {
            preview.src = reader.result;
            preview.hidden = false;
          };
          reader.readAsDataURL(file);
        }
        const response = await fetch(form.getAttribute("action"), {
          method: "POST", body: file ? data : new URLSearchParams(data),
        });
        const page = new DOMParser().parseFromString(await response.text(), "text/html");
        const refreshed = page.getElementById(section.id)?.querySelector(".image-controls");
        if (!response.ok || !response.redirected || !refreshed) {
          const message = refreshed?.querySelector(".banner.bad") || page.querySelector("main .banner.bad");
          throw new Error(message?.textContent.trim() || "Check that you’re signed in and try again.");
        }
        // Refresh only this group so other uploads and unsaved edits survive.
        if (!file && refreshed.querySelector("#shot-caption")) {
          refreshed.querySelector("#shot-caption").value = controls.querySelector("#shot-caption")?.value || "";
        }
        controls.replaceWith(refreshed);
        enableUploads();
        if (section.id === "screenshots") document.dispatchEvent(new Event("gallery-changed"));
        status.className = "status banner ok";
        status.textContent = label + (file ? " saved." : " removed.");
      } catch (error) {
        status.className = "status banner bad";
        const reason = error instanceof TypeError ? "Check your connection and try again." : error.message;
        status.textContent = label + (file ? " upload failed. " : " removal failed. ") + reason;
        if (file) form.querySelector("input[type=file]").value = "";
      } finally {
        reader.abort();
        preview.hidden = true;
        preview.removeAttribute("src");
        for (const element of controls.querySelectorAll("button,input")) element.disabled = false;
        section.removeAttribute("aria-busy");
        save.disabled = --pending > 0;
      }
    });
  }
})();
