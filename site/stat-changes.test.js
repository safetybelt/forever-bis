import assert from "node:assert/strict";
import test from "node:test";
import { parseHTML } from "linkedom";
import { statChanges } from "./items.js";

const w = (weight, error = 0) => ({ weight, error });
const chips = (html) =>
  Array.from(parseHTML(html).document.querySelectorAll(".stats li"), (li) => [
    li.className,
    li.textContent,
  ]);
const compare = (stats, weights, objective, metrics) =>
  statChanges([{ stats }], [{ stats: {} }], weights, objective, metrics);
test("DPS chips use the strict helpful bound, signed shortened labels and effect order", () => {
  const stats = {
    StatStrength: 12,
    StatCritRating: -6,
    PseudoStatMeleeCritPercent: 1,
    PseudoStatSchoolHitPercentFire: 1,
    StatHitRating: 9,
    StatArmor: 10,
    StatStamina: 3,
  };
  const dps = {
    StatStrength: w(1),
    StatCritRating: w(4),
    PseudoStatMeleeCritPercent: w(15),
    PseudoStatSchoolHitPercentFire: w(10),
    StatHitRating: w(1.96, 1),
    StatArmor: w(-1),
  };
  assert.deepEqual(chips(compare(stats, { dps })), [
    ["down", "−6 Crit"],
    ["up", "+1% Melee Crit"],
    ["up", "+12 Strength"],
    ["up", "+1% School Hit Fire"],
  ]);
  assert.equal(compare({ StatHitRating: 9 }, { dps }), "No change in stats that matter");
  assert.equal(compare({}, { dps }), "Same stats");
  assert.deepEqual(
    chips(compare(stats)).map((c) => c[1]),
    [
      "+12 Strength",
      "+3 Stamina",
      "+9 Hit",
      "−6 Crit",
      "+10 Armor",
      "+1% School Hit Fire",
      "+1% Melee Crit",
    ],
  );
  assert.ok(!compare({ "Stat<em>": 1 }).includes("<em>"));
});
test("Tank chips admit either helpful bound and compare effects relative to the winning metrics", () => {
  const weights = {
    tps: { StatStrength: w(8), StatHitRating: w(-1) },
    tmi: { StatStamina: w(-3, 1), StatHitRating: w(2), StatCritRating: w(-1.96, 1) },
  };
  for (const objective of ["tps", "tmi"])
    assert.deepEqual(
      chips(
        compare(
          { StatStrength: 2, StatStamina: 1, StatHitRating: 1, StatCritRating: 1 },
          weights,
          objective,
          { tps: { Mean: 200 }, tmi: { Mean: 10 } },
        ),
      ),
      [
        ["up", "+1 Stamina"],
        ["up", "+2 Strength"],
      ],
    );
});
test("Weapon DPS uses the main or only item's hand weight and keeps signed muted speed adjacent", () => {
  for (const hand of ["MainHand", "OffHand", "Ranged"]) {
    const item = {
      slot: "ItemSlot" + hand,
      stats: { StatStrength: 1 },
      weapon: { min_damage: 45, max_damage: 75, speed: 2 },
    };
    const ref = { ...item, stats: {}, weapon: { min_damage: 40, max_damage: 80, speed: 3 } };
    const items = hand === "MainHand" ? [{ slot: "ItemSlotOffHand", stats: {} }, item] : [item];
    const render = (dps) => chips(statChanges(items, [ref], dps && { dps }));
    const weapon = [
      ["up", "+10.0 Weapon DPS"],
      ["muted", "−1.00 Speed"],
    ];
    assert.deepEqual(render({ StatStrength: w(1), ["PseudoStat" + hand + "Dps"]: w(2) }), [
      ...weapon,
      ["up", "+1 Strength"],
    ]);
    assert.deepEqual(render({ StatStrength: w(1) }), [["up", "+1 Strength"]]);
    assert.deepEqual(render(), [["up", "+1 Strength"], ...weapon]);
  }
});
