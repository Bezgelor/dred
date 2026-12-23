// The normal form works without this check and still decides who gets the name.
(function () {
  const form = document.getElementById("name-form");
  const input = document.getElementById("name");
  const status = document.getElementById("name-status");
  const submit = document.querySelector('button[form="name-form"]');
  let timer, request;

  function show(state, message) {
    status.className = "";
    status.dataset.state = state;
    status.textContent = message;
    input.setAttribute("aria-invalid", String(state === "invalid"));
    submit.disabled = state === "invalid" || state === "empty" || state === "checking";
  }

  async function check(name) {
    const current = new AbortController();
    request = current;
    const timeout = setTimeout(() => current.abort(), 5000);
    try {
      const response = await fetch("/account/name/check", {
        method: "POST",
        body: new URLSearchParams({ name, csrf: form.elements.csrf.value }),
        signal: current.signal
      });
      const message = response.status === 422 ? (await response.text()).trim() : "";
      if (request !== current) return;
      if (response.status === 204) show("available", "This name is available.");
      else if (message) show("invalid", message);
      else throw new Error("Check unavailable");
    } catch {
      if (request === current) show("offline", "Can’t check right now. We’ll check when you submit.");
    } finally {
      clearTimeout(timeout);
    }
  }

  function changed() {
    clearTimeout(timer);
    if (request) request.abort();
    request = null;
    const name = input.value.trim();
    if (!name) return show("empty", "");
    if (Array.from(name).length < 2) return show("invalid", "Enter at least two characters.");
    show("checking", "Checking availability…");
    timer = setTimeout(() => check(name), 300);
  }

  input.addEventListener("input", changed);
  if (status.textContent.trim()) submit.disabled = true;
  else changed();
})();
