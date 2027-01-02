import {
  buildPath,
  buildRowId,
  raceKey,
  badge,
  decimal,
  escapeHtml,
  externalLink,
  link,
  number,
  rows,
  table,
  upstream,
  words,
} from "./html.js";
import { enchant, sources, itemName, itemLink, sameEquippedItem, wowhead } from "./items.js";

export const percent = (n) => `${n.toFixed(2)}%`;
export const simLink = (set) =>
  set.wowsims_link ? externalLink(set.wowsims_link, "Open in wowsims") : "";
export function change(c, objective) {
  const absolute = objective === "dps" && c.dps_delta != null;
  const value = absolute ? c.dps_delta : c[`${objective}_pct`];
  const sign = value < 0 ? "−" : value > 0 ? "+" : "";
  if (absolute) return `${sign}${decimal(Math.abs(value))} DPS`;
  return `${sign}${percent(Math.abs(value))} ± ${percent(c.error_pct)}`;
}
export function metrics(m, objective) {
  return (
    rows(
      objective === "dps"
        ? ["dps"]
        : [objective, ...["tps", "tmi", "dps"].filter((k) => k !== objective)],
      (k) =>
        `<span class="metric"><small>${k.toUpperCase()}</small> ${decimal(m[k].Mean)} <em>± ${m[k].Error95.toFixed(1)}</em></span>`,
    ) +
    (objective !== "dps"
      ? `<span class="metric"><small>Chance of death</small> ${percent(100 * m.chance_of_death)}</span>`
      : "")
  );
}
const points = (t) => t?.trees.map((tree) => tree.points).join("/") ?? "";
export function buildPanels(result, name, pin) {
  const { talents, rotation } = result;
  return `<div class="build-panels">${
    talents
      ? `<details id="talents-panel"><summary>Talents</summary><h3>${escapeHtml(name)} · ${points(talents)}</h3>
  <div class="talent-trees">${rows(
    talents.trees,
    (tree) =>
      `<div><h4>${escapeHtml(tree.name)} · ${tree.points}</h4><ul>${rows(
        talents.picks.filter((p) => p.tree === tree.name),
        (p) => `<li>${wowhead("spell", p.spell_id, p.name)} · ${p.rank}/${p.max_rank}</li>`,
      )}</ul></div>`,
  )}
  </div><div class="controls"><label>Talent string <input readonly value="${escapeHtml(talents.string)}"></label><button type="button" id="copy-talents" hidden>Copy</button></div></details>`
      : ""
  }
  ${rotation ? `<details id="rotation-panel"><summary>Rotation</summary>${simLink(result.best)}${pin ? " · " + externalLink(`${upstream}/blob/${pin}/${rotation.upstream_file}`, "Upstream APL") : ""}</details>` : ""}</div>`;
}
export const hasMana = (r) =>
  Boolean(
    r.best.metrics.mana_left ||
      r.talent_comparison.some(
        (b) =>
          b.best.metrics.mana_left ||
          b.change.mana_left_delta ||
          b.change.mana_left_pct ||
          b.change.seconds_oom_delta ||
          b.change.seconds_oom_pct,
      ),
  );
export function talentComparison(r, objective, published, list) {
  const mana = hasMana(r);
  return (
    "<h2>Talent comparison</h2>" +
    table(
      [
        "Build",
        "Points",
        "Performance",
        "Change from BiS",
        ...(mana ? ["Mana left", "Time out of mana"] : []),
        "Simulation",
      ],
      rows(
        r.talent_comparison,
        (
          b,
        ) => `<tr id="${escapeHtml(buildRowId(b.id))}"${b.id === r.build ? ' aria-current="page"' : ""}><th scope="row" data-build-link>${buildPath(published, list, b) ? link(buildPath(published, list, b), b.name) : escapeHtml(b.name)}<small>${escapeHtml(b.purpose)}</small>${b.screened ? "Screened · shorter gear search" : ""}</th>
    <td>${points(b.talents)}</td><td>${metrics(b.best.metrics, objective)}</td><td>${change(b.change, objective)}</td>
    ${mana ? `<td>${number(b.best.metrics.mana_left)}</td><td>${number(b.best.metrics.seconds_oom)} s</td>` : ""}<td>${simLink(b.best)}</td></tr>`,
      ),
    )
  );
}
function raceGear(best, challenger, factionView) {
  const old = new Map(best.gear.map((i) => [i.slot, i]));
  const next = new Map(challenger.gear.map((i) => [i.slot, i]));
  const slots = [...new Set([...old.keys(), ...next.keys()])].filter(
    (slot) => !sameEquippedItem(old.get(slot), next.get(slot)),
  );
  const hands = ["ItemSlotMainHand", "ItemSlotOffHand"];
  const setupChanged = hands.some((slot) => old.get(slot)?.id !== next.get(slot)?.id);
  // A paired faction replacement or the two-hander placeholder can change in
  // the other hand even when its underlying item did not change.
  const companion = setupChanged
    ? rows(
        hands.filter((slot) => !slots.includes(slot)),
        (slot) => factionView(slot, true),
      )
    : "";
  if (!slots.length) return `Same gear as BiS ${simLink(challenger)}`;
  return `<details><summary>Gear changes (${slots.length})</summary><dl>${rows(slots, (slot) => {
    const item = next.get(slot);
    return `<div data-changed="${escapeHtml(slot)}"><dt>${escapeHtml(words(slot))}</dt><dd><span>${item ? itemName(item) : "Empty"}</span><small>${item ? enchant(item) || "No enchant" : ""}</small><span>${item ? sources(item) : ""}</span></dd>${factionView(slot)}</div>`;
  })}</dl>${simLink(challenger)}</details>${companion}`;
}
// Match RaceResult.ImprovesDPS, including older rows without a signed gap.
function improvesDPS(row, searchedMean) {
  const c = row.change;
  if (c.tie_with_bis) return false;
  if (c.dps_delta != null) return c.dps_delta > 0;
  if (searchedMean === 0 || (c.dps_pct === 0 && c.error_pct === 0))
    return row.set.metrics.dps.Mean > searchedMean;
  return c.dps_pct > c.error_pct;
}
function tankFailure(set) {
  const c = set.constraints;
  if (!c) return "Constraint evidence unavailable";
  const reasons = [];
  if (!c.crit_immune) reasons.push("Vulnerable to crits");
  if (c.tps_min != null && set.metrics.tps.Mean < c.tps_min)
    reasons.push(
      `TPS ${decimal(set.metrics.tps.Mean)} below floor ${decimal(c.tps_min)} (shortfall ${decimal(c.tps_shortfall)})`,
    );
  if (c.tmi_max != null && set.metrics.tmi.Mean > c.tmi_max)
    reasons.push(
      `TMI ${decimal(set.metrics.tmi.Mean)} above ceiling ${decimal(c.tmi_max)} (excess ${decimal(c.tmi_excess)})`,
    );
  return reasons.join(" · ");
}
export function raceComparison(r, objective, factions, isBuild, factionView) {
  let bestRace = r.race;
  let bestScore = 0;
  for (const row of r.race_comparison ?? []) {
    let score;
    if (objective === "dps") {
      if (!improvesDPS(row, r.best.metrics.dps.Mean)) continue;
      score = row.set.metrics.dps.Mean;
    } else {
      const set = r.other_race_bis?.race === row.race ? r.other_race_bis.best : row.set;
      if (row.race === r.race || tankFailure(set)) continue;
      const m = set.metrics[objective],
        base = r.best.metrics[objective];
      score = (m.Mean - base.Mean) * (objective === "tmi" ? -1 : 1);
      if (score <= Math.hypot(m.Error95, base.Error95)) continue;
    }
    if (score > bestScore) {
      bestRace = row.race;
      bestScore = score;
    }
  }
  return (
    "<h2>Race comparison</h2>" +
    table(
      ["Race", "Faction", "Performance", "Change from BiS", "Unavailable gear"],
      rows(r.race_comparison, (race) => {
        const challenger = r.other_race_bis?.race === race.race && r.other_race_bis.best;
        const best =
          objective === "dps"
            ? challenger || (isBuild && race.race === bestRace)
            : race.race === bestRace;
        const failure = objective !== "dps" && tankFailure(race.set);
        const bisMean = r.best.metrics[objective].Mean;
        const bestDelta =
          challenger && bisMean
            ? percent(100 * (challenger.metrics[objective].Mean / bisMean - 1))
            : "";
        return `<tr data-select-race="${escapeHtml(raceKey(race.race))}" data-race="${escapeHtml(factions[race.race])}"><th scope="row"><button type="button" class="race-choice">${escapeHtml(words(race.race))}</button> ${best ? badge("Best race") : ""}</th>
    <td>${escapeHtml(factions[race.race])}</td><td><span data-performance>${metrics(race.set.metrics, objective)}</span>${failure ? `<small><span data-tank-failure>Measurement · ${failure}</span> · ${simLink(race.set)}</small>` : ""}${challenger ? `<small>Best gear</small><span data-best-performance>${metrics(challenger.metrics, objective)}</span>` : ""}</td><td><span data-delta>${change(race.change_from_bis ?? race.change, objective)}</span>${bestDelta ? `<small>Best gear · <span data-best-delta>${bestDelta}</span></small>` : ""}</td>
    <td>${rows(race.unavailable_items, (i) => `<div>${itemLink(i, `#alt-${i.slot}`)}</div>`) || "—"}${challenger ? raceGear(r.best, challenger, factionView) : isBuild && race.race === bestRace ? "<small>Gear searched on " + escapeHtml(words(r.race)) + "</small>" : ""}</td></tr>`;
      }),
    )
  );
}
