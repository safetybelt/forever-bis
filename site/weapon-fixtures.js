import { readFileSync } from "node:fs";

// Render the archived build exactly as the gear page does. Only the two pair
// examples add a comparison. They are fixture measurements, never published data.
export function weaponExample(example) {
  const staff = example === "dungeon-staff";
  const spec = staff ? "mage" : example === "quest" ? "balance_druid" : "dps_warrior";
  const run = staff ? "51734524060" : "51906698361";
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
  const build = spec === "mage" ? "arcane-fire" : spec === "dps_warrior" ? "fury" : published.build;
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
