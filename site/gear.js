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

function names(row) {
  const { item, paired_with: pair } = row;
  const ordered = item.slot === offHand ? [pair, item] : [item, pair];
  return (
    ordered.filter(Boolean).map(itemName).join(" + ") +
    (row.replaces_off_hand ? "<small>Two-hander, replaces off hand</small>" : "")
  );
}
function manaChange(c) {
  const mana = c.mana_left_pct != null ? percent(c.mana_left_pct) : number(c.mana_left_delta);
  const oom =
    c.seconds_oom_pct != null ? percent(c.seconds_oom_pct) : `${number(c.seconds_oom_delta)} s`;
  return `<small>Mana left ${mana} · Time out of mana ${oom}</small>`;
}
function alternative(row, reference, equippedOffHand, objective, mana, visible) {
  const i = row.item,
    c = row.change;
  const items = [i, row.paired_with].filter(Boolean);
  const compared = [reference, row.replaces_off_hand && equippedOffHand].filter(Boolean);
  const allowed = factions.filter((f) => usable(row, f)).join(" ");
  return `<tr data-sources="${escapeHtml(i.sources.map((s) => s.category).join(" "))}" data-usable="${allowed}"${visible ? "" : " hidden"}>
    <td>${names(row)}<small>${items.map(enchant).filter(Boolean).join(" · ")}</small></td><td>${items.map(sources).join("")}</td><td>${change(c, objective)} ${c.tie_with_bis ? badge("Tied with BiS") : ""}
    ${mana ? manaChange(c) : ""}</td><td>${statChanges(items, compared)}${row.set_bonuses_lost?.length ? `<small>Lost · ${escapeHtml(row.set_bonuses_lost.join(", "))}</small>` : ""}</td></tr>`;
}
// Earlier runs published thousands of rows. Only emit records reachable under
// at least one combination of controls, retaining the publisher's rank order.
function reachable(group) {
  const keep = new Set();
  for (const faction of ["", ...factions]) {
    const candidates = group.filter((a) => usable(a, faction));
    for (const row of candidates.slice(0, top)) keep.add(row);
    for (const cat of Object.keys(categories)) {
      const matching = candidates.filter((a) => a.item.sources.some((s) => s.category === cat));
      for (const row of matching.slice(0, perSource)) keep.add(row);
    }
  }
  return group.filter((row) => keep.has(row));
}

function views(original, replacements, render) {
  if (!replacements.size) return render(original);
  const unchanged = ["Any", ...factions.filter((f) => !replacements.has(f))].join(" ");
  return (
    `<div data-view="${unchanged}">${render(original)}</div>` +
    rows([...replacements], ([f, row]) => `<div hidden data-view="${f}">${render(row)}</div>`)
  );
}
function slotRow(slot, reference, r, objective, mana, emptyHand) {
  const group = r.alternatives?.[slot] ?? [];
  const restrictions = (r.restricted_alternatives ?? []).filter(
    (opt) => opt.slot === reference.slot,
  );
  const original = { item: reference };
  const replacements = new Map();
  for (const faction of factions) {
    if (usable(original, faction)) continue;
    const replacement = restrictions.find(
      (opt) =>
        opt.restriction.faction &&
        opt.restriction.faction !== faction &&
        opt.best_without &&
        usable(opt.best_without, faction),
    );
    replacements.set(faction, replacement?.best_without ?? group.find((a) => usable(a, faction)));
  }
  const unavailable = "No usable alternative published.";
  const bestWithout = rows(restrictions, (opt) => {
    const row = opt.best_without;
    const sides = ["Any", ...factions.filter((f) => !row || usable(row, f))].join(" ");
    const detail = row
      ? `${names(row)} ${change(row.change, objective)}`
      : "No alternative published.";
    return `<small data-view="${sides}">${escapeHtml(restriction(opt.restriction, reference.sources))} · Best without restriction · ${detail}</small>`;
  });
  const candidates = r.alternative_slots?.[slot]?.candidates;
  const name = views(original, replacements, (row) =>
    row
      ? `${row === original && emptyHand ? "Two-hander equipped" : names(row)}${row === original ? bestWithout : `<small>Change from BiS · ${change(row.change, objective)}</small>`}`
      : unavailable,
  );
  const enchantCell = views(original, replacements, (row) => (row ? enchant(row.item) : ""));
  const sourceCell = views(original, replacements, (row) => (row ? sources(row.item) : ""));
  const ref = views(original, replacements, (row) => (row ? names(row) : unavailable));
  const delta = views(original, replacements, (row) =>
    row === original ? "BiS · 0.00%" : row ? change(row.change, objective) : "—",
  );
  const equippedOffHand = r.best.gear.find((i) => i.slot === offHand);
  const content = table(
    ["Item and enchant", "Source", `Change in ${objective.toUpperCase()}`, "Stat differences"],
    `<tr class="reference"><td>${ref}<div>${enchantCell}</div></td><td>${sourceCell}</td><td>${delta}</td><td>Reference</td></tr>` +
      rows(reachable(group), (row, i) =>
        alternative(row, reference, equippedOffHand, objective, mana, i < top),
      ),
  );
  return `<tr><th scope="row">${escapeHtml(words(slot))}</th><td>${name}</td><td>${enchantCell}</td><td>${sourceCell}</td></tr><tr class="panel-row"><td colspan="4">
    <details class="slot-panel" id="alt-${escapeHtml(slot)}"><summary>Alternatives (<span>${Math.min(group.length, top)}</span>)</summary>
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
export function renderList(r, list, { pin, profile, warnings = "" } = {}) {
  const objective = { dps: "dps", "tank-threat": "tps", "tank-survival": "tmi" }[list];
  const best = r.best,
    c = best.constraints;
  const name = r.talent_comparison.find((b) => b.id === r.build)?.name ?? r.build;
  const mana = hasMana(r);
  const staff = best.gear.find((i) => i.slot === mainHand && i.hand_type === "HandTypeTwoHand");
  const slots = rows(
    best.gear,
    (i) =>
      slotRow(i.slot, i, r, objective, mana, false) +
      (i === staff && r.alternative_slots?.[offHand]
        ? slotRow(offHand, i, r, objective, mana, true)
        : ""),
  );
  const constraints = c
    ? `<p class="note"><b>Constraints</b> · Crit immune · ${list === "tank-threat" ? `TMI ceiling ${c.tmi_max.toFixed(1)} (${percent(c.tmi_margin_pct)} margin)` : `TPS floor ${c.tps_min.toFixed(1)} (${c.tps_rule === "melee_110" ? "110.00% melee" : "130.00% ranged"})`}</p>`
    : "";
  return `<div class="subtitle">${escapeHtml([name, words(r.race), ...(best.professions ?? []).map(words)].join(" · "))}</div>
    <div class="metrics">${metrics(best.metrics, objective)}</div><div class="controls">${simLink(best)} ${profile ? link("/methodology/", profile) : ""}
    <label>Faction <select id="faction"><option value="Any" selected>Any</option><option value="Alliance">Alliance</option><option value="Horde">Horde</option></select></label></div>
    ${rows(r.page_notes, (n) => `<p class="note">${escapeHtml(n.text)}</p>`)}${warnings}${buildPanels(r, name, pin)}${constraints}
    <h2>Best in slot</h2>${best.set_bonuses?.length ? `<p>Set bonuses · ${escapeHtml(best.set_bonuses.join(", "))}</p>` : ""}
    <div class="controls"><label>Filter by source <select id="source"><option value="" selected>All sources</option>${rows(Object.entries(categories), ([k, v]) => `<option value="${k}">${v}</option>`)}</select></label>
    <button type="button" id="expand">Expand all</button><button type="button" id="collapse">Collapse all</button></div>
    <div class="gear" data-top="${top}" data-per-source="${perSource}">${table(["Slot", "Item", "Enchant", "Source"], slots)}</div>
    ${rows(r.ties, (s, i) => setToggle(`Tied BiS set ${i + 1}`, s, objective))}
    ${rows(r.without_bonus, (b) => setToggle(`Without ${b.bonus}`, b.best, objective, change(b.change, objective)))}
    ${talentComparison(r, objective)}${raceComparison(r, objective, settings.race_to_faction.value)}
    <script defer src="/filter.js"></script>`;
}
function setToggle(label, set, objective, delta = "") {
  const allowed = factions.filter((f) => set.gear.every((item) => usable({ item }, f))).join(" ");
  return `<details data-set="${allowed}"><summary>${escapeHtml(label)}</summary>${delta}${extraSet(set, objective)}</details>`;
}
