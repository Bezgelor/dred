// Browse: a new order applies as soon as it is chosen, and on a narrow screen
// the filters start folded. Without this script there is a Sort button.
(function () {
  "use strict";
  const form = document.getElementById("sort-form"), sort = document.getElementById("sort");
  form.classList.add("live");
  sort.addEventListener("change", () => form.submit());
  if (matchMedia("(max-width: 820px)").matches) document.getElementById("filters").open = false;
})();
