export const upstream = "https://github.com/wowsims/forever";
export const listNames = {
  dps: "DPS",
  "tank-threat": "Tank threat",
  "tank-survival": "Tank survivability",
};
export const specs = {
  balance_druid: ["Balance Druid", "druid"],
  feral_cat_druid: ["Feral Cat Druid", "druid"],
  feral_bear_druid: ["Feral Bear Druid", "druid"],
  hunter: ["Hunter", "hunter"],
  mage: ["Mage", "mage"],
  protection_paladin: ["Protection Paladin", "paladin"],
  retribution_paladin: ["Retribution Paladin", "paladin"],
  dps_priest: ["DPS Priest", "priest"],
  rogue: ["Rogue", "rogue"],
  elemental_shaman: ["Elemental Shaman", "shaman"],
  enhancement_shaman: ["Enhancement Shaman", "shaman"],
  warlock: ["Warlock", "warlock"],
  dps_warrior: ["DPS Warrior", "warrior"],
  protection_warrior: ["Protection Warrior", "warrior"],
};
export const escapeHtml = (value) =>
  String(value).replace(
    /[&<>"']/g,
    (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c],
  );
export function words(value) {
  return String(value)
    .replace(/^(ItemSlot|Race|Profession)(?=[A-Z])/, "")
    .replaceAll("_", " ")
    .replace(/([a-z])([A-Z])/g, "$1 $2")
    .replace(/^./, (c) => c.toUpperCase());
}
export const rows = (values, render) => (values ?? []).map(render).join("");
// Text nodes need no quote escaping, including apostrophes in item and source names.
export const escapeText = (value) =>
  String(value).replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;");
export const link = (url, label) => `<a href="${escapeHtml(url)}">${escapeText(label)}</a>`;
export const externalLink = (url, label) =>
  `<a href="${escapeHtml(url)}" target="_blank" rel="noopener">${escapeText(label)}</a>`;
export const badge = (label) => `<span class="badge">${escapeHtml(label)}</span>`;
export const soon = '<p class="pending">Coming soon</p>';
export const number = (value) => value.toLocaleString("en-US", { maximumSignificantDigits: 6 });
export const decimal = (value) =>
  value.toLocaleString("en-US", { minimumFractionDigits: 1, maximumFractionDigits: 1 });
export const estimate = (value) =>
  value ? `${decimal(value.Mean)} ± ${decimal(value.Error95)}` : "—";
export function table(headers, body) {
  return `<div class="scroll"><table><thead><tr>${rows(headers, (h) => `<th scope="col">${escapeHtml(h)}</th>`)}</tr></thead><tbody>${body}</tbody></table></div>`;
}
export function specLink(id, list) {
  const [name, color] = specs[id];
  return `<a class="spec ${color}" href="${listPath(id, list)}">${name}</a>`;
}
export function heading(title, run) {
  return `${run ? `<div class="meta">WoW Forever · Phase ${run.current_phase}</div>` : ""}<h1>${escapeHtml(title)}</h1>`;
}
export function shell({
  title,
  content,
  run,
  sample,
  color,
  route,
  hasHero,
  pin = run?.upstream_commit,
}) {
  const profiles = run
    ? Object.entries(run.fight_profile_versions)
        .map(([id, v]) => `${id} (${v})`)
        .join(", ")
    : "";
  return `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>${escapeHtml(title)} · Forever BiS</title><link rel="stylesheet" href="/style.css"><script defer src="/filter.js"></script></head>
<body><a class="skip" href="#main">Skip to content</a>${sample ? '<aside class="sample">Sample data, not real results</aside>' : ""}
<header><nav aria-label="Main"><a class="brand" href="/">Forever <b>BiS</b></a>${run ? '<div><a href="/">Tier list</a><a href="/changes/">Changes</a><a href="/methodology/">Methodology</a></div>' : ""}</nav></header>
<main id="main" class="${color ?? (route === "changes" ? "changes" : "")}">${hasHero ? "" : `<section class="hero">${heading(title, run)}</section>`}${content}</main>
<footer><div>Simulation engine · ${externalLink(upstream, "wowsims/forever")} (MIT)${pin ? " · " + externalLink(`${upstream}/commit/${pin}`, pin.slice(0, 7)) : ""}</div>
${run ? `<div>Run ${link("/results/run.json", run.run_id)} · <time datetime="${escapeHtml(run.timestamp)}">${escapeHtml(run.timestamp.slice(0, 10))}</time> · ${escapeHtml(words(run.status))}</div><div>Fight profile · ${link("/methodology/", profiles)}</div>` : ""}</footer></body></html>`;
}

export const raceKey = (race) => race.replace(/^Race/, "").toLowerCase();

export function listPath(spec, list = "dps", build) {
  const base = `/specs/${spec}/${list === "dps" ? "" : list + "/"}`;
  return build ? base + "builds/" + encodeURIComponent(build) + "/" : base;
}

export const buildRowId = (id) => "build-" + id;

export function buildPath(result, list, build) {
  if (build.id === result.build) return listPath(result.spec, list);
  return build.race_comparison ? listPath(result.spec, list, build.id) : "";
}
