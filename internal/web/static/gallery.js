// The original image links still work without JavaScript or when opening a new tab.
function bindGallery() {
  const viewer = document.querySelector("dialog.viewer");
  if (!viewer?.showModal) return;
  const links = [...document.querySelectorAll(".shots figure > a")];
  const [close, prev, next] = viewer.querySelectorAll("button");
  const count = viewer.querySelector("span");
  const image = viewer.querySelector("img");
  const caption = viewer.querySelector("p");
  let index = 0;
  function show(i) {
    index = (i + links.length) % links.length;
    const link = links[index];
    image.src = link.href;
    image.alt = link.querySelector("img").alt;
    caption.textContent = link.parentElement.querySelector("figcaption")?.textContent || "";
    count.textContent = `${index + 1} / ${links.length}`;
  }
  links.forEach((link, i) => {
    link.setAttribute("aria-haspopup", "dialog");
    link.addEventListener("click", (event) => {
      if (event.button || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
      event.preventDefault();
      show(i);
      viewer.showModal();
    });
  });
  close.onclick = () => viewer.close();
  if (prev && next) {
    prev.onclick = () => show(index - 1);
    next.onclick = () => show(index + 1);
    viewer.onkeydown = (event) => {
      if (event.key === "ArrowLeft") show(index - 1);
      else if (event.key === "ArrowRight") show(index + 1);
      else return;
      event.preventDefault();
    };
  }
}
bindGallery();
document.addEventListener("gallery-changed", bindGallery);
