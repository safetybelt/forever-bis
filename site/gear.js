import { warnings } from "./pages.js";
import { measuredWeapons } from "./weapon-partners.js";
import { picker } from "./picker.js";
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
  itemKey,
  itemLink,
  itemName,
  restriction,
  sameEquippedItem,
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
function memberSides(item) {
  const sides = factions.filter((f) => usable({ item }, f));
  return sides.length === factions.length ? "" : ` data-sides="${sides.join(" ")}"`;
}
function cooldown(item) {
  const seconds = item.long_cooldown_seconds;
  const duration =
    seconds >= 7200 && seconds % 3600 === 0 ? `${seconds / 3600} h` : `${seconds / 60} min`;
  return link("/methodology/#long-cooldown-trinkets", duration + " cooldown");
}
function cooldownName(item) {
  return (
    itemName(item) +
    (item.long_cooldown_seconds ? ` <span class="badge">${cooldown(item)}</span>` : "")
  );
}
const choiceFields = { name: cooldownName, link: itemLink, sources };
function choice(item, field) {
  const html = choiceFields[field](item);
  return item.identical?.length ? `<span data-choice=${field}>${html}</span>` : html;
}
function identicalChip(item, statAttributes = () => "") {
  if (!item.identical?.length) return "";
  const type = (m) =>
    m.weapon_type === "WeaponTypeFist"
      ? "Fist Weapon"
      : words(
          (m.weapon_type || m.armor_type || "").replace(/^(?:RangedWeapon|Weapon|Armor)Type/, ""),
        );
  const all = members(item);
  const types = [...new Set(all.map(type).filter(Boolean))].sort().join(", ");
  return `<details class=identical><summary>+${item.identical.length} identical</summary><strong>Identical for this spec</strong>
    <small data-types>${escapeHtml(types)}</small><ul>${rows(
      all,
      (m) =>
        `<li data-member="${itemKey(m)}"${memberSides(m)}${statAttributes(m)}>${cooldownName(m)}<small>${escapeHtml(type(m))}</small><p>${sources(m)}</p></li>`,
    )}</ul></details>`;
}
function objectiveLoss(row, objective) {
  return row.change.tie_with_bis
    ? 0
    : Math.max(0, (objective === "tmi" ? 1 : -1) * row.change[`${objective}_pct`]);
}
function alternative({ row, sides, visible, pinned, rank }, references, objective, mana, build) {
  const i = row.item,
    c = row.change;
  const items = handOrder(row);
  function differences(member, ref) {
    const gear =
      member === i ? items : items.map((item) => (item === i ? { ...member, slot: i.slot } : item));
    return statChanges(
      gear,
      row.paired_with || row.empty_partner || row.replaces_off_hand
        ? ref.hands
        : [ref.reference].filter(Boolean),
      build.stat_weights,
      objective,
      build.best.metrics,
    );
  }
  const defaults = Object.fromEntries(
    Object.entries(references).map(([view, ref]) => [view, differences(i, ref)]),
  );
  const attr = (key, html) => ` data-${key.toLowerCase()}="${escapeHtml(html)}"`;
  function variants(member) {
    const base = member === i ? defaults.Any : differences(member, references.Any);
    const custom = base !== defaults.Any;
    let attrs = custom ? attr("stats", base) : "";
    for (const [view, ref] of Object.entries(references)) {
      if (view === "Any") continue;
      const html = member === i ? defaults[view] : differences(member, ref);
      const fallback = member === i || custom ? base : defaults[view];
      if (html !== fallback) attrs += attr(view, html);
    }
    return attrs;
  }
  const duplicates = ["Any", ...factions, "Challenger"].filter((view) => {
    const equipped = references[view]?.item;
    return repeatsSetup(row, equipped, references[view]?.hands);
  });
  const exclude = duplicates.length ? ` data-equips="${duplicates.join(" ")}"` : "";
  const label = (item, html) =>
    html && row.paired_with ? `${item === i ? choice(i, "link") : itemLink(item)} · ${html}` : html;
  const enchants = items
    .map((item) => label(item, enchant(item)))
    .filter(Boolean)
    .join(" · ");
  const sourceDetails = items
    .map((item) => label(item, item === i ? choice(i, "sources") : sources(item)))
    .join("<br>");
  const name =
    items
      .map((item) =>
        item === i
          ? choice(i, "name") + identicalChip(i, (m) => (m === i ? "" : variants(m)))
          : itemName(item),
      )
      .join(" + ") + (row.replaces_off_hand ? "<small>Two-hander, replaces off hand</small>" : "");
  const usableSides =
    sides.length === factions.length + 1 ? "" : ` data-usable="${sides.join(" ")}"`;
  const delta = change(c, objective);
  const [value, error] = delta.split(" ± ");
  const loss = objectiveLoss(row, objective);
  const lossAttr = c.tie_with_bis
    ? ' class="tied"'
    : ` class=loss style=--amount:${Number(loss.toFixed(4))}`;
  const sourceAttr = i.identical?.length
    ? "data-sources"
    : `data-sources="${escapeHtml(i.sources.map((s) => s.category).join(" "))}"`;
  return `<tr ${i.long_cooldown_seconds ? "data-cooldown" : `data-rank=${rank}`} ${sourceAttr}${usableSides}${exclude}${pinned ? " data-pinned" : ""}${visible && !duplicates.includes("Any") ? "" : " hidden"}>
    <td>${pinned ? badge("Best two-hander") : ""}${name}${row.wowsims_link ? simLink(row) : ""}${enchants ? `<small>${enchants}</small>` : ""}</td><td>${sourceDetails}</td><td${lossAttr}>${value} <em>± ${error}</em> ${row.better_than_bis ? badge("Better than BiS") : c.tie_with_bis ? badge("Tied with BiS") : ""}
    ${mana ? manaChange(c) : ""}</td><td><div${variants(i)}>${defaults.Any}</div>${row.set_bonuses_lost?.length ? `<small class="lost">Lost · ${escapeHtml(row.set_bonuses_lost.join(", "))}</small>` : ""}</td></tr>`;
}
// Earlier runs published thousands of rows. Only emit records reachable under
// at least one combination of controls, retaining the publisher's rank order.
function reachable(group, pinTwoHander, sourceIds, objective, references, policy) {
  const ranked = new Map(),
    pins = new Map(),
    initial = new Set(),
    bounds = {};
  const position = new Map(group.map((row, i) => [row, i + 1]));
  // Equal measured changes share a bound, including distinct rows tied at the cutoff.
  const ends = new Map();
  const metric = (row) => row.change[objective + "_pct"];
  for (const row of group) ends.set(metric(row), position.get(row));
  // An undersized group was published in full, so every rank is certain for that group.
  const cutoff = (rows, size) => (rows[size - 1] ? ends.get(metric(rows[size - 1])) : group.length);
  const overall = cutoff(group, top);
  const bySource = sourceIds.map((cat) =>
    cutoff(
      group.filter((row) => matching(row, "Any", cat).length),
      perSource,
    ),
  );
  for (const side of ["Any", ...factions]) {
    const eligible = group.filter((a) => matching(a, side).length);
    const usableCutoff = side === "Any" ? 0 : cutoff(eligible, top);
    bounds[side] = bySource.map((category, index) =>
      Math.max(
        overall,
        category,
        usableCutoff,
        policy
          ? cutoff(
              eligible.filter((row) => matching(row, side, sourceIds[index]).length),
              perSource,
            )
          : 0,
      ),
    );
    const pin = pinTwoHander && eligible.find((row) => row.replaces_off_hand);
    if (pin) pins.set(pin, [...(pins.get(pin) ?? []), side]);
    const candidates = eligible.filter((row) => row !== pin);
    const keep = new Set();
    const allBound = Math.min(...bounds[side]);
    const equipped = references[side].item;
    const repeats = (row) => repeatsSetup(row, equipped, references[side].hands);
    const all = candidates
      .filter((row) => !repeats(row) && position.get(row) <= allBound)
      .slice(0, top);
    if (side === "Any") for (const row of all) initial.add(row);
    // A row shown under any combination must also qualify for a single on-category.
    // Keep an extra row in case the displayed item is removed from its own panel.
    for (const [index, cat] of sourceIds.entries()) {
      const found = candidates.filter(
        (a) => position.get(a) <= bounds[side][index] && matching(a, side, cat).length,
      );
      for (const row of found.slice(0, top + 1)) keep.add(row);
    }
    for (const row of keep) ranked.set(row, [...(ranked.get(row) ?? []), side]);
  }
  const entries = [
    ...Array.from(pins, ([row, sides]) => ({
      row,
      sides,
      pinned: true,
      visible: sides.includes("Any"),
    })),
    ...group
      .filter((row) => ranked.has(row))
      .map((row) => ({ row, sides: ranked.get(row), visible: initial.has(row) })),
  ];
  return { entries: entries.map((entry) => ({ ...entry, rank: position.get(entry.row) })), bounds };
}
function repeatsSetup(row, equipped, hands) {
  if (!equipped || !members(row.item).some((m) => sameItem(m, equipped))) return false;
  if (!row.wowsims_link) return true;
  const other = hands?.find((i) => i.slot !== row.item.slot);
  return (
    (row.item.enchant || 0) === (equipped.enchant || 0) &&
    (row.empty_partner ? !other : sameEquippedItem(other, row.paired_with))
  );
}
function sameItem(a, b) {
  return a.id === b.id && (a.random_suffix_id || 0) === (b.random_suffix_id || 0);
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
    } else if (row.empty_partner || (item.hand_type === "HandTypeTwoHand" && !row.paired_with)) {
      replacements.set(offHand, {});
    }
  }
  return replacements;
}
function slotReferences(slot, displayedGear) {
  const references = {};
  for (const [view, set] of Object.entries(displayedGear)) {
    const equipped = set.get(slot);
    const main = set.get(mainHand);
    const staff = slot === offHand && main?.hand_type === "HandTypeTwoHand" ? main : undefined;
    references[view] = {
      item: equipped,
      reference: equipped ?? staff,
      hands: [main, set.get(offHand)].filter(Boolean),
    };
    // A weapon alternative can replace both hands. Include the combination
    // when the source filter selects identical members in both equipped slots.
    const variants = [[view, references[view]]];
    const slots = slot === mainHand || slot === offHand ? [mainHand, offHand] : [slot];
    for (const position of slots) {
      const original = set.get(position);
      for (const [key, ref] of variants.slice()) {
        for (const twin of original?.identical ?? []) {
          const selected = { ...twin, slot: position };
          const next = {
            item: ref.item === original ? selected : ref.item,
            reference: ref.reference === original ? selected : ref.reference,
            hands: ref.hands.map((hand) => (hand === original ? selected : hand)),
          };
          const name = key + "_" + position + itemKey(twin);
          references[name] = next;
          variants.push([name, next]);
        }
      }
    }
  }
  return references;
}
function auditTable(entries, slot) {
  if (!entries) return "";
  const handLabel = (i) =>
    escapeHtml(i.name) +
    " #" +
    i.id +
    (i.random_suffix_id ? " · suffix " + i.random_suffix_id : "") +
    (i.enchant
      ? " · " + escapeHtml(i.enchant_name || "Enchant") + " #" + i.enchant
      : " · no enchant");
  const body = entries
    .map((row) => {
      const i = row.item,
        m = row.metric;
      const columns = [
        handLabel(i),
        row.hands.map(handLabel).join(" + "),
        escapeHtml(words(row.race)) + " · " + row.professions.map(escapeHtml).join(", "),
        i.sources.length ? sources(i) : "Source unverified",
        m.Mean.toFixed(2) + " ± " + m.Error95.toFixed(2),
        m.Samples,
        "",
        "",
        "",
      ];
      const attrs = ["Any", "Alliance", "Horde"]
        .map((side) => {
          const eligible = i.sources.filter((s) => side === "Any" || !s.side || s.side === side);
          return `data-audit-${side.toLowerCase()}="${[...new Set(eligible.map((s) => s.category))].join(" ")}"`;
        })
        .join(" ");
      return `<tr id="audit-${row.index}" data-audited data-audit-sides="Any ${row.sides.join(" ")}" ${attrs}>${columns.map((c) => "<td>" + c + "</td>").join("")}</tr>`;
    })
    .join("");
  return (
    "<section data-audit-block><h3>Audited setups</h3>" +
    table(
      [
        "Item and enchant",
        "Measured hands",
        "Race and professions",
        "Source",
        "Mean DPS ± 95% error",
        "Samples",
        "Rank",
        "Paired loss",
        "Tie",
      ],
      body,
    ) +
    "<p hidden data-audit-empty>Coverage: no saved original setup has verified eligibility for the selected race, faction and sources.</p></section>"
  );
}
function slotRow(slot, displayedGear, factionGear, r, objective, mana, sourceIds) {
  const gear = displayedGear.Any;
  const group = r.alternatives?.[slot] ?? [];
  const item = gear.get(slot);
  const staff = gear.get(mainHand);
  const original = {
    item,
    staff: slot === offHand && staff?.hand_type === "HandTypeTwoHand" ? staff : undefined,
  };
  const references = slotReferences(slot, displayedGear);
  const replacements = new Map();
  for (const [side, changes] of factionGear) {
    if (changes.has(slot)) replacements.set(side, changes.get(slot));
  }
  const other = references.Challenger?.reference;
  const base = references.Any.reference;
  const offHandChanged =
    slot === offHand && references.Challenger && !sameEquippedItem(base, other);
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
    return choice(row.item, "name") + identicalChip(row.item) + detail;
  });
  const gearCell = (render) => view((row) => (row?.item ? render(row.item) : ""));
  const grouped = objective === "dps" && r.weapon_partners && [mainHand, offHand].includes(slot);
  const twoHand = staff?.hand_type === "HandTypeTwoHand";
  const slotLabel = grouped
    ? slot === offHand
      ? "OH"
      : twoHand
        ? "Two-hander"
        : "MH"
    : words(slot);
  const equippedRow = `<tr data-slot="${escapeHtml(slot)}"${grouped && twoHand && slot === offHand ? " hidden" : ""}><th scope="row">${escapeHtml(slotLabel)}</th><td>${name}</td><td>${gearCell((i) => enchant(i) || "No enchant")}</td><td>${gearCell((i) => choice(i, "sources"))}</td></tr>`;
  if (grouped) return equippedRow;
  const equippedOffHand = gear.get(offHand);
  const { entries: alternatives, bounds } = reachable(
    group,
    slot === mainHand && item && equippedOffHand,
    sourceIds,
    objective,
    references,
    r.alternatives_policy,
  );
  const initial = alternatives.filter((entry) => entry.visible);
  const longRows = r.long_cooldown_alternatives?.[slot] ?? [];
  const count = initial.length + longRows.length;
  const largest = Math.max(0, ...initial.map((entry) => objectiveLoss(entry.row, objective)));
  const content = table(
    ["Item and enchant", "Source", `Change in ${objective.toUpperCase()}`, "Stat differences"],
    rows(alternatives, (entry) => alternative(entry, references, objective, mana, r)) +
      (longRows.length
        ? `<tr data-cooldown-heading><th colspan="4">Long cooldown, can't be used every fight</th></tr>` +
          rows(longRows, (row) =>
            alternative(
              {
                row,
                visible: true,
                sides: ["Any", ...factions.filter((side) => matching(row, side).length)],
              },
              references,
              objective,
              mana,
              r,
            ),
          )
        : ""),
  );
  const comparisons =
    r.audit_panels && r.weapon_partners && [mainHand, offHand].includes(slot)
      ? `<a href="#measured-weapons">Compare measured ${slot === mainHand ? "main" : "off"} hands</a>`
      : "";
  return `${equippedRow}<tr class="panel-row"><td colspan="4">
    ${comparisons}<details class="slot-panel"${offHandChanged ? " data-challenger-reference-changed" : ""} data-bounds='${JSON.stringify(bounds)}' style="--largest:${Number(largest.toFixed(4)) || 1}" id="alt-${escapeHtml(slot)}"><summary>${r.audit_panels?.[slot] ? "Provisional alternatives" : "Alternatives"} (<span>${count}</span>)</summary>
    ${content}${auditTable(r.audit_panels?.[slot], slot)}<p data-empty${group.length || longRows.length ? " hidden" : ""}>No option from the selected sources in this slot</p>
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
// Most changed slots can reuse the three fields already in the comparison
// row. Only emit another view when faction projection or identical items need it.
function challengerView(r, objective, factionGear, challenger) {
  if (!r.other_race_bis) return;
  const faction = settings.race_to_faction.value[r.other_race_bis.race];
  const { gear, replacements } = challenger;
  const searchedStaff =
    r.best.gear.find((i) => i.slot === mainHand)?.hand_type === "HandTypeTwoHand";
  return (slot, companion = false) => {
    const original = gear.get(slot);
    const staff = slot === offHand && gear.get(mainHand)?.hand_type === "HandTypeTwoHand";
    if (
      companion &&
      !replacements.has(slot) &&
      !factionGear.get(faction).has(slot) &&
      (slot !== offHand || searchedStaff === staff)
    )
      return "";
    if (!companion && !staff && !replacements.has(slot) && !original?.identical?.length) return "";
    const row = replacements.has(slot) ? replacements.get(slot) : { item: original, staff };
    const item = row?.item && {
      ...row.item,
      identical: row.item.identical?.filter((i) => usable({ item: i }, faction)),
    };
    const label = item
      ? choice(item, "name") + identicalChip(item)
      : row?.staff
        ? "Two-hander equipped"
        : row
          ? "Empty"
          : "No usable alternative published.";
    const note = row?.identical
      ? badge("Identical")
      : row?.change
        ? `<small>Change from BiS · ${change(row.change, objective)}</small>`
        : "";
    return `<template${companion ? ` data-companion-hand="${slot}"` : ""}><span>${label}${note}</span><small>${item ? enchant(item) || "No enchant" : ""}</small><span>${item ? choice(item, "sources") : ""}</span></template>`;
  };
}
function setSummary(result, tag, describe) {
  const searched = describe(result.best);
  const other = result.other_race_bis ? describe(result.other_race_bis.best) : searched;
  if (!searched && !other) return "";
  const override = other === searched ? "" : ` data-challenger-text="${escapeHtml(other)}"`;
  return `<${tag}${override}${searched ? "" : " hidden"}>${escapeHtml(searched)}</${tag}>`;
}

export function renderList(
  r,
  list,
  { pin, profile, published = r, heading = "", issues = [] } = {},
) {
  const objective = { dps: "dps", "tank-threat": "tps", "tank-survival": "tmi" }[list];
  const best = r.best,
    c = best.constraints;
  const name = r.talent_comparison.find((b) => b.id === r.build)?.name ?? r.build;
  const mana = hasMana(r);
  const gear = new Map(best.gear.map((item) => [item.slot, item]));
  const slots = [
    ...new Set([
      ...gear.keys(),
      ...Object.keys(r.audit_panels ?? {}),
      ...(r.other_race_bis?.best.gear.map((i) => i.slot) ?? []),
      ...Object.keys(r.alternative_slots ?? {}),
    ]),
  ].sort((a, b) => slotOrder.indexOf(a) - slotOrder.indexOf(b));
  const factionGear = new Map(
    factions.map((side) => [side, factionReplacements(r, slots, gear, side)]),
  );
  let challenger;
  if (r.other_race_bis) {
    // The picker reuses the searched gear row for an unchanged slot, including
    // its identical members. Use that same record for projections and stat differences.
    const set = new Map(
      r.other_race_bis.best.gear.map((item) => {
        const searched = gear.get(item.slot);
        return [item.slot, sameEquippedItem(item, searched) ? searched : item];
      }),
    );
    challenger = {
      gear: set,
      replacements: factionReplacements(
        r,
        slots,
        set,
        settings.race_to_faction.value[r.other_race_bis.race],
      ),
    };
  }
  function project(set, replacements) {
    const shown = new Map(set);
    for (const [slot, row] of replacements) shown.set(slot, row?.item);
    return shown;
  }
  const displayedGear = { Any: gear };
  for (const [side, replacements] of factionGear) displayedGear[side] = project(gear, replacements);
  if (challenger) displayedGear.Challenger = project(challenger.gear, challenger.replacements);
  const present = new Set();
  for (const item of [
    ...best.gear,
    ...(r.other_race_bis?.best.gear ?? []),
    ...Object.values(r.long_cooldown_alternatives ?? {})
      .flat()
      .map((row) => row.item),
    ...Object.values(r.alternatives ?? {})
      .flat()
      .flatMap(handOrder),
  ]) {
    for (const member of members(item))
      for (const source of member.sources) present.add(source.category);
  }
  for (const rows of Object.values(r.audit_panels ?? {}))
    for (const row of rows) for (const source of row.item.sources) present.add(source.category);
  const primaryWeapons = list === "dps" && r.weapon_partners;
  const handAudits = primaryWeapons
    ? [mainHand, offHand]
        .filter((slot) => r.audit_panels?.[slot])
        .map(
          (slot) =>
            `<section id="audit-${slot}">${auditTable(r.audit_panels[slot], slot)}</section>`,
        )
        .join("")
    : "";
  const weapons =
    primaryWeapons || r.audit_panels
      ? measuredWeapons(r, list, objective, present, { top, perSource, handAudits, published })
      : "";

  const sourceIds = Object.keys(categories).filter((category) => present.has(category));
  const lastTrinket = slots.findLast((slot) => slot.startsWith("ItemSlotTrinket"));
  const notes = new Map();
  for (const [slot, group] of Object.entries(r.long_cooldown_alternatives ?? {})) {
    for (const row of group) {
      if (!row.better_than_bis && !row.change.tie_with_bis) continue;
      const gain = row.change[objective + "_pct"] * (objective === "tmi" ? -1 : 1);
      for (const item of members(row.item)) {
        if (!notes.has(item.id) || gain > notes.get(item.id).gain)
          notes.set(item.id, { item, slot, gain, row });
      }
    }
  }
  const noteRows = rows([...notes.values()], ({ item, slot, gain, row }) => {
    const comparison = row.change.tie_with_bis
      ? "ties with"
      : `is technically ${percent(gain)} ± ${percent(row.change.error_pct)} better than`;
    const sides = ["Any", ...factions.filter((side) => usable({ item }, side))].join(" ");
    return `<tr data-view="${sides}"><td colspan="4"><small>${itemLink(item)} ${comparison} ${escapeHtml(gear.get(slot)?.name ?? "the empty trinket slot")}, but its ${cooldown(item)} means it can't be used every fight, so it isn't listed as BiS.<span data-measured-on hidden> Measured on ${escapeHtml(words(r.race))}</span></small></td></tr>`;
  });
  const renderSlot = (slot) =>
    slotRow(slot, displayedGear, factionGear, r, objective, mana, sourceIds);
  const gearRows = rows(slots, (slot) => {
    if (primaryWeapons && slot === offHand) return "";
    if (primaryWeapons && slot === mainHand) {
      const staffViews = Object.keys(displayedGear).filter(
        (view) => displayedGear[view].get(mainHand)?.hand_type === "HandTypeTwoHand",
      );
      return `<tbody class="weapon-group" aria-labelledby="weapon-heading" data-staff-views="${staffViews.join(" ")}">${renderSlot(mainHand)}${slots.includes(offHand) || Object.values(displayedGear).some((set) => set.get(offHand)) ? renderSlot(offHand) : ""}<tr class="panel-row"><td colspan="4">${weapons}</td></tr></tbody>`;
    }
    return `<tbody>${renderSlot(slot)}${slot === lastTrinket ? noteRows : ""}</tbody>`;
  });
  const constraints = c
    ? `<p class="note" id="tank-constraints"><b>Constraints</b> · Crit immune · ${list === "tank-threat" ? `TMI ceiling ${c.tmi_max.toFixed(1)} (${percent(c.tmi_margin_pct)} margin)` : `TPS floor ${c.tps_min.toFixed(1)} (${c.tps_rule === "melee_110" ? "110.00% melee" : "130.00% ranged"})`}</p>`
    : "";
  return `<section class="hero">${heading}<div class="subtitle">${escapeHtml(name)} · <span id="race-name">${escapeHtml(words(r.race))}</span>${setSummary(r, "span", (set) => rows(set.professions, (p) => " · " + words(p)))}${profile ? " · " + link("/methodology/", profile) : ""}</div>
    ${picker(r, list, published, objective, settings.race_to_faction.value, factionGear)}<span id="race-delta"></span>
    <div class="actions"><div class="metrics">${metrics(best.metrics, objective)}</div><div class="controls">${simLink(best)} ${rows(
      ["Talents", "Rotation"].filter((label) => r[label.toLowerCase()]),
      (label) =>
        `<button type="button" aria-expanded="false" aria-controls="${label.toLowerCase()}-panel" hidden>${label}</button>`,
    )}
    <label>Faction <select id="faction"><option value="Any" selected>Any</option><option value="Alliance">Alliance</option><option value="Horde">Horde</option></select></label><div class="segments" role="group" aria-label="Faction" hidden>${rows(["Any", ...factions], (f) => `<button type="button" data-faction="${f}">${f}</button>`)}</div></div></div>${buildPanels(r, name, pin)}</section>
    ${rows(r.page_notes, (n) => `<p class="note">${escapeHtml(n.text)}</p>`)}${constraints}
    <h2 id="gear-heading">Best in slot</h2>${warnings(issues, displayedGear)}${setSummary(r, "p", (set) => (set.set_bonuses?.length ? "Set bonuses · " + set.set_bonuses.join(", ") : ""))}
    <div class="sources" role="group" aria-label="Sources"><strong>Sources</strong>${rows(
      sourceIds,
      (id) =>
        `<button type="button" class="${id}" data-source="${id}" aria-pressed="true"><i></i>${id === "unknown" ? "Unknown" : categories[id]}</button>`,
    )}<button type="button" data-all>All</button><button type="button" data-none>None</button><span class="source-summary" aria-live="polite"></span></div>
    <div class="controls"><button type="button" id="expand">Expand all</button><button type="button" id="collapse">Collapse all</button></div>
    <div class="gear" data-top="${top}" data-per-source="${perSource}"><table aria-label="Best in slot gear">${gearRows}</table></div>
    ${primaryWeapons ? "" : weapons}
    ${rows(r.ties, (s, i) => setToggle(`Tied BiS set ${i + 1}`, s, objective))}
    ${rows(r.without_bonus, (b) => setToggle(`Without ${b.bonus}`, b.best, objective, change(b.change, objective)))}
    ${talentComparison(r, objective, published, list)}${raceComparison(r, objective, settings.race_to_faction.value, r.build !== published.build, challengerView(r, objective, factionGear, challenger))}`;
}
function setToggle(label, set, objective, delta = "") {
  const allowed = factions.filter((f) => set.gear.every((item) => usable({ item }, f))).join(" ");
  return `<details data-set="${allowed}"><summary>${escapeHtml(label)}</summary>${delta}${extraSet(set, objective)}</details>`;
}
