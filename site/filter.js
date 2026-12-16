const faction = document.querySelector("#faction");
const source = document.querySelector("#source");
const gear = document.querySelector(".gear");
const panels = gear.querySelectorAll(".slot-panel");

function filter() {
  const side = faction.value;
  for (const view of document.querySelectorAll("[data-view]"))
    view.hidden = !view.dataset.view.split(" ").includes(side);
  for (const race of document.querySelectorAll("[data-race]"))
    race.hidden = side !== "Any" && side !== race.dataset.race;
  for (const set of document.querySelectorAll("[data-set]"))
    set.hidden = side !== "Any" && !set.dataset.set.split(" ").includes(side);
  for (const group of gear.querySelectorAll("[data-choices]")) {
    const choices = Array.from(group.children);
    const eligible = choices.filter((c) => c.dataset.sides.split(" ").includes(side));
    const matching = eligible.find(
      (c) => !source.value || c.dataset.categories.split(" ").includes(source.value),
    );
    group.dataset.matches = String(Boolean(matching));
    const selected = matching ?? eligible[0];
    for (const c of choices) c.hidden = c !== selected;
  }
  for (const chip of gear.querySelectorAll(".identical")) {
    const types = new Set();
    let count = 0;
    for (const member of chip.querySelectorAll("li")) {
      member.hidden = !member.dataset.sides.split(" ").includes(side);
      if (!member.hidden) {
        count++;
        if (member.dataset.type) types.add(member.dataset.type);
      }
    }
    chip.hidden = count < 2;
    chip.querySelector("summary").textContent = `+${Math.max(0, count - 1)} identical`;
    chip.querySelector("[data-types]").textContent = [...types].sort().join(", ");
  }
  for (const panel of panels) {
    let count = 0;
    let ranked = 0;
    const category = source.value;
    const limit = Number(category ? gear.dataset.perSource : gear.dataset.top);
    for (const row of panel.querySelectorAll("[data-sources]")) {
      const pinned = row.hasAttribute("data-pinned");
      const group = row.querySelector("[data-choices]");
      const matches = group
        ? group.dataset.matches === "true"
        : !category || row.dataset.sources.split(" ").includes(category);
      row.hidden =
        !row.dataset.usable.split(" ").includes(side) || (!pinned && (ranked >= limit || !matches));
      if (!row.hidden) {
        count++;
        if (!pinned) ranked++;
      }
    }
    panel.querySelector("summary span").textContent = count;
    const empty = panel.querySelector("[data-empty]");
    empty.hidden = count > 0;
    empty.textContent = category
      ? `No ${Array.from(source.options).find((o) => o.selected).textContent} option in this slot`
      : "No alternatives in this slot";
  }
}
function navigate() {
  const hash = location.hash.slice(1);
  const params = new URLSearchParams(hash);
  const selected = Array.from(faction.options).find(
    (o) => o.value.toLowerCase() === params.get("faction"),
  );
  (selected ?? faction.options[0]).selected = true;
  filter();
  const target = document.getElementById(params.get("slot") || hash);
  if (target?.matches(".slot-panel, #warnings")) {
    target.setAttribute("open", "");
    target.scrollIntoView();
  }
}
faction.addEventListener("change", () => {
  const hash = faction.value === "Any" ? "" : `#faction=${faction.value.toLowerCase()}`;
  history.pushState(null, "", location.pathname + location.search + hash);
  filter();
});
source.addEventListener("change", filter);
for (const [id, open] of [
  ["expand", true],
  ["collapse", false],
])
  document.getElementById(id).addEventListener("click", () => {
    for (const panel of panels) panel.toggleAttribute("open", open);
  });
for (const anchor of document.querySelectorAll('a[href^="#alt-"], a[href="#warnings"]')) {
  anchor.addEventListener("click", (event) => {
    if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    const id = anchor.getAttribute("href").slice(1);
    const hash = faction.value === "Any" ? id : `faction=${faction.value.toLowerCase()}&slot=${id}`;
    history.pushState(null, "", `#${hash}`);
    navigate();
  });
}
window.addEventListener("hashchange", navigate);
navigate();
