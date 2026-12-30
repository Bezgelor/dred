(function () {
  const key = document.getElementById("secret");
  const button = document.getElementById("copy-key");
  if (!navigator.clipboard?.writeText) return;

  button.hidden = false;
  let reset;
  button.addEventListener("click", async () => {
    try {
      await navigator.clipboard.writeText(key.dataset.secret);
      button.textContent = "Copied";
    } catch {
      window.getSelection().selectAllChildren(key);
      button.textContent = "Copy manually";
    }
    clearTimeout(reset);
    reset = setTimeout(() => { button.textContent = "Copy key"; }, 3000);
  });
})();
