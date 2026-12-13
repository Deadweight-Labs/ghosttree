// Dashboard: the field over the repositories narrows the list. Without a text only
// the first rows stand there; with one, every repository that matches is shown.
// Without this script the first rows stay and "All" leads to the whole list.
(() => {
  const input = document.querySelector("input[data-dash-filter]");
  if (!input) return;
  const rows = [...document.querySelectorAll(".drepo")];
  const none = document.querySelector("[data-dash-none]");
  input.addEventListener("input", () => {
    const q = input.value.trim().toLocaleLowerCase();
    let shown = 0;
    for (const row of rows) {
      const show = q === "" ? !row.classList.contains("more") : row.textContent.toLocaleLowerCase().includes(q);
      row.hidden = !show;
      if (show) shown++;
    }
    if (none) none.hidden = shown !== 0;
  });
})();
