for (const label of document.querySelectorAll("[data-filter]")) {
  const select = label.querySelector("select");
  label.hidden = false;
  select.addEventListener("change", () => {
    for (const slot of label.parentElement.querySelectorAll("section")) {
      const rows = slot.querySelectorAll("[data-sources]");
      let visible = 0;
      for (const row of rows) {
        row.hidden = Boolean(
          select.value && !row.dataset.sources.split(" ").includes(select.value),
        );
        if (!row.hidden) visible++;
      }
      const empty = slot.querySelector("[data-no-matches]");
      if (empty) empty.hidden = visible > 0;
    }
  });
}
