import {
  badge,
  decimal,
  escapeHtml,
  externalLink,
  estimate,
  listNames,
  listPath,
  number,
  raceKey,
  rows,
  soon,
  specLink,
  specs,
  table,
  upstream,
  words,
} from "./html.js";

import defaultBoundaries from "../config/tierlist.json" with { type: "json" };
import projectSettings from "../config/settings.json" with { type: "json" };
import { itemKey, itemLink } from "./items.js";

const specIcons = projectSettings.spec_icons.value;
const treeIcons = projectSettings.tree_icons.value;

// Main talent tree (most points, no tie) of each published DPS build, keyed
// "<spec>/<build>", for the scenarios whose cards use tree icons.
export function mainTrees(results) {
  const trees = {};
  for (const [spec, result] of Object.entries(results)) {
    if (!treeIcons[spec]) continue;
    for (const build of result.talent_comparison ?? []) {
      const points = build.talents?.trees ?? [];
      const most = Math.max(...points.map((t) => t.points));
      const main = points.filter((t) => t.points === most);
      if (main.length === 1) trees[`${spec}/${build.id}`] = main[0].name;
    }
  }
  return trees;
}

// Upstream's spec icon, or for merged-DPS scenarios the build's main tree icon.
function cardIcon(entry, trees) {
  return treeIcons[entry.spec]?.[trees[`${entry.spec}/${entry.build}`]] ?? specIcons[entry.spec];
}
// The screened mark is a CSS-drawn icon (a part-filled circle: a partial search); its
// meaning is in its label, its title and the ranking's legend.
const screenedMeaning = "Screened: gear found by a shorter search; may be slightly low";

function tierChip(entry, list, showBuild, trees, comparisonLinks) {
  const [fullName, color] = specs[entry.spec];
  // DPS is implied on the DPS rankings; tank rankings and other pages keep full names.
  const name = list === "dps" ? fullName.replace(/^DPS /, "") : fullName;
  // Decorative: the spec name follows. Filled by loadIcons, like item icons.
  const icon = `<i class="spec-icon" aria-hidden="true" data-i="${escapeHtml(cardIcon(entry, trees) ?? "")}"></i>`;
  const path = listPath(
    entry.spec,
    entry.build ? list : "dps",
    entry.published_build ? undefined : entry.build,
  );
  const hash = entry.race !== entry.searched_race ? "#race=" + raceKey(entry.race) : "";
  const label = showBuild ? " · " + escapeHtml(entry.build_name) : "";
  const screened = entry.screened
    ? `<span class="screened" role="img" aria-label="${screenedMeaning}" title="${screenedMeaning}"></span>`
    : "";
  const preset = entry.gear_source === "pinned_preset" ? badge("Upstream preset") : "";
  const chip = `<a href="${escapeHtml(comparisonLinks.get(path) ?? path + hash)}" class="chip ${color}"><span class="rank">${entry.rank}</span>${icon}<span><span class="spec">${name}</span>${label}</span>${screened}${preset}<small>${decimal(entry.value)}</small></a>`;
  return entry.wowsims_link
    ? `<div class="tier-entry">${chip}${externalLink(entry.wowsims_link, "Wowsims")}</div>`
    : chip;
}

function tierLanes(ranking, boundaries, list, trees, comparisonLinks) {
  const ranked = ranking.entries.toSorted((a, b) => a.rank - b.rank);
  const bySpec = Object.groupBy(ranked, (e) => e.spec);
  const perBuild = ranked.some((e) => e.build);
  const tiers = boundaries.map((b) => b.tier);
  // An archived ranking can contain tier names that predate the current config.
  const labels = ranked.some((e) => !tiers.includes(e.tier))
    ? [...new Set([...ranked.map((e) => e.tier), ...tiers])]
    : tiers;
  return (
    `<p class="legend">${escapeHtml(ranking.metric.toUpperCase())}. ${perBuild ? "Builds" : "Specs"} within each other's 95% error margin share a rank and tier.${
      ranked.some((e) => e.screened)
        ? ` <span class="screened" aria-hidden="true"></span> ${screenedMeaning}.`
        : ""
    }</p>` +
    rows(labels, (tier) => {
      const entries = ranked.filter((e) => e.tier === tier);
      return `<div class="lane"><strong class="tier">${escapeHtml(tier)}</strong><div>${rows(entries, (e) => tierChip(e, list, e.build && bySpec[e.spec].length > 1, trees, comparisonLinks)) || `<small>No ${perBuild ? "build" : "spec"} in this tier</small>`}</div></div>`;
    })
  );
}
export function rankings(
  tiers,
  run,
  boundaries = defaultBoundaries,
  selected = tiers.dps,
  legacyFight,
  trees = {},
  comparisonLinks = new Map(),
) {
  const fixed = tiers.fixed_dps ?? [];
  const canonicalSeconds = tiers.dps.duration_seconds ?? legacyFight?.duration_seconds;
  const seconds = (view) => view.duration_seconds ?? canonicalSeconds;
  const views = [tiers.dps, ...fixed].sort((a, b) => seconds(a) - seconds(b));
  const picker = fixed.length
    ? `<nav class="duration-picker" aria-label="DPS fight length">${rows(
        views,
        (v) =>
          `<a href="${v === tiers.dps ? "/" : "/duration/" + v.duration_seconds + "/"}" ${v === selected ? 'aria-current="page"' : ""}>${seconds(v) / 60} min</a>`,
      )}</nav>`
    : "";
  const fight = selected.duration_seconds ? selected : legacyFight;
  const description = fight
    ? `<p>${fight.duration_seconds} ± ${fight.variation_seconds} seconds · ${escapeHtml(fight.profile_version ?? fight.version)}</p>`
    : "";
  const minutes = canonicalSeconds / 60;
  const minuteWord =
    ["zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine"][minutes] ??
    minutes;
  const gearDuration = Number.isInteger(minutes)
    ? `${minuteWord}-minute`
    : `${canonicalSeconds}-second`;
  const explanation =
    selected !== tiers.dps
      ? `<p>Each build compares its ${gearDuration} BiS gear with its eligible upstream preset at this fight length. Cards without the Upstream preset label use ${gearDuration} BiS gear.</p>`
      : "";
  const note = [tiers.dps, tiers.tank].some((ranking) => ranking.entries.some((e) => e.build))
    ? '<p class="note">Each tier is a row of cards. Each card is a talent build on its best race; open a card to see the race.</p>'
    : "";
  return (
    note +
    rows(["dps", "tank"], (role) => {
      const ranking = role === "dps" ? selected : tiers.tank;
      const ranked = new Set(ranking.entries.map((e) => e.spec));
      const unranked = Object.entries(run.specs).filter(
        ([id, s]) => s.role === role && !ranked.has(id),
      );
      return `<section><h2>${role === "dps" ? "DPS" : "Tank"} ranking</h2>${role === "dps" ? picker + description + explanation : ""}${
        ranking.status === "pending"
          ? soon
          : tierLanes(
              ranking,
              boundaries,
              role === "dps" ? "dps" : "tank-threat",
              trees,
              comparisonLinks,
            )
      }
      ${unranked.length ? `<ul class="directory">${rows(unranked, ([id, s]) => `<li>${specLink(id)}${s.status === "pending" ? " · Coming soon" : ""}</li>`)}</ul>` : ""}</section>`;
    })
  );
}
export function provenance(base, pin, result) {
  if (base.source === "siml") return "";
  function fileLinks(files) {
    return files
      .map((file) => {
        const parts = file.split("/");
        if (!pin) return escapeHtml(parts.at(-1));
        return externalLink(
          `${upstream}/blob/${pin}/${parts.map(encodeURIComponent).join("/")}`,
          parts.at(-1),
        );
      })
      .join(" · ");
  }
  let note = `Scenario base · ${escapeHtml(base.source)} · ${fileLinks(base.upstream_files)}`;
  const files = result && base.build_upstream_files?.[result.build];
  if (files?.length) {
    const winner = result.talent_comparison?.find((b) => b.id === result.build);
    note += `<br>${escapeHtml(winner?.name ?? result.build)} build · ${fileLinks(files)}`;
  }
  return `<p class="note">${note}</p>`;
}
export function warnings(issues = [], views = {}) {
  const flagged = new Map();
  const initial = new Set();
  for (const [view, gear] of Object.entries(views)) {
    for (const [slot, equipped] of gear) {
      if (!equipped) continue;
      for (const item of [equipped, ...(equipped.identical ?? [])]) {
        if (!item.unsimulated_effect) continue;
        const key = itemKey(item);
        const entry = key + slot;
        if (!flagged.has(entry)) flagged.set(entry, { slot, item, views: [], visible: false });
        if (item !== equipped) continue;
        const warning = flagged.get(entry);
        warning.views.push(view);
        if (view === "Any" && !initial.has(key)) {
          warning.visible = true;
          initial.add(key);
        }
      }
    }
  }
  const count = initial.size;
  const issueLabel = issues.length
    ? `${issues.length} known issue${issues.length === 1 ? "" : "s"}`
    : "";
  const effectLabel = (n) => `${n} item${n === 1 ? "" : "s"} in this BiS`;
  return `<details id="warnings"${!count && !issues.length ? " hidden" : ""}><summary><span class="effect-count"${count ? "" : " hidden"}><b>Unsimulated effects</b> · <span>${effectLabel(count)}</span></span><span class="warning-separator"${count && issues.length ? "" : " hidden"}> · </span><span class="issue-count">${issueLabel}</span></summary>
  <ul>${rows([...flagged.values()], ({ item, slot, views, visible }) => `<li data-warning="${views.join(" ")}" data-slot="${slot}" data-member="${itemKey(item)}"${visible ? "" : " hidden"}>${words(slot)} · ${itemLink(item)}</li>`)}${rows(issues, (issue) => `<li>${escapeHtml(issue)}</li>`)}</ul>
  <p>The <a href="/methodology/#unsimulated-effects">Unsimulated effect badge</a> marks an item whose full effect the simulation may undervalue.</p></details>`;
}
function itemRef(i) {
  return i
    ? `${itemLink(i)}<small${i.enchant ? ' class="ench"' : ""}>${i.enchant ? escapeHtml(i.enchant_name) : "No enchant"}</small>`
    : "—";
}
export function changes(doc) {
  if (doc.first_run) return "<p>First published run, no changes</p>";
  return `<p class="subtitle">Compared with ${escapeHtml(doc.previous_run)}</p>${
    rows(
      doc.changes,
      (c) => `<section><h2>${specLink(c.spec, c.list)} · ${listNames[c.list]}</h2>
  <p>${escapeHtml(words(c.reason))} · ${{ dps: "DPS", "tank-threat": "TPS", "tank-survival": "TMI" }[c.list]} ${estimate(c.before_metric)} → ${estimate(c.after_metric)}</p>
  ${
    c.items.length
      ? table(
          ["Slot", "List entry", "Before", "After", "Reason"],
          rows(
            c.items,
            (i) =>
              `<tr><th scope="row">${escapeHtml(words(i.slot))}</th><td>${i.race ? `${escapeHtml(words(i.race))} · ` : ""}${i.kind === "bis" ? "BiS" : "Alternative"}</td><td>${itemRef(i.before)}</td><td>${itemRef(i.after)}</td><td>${escapeHtml(words(i.reason))}</td></tr>`,
          ),
        )
      : ""
  }</section>`,
    ) || "<p>No changes.</p>"
  }`;
}
function settings(value) {
  if (Array.isArray(value)) return value.map(escapeHtml).join(", ");
  if (typeof value !== "object" || value === null)
    return escapeHtml(value === true ? "Enabled" : value);
  return `<dl>${rows(Object.entries(value), ([key, v]) => `<div><dt>${specs[key] ? `<span class="spec ${specs[key][1]}">${escapeHtml(specs[key][0])}</span>` : escapeHtml(words(key))}</dt><dd>${settings(v)}</dd></div>`)}</dl>`;
}
export function recordedProfile(run, config, kind, id) {
  const version = run[`${kind}_profile_versions`][id];
  const current = config[kind][id];
  const profile = current?.version === version ? current : config.history?.[kind]?.[id]?.[version];
  if (!profile || profile.version !== version)
    throw new Error(
      `${kind} profile version mismatch for ${id}: run ${version}, config ${profile?.version ?? "missing"}`,
    );
  return profile;
}
export function methodology(run, config) {
  const groups = [
    ["fight", "Fight profiles"],
    ["buff", "Buff profiles"],
  ];
  return `<section id="unsimulated-effects"><h2>Unsimulated effects</h2><p>The badge marks an item whose effect upstream only partly simulates or omits. The list may undervalue it. The next run picks up upstream fixes.</p></section><h2>Assumptions</h2><ul><li>Phase ${run.current_phase} gear availability.</li><li>No world buffs.</li><li>Each scenario uses a fixed buff profile.</li><li>Error margins are reported at 95% confidence.</li></ul>
  ${rows(
    groups,
    ([kind, label]) =>
      `<section><h2>${label}</h2>${rows(
        Object.entries(run[`${kind}_profile_versions`]),
        ([id, version]) => {
          const profile = recordedProfile(run, config, kind, id);
          const details = { ...profile };
          delete details.version;
          let summary = "";
          if (kind === "fight") {
            const { duration_seconds, variation_seconds, targets } = details;
            summary = `<p>${number(duration_seconds)} ± ${number(variation_seconds)} seconds · ${targets} ${targets === 1 ? "target" : "targets"}</p>`;
            delete details.duration_seconds;
            delete details.variation_seconds;
            delete details.targets;
          }
          return `<h3>${escapeHtml(id)} · ${escapeHtml(version)}</h3>${summary}${settings(details)}`;
        },
      )}</section>`,
  )}`;
}
