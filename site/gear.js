import { badge, escapeHtml, estimate, link, number, rows, table, words } from "./html.js";

export const categories = {
  raid: "Raid",
  dungeon: "Dungeon",
  crafted: "Crafted",
  quest: "Quest",
  vendor: "Vendor",
  reputation: "Reputation",
  world_drop: "World drop",
  pvp: "PvP",
  unknown: "Source unknown",
};
export function source(s) {
  const zone = s.zone || (s.zone_id && `Zone #${s.zone_id}`);
  const npc = s.npc || s.drop_name || (s.npc_id && `NPC #${s.npc_id}`);
  const details = {
    raid: [s.condition, npc, zone],
    dungeon: [s.condition, npc, zone],
    crafted: [
      s.profession && words(s.profession),
      s.binding?.toLowerCase() !== "unknown" && s.binding,
    ],
    quest: [s.quest || (s.quest_id && `Quest #${s.quest_id}`), s.side],
    vendor: [s.condition, npc, zone],
    reputation: [s.faction || (s.faction_id && `Faction #${s.faction_id}`), s.standing],
    world_drop: [s.condition, zone],
    pvp: [s.pvp_rank],
    unknown: [],
  };
  return [categories[s.category], ...details[s.category]].filter(Boolean).join(" · ");
}
function restriction(r, sources) {
  if (r.kind === "profession")
    return ["Requires", words(r.profession), r.skill_rank].filter(Boolean).join(" ");
  if (r.kind === "faction") return `${r.faction} only`;
  return (
    [
      ...new Set(
        sources
          .filter((s) => s.side === r.faction)
          .map((s) => `${r.faction} ${categories[s.category].toLowerCase()}`),
      ),
    ].join(" / ") || `${r.faction} source`
  );
}
function itemLink(i) {
  return link(`https://www.wowhead.com/forever/item=${i.id}`, i.name);
}
function itemCells(i, pairedWith, replacesOffHand) {
  const pair = i.slot === "ItemSlotOffHand" ? [pairedWith, i] : [i, pairedWith];
  const name = pairedWith ? pair.map(itemLink).join(" + ") : itemLink(i);
  return `<td class="item${i.new_item ? " new" : ""}"><strong>${name}</strong>${replacesOffHand ? "<small>Two-hander, replaces off hand</small>" : ""} ${i.new_item ? badge("New item") : ""} ${rows(i.restrictions, (r) => badge(restriction(r, i.sources)))}
  ${i.unsimulated_effect ? link("#warnings", "Unsimulated effect") : ""}<small>Item ${i.id} · ilvl ${i.ilvl}${i.enchant ? ` · ${escapeHtml(i.enchant_name)} (#${i.enchant})` : ""}</small></td>
  <td>${rows(i.sources, (s) => `<div>${escapeHtml(source(s))}</div>`)}</td>`;
}
function metrics(m) {
  const data = [
    ["DPS", estimate(m.dps)],
    ["TPS", estimate(m.tps)],
  ];
  if (m.tmi) data.push(["TMI", estimate(m.tmi)]);
  if (m.chance_of_death != null)
    data.push(["Chance of death", `${number(100 * m.chance_of_death)}%`]);
  return rows(data, ([k, v]) => `<span class="metric"><small>${k}</small> ${v}</span>`);
}
function changes(c, objective) {
  const data = [
    ["DPS", c.dps_pct],
    ["TPS", c.tps_pct],
    ["TMI", c.tmi_pct],
  ];
  const values = data
    .filter(([, v]) => v != null)
    .map(([k, v]) => `${k} ${number(v)}%${k === objective ? ` ± ${number(c.error_pct)}%` : ""}`);
  if (c.chance_of_death_delta != null)
    values.push(`Death chance ${number(100 * c.chance_of_death_delta)} pp`);
  const mana = c.mana_left_pct != null ? `${number(c.mana_left_pct)}%` : number(c.mana_left_delta);
  const oom =
    c.seconds_oom_pct != null
      ? `${number(c.seconds_oom_pct)}%`
      : `${number(c.seconds_oom_delta)} s`;
  values.push(`Mana left ${mana}`, `Time out of mana ${oom}`);
  return `${values.join(" · ")} ${c.tie_with_bis ? badge("Tied with BiS") : ""}`;
}
function gear(set, offHandRow = "") {
  return `<div class="metrics">${metrics(set.metrics)}</div>
  ${set.professions?.length ? `<p>Professions · ${escapeHtml(set.professions.map(words).join(", "))}</p>` : ""}
  ${set.set_bonuses?.length ? `<p>Set bonuses · ${escapeHtml(set.set_bonuses.join(", "))}</p>` : ""}
  ${table(
    ["Slot", "Item and enchant", "Source"],
    rows(
      set.gear,
      (i) =>
        `<tr><th scope="row">${escapeHtml(words(i.slot))}</th>${itemCells(i)}</tr>${i.slot === "ItemSlotMainHand" ? offHandRow : ""}`,
    ),
  )}`;
}
function alternative(a, objective, filterable = false) {
  return `<tr${filterable ? ` data-sources="${escapeHtml(a.item.sources.map((s) => s.category).join(" "))}"` : ""}>${itemCells(a.item, a.paired_with, a.replaces_off_hand)}
  <td>${changes(a.change, objective)}${a.set_bonuses_lost?.length ? `<small>Lost · ${escapeHtml(a.set_bonuses_lost.join(", "))}</small>` : ""}</td></tr>`;
}
const altHeaders = ["Alternative", "Source", "Change from BiS"];
function alternatives(result, objective, prefix, offHandInGear) {
  const groups = result.alternatives ?? {};
  const slots = new Set([...result.best.gear.map((i) => i.slot), ...Object.keys(groups)]);
  if (offHandInGear) slots.delete("ItemSlotOffHand");
  const options = new Set(
    Object.values(groups).flatMap((group) =>
      (group ?? []).flatMap((a) => a.item.sources.map((s) => s.category)),
    ),
  );
  return `<section class="alternatives"><h3>Per-slot alternatives</h3>
  ${options.size ? `<label hidden data-filter>Filter by source <select><option value="">All sources</option>${rows([...options].sort(), (c) => `<option value="${escapeHtml(c)}">${categories[c]}</option>`)}</select></label>` : ""}
  ${rows(
    [...slots],
    (slot) =>
      `<section id="${escapeHtml(prefix + slot)}"><h4>${escapeHtml(words(slot))}</h4>${
        groups[slot]?.length
          ? `${table(
              altHeaders,
              rows(groups[slot], (a) => alternative(a, objective, true)),
            )}<p hidden data-no-matches>No matching alternatives.</p>`
          : "<p>No alternatives published.</p>"
      }</section>`,
  )}</section>`;
}
function searchResult(result, builds, objective, prefix) {
  const build = builds?.find((b) => b.id === result.build);
  const staff = result.best.gear.find(
    (i) => i.slot === "ItemSlotMainHand" && i.hand_type === "HandTypeTwoHand",
  );
  const offHand = staff && result.alternative_slots?.ItemSlotOffHand;
  const alternativesForHand = result.alternatives?.ItemSlotOffHand ?? [];
  const offHandRow = offHand
    ? `<tr id="${escapeHtml(prefix)}ItemSlotOffHand"><th scope="row">Off Hand</th><td colspan="2">Two-hander equipped
    <details><summary>Alternatives (${alternativesForHand.length})</summary>${table(
      altHeaders,
      `<tr>${itemCells(staff)}<td>BiS · 0%</td></tr>` +
        rows(alternativesForHand, (a) => alternative(a, objective)),
    )}</details></td></tr>`
    : "";
  return `<p class="subtitle">${escapeHtml(build?.name ?? result.build)} · ${escapeHtml(words(result.race))}</p>${gear(result.best, offHandRow)}
  ${rows(result.ties, (s, i) => `<details><summary>Tied BiS set ${i + 1}</summary>${gear(s)}</details>`)}
  ${result.restricted_alternatives?.length ? "<h3>Restricted items</h3>" : ""}${rows(
    result.restricted_alternatives,
    (r) => {
      const i = result.best.gear.find((i) => i.slot === r.slot);
      return `<h4>${escapeHtml(words(r.slot))} · ${escapeHtml(i?.name ?? "")} ${badge(restriction(r.restriction, i?.sources ?? []))}</h4>
    ${r.best_without ? table(["Best without restriction", "Source", "Change from BiS"], alternative(r.best_without, objective)) : "<p>No alternative published.</p>"}`;
    },
  )}
  ${alternatives(result, objective, prefix, offHand)}
  ${rows(result.without_bonus, (b) => `<details><summary>Without ${escapeHtml(b.bonus)}</summary><p>${changes(b.change, objective)}</p>${gear(b.best)}</details>`)}`;
}
export function renderList(result, list) {
  const objective = { dps: "DPS", "tank-threat": "TPS", "tank-survival": "TMI" }[list];
  const c = result.best.constraints;
  const constraints = c
    ? `<p class="note"><b>Constraints</b> · Crit immune · ${list === "tank-threat" ? `TMI ceiling ${number(c.tmi_max)} (${number(c.tmi_margin_pct)}% margin)` : `TPS floor ${number(c.tps_min)} (${c.tps_rule === "melee_110" ? "110% melee" : "130% ranged"})`}</p>`
    : "";
  return `${constraints}<h2>Best in slot</h2>${searchResult(result, result.talent_comparison, objective, "alt-")}
  <h2>Talent comparison</h2>${table(
    ["Build", "Performance", "Change from BiS"],
    rows(
      result.talent_comparison,
      (b) =>
        `<tr><th scope="row">${escapeHtml(b.name)}<small>${escapeHtml(b.purpose)}</small>${b.screened ? "Screened · shorter gear search" : ""}</th><td>${metrics(b.best.metrics)}<small>Mana left ${number(b.best.metrics.mana_left)} · ${number(b.best.metrics.seconds_oom)} s out of mana</small></td><td>${changes(b.change, objective)}</td></tr>`,
    ),
  )}
  <h2>Race comparison</h2>${table(
    ["Race", "Performance", "Change from BiS", "Unavailable gear"],
    rows(
      result.race_comparison,
      (r) =>
        `<tr><th scope="row">${escapeHtml(words(r.race))}</th><td>${metrics(r.set.metrics)}</td><td>${changes(r.change, objective)}</td><td>${rows(r.unavailable_items, (i) => `<div>${link(`#alt-${i.slot}`, i.name)}</div>`) || "—"}</td></tr>`,
    ),
  )}
  ${result.other_race_bis ? `<h2>Challenger-race BiS</h2>${searchResult(result.other_race_bis, result.talent_comparison, objective, "challenger-alt-")}` : ""}
  <script defer src="/filter.js"></script>`;
}
