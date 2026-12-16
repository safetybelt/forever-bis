import { badge, escapeHtml, link, number, rows, table, upstream, words } from "./html.js";
import { itemDetail, wowhead } from "./items.js";

export const percent = (n) => `${n.toFixed(2)}%`;
export const metricValue = (e) => `${e.Mean.toFixed(1)} ± ${e.Error95.toFixed(1)}`;
export const simLink = (set) => (set.wowsims_link ? link(set.wowsims_link, "Open in wowsims") : "");
export function change(c, objective) {
  const value = c[`${objective}_pct`];
  return `${value < 0 ? "−" : value > 0 ? "+" : ""}${percent(Math.abs(value))} ± ${percent(c.error_pct)}`;
}
export function metrics(m, objective) {
  return (
    rows(
      objective === "dps"
        ? ["dps"]
        : [objective, ...["tps", "tmi", "dps"].filter((k) => k !== objective)],
      (k) => `<span class="metric"><small>${k.toUpperCase()}</small> ${metricValue(m[k])}</span>`,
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
      ? `<details><summary>Talents</summary><h3>${escapeHtml(name)} · ${points(talents)}</h3>
  ${rows(
    talents.trees,
    (tree) =>
      `<h4>${escapeHtml(tree.name)} · ${tree.points}</h4><ul>${rows(
        talents.picks.filter((p) => p.tree === tree.name),
        (p) => `<li>${wowhead("spell", p.spell_id, p.name)} · ${p.rank}/${p.max_rank}</li>`,
      )}</ul>`,
  )}
  <label>Talent string <input readonly value="${escapeHtml(talents.string)}"></label></details>`
      : ""
  }
  ${rotation ? `<details><summary>Rotation</summary>${simLink(result.best)} · ${link(`${upstream}/blob/${pin}/${rotation.upstream_file}`, "Upstream APL")}</details>` : ""}</div>`;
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
export function talentComparison(r, objective) {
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
        ) => `<tr><th scope="row">${escapeHtml(b.name)}<small>${escapeHtml(b.purpose)}</small>${b.screened ? "Screened · shorter gear search" : ""}</th>
    <td>${points(b.talents)}</td><td>${metrics(b.best.metrics, objective)}</td><td>${change(b.change, objective)}</td>
    ${mana ? `<td>${number(b.best.metrics.mana_left)}</td><td>${number(b.best.metrics.seconds_oom)} s</td>` : ""}<td>${simLink(b.best)}</td></tr>`,
      ),
    )
  );
}
function raceGear(best, challenger) {
  const old = new Map(best.gear.map((i) => [i.slot, i]));
  const next = new Map(challenger.gear.map((i) => [i.slot, i]));
  const slots = [...new Set([...old.keys(), ...next.keys()])].filter((slot) => {
    const a = old.get(slot),
      b = next.get(slot);
    return (
      a?.id !== b?.id ||
      (a?.random_suffix_id || 0) !== (b?.random_suffix_id || 0) ||
      a?.enchant !== b?.enchant
    );
  });
  if (!slots.length) return `Same gear as BiS ${simLink(challenger)}`;
  return `<details><summary>Gear changes (${slots.length})</summary><dl>${rows(slots, (slot) => `<div><dt>${escapeHtml(words(slot))}</dt><dd>${next.has(slot) ? itemDetail(next.get(slot)) : "Empty"}</dd></div>`)}</dl>${simLink(challenger)}</details>`;
}
export function raceComparison(r, objective, factions) {
  return (
    "<h2>Race comparison</h2>" +
    table(
      ["Race", "Faction", "Performance", "Change from BiS", "Unavailable gear"],
      rows(r.race_comparison, (race) => {
        const challenger = r.other_race_bis?.race === race.race && r.other_race_bis.best;
        const bisMean = r.best.metrics[objective].Mean;
        const bestDelta =
          challenger && bisMean
            ? percent(100 * (challenger.metrics[objective].Mean / bisMean - 1))
            : "";
        return `<tr data-race="${escapeHtml(factions[race.race])}"><th scope="row">${escapeHtml(words(race.race))} ${challenger ? badge("Best race") : ""}</th>
    <td>${escapeHtml(factions[race.race])}</td><td>${metrics(race.set.metrics, objective)}${challenger ? `<small>Best gear</small>${metrics(challenger.metrics, objective)}` : ""}</td><td>${change(race.change, objective)}${bestDelta ? `<small>Best gear · ${bestDelta}</small>` : ""}</td>
    <td>${rows(race.unavailable_items, (i) => `<div>${link(`#alt-${i.slot}`, i.name)}</div>`) || "—"}${challenger ? raceGear(r.best, challenger) : ""}</td></tr>`;
      }),
    )
  );
}
