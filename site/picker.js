import { buildPath, raceKey, badge, escapeHtml, link, rows, words } from "./html.js";
import { percent } from "./comparisons.js";
import { enchant } from "./items.js";

// wowsims links contain zlib-compressed protobufs. Changing a racial often
// shifts an otherwise identical DEFLATE suffix by a few bits. Keep literal
// bytes and copy ranges from earlier links, preserving the exact published URL.
function linkPatches(base) {
  let dictionary = "";
  function append(link, encode) {
    if (!link) return null;
    const [prefix, payload] = link.split("#");
    if (!base || prefix !== base.split("#")[0] || !payload) return link;
    const bytes = Buffer.from(payload, "base64");
    const bits = Array.from(bytes, (b) =>
      b.toString(2).padStart(8, "0").split("").reverse().join(""),
    ).join("");
    const parts = [];
    if (encode) {
      let literal = 0;
      for (let i = 0; i + 96 <= bits.length; ) {
        const offset = dictionary.indexOf(bits.slice(i, i + 96));
        if (offset < 0) {
          i += 8;
          continue;
        }
        if (i > literal) parts.push(bytes.subarray(literal / 8, i / 8).toString("base64"));
        let end = i + 96;
        while (end < bits.length && bits[end] === dictionary[offset + end - i]) end++;
        end -= end % 8;
        parts.push(offset, (end - i) / 8);
        i = literal = end;
      }
      if (literal < bits.length) parts.push(bytes.subarray(literal / 8).toString("base64"));
    }
    dictionary += bits;
    return parts;
  }
  append(base, false);
  return (url) => append(url, true);
}

export function picker(r, list, published, objective, factions, factionGear) {
  const searched = raceKey(r.race);
  const options = published.talent_comparison.toSorted(
    (a, b) => Number(b.id === published.build) - Number(a.id === published.build),
  );
  const winner = options[0];
  const current = options.find((b) => b.id === r.build);
  const buildOptions = rows(options, (b) => {
    const path = buildPath(published, list, b);
    return `<option value="${escapeHtml(path)}"${b.id === r.build ? " selected" : ""}${path ? "" : " disabled"}>${escapeHtml(b.name)}${b.screened ? " (screened)" : ""}</option>`;
  });
  const raceOptions = rows(
    r.race_comparison,
    (row) =>
      `<option value="${escapeHtml(raceKey(row.race))}" data-side="${escapeHtml(factions[row.race])}"${row.race === r.race ? " selected" : ""}>${escapeHtml(words(row.race))} · ${escapeHtml(factions[row.race])}</option>`,
  );
  const nav = rows(
    options.filter((b) => buildPath(published, list, b)),
    (b) => link(buildPath(published, list, b), b.name + (b.screened ? " (screened)" : "")),
  );
  const diff = {};
  const gear = new Map(r.best.gear.map((i) => [i.slot, i]));
  const patchLink = linkPatches(r.best.wowsims_link);
  for (const row of r.race_comparison ?? []) {
    if (row.race === r.race) continue;
    const challenger = r.other_race_bis?.race === row.race;
    const set = challenger ? r.other_race_bis.best : row.set;
    const enchants = {};
    if (!challenger)
      for (const item of set.gear) {
        const replacements = factionGear.get(factions[row.race]);
        if (
          (!replacements?.has(item.slot) || replacements.get(item.slot)?.identical) &&
          gear.get(item.slot)?.enchant !== item.enchant
        )
          enchants[item.slot] = enchant(item) || "No enchant";
      }
    diff[raceKey(row.race)] = {
      link: patchLink(set.wowsims_link),
      enchants,
      unavailable: (row.unavailable_items ?? []).map((i) => i.slot),
      challenger,
    };
  }
  const data = JSON.stringify(diff).replaceAll("<", "\\u003c");
  const behind =
    current && current.id !== published.build
      ? `${percent(Math.abs(current.change[objective + "_pct"]))} behind ${escapeHtml(winner.name)}`
      : "";
  return `<div class="controls picker"><label>Build <select id="build">${buildOptions}</select></label><label>Race <select id="race" data-searched="${escapeHtml(searched)}">${raceOptions}</select></label><noscript>${nav}</noscript></div>
    <span id="build-gap">${behind}</span>${current?.screened ? badge("Screened") + " Gear found by a shorter search from " + escapeHtml(winner.name) + "'s gear" : ""}
    <script type="application/json" id="race-data">${data}</script>`;
}
