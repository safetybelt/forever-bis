import { badge, escapeHtml, escapeText, link, rows, words } from "./html.js";

export const categories = {
  dungeon: "Dungeon",
  raid: "Raid",
  crafted: "Crafted",
  quest: "Quest",
  vendor: "Vendor",
  reputation: "Reputation",
  world_drop: "World drop",
  pvp: "PvP",
  unknown: "Source unknown",
};

export function wowhead(kind, id, label) {
  return id ? link(`https://www.wowhead.com/forever/${kind}=${id}`, label) : escapeHtml(label);
}

export function source(s, tagged = false) {
  const place = (kind, id, name) =>
    (id || name) && wowhead(kind, id, name || `${words(kind)} #${id}`);
  const zone = place("zone", s.zone_id, s.zone);
  const named = s.npc || s.drop_name;
  const npc = place("npc", s.npc_id, named);
  const text = (v) => v && escapeHtml(v);
  const details = {
    raid: [text(s.condition), npc, zone],
    dungeon: [text(s.condition), npc, zone],
    crafted: [
      s.profession && text(words(s.profession)),
      s.binding?.toLowerCase() !== "unknown" && text(s.binding),
    ],
    quest: [place("quest", s.quest_id, s.quest), text(s.side)],
    vendor: [text(s.condition), npc, zone],
    reputation: [place("faction", s.faction_id, s.faction), text(s.standing)],
    world_drop: [text(s.condition), named && npc, zone],
    pvp: [text(s.pvp_rank)],
    unknown: [],
  };
  return [
    tagged ? `<b class=${s.category}>${categories[s.category]}</b>` : categories[s.category],
    ...details[s.category],
  ]
    .filter(Boolean)
    .join(" · ");
}

export function restriction(r, sources) {
  if (r.kind === "profession")
    return [r.set_id ? "Set bonus requires" : "Requires", words(r.profession), r.skill_rank]
      .filter(Boolean)
      .join(" ");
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

const qualities = [
  "poor",
  "common",
  "uncommon",
  "rare",
  "epic",
  "legendary",
  "artifact",
  "heirloom",
];
export function itemLink(i, href = "https://www.wowhead.com/forever/item=" + i.id) {
  const known = qualities.indexOf(i.quality);
  const quality = known >= 0 && typeof i.icon === "string" ? known : 1;
  const name = known >= 0 ? (i.icon ?? "") : "";
  return `<a class="item q${quality}${i.new_item ? " new" : ""}" href="${escapeHtml(href)}"><i data-i="${escapeHtml(name)}"></i>${escapeText(i.name)}</a>`;
}
export function itemName(i) {
  return `${itemLink(i)} ${rows(i.restrictions, (r) => badge(restriction(r, i.sources)))}${i.new_item ? badge("New item") : ""}${i.unsimulated_effect ? '<a class="badge warn" href="/methodology/#unsimulated-effects">Unsimulated effect</a>' : ""}`;
}
export const enchant = (i) =>
  i.enchant
    ? i.enchant_spell_id
      ? wowhead("spell", i.enchant_spell_id, i.enchant_name)
      : `<span class=ench>${escapeHtml(i.enchant_name)}</span>`
    : "";
export const sources = (i) => (i.sources ?? []).map((s) => source(s, true)).join("<br>");
export const itemDetail = (i) => `${itemName(i)}<small>${enchant(i)}</small>${sources(i)}`;

export function usable(row, faction) {
  return (
    !faction ||
    [row.item, row.paired_with].every(
      (i) => !i?.restrictions?.some((r) => r.faction && r.faction !== faction),
    )
  );
}

export function statChanges(items, references) {
  if (![...items, ...references].every((i) => i.stats)) return "";
  const signed = (n) => (n > 0 ? "+" : "−") + Number(Math.abs(n).toFixed(2));
  const differences = [];
  const totals = new Map();
  function addStats(gear, sign) {
    for (const i of gear)
      for (const [key, value] of Object.entries(i.stats))
        totals.set(key, (totals.get(key) ?? 0) + sign * value);
  }
  addStats(items, 1);
  addStats(references, -1);
  for (const [stat, delta] of totals) {
    if (delta) differences.push(`${signed(delta)} ${words(stat.replace(/^Stat/, ""))}`);
  }
  const item = items.find((i) => i.slot === "ItemSlotMainHand") ?? items[0];
  const reference = references.find((i) => i.slot === "ItemSlotMainHand") ?? references[0];
  if (item.weapon && reference?.weapon) {
    for (const [key, name] of [
      ["speed", "speed"],
      ["min_damage", "min damage"],
      ["max_damage", "max damage"],
    ]) {
      const delta = item.weapon[key] - reference.weapon[key];
      if (delta) differences.push(`${signed(delta)} ${name}`);
    }
  }
  return escapeHtml(differences.join(" · ") || "Same stats");
}
