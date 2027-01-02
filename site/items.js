import { badge, escapeHtml, escapeText, link, rows, words } from "./html.js";
import { displayIcon } from "./reviewed-icons.js";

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

export function source(s, tagged = false, fullRoute = false) {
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
    quest: [place("quest", s.quest_id, s.quest), fullRoute && zone, text(s.side)],
    vendor: [text(s.condition), npc, zone],
    reputation: [
      place("faction", s.faction_id, s.faction),
      text(s.standing),
      fullRoute && npc,
      fullRoute && zone,
    ],
    world_drop: [text(s.condition), named && npc, zone],
    pvp: [text(s.pvp_rank), fullRoute && text(s.condition), fullRoute && npc, fullRoute && zone],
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
export const itemKey = (i) => `${i.id}s${i.random_suffix_id || 0}`;
export function sameEquippedItem(a, b) {
  return (
    a?.id === b?.id &&
    (a?.random_suffix_id || 0) === (b?.random_suffix_id || 0) &&
    a?.enchant === b?.enchant
  );
}
export function itemLink(i, href = "https://www.wowhead.com/forever/item=" + i.id) {
  const known = qualities.indexOf(i.quality);
  const quality = known >= 0 && typeof i.icon === "string" ? known : 1;
  const name = known >= 0 ? (displayIcon(i) ?? "") : "";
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

// Numeric enum order from the pinned common.proto, for historical lists.
const statOrder = new Map(
  [
    "StatStrength",
    "StatAgility",
    "StatStamina",
    "StatIntellect",
    "StatHealingPower",
    "StatSpellDamage",
    "StatArcaneDamage",
    "StatFireDamage",
    "StatFrostDamage",
    "StatHolyDamage",
    "StatNatureDamage",
    "StatShadowDamage",
    "StatSpellPiercing",
    "StatSpirit",
    "StatAttackPower",
    "StatRangedAttackPower",
    "StatFeralAttackPower",
    "StatHitRating",
    "StatCritRating",
    "StatHasteRating",
    "StatArmorPenetration",
    "StatExpertiseRating",
    "StatDefenseRating",
    "StatBlockRating",
    "StatBlockValue",
    "StatDodgeRating",
    "StatParryRating",
    "StatArmor",
    "StatBonusArmor",
    "StatHealth",
    "StatMana",
    "StatMP5",
    "StatArcaneResistance",
    "StatFireResistance",
    "StatFrostResistance",
    "StatNatureResistance",
    "StatShadowResistance",
    "StatPhysicalDamage",
    "StatArmorNoMods",
    "StatHP5",
    "PseudoStatMainHandDps",
    "PseudoStatOffHandDps",
    "PseudoStatRangedDps",
    "PseudoStatBlockValueMultiplier",
    "PseudoStatDodgePercent",
    "PseudoStatParryPercent",
    "PseudoStatSchoolHitPercentArcane",
    "PseudoStatSchoolHitPercentFire",
    "PseudoStatSchoolHitPercentFrost",
    "PseudoStatSchoolHitPercentHoly",
    "PseudoStatSchoolHitPercentNature",
    "PseudoStatSchoolHitPercentShadow",
    "PseudoStatMeleeHitPercent",
    "PseudoStatSpellHitPercent",
    "PseudoStatMeleeCritPercent",
    "PseudoStatSpellCritPercent",
    "PseudoStatBlockPercent",
    "PseudoStatMeleeSpeedMultiplier",
    "PseudoStatRangedSpeedMultiplier",
    "PseudoStatCastSpeedMultiplier",
    "PseudoStatMeleeHastePercent",
    "PseudoStatRangedHastePercent",
    "PseudoStatSpellHastePercent",
    "PseudoStatBlockValuePerStrength",
    "PseudoStatRangedHitPercent",
    "PseudoStatRangedCritPercent",
    "PseudoStatReducedCritTakenPercent",
    "PseudoStatExpertisePercent",
    "PseudoStatOffHandHitPercent",
    "PseudoStatOffHandCritPercent",
    "PseudoStatMainHandHitRating",
    "PseudoStatMainHandCritRating",
    "PseudoStatOffHandHitRating",
    "PseudoStatOffHandCritRating",
    "PseudoStatRangedHitRating",
    "PseudoStatRangedCritRating",
    "PseudoStatRangedCritSuppressionPercent",
    "PseudoStatFeralCombatSkill",
    "PseudoStatMainHandWeaponSkill",
    "PseudoStatOffHandWeaponSkill",
  ].map((name, index) => [name, index]),
);
export function statChanges(
  items,
  references,
  weights,
  objective = "dps",
  metrics = {},
  weaponPairs,
) {
  if (![...items, ...references].every((i) => i.stats)) return "";
  const totals = new Map();
  for (const [gear, sign] of [
    [items, 1],
    [references, -1],
  ])
    for (const i of gear)
      for (const [key, value] of Object.entries(i.stats))
        totals.set(key, (totals.get(key) ?? 0) + sign * value);

  const chips = [];
  let changed = false;
  function add(stat, delta, html, order) {
    changed = true;
    let effect = 0;
    if (weights) {
      let relevant = false;
      for (const metric of objective === "dps" ? ["dps"] : ["tps", "tmi"]) {
        const entry = weights[metric]?.[stat];
        if (!entry) continue;
        const { weight, error } = entry;
        relevant ||= metric === "tmi" ? weight + 1.96 * error < 0 : weight - 1.96 * error > 0;
        const scale = objective === "dps" ? 1 : metrics[metric]?.Mean;
        if (scale) effect = Math.max(effect, Math.abs((delta * weight) / scale));
      }
      if (!relevant) return;
    }
    chips.push({ html, effect, order });
  }
  function chip(delta, number, label, muted = false) {
    const color = muted ? "muted" : delta >= 0 ? "up" : "down";
    return `<li class=${color}>${delta >= 0 ? "+" : "−"}${number} ${escapeText(label)}</li>`;
  }
  for (const [stat, delta] of totals) {
    if (!delta) continue;
    // School hit names carry the percent unit before the school (e.g. PercentFire).
    const name = stat.replace(/^(?:PseudoStat|Stat)/, "");
    const unitless = name
      .replace(/^SchoolHitPercent(?=[A-Z])/, "SchoolHit")
      .replace(/Percent$/, "");
    const percent = unitless !== name;
    const label = words(unitless).replace(/ Rating$/, "");
    const number = Number(Math.abs(delta).toFixed(2)) + (percent ? "%" : "");
    add(stat, delta, chip(delta, number, label), statOrder.get(stat) ?? Infinity);
  }
  const main = (gear) => gear.find((i) => i.slot === "ItemSlotMainHand") ?? gear[0];
  for (const [item, reference] of weaponPairs ?? [[main(items), main(references)]]) {
    if (!item?.weapon || !reference?.weapon) {
      if (weaponPairs && Boolean(item?.weapon) !== Boolean(reference?.weapon)) changed = true;
      continue;
    }
    const dps = (w) => (w.min_damage + w.max_damage) / (2 * w.speed);
    const delta = dps(item.weapon) - dps(reference.weapon);
    const speed = item.weapon.speed - reference.weapon.speed;
    if (delta || speed) {
      const hand =
        item.slot === "ItemSlotOffHand"
          ? "OffHand"
          : item.slot === "ItemSlotRanged"
            ? "Ranged"
            : "MainHand";
      const prefix = weaponPairs ? (hand === "OffHand" ? "OH " : "MH ") : "";
      add(
        `PseudoStat${hand}Dps`,
        delta,
        (!weaponPairs || delta
          ? chip(delta, Math.abs(delta).toFixed(1), prefix + "Weapon DPS")
          : "") +
          (!weaponPairs || speed
            ? chip(speed, Math.abs(speed).toFixed(2), prefix + "Speed", true)
            : ""),
        Infinity,
      );
    } else if (
      item.weapon.min_damage !== reference.weapon.min_damage ||
      item.weapon.max_damage !== reference.weapon.max_damage
    )
      changed = true;
  }
  chips.sort((a, b) => b.effect - a.effect || a.order - b.order);
  return chips.length
    ? `<ul class=stats>${chips.map((c) => c.html).join("")}</ul>`
    : changed
      ? "No change in stats that matter"
      : "Same stats";
}
