function loadIcons(root) {
  for (const icon of root.querySelectorAll(".item > i[data-i]:not(.loaded)")) {
    if (icon.closest("[hidden], details:not([open])")) continue;
    icon.style.backgroundImage = `url("/icons/${icon.dataset.i}.jpg")`;
    icon.classList.add("loaded");
  }
}
document.addEventListener(
  "toggle",
  (event) => {
    if (event.target.open) loadIcons(event.target);
  },
  true,
);
if (document.querySelector(".gear")) setupGear();
else loadIcons(document);

// Each identical list already contains the name, badges, link and sources of
// every member. Copy the selected member into its row's visible fields.
function showMember(fields, member) {
  for (const field of fields) {
    let nodes = [];
    if (member) {
      switch (field.dataset.choice) {
        case "name":
          nodes = member.firstElementChild.childNodes;
          break;
        case "link":
          nodes = [member.querySelector("a.item")];
          break;
        case "sources":
          nodes = member.lastElementChild.childNodes;
          break;
      }
    }
    field.replaceChildren(...Array.from(nodes, (node) => node.cloneNode(true)));
  }
}

function setupGear() {
  const faction = document.querySelector("#faction");
  const source = document.querySelector("#source");
  const gear = document.querySelector(".gear");
  const panels = gear.querySelectorAll(".slot-panel");
  const groups = Array.from(gear.querySelectorAll(".identical"), (chip) => {
    // Gear and reference rows can publish separate views for each faction.
    const view = chip.closest("[data-view]")?.dataset.view;
    const fields = Array.from(chip.closest("tr").querySelectorAll("[data-choice]")).filter(
      (field) => field.closest("[data-view]")?.dataset.view === view,
    );
    const members = Array.from(chip.querySelectorAll("li"), (element) => ({
      element,
      sides: element.dataset.sides?.split(" "),
      type: element.firstElementChild.nextElementSibling.textContent,
      categories: Array.from(
        element.lastElementChild.querySelectorAll("b"),
        (tag) => tag.className,
      ),
    }));
    return { chip, fields, members, selected: members[0] };
  });

  const segments = document.querySelector(".segments");
  segments.hidden = false;
  faction.closest("label").hidden = true;
  for (const button of segments.children)
    button.addEventListener("click", () => {
      Array.from(faction.options).find((o) => o.value === button.dataset.faction).selected = true;
      changeFaction();
    });
  function filter() {
    for (const button of segments.children)
      button.setAttribute("aria-pressed", String(button.dataset.faction === faction.value));
    const side = faction.value;
    for (const view of document.querySelectorAll("[data-view]"))
      view.hidden = !view.dataset.view.split(" ").includes(side);
    for (const race of document.querySelectorAll("[data-race]"))
      race.hidden = side !== "Any" && side !== race.dataset.race;
    for (const set of document.querySelectorAll("[data-set]"))
      set.hidden = side !== "Any" && !set.dataset.set.split(" ").includes(side);
    for (const group of groups) {
      const { chip, fields, members } = group;
      const eligible = members.filter((m) => side === "Any" || !m.sides || m.sides.includes(side));
      const matching = eligible.find((c) => !source.value || c.categories.includes(source.value));
      chip.dataset.matches = String(Boolean(matching));
      const selected = matching ?? eligible[0];
      if (selected !== group.selected) {
        showMember(fields, selected?.element);
        group.selected = selected;
      }
      const types = new Set();
      for (const member of members) {
        member.element.hidden = !eligible.includes(member);
        if (!member.element.hidden && member.type) types.add(member.type);
      }
      const count = eligible.length;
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
        const group = row.querySelector(".identical");
        const matches = group
          ? group.dataset.matches === "true"
          : !category || row.dataset.sources.split(" ").includes(category);
        row.hidden =
          (row.dataset.usable && !row.dataset.usable.split(" ").includes(side)) ||
          (!pinned && (ranked >= limit || !matches));
        if (!row.hidden) {
          count++;
          if (!pinned) ranked++;
        }
      }
      const losses = Array.from(panel.querySelectorAll("[data-sources]:not([hidden]) > .loss"));
      const largest = Math.max(
        0,
        ...losses.map((cell) => Number(cell.style.getPropertyValue("--amount"))),
      );
      panel.style.setProperty("--largest", String(largest || 1));
      panel.querySelector("summary span").textContent = count;
      const empty = panel.querySelector("[data-empty]");
      empty.hidden = count > 0;
      empty.textContent = category
        ? `No ${Array.from(source.options).find((o) => o.selected).textContent} option in this slot`
        : "No alternatives in this slot";
    }
    loadIcons(document);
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
  function changeFaction() {
    const hash = faction.value === "Any" ? "" : `#faction=${faction.value.toLowerCase()}`;
    history.pushState(null, "", location.pathname + location.search + hash);
    filter();
  }
  faction.addEventListener("change", changeFaction);
  source.addEventListener("change", filter);
  for (const [id, open] of [
    ["expand", true],
    ["collapse", false],
  ])
    document.getElementById(id).addEventListener("click", () => {
      for (const panel of panels) panel.toggleAttribute("open", open);
    });
  document.addEventListener("click", (event) => {
    const anchor = event.target.closest('a[href^="#alt-"], a[href="#warnings"]');
    if (!anchor || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    const id = anchor.getAttribute("href").slice(1);
    const hash = faction.value === "Any" ? id : `faction=${faction.value.toLowerCase()}&slot=${id}`;
    history.pushState(null, "", `#${hash}`);
    navigate();
  });
  window.addEventListener("hashchange", navigate);
  navigate();
}
