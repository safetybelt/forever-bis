import settings from "../config/settings.json" with { type: "json" };
import { badge, escapeHtml, link, number, rows, table, words } from "./html.js";
import {
  buildPanels,
  change,
  hasMana,
  metrics,
  percent,
  raceComparison,
  simLink,
  talentComparison,
} from "./comparisons.js";
import {
  categories,
  enchant,
  itemLink,
  itemName,
  restriction,
  sources,
  statChanges,
  usable,
} from "./items.js";
const { top, per_source: perSource } = settings.alternatives;
const factions = ["Alliance", "Horde"];
const mainHand = "ItemSlotMainHand",
  offHand = "ItemSlotOffHand";
const slotOrder = [
  "Head",
  "Neck",
  "Shoulder",
  "Back",
  "Chest",
  "Wrist",
  "Hands",
  "Waist",
  "Legs",
  "Feet",
  "Finger1",
  "Finger2",
  "Trinket1",
  "Trinket2",
  "MainHand",
  "OffHand",
  "Ranged",
].map((name) => `ItemSlot${name}`);
function handOrder(row) {
  const { item, paired_with: pair } = row;
  return (item.slot === offHand ? [pair, item] : [item, pair]).filter(Boolean);
}
function names(row) {
  return (
    handOrder(row).map(itemName).join(" + ") +
    (row.replaces_off_hand ? "<small>Two-hander, replaces off hand</small>" : "")
  );
}
function manaChange(c) {
  const mana = c.mana_left_pct != null ? percent(c.mana_left_pct) : number(c.mana_left_delta);
  const oom =
    c.seconds_oom_pct != null ? percent(c.seconds_oom_pct) : `${number(c.seconds_oom_delta)} s`;
  return `<small>Mana left ${mana} · Time out of mana ${oom}</small>`;
}
function members(item) {
  return [item, ...(item.identical ?? [])];
}
function matching(row, side, category) {
  return members(row.item).filter(
    (item) =>
      (side === "Any" || usable({ item, paired_with: row.paired_with }, side)) &&
      (!category || item.sources.some((s) => s.category === category)),
  );
}
function asRepresentative(item, chosen) {
  return {
    ...chosen,
    slot: item.slot,
    hand_type: item.hand_type,
    enchant: item.enchant,
    enchant_name: item.enchant_name,
    enchant_spell_id: item.enchant_spell_id,
    identical: members(item).filter((member) => member !== chosen),
  };
}
function memberData(item) {
  const sides = ["Any", ...factions.filter((f) => usable({ item }, f))];
  return `data-sides="${sides.join(" ")}" data-categories="${escapeHtml(item.sources.map((s) => s.category).join(" "))}"`;
}
function variants(item, render) {
  if (!item.identical?.length) return render(item);
  return `<span data-choices>${members(item)
    .map((m, i) => `<span data-choice ${memberData(m)}${i ? " hidden" : ""}>${render(m)}</span>`)
    .join("")}</span>`;
}
function identicalChip(item) {
  if (!item.identical?.length) return "";
  const type = (m) =>
    m.weapon_type === "WeaponTypeFist"
      ? "Fist Weapon"
      : words(
          (m.weapon_type || m.armor_type || "").replace(/^(?:RangedWeapon|Weapon|Armor)Type/, ""),
        );
  const all = members(item);
  const types = [...new Set(all.map(type).filter(Boolean))].sort().join(", ");
  return `<details class="identical"><summary class="badge">+${item.identical.length} identical</summary><strong>Identical for this spec</strong>
    <small data-types>${escapeHtml(types)}</small><ul>${rows(
      all,
      (m) =>
        `<li ${memberData(m)} data-type="${escapeHtml(type(m))}">${itemName(m)} · ${escapeHtml(type(m))}<div>${sources(m)}</div></li>`,
    )}</ul></details>`;
}
function objectiveLoss(row, objective) {
  return row.change.tie_with_bis
    ? 0
    : Math.max(0, (objective === "tmi" ? 1 : -1) * row.change[`${objective}_pct`]);
}
function alternative({ row, sides, visible, pinned }, reference, equippedOffHand, objective, mana) {
  const i = row.item,
    c = row.change;
  const items = handOrder(row);
  const compared = [reference, row.replaces_off_hand && equippedOffHand].filter(Boolean);
  const label = (item, html) => (html && row.paired_with ? `${itemLink(item)} · ${html}` : html);
  const enchants = items
    .map((item) =>
      item === i && row.paired_with
        ? variants(i, (m) => label(m, enchant(i)))
        : label(item, enchant(item)),
    )
    .filter(Boolean)
    .join(" · ");
  const sourceDetails = items
    .map((item) =>
      item === i ? variants(i, (m) => label(m, sources(m))) : label(item, sources(item)),
    )
    .join("<br>");
  const name =
    items
      .map((item) => (item === i ? variants(i, itemName) + identicalChip(i) : itemName(item)))
      .join(" + ") + (row.replaces_off_hand ? "<small>Two-hander, replaces off hand</small>" : "");
  const usableSides =
    sides.length === factions.length + 1 ? "" : ` data-usable="${sides.join(" ")}"`;
  const delta = change(c, objective);
  const [value, error] = delta.split(" ± ");
  const loss = objectiveLoss(row, objective);
  const lossAttr = c.tie_with_bis
    ? ' class="tied"'
    : ` class=loss style=--amount:${Number(loss.toFixed(4))}`;
  return `<tr data-sources="${escapeHtml(
    members(i)
      .flatMap((m) => m.sources.map((s) => s.category))
      .join(" "),
  )}"${usableSides}${pinned ? " data-pinned" : ""}${visible ? "" : " hidden"}>
    <td>${pinned ? badge("Best two-hander") : ""}${name}${enchants ? `<small>${enchants}</small>` : ""}</td><td>${sourceDetails}</td><td${lossAttr}>${value} <em>± ${error}</em> ${c.tie_with_bis ? badge("Tied with BiS") : ""}
    ${mana ? manaChange(c) : ""}</td><td>${statChanges(items, compared)}${row.set_bonuses_lost?.length ? `<small class="lost">Lost · ${escapeHtml(row.set_bonuses_lost.join(", "))}</small>` : ""}</td></tr>`;
}
// Earlier runs published thousands of rows. Only emit records reachable under
// at least one combination of controls, retaining the publisher's rank order.
function reachable(group, pinTwoHander) {
  const ranked = new Map(),
    pins = new Map();
  const initial = new Set();
  for (const side of ["Any", ...factions]) {
    const eligible = side === "Any" ? group : group.filter((a) => matching(a, side).length);
    const pin = pinTwoHander && eligible.find((row) => row.replaces_off_hand);
    if (pin) pins.set(pin, [...(pins.get(pin) ?? []), side]);
    const candidates = pin ? eligible.filter((row) => row !== pin) : eligible;
    const keep = new Set(candidates.slice(0, top));
    if (side === "Any") for (const row of keep) initial.add(row);
    for (const cat of Object.keys(categories)) {
      const found = candidates.filter((a) => matching(a, side, cat).length);
      for (const row of found.slice(0, perSource)) keep.add(row);
    }
    for (const row of keep) ranked.set(row, [...(ranked.get(row) ?? []), side]);
  }
  return [
    ...Array.from(pins, ([row, sides]) => ({
      row,
      sides,
      pinned: true,
      visible: sides.includes("Any"),
    })),
    ...group
      .filter((row) => ranked.has(row))
      .map((row) => ({
        row,
        sides: ranked.get(row),
        visible: initial.has(row),
      })),
  ];
}
function views(original, replacements, render) {
  if (!replacements.size) return render(original);
  const unchanged = ["Any", ...factions.filter((f) => !replacements.has(f))].join(" ");
  return (
    `<div data-view="${unchanged}">${render(original)}</div>` +
    rows([...replacements], ([f, row]) => `<div hidden data-view="${f}">${render(row)}</div>`)
  );
}
// Project a measured replacement onto the slots it occupies. A two-hander
// is the off-hand panel's reference even though that gear slot has no item.
function factionReplacements(r, slots, gear, faction) {
  const replacements = new Map();
  for (const slot of slots) {
    const item = gear.get(slot);
    if (!item || replacements.has(slot) || usable({ item }, faction)) continue;
    const twin = matching({ item }, faction)[0];
    if (twin) {
      const replacement = asRepresentative(item, twin);
      replacements.set(slot, { item: replacement, identical: true });
      if (slot === mainHand && item.hand_type === "HandTypeTwoHand")
        replacements.set(offHand, { staff: replacement, identical: true });
      continue;
    }
    const restriction = r.restricted_alternatives?.find(
      (opt) =>
        opt.slot === slot &&
        opt.restriction.faction &&
        opt.restriction.faction !== faction &&
        opt.best_without &&
        usable(opt.best_without, faction),
    );
    let row =
      restriction?.best_without ?? r.alternatives?.[slot]?.find((a) => matching(a, faction).length);
    if (row && !usable(row, faction))
      row = { ...row, item: asRepresentative(row.item, matching(row, faction)[0]) };
    if (!row) {
      replacements.set(slot, null);
      if (slot === mainHand && item.hand_type === "HandTypeTwoHand")
        replacements.set(offHand, null);
      continue;
    }
    for (const replacement of handOrder(row)) {
      replacements.set(replacement.slot, { item: replacement, change: row.change });
    }
    if (row.replaces_off_hand || row.item.hand_type === "HandTypeTwoHand") {
      replacements.set(offHand, { staff: row.item, change: row.change });
    } else if (item.hand_type === "HandTypeTwoHand" && !row.paired_with) {
      replacements.set(offHand, {});
    }
  }
  return replacements;
}
function slotRow(slot, gear, factionGear, r, objective, mana) {
  const group = r.alternatives?.[slot] ?? [];
  const item = gear.get(slot);
  const staff = gear.get(mainHand);
  const original = {
    item,
    staff: slot === offHand && staff?.hand_type === "HandTypeTwoHand" ? staff : undefined,
  };
  const reference = original.item ?? original.staff;
  const replacements = new Map();
  for (const [side, changes] of factionGear) {
    if (changes.has(slot)) replacements.set(side, changes.get(slot));
  }
  const view = (render) => views(original, replacements, render);
  const unavailable = "No usable alternative published.";
  const restrictions = (r.restricted_alternatives ?? []).filter((opt) => opt.slot === slot);
  const bestWithout = rows(restrictions, (opt) => {
    const row = opt.best_without;
    const sides = ["Any", ...factions.filter((f) => !row || usable(row, f))].join(" ");
    const detail = row
      ? `${names(row)} ${change(row.change, objective)}`
      : "No alternative published.";
    return `<small data-view="${sides}">${escapeHtml(restriction(opt.restriction, item?.sources ?? []))} · Best without restriction · ${detail}</small>`;
  });
  const candidates = r.alternative_slots?.[slot]?.candidates;
  const name = view((row) => {
    if (!row) return unavailable;
    if (!row.item) return row.staff ? "Two-hander equipped" : "Empty";
    const detail =
      row === original
        ? bestWithout
        : row.identical
          ? badge("Identical")
          : `<small>Change from BiS · ${change(row.change, objective)}</small>`;
    return variants(row.item, itemName) + identicalChip(row.item) + detail;
  });
  const gearCell = (render) => view((row) => (row?.item ? render(row.item) : ""));
  const refCell = (render, empty = "") =>
    view((row) => {
      const ref = row?.item ?? row?.staff;
      if (ref) return render(ref);
      return !row && empty ? unavailable : empty;
    });
  const delta = view((row) =>
    row === original
      ? "BiS · 0.00%"
      : row?.identical
        ? "Identical"
        : row?.change
          ? change(row.change, objective)
          : "—",
  );
  const equippedOffHand = gear.get(offHand);
  const alternatives = reachable(group, slot === mainHand && item && equippedOffHand);
  const initial = alternatives.filter((entry) => entry.visible);
  const count = initial.length;
  const largest = Math.max(0, ...initial.map((entry) => objectiveLoss(entry.row, objective)));
  const content = table(
    ["Item and enchant", "Source", `Change in ${objective.toUpperCase()}`, "Stat differences"],
    `<tr class="reference"><td>${refCell((i) => variants(i, itemName) + identicalChip(i), "Empty slot")}<div>${refCell(enchant)}</div></td><td>${refCell((i) => variants(i, sources))}</td><td>${delta}</td><td>Reference</td></tr>` +
      rows(alternatives, (entry) =>
        alternative(entry, reference, equippedOffHand, objective, mana),
      ),
  );
  return `<tr><th scope="row">${escapeHtml(words(slot))}</th><td>${name}</td><td>${gearCell((i) => enchant(i) || "No enchant")}</td><td>${gearCell((i) => variants(i, sources))}</td></tr><tr class="panel-row"><td colspan="4">
    <details class="slot-panel" style="--largest:${Number(largest.toFixed(4)) || 1}" id="alt-${escapeHtml(slot)}"><summary>Alternatives (<span>${count}</span>)</summary>
    ${content}<p data-empty${group.length ? " hidden" : ""}>No alternatives in this slot</p>
    ${candidates != null ? `<small>Best of ${number(candidates)} candidates</small>` : ""}</details></td></tr>`;
}
function extraSet(set, objective) {
  return `<div class="metrics">${metrics(set.metrics, objective)}</div>${simLink(set)}
    ${set.professions?.length ? `<p>Professions · ${escapeHtml(set.professions.map(words).join(", "))}</p>` : ""}
    ${set.set_bonuses?.length ? `<p>Set bonuses · ${escapeHtml(set.set_bonuses.join(", "))}</p>` : ""}
    ${table(
      ["Slot", "Item and enchant", "Source"],
      rows(
        set.gear,
        (i) =>
          `<tr><th scope="row">${escapeHtml(words(i.slot))}</th><td>${itemName(i)}<small>${enchant(i)}</small></td><td>${sources(i)}</td></tr>`,
      ),
    )}`;
}
export function renderList(r, list, { pin, profile, heading = "", warnings = "" } = {}) {
  const objective = { dps: "dps", "tank-threat": "tps", "tank-survival": "tmi" }[list];
  const best = r.best,
    c = best.constraints;
  const name = r.talent_comparison.find((b) => b.id === r.build)?.name ?? r.build;
  const mana = hasMana(r);
  const gear = new Map(best.gear.map((item) => [item.slot, item]));
  const slots = [...new Set([...gear.keys(), ...Object.keys(r.alternative_slots ?? {})])].sort(
    (a, b) => slotOrder.indexOf(a) - slotOrder.indexOf(b),
  );
  const factionGear = factions.map((side) => [side, factionReplacements(r, slots, gear, side)]);
  const gearRows = rows(
    slots,
    (slot) => `<tbody>${slotRow(slot, gear, factionGear, r, objective, mana)}</tbody>`,
  );
  const constraints = c
    ? `<p class="note"><b>Constraints</b> · Crit immune · ${list === "tank-threat" ? `TMI ceiling ${c.tmi_max.toFixed(1)} (${percent(c.tmi_margin_pct)} margin)` : `TPS floor ${c.tps_min.toFixed(1)} (${c.tps_rule === "melee_110" ? "110.00% melee" : "130.00% ranged"})`}</p>`
    : "";
  return `<section class="hero">${heading}<div class="subtitle">${escapeHtml([name, words(r.race), ...(best.professions ?? []).map(words)].join(" · "))}${profile ? " · " + link("/methodology/", profile) : ""}</div>
    <div class="actions"><div class="metrics">${metrics(best.metrics, objective)}</div><div class="controls">${simLink(best)} ${buildPanels(r, name, pin)}
    <label>Faction <select id="faction"><option value="Any" selected>Any</option><option value="Alliance">Alliance</option><option value="Horde">Horde</option></select></label><div class="segments" role="group" aria-label="Faction" hidden>${rows(["Any", ...factions], (f) => `<button type="button" data-faction="${f}">${f}</button>`)}</div></div></div></section>
    ${rows(r.page_notes, (n) => `<p class="note">${escapeHtml(n.text)}</p>`)}${warnings}${constraints}
    <h2>Best in slot</h2>${best.set_bonuses?.length ? `<p>Set bonuses · ${escapeHtml(best.set_bonuses.join(", "))}</p>` : ""}
    <div class="controls"><label>Filter by source <select id="source"><option value="" selected>All sources</option>${rows(Object.entries(categories), ([k, v]) => `<option value="${k}">${v}</option>`)}</select></label>
    <button type="button" id="expand">Expand all</button><button type="button" id="collapse">Collapse all</button></div>
    <div class="gear" data-top="${top}" data-per-source="${perSource}"><table aria-label="Best in slot gear">${gearRows}</table></div>
    ${rows(r.ties, (s, i) => setToggle(`Tied BiS set ${i + 1}`, s, objective))}
    ${rows(r.without_bonus, (b) => setToggle(`Without ${b.bonus}`, b.best, objective, change(b.change, objective)))}
    ${talentComparison(r, objective)}${raceComparison(r, objective, settings.race_to_faction.value)}
    <script defer src="/filter.js"></script>`;
}
function setToggle(label, set, objective, delta = "") {
  const allowed = factions.filter((f) => set.gear.every((item) => usable({ item }, f))).join(" ");
  return `<details data-set="${allowed}"><summary>${escapeHtml(label)}</summary>${delta}${extraSet(set, objective)}</details>`;
}
