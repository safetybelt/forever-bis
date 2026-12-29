document.addEventListener("click", (event) => {
  if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey || event.button > 0) return;
  const anchor = event.target.closest?.("a[href]");
  if (anchor && new URL(anchor.getAttribute("href"), location.href).host !== location.host) {
    anchor.target = "_blank";
    anchor.rel = "noopener";
  }
});
function loadIcons(root) {
  for (const icon of root.querySelectorAll(
    ".item > i[data-i]:not(.loaded), i.spec-icon[data-i]:not(.loaded)",
  )) {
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

function updateWarnings(view, equippedChanges) {
  const line = document.querySelector("#warnings");
  const seen = new Set();
  for (const item of line.querySelectorAll("[data-warning]")) {
    const { slot, member, warning } = item.dataset;
    const selected = equippedChanges.get(slot);
    const equipped = selected ? selected === member : warning.split(" ").includes(view);
    item.hidden = !equipped || seen.has(member);
    if (!item.hidden) seen.add(member);
  }
  const count = seen.size;
  const issues = line.querySelector(".issue-count").textContent;
  line.hidden = !count && !issues;
  line.querySelector(".warning-separator").hidden = !count || !issues;
  line.querySelector(".effect-count").hidden = !count;
  line.querySelector(".effect-count span").textContent =
    `${count} item${count === 1 ? "" : "s"} in this BiS`;
}

function setupHeaderPanels() {
  const toggles = document.querySelectorAll(".actions [aria-controls]");
  let active;
  function toggle(next) {
    const closing = active;
    active = next === closing ? null : next;
    for (const button of toggles) {
      const panel = document.getElementById(button.getAttribute("aria-controls"));
      button.setAttribute("aria-expanded", String(active === button));
      panel.hidden = active !== button;
      panel.toggleAttribute("open", active === button);
    }
    if (!active) closing?.focus();
  }
  for (const button of toggles) {
    button.hidden = false;
    const panel = document.getElementById(button.getAttribute("aria-controls"));
    panel.querySelector("summary").hidden = true;
    panel.hidden = true;
    button.addEventListener("click", () => toggle(button));
  }
  document.addEventListener("keydown", (event) => {
    if (active && event.key === "Escape") toggle(active);
  });
  const copy = document.querySelector("#copy-talents");
  if (copy) {
    copy.hidden = false;
    copy.addEventListener("click", async () => {
      const input = document.querySelector("#talents-panel input");
      try {
        await navigator.clipboard.writeText(input.value);
      } catch {
        input.focus();
        input.select();
      }
    });
  }
}

function setupGear() {
  setupHeaderPanels();
  const faction = document.querySelector("#faction");
  const chips = Array.from(document.querySelectorAll("[data-source]"));
  let hiddenSources = new Set();
  const sourceSummary = document.querySelector(".source-summary");
  const gear = document.querySelector(".gear");
  const updateWeapons = setupMeasuredWeapons();
  const weaponPanel = gear.querySelector("#weapon-alternatives");
  const weaponMode = weaponPanel?.querySelector("#weapon-mode");
  const updateAlternatives = setupWeaponAlternatives(weaponPanel, gear.dataset);
  const panels = gear.querySelectorAll(".slot-panel[data-bounds]");
  const bounds = new Map(Array.from(panels, (panel) => [panel, JSON.parse(panel.dataset.bounds)]));
  const groupByChip = new WeakMap();
  function identicalGroup(chip) {
    if (groupByChip.has(chip)) return groupByChip.get(chip);
    // Gear rows can publish separate views for each faction.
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
    const group = { fields, members, selected: members[0] };
    groupByChip.set(chip, group);
    return group;
  }
  const segments = document.querySelector(".segments");
  segments.hidden = false;
  faction.closest("label").hidden = true;
  for (const button of segments.children)
    button.addEventListener("click", () => {
      Array.from(faction.options).find((o) => o.value === button.dataset.faction).selected = true;
      changeFaction();
    });
  function filter(challenger) {
    const view = challenger ? "Challenger" : faction.value;
    const equippedChanges = new Map();
    for (const button of segments.children)
      button.setAttribute("aria-pressed", String(button.dataset.faction === faction.value));
    const side = faction.value;
    for (const view of document.querySelectorAll("[data-view]"))
      view.hidden = !view.dataset.view.split(" ").includes(side);
    for (const race of document.querySelectorAll("[data-race]"))
      race.hidden = side !== "Any" && side !== race.dataset.race;
    for (const set of document.querySelectorAll("[data-set]"))
      set.hidden = side !== "Any" && !set.dataset.set.split(" ").includes(side);
    const sourcesOn = chips.filter((button) => !hiddenSources.has(button.dataset.source));
    const includesSource = (category) => !hiddenSources.has(category);
    updateWeapons(side, includesSource);
    if (weaponPanel) {
      const group = weaponPanel.closest(".weapon-group");
      const staff = group.dataset.staffViews.split(" ").includes(view);
      group.querySelector('[data-slot="ItemSlotMainHand"] th').textContent = staff
        ? "Two-hander"
        : "MH";
      const off = group.querySelector('[data-slot="ItemSlotOffHand"]');
      if (off) off.hidden = staff;
    }
    updateAlternatives(side, includesSource, sourcesOn.length);
    for (const block of document.querySelectorAll("[data-audit-block]")) {
      const lookup = block.querySelector("[data-audit-lookup]");
      const eligibleWeapons = new Set();
      let count = 0;
      for (const row of block.querySelectorAll("[data-audited]")) {
        const cats = row
          .getAttribute("data-audit-" + side.toLowerCase())
          .split(" ")
          .filter(Boolean);
        row.hidden =
          race.value !== searched ||
          !row.dataset.auditSides.split(" ").includes(side) ||
          !(hiddenSources.size === 0 || cats.some(includesSource));
        if (lookup && !row.hidden) {
          eligibleWeapons.add(row.dataset.focal);
          row.hidden = row.dataset.focal !== lookup.value;
        }
        if (!row.hidden) count++;
      }
      if (lookup) {
        for (const o of lookup.options)
          o.hidden = Boolean(o.value && !eligibleWeapons.has(o.value));
        if (lookup.value && !eligibleWeapons.has(lookup.value)) lookup.value = "";
        block.querySelector("[data-audit-empty]").textContent = eligibleWeapons.size
          ? "Choose a weapon to view the measured setups."
          : "No audited setup has corroborated coverage for this weapon, source, faction and race view.";
      }
      block.querySelector("[data-audit-empty]").hidden = count > 0;
    }
    for (const button of chips)
      button.setAttribute("aria-pressed", String(includesSource(button.dataset.source)));
    if (sourceSummary)
      sourceSummary.textContent =
        sourcesOn.length < chips.length
          ? `Showing ${sourcesOn.length} of ${chips.length} sources`
          : "";
    for (const chip of gear.querySelectorAll(".identical")) {
      const group = identicalGroup(chip);
      const { fields, members } = group;
      const eligible = members.filter((m) => side === "Any" || !m.sides || m.sides.includes(side));
      const matching = eligible.find((c) => c.categories.some(includesSource));
      chip.dataset.matches = String(Boolean(matching));
      const selected = matching ?? eligible[0];
      if (
        selected &&
        selected !== members[0] &&
        !chip.closest(".slot-panel, [data-view][hidden]")
      ) {
        equippedChanges.set(
          chip.closest("[data-slot]").dataset.slot,
          selected.element.dataset.member,
        );
      }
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
    updateWarnings(view, equippedChanges);
    for (const panel of panels) {
      const slot = panel.id.slice(4);
      const slots = ["ItemSlotMainHand", "ItemSlotOffHand"];
      const key = (
        view +
        (slots.includes(slot) ? slots : [slot])
          .filter((s) => equippedChanges.has(s))
          .map((s) => "_" + s + equippedChanges.get(s))
          .join("")
      ).toLowerCase();
      let count = 0;
      let ranked = 0;
      const cutoffs = bounds.get(panel)[side];
      const bound = Math.min(
        ...chips.flatMap((button, i) =>
          includesSource(button.dataset.source) ? [cutoffs[i]] : [],
        ),
      );
      const limit = Number(gear.dataset.top);
      for (const row of panel.querySelectorAll("[data-sources]")) {
        const pinned = row.hasAttribute("data-pinned");
        const cooldown = row.hasAttribute("data-cooldown");
        const group = row.querySelector(".identical");
        const matches = group
          ? group.dataset.matches === "true"
          : row.dataset.sources.split(" ").some(includesSource);
        const stat = row.lastElementChild.firstElementChild;
        if (stat.attributes.length || group) {
          if (!stat.hasAttribute("data-original")) stat.dataset.original = stat.innerHTML;
          const member = groupByChip.get(group)?.selected?.element;
          const html =
            member?.getAttribute("data-" + key) ??
            member?.dataset.stats ??
            stat.getAttribute("data-" + key) ??
            stat.dataset.original;
          if (stat.innerHTML !== html) stat.innerHTML = html;
        }
        row.hidden =
          sourcesOn.length === 0 ||
          row.dataset.equips?.split(" ").includes(view) ||
          (row.dataset.usable && !row.dataset.usable.split(" ").includes(side)) ||
          (!pinned &&
            (!matches || (!cooldown && (ranked >= limit || Number(row.dataset.rank) > bound))));
        if (!row.hidden) {
          count++;
          if (!pinned && !cooldown) ranked++;
        }
      }
      const heading = panel.querySelector("[data-cooldown-heading]");
      if (heading) heading.hidden = !panel.querySelector("[data-cooldown]:not([hidden])");
      const losses = Array.from(panel.querySelectorAll("[data-sources]:not([hidden]) > .loss"));
      const largest = Math.max(
        0,
        ...losses.map((cell) => Number(cell.style.getPropertyValue("--amount"))),
      );
      panel.style.setProperty("--largest", String(largest || 1));
      const audited = panel.querySelectorAll("[data-audited]:not([hidden])").length;
      panel.querySelector("summary span").textContent = audited
        ? count + " ordinary + " + audited + " audited"
        : count;
      const empty = panel.querySelector("[data-empty]");
      empty.hidden = count > 0 || audited > 0;
      empty.textContent = sourcesOn.length
        ? "No option from the selected sources in this slot"
        : "Pick at least one source";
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
    for (const note of document.querySelectorAll("[data-measured-on]")) note.hidden = !entry;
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
    const constraints = document.querySelector("#tank-constraints");
    if (constraints) {
      const failure = !entry?.challenger && row?.querySelector("[data-tank-failure]");
      constraints.hidden = Boolean(failure);
      document.querySelector("#gear-heading").textContent = failure
        ? failure.textContent
        : "Best in slot";
    }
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
    if (
      weaponPanel &&
      entry.challenger &&
      (changes.has("ItemSlotMainHand") || changes.has("ItemSlotOffHand"))
    ) {
      const results = weaponPanel.querySelector("[data-weapon-results]");
      const note = weaponPanel.querySelector("[data-weapon-challenger]");
      results.hidden = true;
      note.hidden = false;
      undo.push(() => {
        results.hidden = false;
        note.hidden = true;
      });
    }
    for (const equipped of gear.querySelectorAll("[data-slot]")) {
      const slot = equipped.dataset.slot;
      const panel = document.getElementById("alt-" + slot);
      const change = changes.get(slot);
      const changedReference =
        entry.challenger && panel?.hasAttribute("data-challenger-reference-changed");
      const cells = equipped.querySelectorAll(":scope > td");
      if (panel) {
        const note = document.createElement("p");
        note.className = "measured";
        note.textContent =
          change && !changedReference
            ? `Alternatives were measured for the ${searchedName} BiS.`
            : `Measured on ${searchedName}`;
        panel.querySelector("summary").after(note);
        undo.push(() => {
          note.remove();
          panel.classList.remove("challenger");
        });
        if (change || changedReference) {
          panel.classList.add("challenger");
          replaceCell(
            panel.querySelector("summary"),
            (panel.querySelector("[data-audit-block]")
              ? "Provisional alternatives"
              : "Alternatives") + "<span hidden></span>",
          );
        }
      }
      if (change) {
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
  }
  function params() {
    const hash = location.hash.slice(1);
    return hash && !hash.includes("=")
      ? new URLSearchParams([["slot", hash]])
      : new URLSearchParams(hash);
  }
  let currentSlot;
  function writeHash(key, side, slot, followSlot = false) {
    const parts = new URLSearchParams();
    if (key !== searched) parts.set("race", key);
    if (side !== "Any") parts.set("faction", side.toLowerCase());
    const hidden = chips.map((b) => b.dataset.source).filter((id) => hiddenSources.has(id));
    if (hidden.length) parts.set("hide", hidden.join(","));
    if (weaponMode && weaponMode.value !== "all") parts.set("weapons", weaponMode.value);
    if (slot) parts.set("slot", slot);
    const hash = parts.toString().replace(/(hide=[^&]*)/, (part) => part.replaceAll("%2C", ","));
    history.pushState(null, "", location.pathname + location.search + (hash ? "#" + hash : ""));
    navigate(followSlot);
  }
  function navigate(followSlot = false) {
    while (undo.length) undo.pop()();
    for (const [anchor, path] of buildLinks) anchor.setAttribute("href", path + location.hash);
    const state = params();
    if (weaponMode) {
      const selected = [...weaponMode.options].find(
        (o) => o.value === state.get("weapons") && !o.hasAttribute("disabled"),
      );
      (selected ?? weaponMode.options[0]).selected = true;
    }
    hiddenSources = new Set(
      (state.get("hide") ?? "")
        .split(",")
        .filter((id) => chips.some((b) => b.dataset.source === id)),
    );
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
    showRace(option?.value ?? searched);
    filter(differences[option?.value]?.challenger);
    const slot = state.get("slot");
    if (followSlot || slot !== currentSlot) {
      const handLink = ["alt-ItemSlotMainHand", "alt-ItemSlotOffHand", "measured-weapons"].includes(
        slot,
      );
      const target = document.getElementById(slot) ?? (handLink ? weaponPanel : null);
      if (target === weaponPanel && weaponPanel) {
        weaponPanel.open = true;
        weaponPanel.scrollIntoView();
      }
      if (target?.closest("#weapon-alternatives") && target !== weaponPanel) {
        for (
          let parent = target.closest("details");
          parent;
          parent = parent.parentElement.closest("details")
        )
          parent.open = true;
      }
      if (target?.matches("[data-audited]")) {
        target.closest("details").open = true;
        target.scrollIntoView();
      }
      if (target?.matches('#measured-weapons, section[id^="audit-"]')) target.scrollIntoView();
      if (target?.matches(".slot-panel, #warnings")) {
        target.setAttribute("open", "");
        target.scrollIntoView();
      }
    }
    currentSlot = slot;
  }
  function chooseRace(key) {
    const option = Array.from(race.options).find((o) => o.value === key);
    writeHash(key, key === searched ? "Any" : option.dataset.side, params().get("slot"));
  }
  weaponMode?.addEventListener("change", () =>
    writeHash(race.value ?? searched, faction.value, params().get("slot")),
  );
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
  document.querySelector(".sources").addEventListener("click", (event) => {
    const button = event.target.closest("button");
    if (!button) return;
    if (button.hasAttribute("data-all")) hiddenSources.clear();
    else if (button.hasAttribute("data-none"))
      hiddenSources = new Set(chips.map((b) => b.dataset.source));
    else if (!hiddenSources.delete(button.dataset.source)) hiddenSources.add(button.dataset.source);
    writeHash(race.value ?? searched, faction.value, params().get("slot"));
  });
  for (const [id, open] of [
    ["expand", true],
    ["collapse", false],
  ])
    document.getElementById(id).addEventListener("click", () => {
      for (const panel of panels) panel.toggleAttribute("open", open);
      weaponPanel?.toggleAttribute("open", open);
    });
  document.addEventListener("click", (event) => {
    const anchor = event.target.closest(
      'a[href^="#alt-"], a[href^="#audit-"], a[href="#warnings"], a[href="#measured-weapons"]',
    );
    if (
      !anchor ||
      event.button > 0 ||
      event.ctrlKey ||
      event.metaKey ||
      event.shiftKey ||
      event.altKey
    )
      return;
    event.preventDefault();
    const id = anchor.getAttribute("href").slice(1);
    writeHash(race.value ?? searched, faction.value, id, true);
  });
  document.querySelector("[data-audit-lookup]")?.addEventListener("change", () => navigate());
  window.addEventListener("hashchange", () => navigate());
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

function setupMeasuredWeapons() {
  const section = document.querySelector(".weapon-comparison");
  if (!section) return () => {};
  const output = section.querySelector("[data-selected-setup]");
  section.addEventListener("click", (event) => {
    const row = event.target.closest("[data-select-setup]")?.closest("tr");
    if (row) {
      row.closest("details").append(output);
      output.dataset.requestId = row.dataset.request;
      const [setup, mh, oh, value, change] = Array.from(row.children, (cell) => cell.textContent);
      const metric = row.closest("table").querySelectorAll("th")[3].textContent;
      output.textContent = `Selected setup · ${setup} · MH: ${mh} · OH: ${oh} · ${value} ${metric} · ${change} vs BiS`;
    }
  });
  const alternateStyles =
    {
      pair: ["two_hand"],
      two_hand: ["pair"],
      main_hand_only: ["pair", "two_hand"],
    }[section.dataset.referenceStyle] ?? [];
  const panels = Array.from(section.querySelectorAll("[data-hand-panel]"), (panel) => {
    const list = panel.querySelector("[data-weapons]");
    const groups = Array.from(list.children, (details) => ({
      details,
      records: Array.from(details.querySelectorAll("[data-request]")),
    }));
    const more = panel.querySelector("[data-more-weapons]");
    let visible = [];
    function paginate() {
      const all = more.getAttribute("aria-expanded") === "true";
      more.hidden = visible.length <= 5;
      more.textContent = all ? "Show first five weapons" : "Show all weapons";
      visible.forEach(({ details }, i) => {
        details.hidden = !all && i >= 5;
      });
    }
    more.addEventListener("click", () => {
      more.setAttribute("aria-expanded", String(more.getAttribute("aria-expanded") !== "true"));
      paginate();
    });
    return (side, includesSource) => {
      visible = [];
      let alternate;
      for (const { details, records } of groups) {
        const eligible = records.filter((row) => {
          row.hidden =
            !row.dataset.allowed.split(" ").includes(side) ||
            !row.dataset.origin.split(" ").some(includesSource);
          if (
            !row.hidden &&
            alternateStyles.includes(row.dataset.style) &&
            (!alternate || Number(row.dataset.order) < Number(alternate.dataset.order))
          )
            alternate = row;
          return !row.hidden;
        });
        details.hidden = !eligible.length;
        if (!eligible.length) continue;
        const leader = eligible[0];
        details.querySelector("[data-best]").textContent = leader.dataset.leader;
        const count = details.querySelector("[data-partners]");
        if (count) {
          const n = new Set(
            eligible.filter((r) => r.dataset.style === "pair").map((r) => r.dataset.partner),
          ).size;
          count.textContent = `${n} measured partner${n === 1 ? "" : "s"}`;
        }
        visible.push({ details, order: Number(leader.dataset.order) });
      }
      visible.sort((a, b) => a.order - b.order);
      for (const { details } of visible) list.append(details);
      panel.querySelector("[data-no-setups]").hidden = Boolean(visible.length);
      paginate();
      return alternate;
    };
  });
  return (side, includesSource) => {
    const summary = section.querySelector("[data-alternate-style]");
    const alternate = panels
      .map((update) => update(side, includesSource))
      .filter(Boolean)
      .sort((a, b) => Number(a.dataset.order) - Number(b.dataset.order))[0];
    summary.textContent = alternate
      ? `Best measured alternate style · ${alternate.querySelector("button").textContent} · ${alternate.lastElementChild.textContent} vs BiS`
      : "No measured alternate style under these filters.";
    output.textContent = "";
    delete output.dataset.requestId;
  };
}

function setupWeaponAlternatives(panel, limits) {
  if (!panel) return () => {};
  const records = JSON.parse(panel.querySelector("script").textContent);
  const source = panel.querySelector("[data-weapon-fragments]").content.children;
  const fragments = Array.from(source, (el) => el.innerHTML);
  const empty = panel.querySelector("[data-weapon-empty]");
  const list = panel.querySelector("[data-weapon-list]");
  const noMatches = empty.textContent;
  const ref = panel.querySelector("[data-weapon-results]").dataset;
  const selector = panel.querySelector("#weapon-mode");
  function scaleVisibleBars() {
    let largest = 0;
    for (const bar of list.querySelectorAll(".weapon-change")) {
      if (!bar.closest("details:not([open]), [hidden]")) {
        largest = Math.max(largest, Number(bar.style.getPropertyValue("--amount")));
      }
    }
    panel.style.setProperty("--largest", String(largest || 1));
  }
  // Native toggle events from nested partner and identical disclosures do not bubble.
  panel.addEventListener("toggle", scaleVisibleBars, true);
  return (side, includesSource, chipCount) => {
    const limit = Number(chipCount === 1 ? limits.perSource : limits.top);
    const modeTarget = panel.querySelector("[data-mode-target]");
    const replacing = [...selector.options].find((o) => o.value === selector.value)?.dataset
      .reference;
    modeTarget.hidden = !replacing;
    modeTarget.textContent = replacing ? "Replacing " + replacing : "";
    const { groups, qualifying } = selectWeaponSetups(
      records,
      side,
      includesSource,
      limit,
      selector.value,
      ref,
    );
    list.querySelector("tbody").innerHTML = weaponRowsHtml(
      groups,
      (i) => fragments[i],
      selector.value,
    );
    const reference = panel.previousElementSibling.querySelector("[data-replacement-sides]");
    const changedHands = !panel.querySelector("[data-weapon-challenger]").hidden;
    reference.hidden =
      !changedHands && !reference.dataset.replacementSides.split(" ").includes(side);
    panel.querySelector("[data-weapon-count]").textContent = changedHands ? 0 : groups.length;
    empty.hidden = Boolean(groups.length);
    list.hidden = !groups.length;
    scaleVisibleBars();
    empty.textContent = chipCount ? noMatches : "Pick at least one source";
    panel.dataset.qualifying = qualifying;
  };
}
