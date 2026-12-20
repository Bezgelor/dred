// Install opens the DRED app. Where there is none nothing happens, so say where to get it.
(() => {
  let note;
  document.addEventListener("click", (e) => {
    if (!e.target.closest?.('a[href^="dred:"]')) return;
    let left = false;
    const leave = () => (left = true);
    addEventListener("blur", leave, { once: true });
    setTimeout(() => {
      removeEventListener("blur", leave);
      if (left || document.hidden) return;
      note ??= document.createElement("p");
      note.className = "toast";
      note.setAttribute("role", "status");
      const get = document.createElement("a");
      get.href = "/get";
      get.textContent = "Get the DRED app";
      note.replaceChildren("Nothing opened? Install needs the app. ", get);
      document.body.append(note);
    }, 2000);
  });
})();
