import {
  badge,
  decimal,
  escapeHtml,
  estimate,
  link,
  listNames,
  number,
  rows,
  soon,
  specLink,
  specs,
  table,
  upstream,
  words,
} from "./html.js";

import defaultBoundaries from "../config/tierlist.json" with { type: "json" };
import { itemLink } from "./items.js";

function tierLanes(ranking, boundaries) {
  const ranked = ranking.entries.toSorted((a, b) => a.rank - b.rank);
  const tiers = boundaries.map((b) => b.tier);
  // An archived ranking can contain tier names that predate the current config.
  const labels = ranked.some((e) => !tiers.includes(e.tier))
    ? [...new Set([...ranked.map((e) => e.tier), ...tiers])]
    : tiers;
  return (
    `<p class="legend">${escapeHtml(ranking.metric.toUpperCase())} ± 95% error</p>` +
    rows(labels, (tier) => {
      const entries = ranked.filter((e) => e.tier === tier);
      return `<div class="lane"><strong class="tier">${escapeHtml(tier)}</strong><div>${rows(entries, (e) => `<div class="chip"><span class="rank">${e.rank} ${e.tie ? badge("Tie") : ""}</span>${specLink(e.spec)} <small>${decimal(e.value)} ± ${decimal(e.error_95)}</small></div>`) || "<small>No spec in this tier</small>"}</div></div>`;
    })
  );
}
export function rankings(tiers, run, boundaries = defaultBoundaries) {
  return rows(["dps", "tank"], (role) => {
    const ranking = tiers[role];
    const ranked = new Set(ranking.entries.map((e) => e.spec));
    const unranked = Object.entries(run.specs).filter(
      ([id, s]) => s.role === role && !ranked.has(id),
    );
    return `<section><h2>${role === "dps" ? "DPS" : "Tank"} ranking</h2>${
      ranking.status === "pending" ? soon : tierLanes(ranking, boundaries)
    }
      ${unranked.length ? `<ul class="directory">${rows(unranked, ([id, s]) => `<li>${specLink(id)}${s.status === "pending" ? " · Coming soon" : ""}</li>`)}</ul>` : ""}</section>`;
  });
}
export function provenance(base, pin, result) {
  if (base.source === "siml") return "";
  function fileLinks(files) {
    return files
      .map((file) => {
        const parts = file.split("/");
        return link(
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
export function warnings(id, doc, list, best) {
  const effects = doc.unsimulated_effects.filter((i) =>
    i.results.some((r) => r.spec === id && (!list || r.list === list)),
  );
  const entries =
    rows(doc.known_issues[id], (s) => `<li>${escapeHtml(s)}</li>`) +
    rows(effects, (i) => `<li>Unsimulated effect · ${itemLink(i)}</li>`);
  const count = new Set(
    best?.gear.filter((i) => i.unsimulated_effect).map((i) => `${i.id}/${i.random_suffix_id || 0}`),
  ).size;
  const summary = best
    ? ` · ${count} unsimulated-effect ${count === 1 ? "item" : "items"} in BiS · ${doc.known_issues[id]?.length ?? 0} known issues`
    : "";
  return `<details id="warnings"><summary>Warnings${summary}</summary>${entries ? `<ul>${entries}</ul>` : "<p>No warnings published.</p>"}</details>`;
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
              `<tr><th scope="row">${escapeHtml(words(i.slot))}</th><td>${i.kind === "bis" ? "BiS" : "Alternative"}</td><td>${itemRef(i.before)}</td><td>${itemRef(i.after)}</td><td>${escapeHtml(words(i.reason))}</td></tr>`,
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
export function methodology(run, config) {
  const groups = [
    ["fight", "Fight profiles"],
    ["buff", "Buff profiles"],
  ];
  return `<h2>Assumptions</h2><ul><li>Phase ${run.current_phase} gear availability.</li><li>No world buffs.</li><li>Each scenario uses a fixed buff profile.</li><li>Error margins are reported at 95% confidence.</li></ul>
  ${rows(
    groups,
    ([kind, label]) =>
      `<section><h2>${label}</h2>${rows(
        Object.entries(run[`${kind}_profile_versions`]),
        ([id, version]) => {
          const profile = config[kind][id];
          if (!profile || profile.version !== version)
            throw new Error(
              `${kind} profile version mismatch for ${id}: run ${version}, config ${profile?.version ?? "missing"}`,
            );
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
