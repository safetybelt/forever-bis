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
          nodes = Array.from(member.childNodes).slice(0, -2);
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
      type: element.lastElementChild.previousElementSibling.textContent,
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
  const race = document.querySelector("#race");
  const build = document.querySelector("#build");
  const searched = race.dataset.searched;
  const raceName = document.querySelector("#race-name");
  const searchedName = raceName.textContent;
  const performance = document.querySelector(".actions .metrics");
  const baseMetric = performance.innerHTML;
  const sim = document.querySelector(".actions .controls > a");
  const baseLink = sim?.getAttribute("href");
  const summaries = Array.from(document.querySelectorAll("[data-challenger-text]"), (el) => [
    el,
    el.textContent,
  ]);
  const buildLinks = Array.from(document.querySelectorAll("[data-build-link] > a"), (a) => [
    a,
    a.getAttribute("href"),
  ]);
  const differences = JSON.parse(document.querySelector("#race-data").textContent);
  let decoded = false;
  const undo = [];
  function replaceCell(cell, html) {
    const original = Array.from(cell.childNodes);
    undo.push(() => cell.replaceChildren(...original));
    cell.innerHTML = html;
  }
  function showRace(key) {
    const entry = Object.hasOwn(differences, key) && differences[key];
    const row = entry ? document.querySelector(`[data-select-race="${key}"]`) : null;
    const name = row?.querySelector(".race-choice")?.textContent ?? searchedName;
    raceName.textContent = name;
    faction.disabled = Boolean(entry);
    for (const button of segments.children) {
      button.disabled = faction.disabled;
      button.textContent =
        entry && button.dataset.faction === faction.value
          ? `${faction.value} (${name})`
          : button.dataset.faction;
    }
    performance.innerHTML = row
      ? row.querySelector(entry.challenger ? "[data-best-performance]" : "[data-performance]")
          .innerHTML
      : baseMetric;
    const delta = row?.querySelector(entry.challenger ? "[data-best-delta]" : "[data-delta]");
    document.querySelector("#race-delta").textContent = delta
      ? `${delta.textContent} from BiS`
      : "";
    if (sim) {
      if (entry && !decoded) {
        decodeSimLinks(baseLink, differences);
        decoded = true;
      }
      const url = entry ? entry.link : baseLink;
      sim.hidden = !url;
      if (url) sim.setAttribute("href", url);
    }
    for (const [el, searchedText] of summaries) {
      el.textContent = entry?.challenger ? el.dataset.challengerText : searchedText;
      el.hidden = !el.textContent;
    }
    if (!entry) return;
    const companion = row.querySelector("template[data-companion-hand]");
    const changes = new Map(
      Array.from(row.querySelectorAll("[data-changed]"), (el) => [el.dataset.changed, el]),
    );
    for (const panel of panels) {
      const slot = panel.id.slice(4);
      const change = changes.get(slot);
      const cells = panel.closest("tr").previousElementSibling.querySelectorAll(":scope > td");
      const note = document.createElement("p");
      note.className = "measured";
      note.textContent = change
        ? `Alternatives were measured for the ${searchedName} BiS.`
        : `Measured on ${searchedName}`;
      panel.querySelector("summary").after(note);
      undo.push(() => {
        note.remove();
        panel.classList.remove("challenger");
      });
      if (change) {
        panel.classList.add("challenger");
        replaceCell(panel.querySelector("summary"), "Alternatives<span hidden></span>");
        const details = (change.querySelector("template")?.content ?? change.querySelector("dd"))
          .children;
        for (const [i, cell] of cells.entries()) replaceCell(cell, details[i].innerHTML);
      } else if (companion?.dataset.companionHand === slot) {
        for (const [i, cell] of cells.entries())
          replaceCell(cell, companion.content.children[i].innerHTML);
        continue;
      } else if (Object.hasOwn(entry.enchants, slot)) {
        replaceCell(cells[1], entry.enchants[slot]);
      } else continue;
      const mark = document.createElement("small");
      mark.className = "race-mark";
      mark.textContent = change ? `${name} BiS` : `Re-optimized for ${name}`;
      cells[1].append(mark);
      undo.push(() => mark.remove());
    }
    loadIcons(gear);
  }
  function params() {
    const hash = location.hash.slice(1);
    return hash && !hash.includes("=")
      ? new URLSearchParams([["slot", hash]])
      : new URLSearchParams(hash);
  }
  function writeHash(key, side, slot) {
    const parts = new URLSearchParams();
    if (key !== searched) parts.set("race", key);
    if (side !== "Any") parts.set("faction", side.toLowerCase());
    if (slot) parts.set("slot", slot);
    const hash = parts.toString();
    history.pushState(null, "", location.pathname + location.search + (hash ? "#" + hash : ""));
    navigate();
  }
  function navigate() {
    while (undo.length) undo.pop()();
    for (const [anchor, path] of buildLinks) anchor.setAttribute("href", path + location.hash);
    const state = params();
    const option =
      Array.from(race.options).find((o) => o.value === state.get("race")) ??
      Array.from(race.options).find((o) => o.value === searched);
    if (option) option.selected = true;
    const side =
      option && option.value !== searched
        ? option.dataset.side.toLowerCase()
        : state.get("faction");
    const selected = Array.from(faction.options).find((o) => o.value.toLowerCase() === side);
    (selected ?? faction.options[0]).selected = true;
    filter();
    showRace(option?.value ?? searched);
    const target = document.getElementById(state.get("slot"));
    if (target?.matches(".slot-panel, #warnings")) {
      target.setAttribute("open", "");
      target.scrollIntoView();
    }
  }
  function chooseRace(key) {
    const option = Array.from(race.options).find((o) => o.value === key);
    writeHash(key, key === searched ? "Any" : option.dataset.side, params().get("slot"));
  }
  race.addEventListener("change", () => chooseRace(race.value));
  build.addEventListener("change", () => {
    location.href = location.origin + build.value + location.hash;
  });
  for (const row of document.querySelectorAll("[data-select-race]"))
    row.addEventListener("click", (event) => {
      if (!event.target.closest("a,details")) chooseRace(row.dataset.selectRace);
    });
  function changeFaction() {
    if (!faction.disabled) writeHash(searched, faction.value, params().get("slot"));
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
    writeHash(race.value ?? searched, faction.value, id);
  });
  window.addEventListener("hashchange", navigate);
  navigate();
}

// Expand copy ranges in the DEFLATE bit order used by the build-time encoder.
function decodeSimLinks(base, entries) {
  const [prefix, payload] = base.split("#");
  const dictionary = Array.from(atob(payload), (c) => c.charCodeAt(0));
  for (const entry of Object.values(entries)) {
    if (!Array.isArray(entry.link)) continue;
    const bytes = [];
    for (let i = 0; i < entry.link.length; i++) {
      const part = entry.link[i];
      if (typeof part === "string") {
        for (const c of atob(part)) bytes.push(c.charCodeAt(0));
      } else {
        const length = entry.link[++i];
        for (let j = 0; j < length; j++) {
          const offset = (part >> 3) + j;
          const word = dictionary[offset] | (dictionary[offset + 1] << 8);
          bytes.push((word >> (part % 8)) & 255);
        }
      }
    }
    entry.link = prefix + "#" + btoa(String.fromCharCode(...bytes));
    dictionary.push(...bytes);
  }
}
