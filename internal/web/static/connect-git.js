const platform = /Windows/i.test(navigator.userAgent) ? "windows" : "unix";
document.getElementById(platform).open = true;

for (const pre of document.querySelectorAll(".git-setup pre")) {
  const button = document.createElement("button");
  button.className = "btn ghost";
  button.type = "button";
  button.textContent = "Copy commands";
  button.setAttribute("aria-live", "polite");
  button.addEventListener("click", async () => {
    try {
      await navigator.clipboard.writeText(pre.textContent);
      button.textContent = "Copied";
    } catch {
      window.getSelection().selectAllChildren(pre);
      button.textContent = "Selected — copy manually";
    }
    setTimeout(() => { button.textContent = "Copy commands"; }, 3000);
  });
  pre.after(button);
}
