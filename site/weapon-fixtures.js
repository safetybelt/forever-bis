import { readFileSync } from "node:fs";

// Render the archived build exactly as the gear page does. Only the two pair
// examples add a comparison. They are fixture measurements, never published data.
export function weaponExample(example) {
  const staff = example === "dungeon-staff";
  const mage = staff || example === "sageblade" || example === "fire";
  const spec = mage ? "mage" : example === "quest" ? "balance_druid" : "dps_warrior";
  const run = mage ? "51734524060" : "51906698361";
  // Drop only this verified member's artwork and name in the metadata fallback fixture.
  function omitMemberMetadata(_, entry) {
    if (entry?.id === 272604) {
      delete entry.name;
      delete entry.icon;
    }
    return entry;
  }
  const published = JSON.parse(
    readFileSync(new URL(`../results/runs/${run}/specs/${spec}/dps.json`, import.meta.url)),
    example === "missing-member" ? omitMemberMetadata : undefined,
  );
  const build = staff
    ? "arcane-fire"
    : mage
      ? "fire"
      : spec === "dps_warrior"
        ? "fury"
        : published.build;
  const view =
    build === published.build
      ? published
      : {
          ...published.talent_comparison.find((b) => b.id === build),
          spec,
          build,
          race: published.race,
          talent_comparison: published.talent_comparison,
        };
  const capture = view.weapon_partners;
  if (example === "sageblade") {
    // Three saved request records from the Fire publication, plus its reference.
    capture.records = Object.fromEntries(
      Object.entries(capture.records).filter(
        ([request, r]) =>
          request === capture.reference ||
          (r.main_hand.id === 22383 &&
            [13353, 19311].includes(r.off_hand.id) &&
            r.main_hand.enchant === 8217 &&
            r.off_hand.enchant === 7659) ||
          (r.main_hand.id === 20069 && r.main_hand.enchant === 7662 && !r.off_hand.id),
      ),
    );
  }
  if (example === "pvp" || example === "dungeon-pair") {
    const pvp = example === "pvp";
    const hands = Object.values(capture.records).flatMap((r) => [r.main_hand, r.off_hand]);
    const ref = capture.records[capture.reference];
    const delta = pvp ? -12.5 : -7.25;
    const mean = ref.comparison.reference_mean * (1 + delta / 100);
    capture.records["fixture-pair"] = {
      ...ref,
      style: "pair",
      main_hand: hands.find((h) => h.id === (pvp ? 272592 : 11684)),
      off_hand: hands.find((h) => h.id === (pvp ? 272598 : 12590)),
      metrics: { ...ref.metrics, dps: { ...ref.metrics.dps, Mean: mean } },
      comparison: { ...ref.comparison, candidate_mean: mean, delta, error95: pvp ? 0.23 : 0.31 },
    };
  }
  return { published, view };
}
