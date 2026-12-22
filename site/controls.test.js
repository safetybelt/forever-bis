import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { runInNewContext } from "node:vm";
import { parseHTML } from "linkedom";
import { raceComparison } from "./comparisons.js";
import { renderList } from "./gear.js";
import { rankings } from "./pages.js";

const read = (path) => readFileSync(new URL(path, import.meta.url), "utf8");
const fixture = (spec = "mage") => JSON.parse(read(`fixtures/dps-only/specs/${spec}/dps.json`));
const pin = "9c28cd2e220fda3dd04c6506d3bd5140dc36827a";
function render(result, published = result, list = "dps") {
  return parseHTML(
    renderList(result, list, {
      pin,
      published,
      profile: "raid",
      issues: JSON.parse(read("fixtures/dps-only/warnings.json")).known_issues[result.spec],
    }),
  );
}
// LinkeDOM supplies DOM events and selectors. Model browser URL navigation
// separately so the actual deployed script can also handle history and deep links.
function browser(result, hash = "", published = result, navigator = {}, list = "dps") {
  const { window, document } = render(result, published, list);
  const location = new URL(`https://example.com/specs/mage/${hash}`);
  const history = {
    pushState(_state, _title, path) {
      location.href = new URL(path, location).href;
    },
  };
  for (const target of document.querySelectorAll("details")) target.scrollIntoView = () => {};
  runInNewContext(read("filter.js"), {
    window,
    document,
    location,
    history,
    navigator,
    URL,
    URLSearchParams,
    atob,
    btoa,
  });
  const pick = (id, value) => {
    if (id === "source") {
      document.querySelector(value ? "[data-none]" : "[data-all]").click();
      if (value) document.querySelector(`[data-source="${value}"]`).click();
      return;
    }
    const select = document.getElementById(id);
    Array.from(select.options).find((o) => o.value === value).selected = true;
    select.dispatchEvent(new window.Event("change"));
  };
  const panel = (slot) => document.getElementById(`alt-ItemSlot${slot}`);
  const visible = (slot) =>
    Array.from(panel(slot).querySelectorAll("[data-sources]")).filter((row) => !row.hidden);
  return { document, window, location, pick, panel, visible };
}

function weaponFixture({ pair = false } = {}) {
  const result = fixture();
  const [weaponPair] = result.alternatives.ItemSlotMainHand;
  const sword = weaponPair.item;
  const tome = weaponPair.paired_with;
  const staff = result.best.gear.find((i) => i.slot === sword.slot);
  if (pair) result.best.gear = [...result.best.gear.filter((i) => i !== staff), sword, tome];
  return { result, sword, tome, staff, change: weaponPair.change };
}

function displayedText(element) {
  const copy = element.cloneNode(true);
  for (const hidden of copy.querySelectorAll("[hidden]")) hidden.remove();
  return copy.textContent.trim();
}

test("Best two-hander stays pinned outside the source and faction caps", () => {
  const { result, sword, staff, change } = weaponFixture({ pair: true });
  const better = Array.from({ length: 27 }, (_, n) => ({
    item: { ...sword, id: 1000 + n, name: `Sword ${n}` },
    change,
  }));
  const twoHander = { item: staff, change: { ...change, dps_pct: -9.72 }, replaces_off_hand: true };
  const group = [...better, twoHander];
  result.alternatives[sword.slot] = group;
  const { panel, pick, visible } = browser(result);
  const checkPin = (rows, expected, count) => {
    assert.equal(rows.length, count);
    assert.match(rows[0].textContent, /Best two-hander/i);
    assert.ok(rows[0].textContent.includes(expected));
    assert.equal(rows.filter((row) => row.textContent.includes(expected)).length, 1);
  };
  for (const faction of ["Any", "Alliance", "Horde"]) {
    pick("faction", faction);
    for (const [source, count] of [
      ["", 6],
      ["raid", 6],
      ["vendor", 1],
    ]) {
      pick("source", source);
      checkPin(visible("MainHand"), staff.name, count);
      assert.match(visible("MainHand")[0].textContent, /−9.72%/);
      assert.equal(panel("MainHand").querySelector("summary span").textContent, String(count));
    }
  }
  staff.restrictions = [{ kind: "faction", faction: "Alliance" }];
  assert.equal(browser(result, "#faction=horde").visible("MainHand").length, 5);
  const hordeStaff = { ...staff, id: 8371, name: "Horde staff", restrictions: [] };
  group.push({ ...twoHander, item: hordeStaff });
  checkPin(browser(result, "#faction=horde").visible("MainHand"), hordeStaff.name, 6);
  result.alternatives[sword.slot] = [twoHander, ...better];
  checkPin(browser(result).visible("MainHand"), staff.name, 6);
});

test("An empty off-hand slot shows its published alternatives and their added stats", () => {
  const { result, staff, sword, tome, change } = weaponFixture();
  result.best.gear = [
    ...result.best.gear.filter((i) => i !== staff),
    sword,
    { ...sword, slot: "ItemSlotRanged" },
  ];
  result.alternatives[tome.slot] = [{ item: { ...tome, weapon: { speed: 2 } }, change }];
  const { panel, visible } = browser(result);
  const off = panel("OffHand");
  assert.ok(off);
  const gearRow = off.closest("tr").previousElementSibling;
  assert.deepEqual(Array.from(gearRow.querySelectorAll("td"), displayedText), ["Empty", "", ""]);
  assert.equal(off.closest("tbody").nextElementSibling.querySelector("th").textContent, "Ranged");
  assert.equal(off.querySelector(".reference"), null);
  assert.match(visible("OffHand")[0].textContent, /Vault Tome.*\+12 Stamina/s);
});

for (const [description, pair] of [
  ["Faction staff replaces a restricted staff in both hand views", false],
  ["Faction two-hander clears the equipped one-hand pair", true],
]) {
  test(description, () => {
    const { result, staff, sword, change } = weaponFixture({ pair });
    const equipped = pair ? sword : staff;
    const restriction = { kind: "faction", faction: "Alliance" };
    const hordeStaff = {
      ...staff,
      id: 3287,
      name: "Horde staff",
      enchant: 1,
      enchant_name: "Power",
    };
    equipped.restrictions = [restriction];
    result.restricted_alternatives.push({
      slot: equipped.slot,
      restriction,
      best_without: { item: hordeStaff, change, replaces_off_hand: pair },
    });
    const { pick, panel } = browser(result);
    pick("faction", "Horde");
    const gearRow = (slot) => panel(slot).closest("tr").previousElementSibling;
    assert.match(displayedText(gearRow("MainHand")), /Horde staff.*Power/s);
    assert.deepEqual(Array.from(gearRow("OffHand").querySelectorAll("td"), displayedText), [
      "Two-hander equipped",
      "",
      "",
    ]);
    assert.equal(panel("OffHand").querySelector(".reference"), null);
    pick("faction", "Any");
    assert.match(displayedText(gearRow("OffHand")), pair ? /Vault Tome/ : /Two-hander equipped/);
  });
}

test("Visible losses rescale with the filter and the segmented control keeps its hash", () => {
  const r = fixture();
  for (const [index, row] of r.alternatives.ItemSlotHead.entries()) {
    row.change = { ...row.change, dps_pct: -(index + 1), tie_with_bis: index === 2 };
  }
  const { document, panel, pick, location, window } = browser(r);
  const cell = () => panel("Head").querySelector("[data-sources] .loss");
  assert.equal(cell().style.getPropertyValue("--amount"), "1");
  assert.equal(panel("Head").style.getPropertyValue("--largest"), "5");
  pick("source", "dungeon");
  assert.equal(panel("Head").style.getPropertyValue("--largest"), "1");
  const button = document.querySelector('[data-faction="Horde"]');
  button.dispatchEvent(new window.Event("click"));
  assert.match(location.hash, /^#faction=horde&hide=/);
  assert.equal(button.getAttribute("aria-pressed"), "true");
  assert.equal(panel("Head").querySelector(".tied.loss"), null);
});

test("A faction replacement pair shows each item in its own hand", () => {
  const { result, staff, sword, tome } = weaponFixture();
  const restriction = { kind: "faction", faction: "Alliance" };
  staff.restrictions = [restriction];
  result.restricted_alternatives.push({
    slot: staff.slot,
    restriction,
    best_without: result.alternatives[staff.slot][0],
  });
  const { panel } = browser(result, "#faction=horde");
  for (const [slot, item] of [
    ["MainHand", sword],
    ["OffHand", tome],
  ]) {
    const gearRow = panel(slot).closest("tr").previousElementSibling;
    const visibleItems = gearRow.querySelector("td").cloneNode(true);
    for (const hidden of visibleItems.querySelectorAll("[hidden]")) hidden.remove();
    assert.deepEqual(Array.from(visibleItems.querySelectorAll(".item"), displayedText), [
      item.name,
    ]);
  }
});

test("Off-hand pair details label each enchant and source in main-hand order", () => {
  const { result } = weaponFixture();
  const [row] = result.alternatives.ItemSlotOffHand;
  for (const [item, effect, npc] of [
    [row.paired_with, "Spellpower", "Sword keeper"],
    [row.item, "Intellect", "Tome keeper"],
  ]) {
    Object.assign(item, { enchant: 1, enchant_name: effect, sources: [{ category: "raid", npc }] });
  }
  const [name, source] = browser(result).visible("OffHand")[0].querySelectorAll("td");
  assert.match(
    name.textContent,
    /Vault Sword.*Vault Tome.*Vault Sword.*Spellpower.*Vault Tome.*Intellect/s,
  );
  assert.match(source.textContent, /Vault Sword.*Sword keeper.*Vault Tome.*Tome keeper/s);
});

test("Paired alternatives subtract both displayed weapons after a faction swap", () => {
  const { result, sword, tome, staff, change } = weaponFixture();
  staff.restrictions = [{ kind: "faction", faction: "Alliance" }];
  staff.stats = { StatStamina: 20 };
  sword.stats = { StatStamina: 10 };
  tome.stats = { StatStamina: 12 };
  result.restricted_alternatives.push({
    slot: staff.slot,
    restriction: staff.restrictions[0],
    best_without: { item: sword, paired_with: tome, change },
  });
  for (const [item, partner] of [
    [sword, tome],
    [tome, sword],
  ]) {
    result.alternatives[item.slot] = [
      {
        item: { ...item, id: item.id + 1, stats: { StatStamina: item.stats.StatStamina + 3 } },
        paired_with: partner,
        change,
      },
    ];
  }
  const { visible, pick } = browser(result);
  for (const [side, expected] of [
    ["Any", "+5 Stamina"],
    ["Horde", "+3 Stamina"],
  ]) {
    pick("faction", side);
    for (const hand of ["MainHand", "OffHand"]) {
      assert.equal(visible(hand)[0].lastElementChild.textContent, expected);
    }
  }
});

test("Source and faction controls select the best eligible published rows in every panel", () => {
  const r = fixture();
  const head = r.alternatives.ItemSlotHead;
  const vendor = head.find((a) => a.item.sources[0].category === "vendor");
  for (const name of ["Silver helm", "Bronze helm", "Copper helm", "Iron helm"]) {
    const row = structuredClone(vendor);
    Object.assign(row.item, { id: 200 + head.length, name, restrictions: [] });
    head.push(row);
  }
  const { document, pick, panel, visible, location } = browser(r);
  const names = () => visible("Head").map((row) => row.querySelector("a.item").textContent);
  assert.deepEqual(
    names(),
    head.slice(0, 5).map((a) => a.item.name),
  );
  pick("source", "vendor");
  assert.deepEqual(names(), [
    vendor.item.name,
    "Silver helm",
    "Bronze helm",
    "Copper helm",
    "Iron helm",
  ]);
  assert.equal(visible("OffHand").length, 0);
  assert.equal(
    panel("OffHand").querySelector("[data-empty]").textContent,
    "No option from the selected sources in this slot",
  );
  assert.match(
    displayedText(panel("MainHand").closest("tr").previousElementSibling),
    /Vault Staff/,
  );
  pick("faction", "Alliance");
  assert.match(location.hash, /^#faction=alliance&hide=/);
  assert.deepEqual(names(), ["Silver helm", "Bronze helm", "Copper helm", "Iron helm"]);
  pick("faction", "Horde");
  const gearRow = panel("Head").closest("tr").previousElementSibling;
  const displayed = () =>
    Array.from(gearRow.querySelectorAll("[data-view]"))
      .filter((el) => !el.hidden)
      .map((el) => el.textContent)
      .join(" ");
  assert.match(displayed(), /Warden's Cowl.*−1.50% ± 0.50%/);
  assert.doesNotMatch(displayed(), /Crown of the Owl/);
  assert.deepEqual(names(), [
    vendor.item.name,
    "Silver helm",
    "Bronze helm",
    "Copper helm",
    "Iron helm",
  ]);
  assert.equal(document.querySelector('[data-race="Alliance"]').hidden, true);
  pick("source", "raid");
  assert.equal(visible("OffHand").length, 1);
  assert.match(visible("OffHand")[0].textContent, /Vault Sword.*Vault Tome/);
  pick("source", "");
  assert.ok(!names().includes("Scout's Cap"));
  pick("faction", "Any");
  assert.equal(location.hash, "");
  assert.match(displayed(), /Crown of the Owl/);
  assert.deepEqual(
    names(),
    head.slice(0, 5).map((a) => a.item.name),
  );
});

test("Returning to Any loads Mage race-comparison icons revealed by the faction switch", () => {
  const { document, pick } = browser(fixture("mage"), "#faction=alliance");
  const race = document.querySelector('[data-race="Horde"]');
  const icon = race.querySelector('a[href^="#alt-"] [data-i]');
  assert.ok(race.hidden);
  assert.ok(icon.dataset.i);
  assert.ok(!icon.style.backgroundImage);
  pick("faction", "Any");
  assert.equal(race.hidden, false);
  assert.equal(icon.style.backgroundImage, `url("/icons/${icon.dataset.i}.jpg")`);
});
test("Faction deep links check both hands and slot links open the panel while retaining faction", () => {
  const r = fixture();
  r.alternatives.ItemSlotOffHand[0].paired_with.restrictions = [
    { kind: "faction", faction: "Alliance" },
  ];
  const { document, window, location, panel, visible, pick } = browser(r, "#faction=horde");
  assert.equal(document.querySelector("#faction").value, "Horde");
  pick("source", "raid");
  assert.equal(visible("OffHand").length, 0);
  const all = Array.from(document.querySelectorAll(".slot-panel"));
  document.querySelector("#expand").click();
  assert.ok(all.every((el) => el.hasAttribute("open")));
  document.querySelector("#collapse").click();
  assert.ok(all.every((el) => !el.hasAttribute("open")));
  document.querySelector('a[href="#alt-ItemSlotHead"]').click();
  assert.ok(panel("Head").hasAttribute("open"));
  assert.match(location.hash, /^#faction=horde&hide=[\w,]+&slot=alt-ItemSlotHead$/);
  assert.ok(!panel("OffHand").hasAttribute("open"));
  assert.equal(
    document.querySelector("a.warn").getAttribute("href"),
    "/methodology/#unsimulated-effects",
  );
  location.hash = "#alt-ItemSlotOffHand";
  window.dispatchEvent(new window.Event("hashchange"));
  assert.ok(panel("OffHand").hasAttribute("open"));
  assert.equal(document.querySelector("#faction").value, "Any");
  assert.equal(visible("OffHand").length, 1);
});

test("Gear, header and build panels use published identities, ranks and pinned files", () => {
  const r = fixture(),
    head = r.best.gear[0];
  head.restrictions.push({
    kind: "profession",
    profession: "Tailoring",
    set_id: 71,
    skill_rank: 300,
  });
  head.sources = [
    {
      category: "world_drop",
      npc: "Firecaller Radison",
      npc_id: 42,
      zone: "Darkshore",
      zone_id: 148,
    },
    { category: "quest", quest: "The Lost Scout", quest_id: 200, side: "Alliance" },
    { category: "reputation", faction: "Argent Dawn", faction_id: 529, standing: "Revered" },
  ];
  const staff = r.best.gear.find((i) => i.slot === "ItemSlotMainHand");
  staff.weapon = { speed: 3, min_damage: 40, max_damage: 61 };
  const pair = r.alternatives.ItemSlotOffHand[0];
  pair.item.stats = { StatStrength: 12 };
  pair.paired_with.weapon = { speed: 2, min_damage: 30, max_damage: 51 };
  pair.change.tie_with_bis = true;
  const { document } = render(r);
  const href = (root, url) => root.querySelector(`a[href="${url}"]`);
  const gear = document.querySelector(".gear");
  assert.match(document.querySelector(".subtitle").textContent, /Arcane · Human · Engineering/);
  assert.match(document.querySelector(".metrics").textContent, /DPS 100.0 ± 0.5/);
  assert.ok(href(document.querySelector(".actions .controls"), r.best.wowsims_link));
  assert.equal(href(document.querySelector(".subtitle"), "/methodology/").textContent, "raid");
  const callout = document.querySelector("#warnings");
  assert.match(
    callout.querySelector("summary").textContent,
    /Unsimulated effects · 1 item in this BiS/,
  );
  assert.ok(document.querySelector(".hero .build-panels"));
  const [talents, rotation] = document.querySelectorAll(".build-panels details");
  assert.equal(talents.querySelector("input").getAttribute("value"), r.talents.string);
  assert.match(
    talents.querySelector("h3").textContent,
    new RegExp(r.talents.trees.map((t) => t.points).join("/")),
  );
  for (const p of r.talents.picks) {
    const talent = href(talents, `https://www.wowhead.com/forever/spell=${p.spell_id}`);
    assert.equal(talent.textContent, p.name);
    assert.equal(talent.closest("ul").previousElementSibling.textContent.split(" · ")[0], p.tree);
    assert.ok(talent.parentElement.textContent.endsWith(`${p.rank}/${p.max_rank}`));
  }
  assert.ok(href(rotation, r.best.wowsims_link));
  assert.ok(
    href(rotation, `https://github.com/wowsims/forever/blob/${pin}/${r.rotation.upstream_file}`),
  );
  for (const [path, name] of [
    ["item=11", "Crown of the Owl"],
    ["spell=15389", head.enchant_name],
    ["npc=42", "Firecaller Radison"],
    ["zone=148", "Darkshore"],
    ["quest=200", "The Lost Scout"],
    ["faction=529", "Argent Dawn"],
  ])
    assert.equal(href(gear, `https://www.wowhead.com/forever/${path}`).textContent, name);
  assert.match(gear.textContent, /Set bonus requires Tailoring 300/);
  assert.match(gear.textContent, /Requires Tailoring 300/);
  assert.doesNotMatch(gear.textContent, /Item 11|#1503|suffix 4/i);
  const offHand = gear.querySelector("#alt-ItemSlotOffHand");
  assert.ok(offHand.textContent.includes("Best of 1 candidates"));
  const row = offHand.querySelector("[data-sources]");
  for (const expected of [
    "Vault Sword",
    "Vault Tome",
    "+12 Strength",
    "+3.4 Weapon DPS",
    "\u22121.00 Speed",
    "Tied with BiS",
  ])
    assert.ok(row.textContent.includes(expected), expected);
});

test("Challenger row lists only changed slots including enchant-only and removed gear", () => {
  const r = fixture(),
    challenger = r.other_race_bis.best;
  challenger.gear = structuredClone(r.best.gear);
  const row = () => render(r).document.querySelector('[data-race="Horde"]');
  const same = row();
  assert.match(same.textContent, /Best race.*Same gear as BiS/s);
  assert.equal(same.querySelector("details, table"), null);
  challenger.gear[0].enchant++;
  challenger.gear[0].enchant_name = "Changed enchant";
  challenger.gear[0].enchant_spell_id = 10;
  challenger.gear.pop();
  const different = row(),
    panel = different.querySelector("details");
  assert.deepEqual(
    Array.from(panel.querySelectorAll("dt"), (el) => el.textContent),
    ["Head", "Main Hand"],
  );
  assert.match(panel.textContent, /Empty/);
  assert.equal(panel.querySelector('a[href$="spell=10"]').textContent, "Changed enchant");
  assert.ok(panel.querySelector(`a[href="${challenger.wowsims_link}"]`));
  assert.equal(different.querySelector("table"), null);
  challenger.gear = structuredClone(r.best.gear);
  challenger.gear[0].random_suffix_id++;
  assert.deepEqual(
    Array.from(row().querySelectorAll("dt"), (el) => el.textContent),
    ["Head"],
  );
});

test("Build comparisons show mana columns only when a build reports mana or a mana change", () => {
  const r = fixture("dps_warrior");
  r.best.metrics.mana_left = 0;
  for (const b of r.talent_comparison) {
    b.best.metrics.mana_left = 0;
    Object.assign(b.change, {
      mana_left_pct: 0,
      mana_left_delta: 0,
      seconds_oom_pct: 0,
      seconds_oom_delta: 0,
    });
  }
  const text = () => render(r).document.toString();
  assert.doesNotMatch(text(), />Mana left|Time out of mana|>TPS</);
  r.talent_comparison.at(-1).change.mana_left_delta = 1;
  assert.match(text(), /<th scope="col">Mana left<\/th>/);
  assert.match(text(), /<th scope="col">Time out of mana<\/th>/);
  const { document } = render(r);
  const table = Array.from(document.querySelectorAll("h2")).find(
    (h) => h.textContent === "Talent comparison",
  ).nextElementSibling;
  for (const [i, b] of r.talent_comparison.entries()) {
    const row = table.querySelectorAll("tbody tr")[i];
    assert.ok(row.textContent.includes(b.purpose));
    assert.ok(row.textContent.includes(b.talents.trees.map((t) => t.points).join("/")));
    assert.ok(row.querySelector(`a[href="${b.best.wowsims_link}"]`));
  }
});

test("The mobile stylesheet stacks the gear and its inline panels below 640 pixels", () => {
  const { document } = render(fixture());
  const style = document.createElement("style");
  style.textContent = read("style.css");
  const mobile = Array.from(style.sheet.cssRules).find(
    (rule) => rule.conditionText === "(max-width: 40rem)",
  );
  assert.ok(mobile);
  for (const element of document.querySelectorAll(
    ".gear table, .gear tbody, .gear tr, .gear td, .gear th",
  )) {
    assert.ok(
      Array.from(mobile.cssRules).some(
        (rule) => rule.style.display === "block" && element.matches(rule.selectorText),
      ),
    );
  }
});
test("Identical members expand in place and follow source and faction selection", () => {
  const { visible, panel, pick } = browser(fixture("rogue"));
  const head = () => visible("Head")[0];
  const gearRow = panel("Head").closest("tr").previousElementSibling;
  const chip = head().querySelector("details.identical");
  assert.equal(visible("Head").length, 1);
  assert.equal(chip.querySelector("summary").textContent, "+1 identical");
  chip.toggleAttribute("open", true);
  assert.match(chip.textContent, /Identical for this spec/);
  assert.equal(chip.querySelector("[data-types]").textContent, "Cloth, Leather");
  assert.deepEqual(
    Array.from(chip.querySelectorAll("li a.item"), (a) => [a.textContent, a.href]),
    [
      ["Keeper Cap", "https://www.wowhead.com/forever/item=22"],
      ["Scout Cap", "https://www.wowhead.com/forever/item=24"],
    ],
  );
  assert.match(chip.querySelectorAll("li")[1].textContent, /Horde only.*Leather.*Quest/);
  assert.match(gearRow.querySelector(".identical summary").textContent, /\+1 identical/);
  pick("source", "quest");
  const shown = () =>
    Array.from(head().querySelectorAll("td:first-child [data-choice]")).find((v) => !v.hidden)
      .textContent;
  assert.match(shown(), /Scout Cap/);
  assert.equal(head().querySelector(".stats li").textContent, "+6 Stamina");
  pick("faction", "Horde");
  assert.equal(head().querySelector(".stats li").textContent, "+4 Stamina");
  pick("faction", "Alliance");
  assert.equal(visible("Head").length, 0);
  pick("source", "");
  assert.match(shown(), /Keeper Cap/);
  assert.ok(head().querySelector(".identical").hidden);
  assert.doesNotMatch(displayedText(head()), /Scout Cap/);
  pick("faction", "Horde");
  assert.match(displayedText(gearRow), /Outrider Crown.*Identical/);
  assert.equal(gearRow.querySelector(".stats"), null);
  assert.doesNotMatch(displayedText(gearRow), /%|Crown of the Owl/);
  assert.equal(panel("Head").querySelector(".reference"), null);
});
test("The faction picks a usable alternative member and keeps a five-group panel", () => {
  const r = fixture("rogue");
  const [group] = r.alternatives.ItemSlotHead;
  group.item.restrictions = [{ kind: "faction", faction: "Alliance" }];
  for (let n = 0; n < 6; n++) {
    r.alternatives.ItemSlotHead.push({
      ...group,
      item: { ...group.item, id: 1000 + n, name: `Helm ${n}`, restrictions: [], identical: [] },
    });
  }
  const { pick, visible } = browser(r);
  assert.equal(visible("Head").length, 5);
  pick("faction", "Horde");
  const rows = visible("Head");
  assert.equal(rows.length, 5);
  assert.match(displayedText(rows[0]), /Scout Cap/);
  assert.doesNotMatch(displayedText(rows[0]), /Keeper Cap/);
  assert.match(displayedText(rows[4]), /Helm 3/);
  pick("source", "quest");
  assert.equal(visible("Head").length, 1);
});

test("Build race badge and picker use signed DPS gains and the highest qualifying race mean", () => {
  const published = fixture();
  const build = published.talent_comparison.find((b) => b.id !== published.build);
  build.best.metrics.dps.Mean = 200;
  // Human [0, 0, 600] and Gnome [100, 100] share a +100 DPS comparison.
  const scores = {
    RaceHuman: [200, 0, true],
    RaceGnome: [100, 100, false],
    RaceOrc: [70, null, false],
    RaceUndead: [250, 250, true],
    RaceTroll: [300, -10, false],
  };
  for (const row of build.race_comparison) {
    const [mean, delta, tied] = scores[row.race] ?? [200, 0, true];
    row.set.metrics.dps.Mean = mean;
    row.change =
      delta === null
        ? { dps_pct: 150, error_pct: 1, tie_with_bis: tied }
        : { dps_delta: delta, dps_pct: 0, error_pct: 0, tie_with_bis: tied };
    row.change_from_bis = { ...row.change };
  }
  const r = {
    ...build,
    build: build.id,
    race: published.race,
    spec: published.spec,
    talent_comparison: published.talent_comparison,
  };
  const { document, pick } = browser(r, "", published);
  const badges = document.querySelectorAll("[data-select-race] .badge");
  assert.equal(badges.length, 1);
  assert.equal(badges[0].closest("tr").getAttribute("data-select-race"), "gnome");
  const deltaText = (race) =>
    document.querySelector(`[data-select-race="${race}"] [data-delta]`).textContent;
  assert.equal(deltaText("gnome"), "+100.0 DPS");
  assert.equal(deltaText("human"), "0.0 DPS");
  assert.equal(deltaText("orc"), "+150.00% ± 1.00%");
  assert.equal(deltaText("troll"), "−10.0 DPS");
  pick("race", "gnome");
  assert.match(document.querySelector("#race-delta").textContent, /\+100\.0 DPS/);
});

test("Build navigation preserves race, faction and slot; race gear and metrics round trip", () => {
  const published = fixture();
  for (const build of published.talent_comparison) {
    const r =
      build.id === published.build
        ? published
        : {
            ...build,
            spec: published.spec,
            build: build.id,
            race: published.race,
            talent_comparison: published.talent_comparison,
          };
    const { document, pick, panel, location, window } = browser(
      r,
      "#slot=alt-ItemSlotHead",
      published,
    );
    const select = document.querySelector("#race");
    const hero = document.querySelector(".hero");
    const metric = () => hero.querySelector(".metrics").textContent;
    const sim = () => hero.querySelector(".actions .controls > a").getAttribute("href");
    const startMetric = metric(),
      originalGear = panel("Head").closest("tr").previousElementSibling.textContent;
    const faction = document.querySelector("#faction");
    const orc = r.race_comparison.find((row) => row.race === "RaceOrc");
    pick("race", "orc");
    assert.equal(location.hash, "#race=orc&faction=horde&slot=alt-ItemSlotHead");
    assert.equal(select.value, "orc");
    assert.equal(sim(), orc.set.wowsims_link);
    assert.ok(metric().includes(orc.set.metrics.dps.Mean.toFixed(1)));
    assert.ok(metric().includes("± " + orc.set.metrics.dps.Error95.toFixed(1)));
    const delta = orc.change_from_bis ?? orc.change;
    assert.ok(
      hero
        .querySelector("#race-delta")
        .textContent.includes(Math.abs(delta.dps_pct).toFixed(2) + "%"),
    );
    assert.equal(faction.value, "Horde");
    assert.ok(faction.disabled);
    assert.equal(hero.querySelector('[data-faction="Horde"]').textContent, "Horde (Orc)");
    assert.equal(document.querySelectorAll(".race-mark").length, 1);
    assert.match(
      document.querySelector(".race-mark").parentElement.textContent,
      /Spell Power.*Re-optimized for Orc/,
    );
    for (const note of document.querySelectorAll(".slot-panel .measured"))
      assert.equal(note.textContent, "Measured on Human");
    assert.equal(panel("Head").hasAttribute("open"), true);
    if (r !== published) {
      assert.match(hero.querySelector("#build-gap").textContent, /behind Arcane/);
      assert.match(
        document.querySelector('[data-select-race="orc"]').textContent,
        /Best race.*Gear searched on Human/s,
      );
      assert.equal(document.querySelector('[data-select-race="orc"] details'), null);
    }
    pick("race", "human");
    assert.equal(location.hash, "#slot=alt-ItemSlotHead");
    assert.equal(faction.disabled, false);
    assert.equal(faction.value, "Any");
    assert.equal(metric(), startMetric);
    assert.equal(sim(), r.best.wowsims_link);
    assert.equal(document.querySelector(".race-mark,.measured"), null);
    assert.equal(panel("Head").closest("tr").previousElementSibling.textContent, originalGear);
    location.hash = "#race=unknown&faction=alliance";
    window.dispatchEvent(new window.Event("hashchange"));
    assert.equal(select.value, "human");
    assert.equal(faction.value, "Alliance");
    for (const row of r.race_comparison) {
      const key = row.race.slice(4).toLowerCase();
      document.querySelector(`[data-select-race="${key}"] button`).click();
      assert.equal(select.value, key);
      assert.equal(
        sim(),
        (r.other_race_bis?.race === row.race ? r.other_race_bis.best : row.set).wowsims_link,
      );
    }
    pick("race", "orc");
    const hash = location.hash;
    pick("build", "/specs/mage/builds/fire/");
    assert.equal(location.pathname, "/specs/mage/builds/fire/");
    assert.equal(location.hash, hash);
  }
});
test("The challenger uses its searched items and hides alternatives for changed slots", () => {
  const r = fixture();
  const { document, panel, pick } = browser(r, "#race=troll");
  const set = r.other_race_bis.best;
  assert.equal(
    document.querySelector(".actions .controls > a").getAttribute("href"),
    set.wowsims_link,
  );
  assert.match(document.querySelector(".actions .metrics").textContent, /104.0/);
  assert.match(document.querySelector("#race-delta").textContent, /4.00% from BiS/);
  const gear = panel("Head").closest("tr").previousElementSibling;
  assert.ok(gear.textContent.includes(set.gear[0].name));
  assert.equal(document.querySelectorAll(".race-mark").length, 2);
  assert.match(gear.textContent, /Troll BiS/);
  assert.ok(panel("Head").classList.contains("challenger"));
  assert.match(panel("Head").querySelector(".measured").textContent, /measured for the Human BiS/);
  pick("race", "human");
  assert.ok(!panel("Head").classList.contains("challenger"));
  assert.match(gear.textContent, /Crown of the Owl/);
});

test("A restricted challenger item uses its faction's identical member or measured replacement", () => {
  const r = fixture();
  const item = r.other_race_bis.best.gear[0];
  item.restrictions = [{ kind: "faction", faction: "Alliance" }];
  item.identical = [{ ...item, id: 282, name: "Horde Crown", restrictions: [], identical: [] }];
  const head = () => browser(r, "#race=troll").panel("Head").closest("tr").previousElementSibling;
  assert.match(displayedText(head()), /Horde Crown.*Identical.*Troll BiS/s);
  item.identical = [];
  assert.match(displayedText(head()), /Warden's Cowl.*Change from BiS.*Troll BiS/s);
});

test("Challenger weapon setups update both hands and restore the searched setup", () => {
  const { result, staff, sword, tome } = weaponFixture();
  const challenger = result.other_race_bis.best;
  for (const [from, to, wanted, restored] of [
    [[staff], [], ["Empty", "Empty"], [staff.name, "Two-hander equipped"]],
    [[sword, tome], [staff], [staff.name, "Two-hander equipped"], [sword.name, tome.name]],
    [[staff], [sword, tome], [sword.name, tome.name], [staff.name, "Two-hander equipped"]],
  ]) {
    result.best.gear = [result.best.gear[0], ...from];
    challenger.gear = [challenger.gear[0], ...to];
    const { panel, pick } = browser(result, "#race=troll");
    const hands = () =>
      ["MainHand", "OffHand"].map((slot) =>
        displayedText(panel(slot).closest("tr").previousElementSibling.querySelector("td")),
      );
    assert.deepEqual(hands(), wanted);
    pick("race", "human");
    assert.deepEqual(hands(), restored);
  }
});

test("Challenger set bonuses and professions follow the selected set", () => {
  const result = fixture();
  result.other_race_bis.best.professions = ["Tailoring"];
  const { document, pick } = browser(result);
  const subtitle = document.querySelector(".subtitle");
  const heading = Array.from(document.querySelectorAll("h2")).find(
    (h) => h.textContent === "Best in slot",
  );
  const summary = () =>
    heading.nextElementSibling.nextElementSibling.matches("p:not([hidden])")
      ? heading.nextElementSibling.nextElementSibling.textContent
      : "";
  pick("race", "troll");
  assert.equal(summary(), "");
  assert.match(subtitle.textContent, /Troll · Tailoring/);
  assert.doesNotMatch(subtitle.textContent, /Engineering|Enchanting/);
  pick("race", "human");
  assert.equal(summary(), "Set bonuses · Vault Regalia (2pc)");
  assert.match(subtitle.textContent, /Human · Engineering · Enchanting/);
});

test("Talent comparison build links preserve the current picker hash", () => {
  const hash = "#race=orc&faction=horde&slot=alt-ItemSlotHead";
  const { document, location, pick, window } = browser(fixture(), hash);
  const heading = Array.from(document.querySelectorAll("h2")).find(
    (h) => h.textContent === "Talent comparison",
  );
  const links = Array.from(heading.nextElementSibling.querySelectorAll("th a"));
  const paths = ["/specs/mage/", "/specs/mage/builds/frost/", "/specs/mage/builds/fire/"];
  const check = () =>
    assert.deepEqual(
      links.map((a) => a.getAttribute("href")),
      paths.map((path) => path + location.hash),
    );
  check();
  pick("race", "human");
  check();
  location.hash = "";
  window.dispatchEvent(new window.Event("hashchange"));
  check();
});

test("Source chips combine published group bounds and preserve the other hash keys", () => {
  const r = fixture();
  const base = r.alternatives.ItemSlotHead[0];
  r.other_race_bis.best.gear[0].sources = [{ category: "raid" }];
  r.restricted_alternatives[0].best_without.item.sources = [{ category: "raid" }];
  const ids = [
    "raid",
    "raid",
    "raid",
    "raid",
    "raid",
    "crafted",
    "crafted",
    "crafted",
    "vendor",
    "vendor",
    "vendor",
  ];
  r.alternatives.ItemSlotHead = ids.map((category, n) => ({
    item: {
      ...base.item,
      id: 1000 + n,
      restrictions: n < 5 ? [{ kind: "faction", faction: "Alliance" }] : [],
      sources: [{ category }],
    },
    change: { ...base.change, dps_pct: -n },
  }));
  // The fourth Crafted row was also published in Vendor's top three.
  r.alternatives.ItemSlotHead[8].item.sources.push({ category: "crafted" });
  const { document, panel, visible, location, window, pick } = browser(r);
  const chip = (id) => document.querySelector(`[data-source="${id}"]`);
  const ranks = () => visible("Head").map((row) => Number(row.dataset.rank));
  const ordered = [...document.querySelectorAll("[data-source]")].map((b) => b.dataset.source);
  assert.deepEqual(ordered, ["raid", "crafted", "vendor"]);
  assert.ok(ordered.every((id) => chip(id).getAttribute("aria-pressed") === "true"));
  document.querySelector("[data-none]").click();
  assert.deepEqual(ranks(), []);
  assert.equal(
    displayedText(panel("Head").querySelector("[data-empty]")),
    "Pick at least one source",
  );
  chip("vendor").click();
  assert.deepEqual(ranks(), [9, 10, 11]);
  chip("crafted").click();
  assert.deepEqual(ranks(), [6, 7, 8]); // Vendor's next row is below Crafted's third.
  assert.equal(location.hash, "#hide=raid");
  pick("race", "orc");
  assert.deepEqual(ranks(), [6, 7, 8, 9, 10]); // Horde's fifth usable published row extends both bounds.
  document.querySelector('a[href="#alt-ItemSlotHead"]').click();
  assert.equal(location.hash, "#race=orc&faction=horde&hide=raid&slot=alt-ItemSlotHead");
  location.hash = "#race=orc&faction=horde&hide=bogus,vendor,raid&slot=alt-ItemSlotHead";
  window.dispatchEvent(new window.Event("hashchange"));
  assert.deepEqual(ranks(), [6, 7, 8, 9]);
  chip("crafted").click();
  assert.equal(
    location.hash,
    "#race=orc&faction=horde&hide=raid,crafted,vendor&slot=alt-ItemSlotHead",
  );
  document.querySelector("[data-all]").click();
  assert.equal(location.hash, "#race=orc&faction=horde&slot=alt-ItemSlotHead");
});

test("Source summary counts the chips that are on and clears when all are on", () => {
  const { document, window, location } = browser(fixture());
  const summary = document.querySelector(".source-summary");
  const chips = [...document.querySelectorAll("[data-source]")];
  const total = chips.length;
  assert.ok(total > 2);
  assert.equal(summary.getAttribute("aria-live"), "polite");
  assert.equal(summary.textContent, "");
  for (const chip of chips) {
    assert.ok(chip.querySelector("i"));
    assert.equal(chip.querySelector(".check"), null);
    assert.doesNotMatch(chip.textContent, /\u2713/);
  }
  assert.equal(document.querySelectorAll("[data-reset]").length, 0);
  assert.ok(
    ![...document.querySelectorAll(".sources button")].some((b) => /reset/i.test(b.textContent)),
  );
  chips[0].click();
  assert.equal(summary.textContent, `Showing ${total - 1} of ${total} sources`);
  assert.equal(chips[0].getAttribute("aria-pressed"), "false");
  chips[0].click();
  assert.equal(summary.textContent, "");
  document.querySelector("[data-none]").click();
  assert.equal(summary.textContent, `Showing 0 of ${total} sources`);
  document.querySelector("[data-all]").click();
  assert.equal(summary.textContent, "");
  assert.equal(location.hash, "");
  location.hash = "#hide=raid,pvp";
  window.dispatchEvent(new window.Event("hashchange"));
  assert.equal(summary.textContent, `Showing ${total - 2} of ${total} sources`);
});

test("A loaded hide hash shows the source summary", () => {
  const { document } = browser(fixture(), "#hide=raid,pvp");
  const total = document.querySelectorAll("[data-source]").length;
  assert.equal(
    document.querySelector(".source-summary").textContent,
    `Showing ${total - 2} of ${total} sources`,
  );
  assert.equal(
    document.querySelector('[data-source="raid"]').getAttribute("aria-pressed"),
    "false",
  );
});

test("Two clicks exclude Raid and PvP, including pinned rows only while a source is on", () => {
  const { document, location } = browser(fixture());
  for (const id of ["raid", "pvp"]) document.querySelector(`[data-source="${id}"]`).click();
  assert.equal(location.hash, "#hide=raid,pvp");
  const { result, staff, change } = weaponFixture({ pair: true });
  result.alternatives.ItemSlotMainHand = [{ item: staff, change, replaces_off_hand: true }];
  const view = browser(result);
  assert.ok(view.visible("MainHand")[0].hasAttribute("data-pinned"));
  view.document.querySelector("[data-none]").click();
  assert.deepEqual(view.visible("MainHand"), []);
});

test("Sources below the publication quota leave other selected categories unbounded", () => {
  const r = fixture();
  r.best.gear[0].sources = [{ category: "reputation" }];
  const [base] = r.alternatives.ItemSlotHead;
  for (const sparseCount of [0, 1, 2]) {
    const categories = [
      ...Array(5).fill("raid"),
      ...Array(3).fill("dungeon"),
      ...Array(sparseCount).fill("reputation"),
    ];
    r.alternatives.ItemSlotHead = categories.map((category, n) => ({
      item: { ...base.item, id: 1000 + n, sources: [{ category }] },
      change: { ...base.change, dps_pct: -n },
    }));
    const { pick, document, visible } = browser(r);
    const ranks = () => visible("Head").map((row) => Number(row.dataset.rank));
    pick("source", "dungeon");
    assert.deepEqual(ranks(), [6, 7, 8]);
    document.querySelector('[data-source="reputation"]').click();
    assert.deepEqual(ranks(), [6, 7, 8]);
    document.querySelector('[data-source="dungeon"]').click();
    assert.deepEqual(ranks(), [9, 10].slice(0, sparseCount));
  }
});

test("Source changes preserve the linked slot without reopening or scrolling to it", () => {
  const { document, location, panel } = browser(fixture(), "#slot=alt-ItemSlotHead");
  const target = panel("Head");
  assert.ok(target.hasAttribute("open"));
  target.removeAttribute("open");
  let scrolls = 0;
  target.scrollIntoView = () => scrolls++;
  for (const selector of [
    '[data-source="raid"]',
    '[data-source="pvp"]',
    "[data-none]",
    "[data-all]",
  ]) {
    document.querySelector(selector).click();
    assert.equal(new URLSearchParams(location.hash.slice(1)).get("slot"), target.id);
    assert.equal(scrolls, 0);
    assert.equal(target.hasAttribute("open"), false);
  }
  document.querySelector('a[href="#alt-ItemSlotHead"]').click();
  assert.equal(scrolls, 1);
  assert.ok(target.hasAttribute("open"));
});

test("Warnings follow displayed item and suffix, faction replacements and the challenger", () => {
  const r = fixture();
  const [head, staff] = r.best.gear;
  head.unsimulated_effect = true;
  staff.unsimulated_effect = false;
  r.best.gear.push(
    { ...head, slot: "ItemSlotFeet", restrictions: [] },
    {
      ...head,
      slot: "ItemSlotChest",
      random_suffix_id: 99,
      name: "Crown of Fire",
      restrictions: [],
    },
  );
  const replacement = r.restricted_alternatives[0].best_without.item;
  replacement.unsimulated_effect = true;
  r.alternatives.ItemSlotHead[1].item.unsimulated_effect = true;
  const other = r.other_race_bis.best.gear[0];
  Object.assign(other, {
    id: 999,
    name: "Troll Crown",
    unsimulated_effect: true,
    restrictions: [],
  });
  const { document, pick } = browser(r);
  const line = document.querySelector("#warnings");
  assert.equal(line.previousElementSibling.textContent, "Best in slot");
  const items = () =>
    [...line.querySelectorAll("[data-warning]:not([hidden]) a")].map((a) => a.textContent);
  assert.deepEqual(items(), [head.name, "Crown of Fire"]);
  assert.match(
    displayedText(line.querySelector("summary")),
    /2 items in this BiS · 2 known issues/,
  );
  assert.doesNotMatch(line.textContent, /Runesilk Hood/);
  pick("faction", "Horde");
  assert.deepEqual(new Set(items()), new Set([head.name, replacement.name, "Crown of Fire"]));
  pick("race", "troll");
  assert.deepEqual(items(), ["Troll Crown"]);
  assert.match(displayedText(line.querySelector("summary")), /1 item in this BiS/);
  for (const badge of document.querySelectorAll(".warn"))
    assert.equal(badge.getAttribute("href"), "/methodology/#unsimulated-effects");
  assert.equal(line.querySelector("p a").getAttribute("href"), "/methodology/#unsimulated-effects");
  const clean = fixture("rogue");
  for (const i of clean.best.gear) i.unsimulated_effect = false;
  clean.best.gear[0].unsimulated_effect = true;
  const cleanView = browser(clean);
  const cleanLine = cleanView.document.querySelector("#warnings");
  assert.equal(cleanLine.hidden, false);
  cleanView.pick("faction", "Horde");
  assert.ok(cleanLine.hidden);
  cleanView.pick("faction", "Any");
  assert.equal(cleanLine.hidden, false);
});

test("Stat differences use the displayed item and exclude any group containing it", () => {
  const r = fixture();
  const [replacement, alternative] = r.alternatives.ItemSlotHead;
  const equipped = r.best.gear[0];
  equipped.stats = { StatStamina: 10 };
  const factionItem = r.restricted_alternatives[0].best_without.item;
  factionItem.stats = { StatStamina: 18 };
  replacement.item.identical = [{ ...factionItem }];
  Object.assign(replacement.item, { id: 888, name: "Twin helm" });
  alternative.item.stats = { StatStamina: 25 };
  const other = r.other_race_bis.best.gear[0];
  Object.assign(other, { id: 999, stats: { StatStamina: 20 }, restrictions: [] });
  const { document, pick, panel, visible } = browser(r);
  assert.equal(document.querySelectorAll(".reference").length, 0);
  const row = () =>
    [...panel("Head").querySelectorAll("[data-sources]")].find((el) =>
      el.textContent.includes(alternative.item.name),
    );
  assert.match(row().lastElementChild.textContent, /\+15 Stamina/);
  const loss = row().children[2].textContent;
  pick("faction", "Horde");
  assert.match(row().lastElementChild.textContent, /\+7 Stamina/);
  assert.ok(visible("Head").every((el) => !el.textContent.includes("Twin helm")));
  pick("race", "troll");
  assert.match(row().lastElementChild.textContent, /\+5 Stamina/);
  assert.equal(row().children[2].textContent, loss);
  pick("race", "human");
  assert.match(row().lastElementChild.textContent, /\+15 Stamina/);
});

test("Talents and Rotation switch below an unchanged action row and restore focus", () => {
  const result = fixture();
  const raw = render(result).document;
  const region = raw.querySelector(".actions").nextElementSibling;
  assert.ok(region.matches(".hero > .build-panels"));
  assert.deepEqual(
    [...region.querySelectorAll("details:not([open]) > summary")].map((s) => s.textContent),
    ["Talents", "Rotation"],
  );
  const sheet = raw.createElement("style");
  sheet.textContent = read("style.css");
  const wide = [...sheet.sheet.cssRules].find(
    (rule) => rule.conditionText === "(min-width: 900px)",
  );
  assert.ok(
    [...wide.cssRules].some(
      (rule) => rule.selectorText === ".talent-trees" && rule.style.display === "grid",
    ),
  );
  assert.equal(region.querySelector(".talent-trees").children.length, result.talents.trees.length);
  const { document, window } = browser(result);
  const actions = document.querySelector(".actions");
  const [talents, rotation] = actions.querySelectorAll("button[aria-controls]");
  const markup = () =>
    actions.outerHTML.replaceAll('aria-expanded="true"', 'aria-expanded="false"');
  const closed = markup();
  const open = () =>
    [...actions.nextElementSibling.querySelectorAll("details[open]:not([hidden])")].map(
      (d) => d.id,
    );
  let focus;
  for (const button of [talents, rotation])
    button.focus = () => {
      focus = button.getAttribute("aria-controls");
    };
  talents.click();
  assert.deepEqual(open(), [talents.getAttribute("aria-controls")]);
  assert.equal(talents.getAttribute("aria-expanded"), "true");
  assert.equal(markup(), closed);
  rotation.click();
  assert.deepEqual(open(), [rotation.getAttribute("aria-controls")]);
  assert.equal(talents.getAttribute("aria-expanded"), "false");
  assert.equal(markup(), closed);
  document.dispatchEvent(Object.assign(new window.Event("keydown"), { key: "Escape" }));
  assert.deepEqual(open(), []);
  assert.equal(focus, "rotation-panel");
  talents.click();
  talents.click();
  assert.deepEqual(open(), []);
  assert.equal(focus, "talents-panel");
});

test("Copy writes the talent string or selects it when the clipboard is unavailable", async () => {
  const r = fixture();
  let copied;
  for (const navigator of [
    {
      clipboard: {
        writeText(text) {
          copied = text;
        },
      },
    },
    {},
  ]) {
    const { document } = browser(r, "", r, navigator);
    const input = document.querySelector("#talents-panel input");
    let selected = false;
    input.select = () => {
      selected = true;
    };
    document.querySelector("#copy-talents").click();
    await Promise.resolve();
    assert.equal(copied, r.talents.string);
    assert.equal(selected, !navigator.clipboard);
  }
});

test("The page script fills tier list spec icons like item icons", () => {
  const tiers = JSON.parse(read("fixtures/with-tanks/tierlist.json"));
  const run = JSON.parse(read("fixtures/with-tanks/run.json"));
  const { window, document } = parseHTML(`<main>${rankings(tiers, run)}</main>`);
  runInNewContext(read("filter.js"), {
    window,
    document,
    location: new URL("https://example.com/"),
  });
  const icons = [...document.querySelectorAll("i.spec-icon[data-i]")];
  assert.ok(icons.length);
  for (const icon of icons) {
    assert.ok(icon.classList.contains("loaded"));
    assert.equal(icon.style.backgroundImage, `url("/icons/${icon.dataset.i}.jpg")`);
  }
});

test("Older identical members clear the representative's chips and restore them on return", () => {
  const r = fixture("rogue");
  const row = r.alternatives.ItemSlotHead[0];
  row.item.stats = { StatStamina: 15 };
  delete row.item.identical[0].stats;
  const { pick, visible } = browser(r);
  const cell = () => visible("Head")[0].lastElementChild;
  assert.equal(cell().textContent, "+3 Stamina");
  pick("source", "quest");
  assert.equal(cell().textContent, "");
  pick("source", "");
  assert.equal(cell().textContent, "+3 Stamina");
});

test("Long-cooldown trinkets have separate rows, counts and searched-race notes", () => {
  const r = JSON.parse(read("fixtures/with-tanks/specs/mage/dps.json"));
  const slot = "ItemSlotTrinket1";
  const original = r.long_cooldown_alternatives[slot][0];
  r.alternatives[slot] = Array.from({ length: 7 }, (_, i) => ({
    ...original,
    better_than_bis: false,
    item: {
      ...original.item,
      long_cooldown_seconds: undefined,
      id: 10000 + i,
      name: "Regular " + i,
    },
    change: { ...original.change, dps_pct: -i - 1 },
  }));
  const { document, panel, pick, visible } = browser(r);
  const notes = () =>
    [...document.querySelectorAll("[data-measured-on]")]
      .map((el) => el.closest("tr"))
      .filter((el) => !el.hidden)
      .map(displayedText);
  assert.equal(visible("Trinket1").length, 8);
  assert.equal(panel("Trinket1").querySelector("summary span").textContent, "8");
  assert.equal(
    panel("Trinket1").querySelector("[data-cooldown-heading]").textContent,
    "Long cooldown, can't be used every fight",
  );
  const cooldownRows = visible("Trinket1").slice(5);
  assert.match(cooldownRows[0].textContent, /Better than BiS/);
  assert.match(cooldownRows[1].textContent, /Tied with BiS/);
  assert.deepEqual(
    cooldownRows.map(
      (row) => row.querySelector('a[href="/methodology/#long-cooldown-trinkets"]').textContent,
    ),
    ["60 min cooldown", "30 min cooldown", "4 h cooldown"],
  );
  assert.equal(notes().length, 2);
  assert.match(
    notes()[0],
    /Arcanite Dragonling is technically 1\.42% ± 0\.21% better than Vilebranch Icon, but its 60 min cooldown means it can't be used every fight, so it isn't listed as BiS\.$/,
  );
  assert.match(notes()[1], /Six Demon Bag ties with Vilebranch Icon/);
  assert.ok(panel("Trinket2").closest("tr").nextElementSibling.querySelector("[data-measured-on]"));
  pick("source", "vendor");
  assert.equal(visible("Trinket1").length, 0);
  assert.ok(panel("Trinket1").querySelector("[data-cooldown-heading]").hidden);
  pick("faction", "Horde");
  assert.equal(notes().length, 1);
  pick("race", "troll");
  assert.match(notes()[0], /Measured on Human$/);
  delete r.long_cooldown_alternatives;
  const old = browser(r);
  assert.equal(
    old.document.querySelector("[data-cooldown], [data-cooldown-heading], [data-measured-on]"),
    null,
  );
});

test("Challenger weapon change hides the stale off-hand comparison until Human is selected", () => {
  const { document, panel, pick } = browser(fixture());
  const off = panel("OffHand");
  document.querySelector("#expand").click();
  assert.ok(off.hasAttribute("open"));
  const row = off.closest("tr").previousElementSibling;
  pick("race", "troll");
  assert.match(displayedText(row), /Empty/);
  assert.equal(off.querySelector(".measured").textContent, "Measured on Human");
  assert.ok(off.classList.contains("challenger"));
  pick("race", "human");
  assert.ok(!off.classList.contains("challenger"));
  assert.equal(off.querySelector(".measured"), null);
  assert.match(displayedText(row), /Two-hander equipped/);
  assert.match(displayedText(off), /Vault Sword.*Vault Tome/);
});

test("Picker clears the searched race's only effect warning on Troll and restores it on Human", () => {
  const r = fixture();
  r.other_race_bis.best.gear[0].unsimulated_effect = false;
  const { document, pick } = browser(r);
  const summary = document.querySelector("#warnings summary");
  assert.match(displayedText(summary), /1 item in this BiS/);
  pick("race", "troll");
  assert.equal(displayedText(summary), "2 known issues");
  pick("race", "human");
  assert.match(displayedText(summary), /1 item in this BiS/);
});

test("Quest selects the identical challenger crown and Human restores its equipped item", () => {
  const r = fixture();
  const crown = r.other_race_bis.best.gear[0];
  Object.assign(crown, { name: "Raid Crown", sources: [{ category: "raid" }] });
  crown.identical = [{ ...crown, id: 282, name: "Quest Crown", sources: [{ category: "quest" }] }];
  const { panel, pick } = browser(r);
  const row = panel("Head").closest("tr").previousElementSibling;
  const name = () => row.querySelector("td a.item").textContent;
  pick("race", "troll");
  assert.equal(name(), "Raid Crown");
  pick("source", "quest");
  assert.equal(name(), "Quest Crown");
  assert.match(row.lastElementChild.textContent, /Quest/);
  pick("source", "");
  assert.equal(name(), "Raid Crown");
  pick("race", "human");
  assert.equal(name(), r.best.gear[0].name);
});

test("Raid toggle compares Scout Cap against the visible equipped crown", () => {
  const { document, visible, panel } = browser(fixture("rogue"));
  const raid = document.querySelector('[data-source="raid"]');
  const equipped = () =>
    panel("Head")
      .closest("tr")
      .previousElementSibling.querySelector("td [data-view]:not([hidden]) a.item").textContent;
  raid.click();
  assert.equal(equipped(), "Outrider Crown");
  assert.match(visible("Head")[0].textContent, /Scout Cap/);
  assert.equal(visible("Head")[0].querySelector(".stats li").textContent, "+4 Stamina");
  raid.click();
  assert.equal(equipped(), "Crown of the Owl");
  assert.equal(visible("Head")[0].lastElementChild.textContent, "Same stats");
});

test("Raid toggle removes and restores the equipped crown warning and link", () => {
  const { document } = browser(fixture("rogue"));
  const raid = document.querySelector('[data-source="raid"]');
  const warnings = document.querySelector("#warnings");
  const links = () =>
    [...warnings.querySelectorAll("[data-warning]:not([hidden]) a")].map((a) => a.href);
  raid.click();
  assert.ok(warnings.hidden);
  assert.deepEqual(links(), []);
  raid.click();
  assert.equal(warnings.hidden, false);
  assert.match(displayedText(warnings.querySelector("summary")), /1 item in this BiS/);
  assert.deepEqual(links(), ["https://www.wowhead.com/forever/item=11"]);
});

test("Paired weapon differences include both source-selected equipped members", () => {
  const { result, sword, tome, staff, change } = weaponFixture({ pair: true });
  for (const item of [sword, tome]) {
    item.stats = { StatStamina: 10 };
    item.identical = [
      { ...item, id: item.id + 1000, stats: { StatStamina: 12 }, sources: [{ category: "quest" }] },
    ];
  }
  const upgrade = { ...staff, stats: { StatStamina: 30 }, sources: [{ category: "quest" }] };
  result.alternatives[sword.slot] = [{ item: upgrade, replaces_off_hand: true, change }];
  const { visible, pick } = browser(result);
  const diff = () => visible("MainHand")[0].lastElementChild.textContent;
  assert.equal(diff(), "+10 Stamina");
  pick("source", "quest");
  assert.equal(diff(), "+6 Stamina");
  pick("source", "");
  assert.equal(diff(), "+10 Stamina");
});

test("A source-selected identical member can introduce its own warning link", () => {
  const r = fixture("rogue");
  r.best.gear[0].unsimulated_effect = false;
  r.best.gear[0].identical[0].unsimulated_effect = true;
  const { document } = browser(r);
  const warnings = document.querySelector("#warnings");
  assert.ok(warnings.hidden);
  document.querySelector('[data-source="raid"]').click();
  assert.equal(warnings.hidden, false);
  const link = warnings.querySelector("[data-warning]:not([hidden]) a");
  assert.equal(link.textContent, "Outrider Crown");
  assert.equal(link.href, "https://www.wowhead.com/forever/item=23");
});

test("An unchanged challenger slot compares against the source-selected member of the reused row", () => {
  const r = fixture();
  const rogue = fixture("rogue");
  const crown = rogue.best.gear[0];
  crown.restrictions = [];
  r.best.gear[0] = crown;
  r.other_race_bis.best.gear[0] = { ...crown, identical: [] };
  r.alternatives.ItemSlotHead = rogue.alternatives.ItemSlotHead;
  const { document, panel, pick, visible } = browser(r);
  const raid = document.querySelector('[data-source="raid"]');
  const gearRow = panel("Head").closest("tr").previousElementSibling;
  const name = () => gearRow.querySelector("td a.item").textContent;
  pick("race", "troll");
  assert.equal(name(), "Crown of the Owl");
  raid.click();
  assert.equal(name(), "Outrider Crown");
  const option = () => visible("Head")[0];
  assert.equal(option().querySelector("td a.item").textContent, "Scout Cap");
  assert.equal(option().lastElementChild.textContent, "+4 Stamina");
  pick("race", "human");
  assert.equal(name(), "Outrider Crown");
  assert.equal(option().lastElementChild.textContent, "+4 Stamina");
  raid.click();
  assert.equal(name(), "Crown of the Owl");
  assert.equal(option().lastElementChild.textContent, "Same stats");
});

test("Tank badges compare eligible final setups while the challenger keeps its gear and link", () => {
  const r = JSON.parse(read("fixtures/with-tanks/specs/protection_warrior/tank-threat.json"));
  const [orc, human, dwarf] = r.race_comparison;
  r.race_comparison = [orc, human, dwarf];
  const score = (set, mean, error, tmi) => {
    set.metrics.tps.Mean = mean;
    set.metrics.tps.Error95 = error;
    set.metrics.tmi.Mean = tmi;
  };
  score(r.best, 160, 3, 40);
  score(human.set, 170, 1, 48);
  human.set.constraints.tmi_excess = 2;
  score(dwarf.set, 165, 2, 39);
  const other = structuredClone(human.set);
  delete other.constraints.tmi_excess;
  score(other, 155, 4, 38);
  other.gear[0].enchant++;
  other.wowsims_link = "https://wowsims.com/forever/#challenger";
  r.other_race_bis = { race: human.race, best: other };
  function check(expected) {
    const { document } = parseHTML(
      raceComparison(
        r,
        "tps",
        { RaceOrc: "Horde", RaceHuman: "Alliance", RaceDwarf: "Alliance" },
        false,
        () => "",
      ),
    );
    const rows = Array.from(document.querySelectorAll("[data-select-race]"));
    assert.deepEqual(
      rows
        .filter((row) => row.textContent.includes("Best race"))
        .map((row) => row.dataset.selectRace),
      [expected],
    );
    const row = rows.find((row) => row.dataset.selectRace === "human");
    assert.match(row.textContent, /Gear changes \(1\)/);
    assert.match(row.textContent, /excess 2/);
    assert.equal(
      Array.from(row.querySelectorAll("details a")).at(-1).getAttribute("href"),
      other.wowsims_link,
    );
  }
  check("dwarf");
  r.race_comparison = [orc, human];
  check("orc");
  score(other, 165, 4, 38);
  check("orc");
  score(other, 165.01, 4, 38);
  check("human");
});

test("Survivability labels the TPS shortfall and awards the badge on eligible TMI", () => {
  const r = JSON.parse(read("fixtures/with-tanks/specs/protection_warrior/tank-survival.json"));
  const [orc, human, dwarf] = r.race_comparison;
  r.race_comparison = [orc, human, dwarf];
  delete r.other_race_bis;
  human.set.metrics.tmi.Mean = 35;
  human.set.metrics.tps.Mean = 145;
  human.set.constraints.tps_min = 150;
  human.set.constraints.tps_shortfall = 5;
  dwarf.set.metrics.tmi.Mean = 38;
  dwarf.set.metrics.tmi.Error95 = 0.1;
  r.best.metrics.tmi.Mean = 40;
  r.best.metrics.tmi.Error95 = 0.1;
  const { document } = parseHTML(
    raceComparison(
      r,
      "tmi",
      { RaceOrc: "Horde", RaceHuman: "Alliance", RaceDwarf: "Alliance" },
      false,
      () => "",
    ),
  );
  assert.match(
    document.querySelector("[data-tank-failure]").textContent,
    /TPS 145.*below floor 150.*shortfall 5/,
  );
  assert.deepEqual(
    Array.from(document.querySelectorAll("[data-select-race]"))
      .filter((row) => row.textContent.includes("Best race"))
      .map((row) => row.dataset.selectRace),
    ["dwarf"],
  );
});

// The collection is serialized by #376's Go types, with seeded FinalRequest keys
// and controlled estimates. Ordinary gear supplies labels, never measurements.
function captureFixture({ restrictedHelm = false } = {}) {
  const { result, sword, tome, staff, change } = weaponFixture();
  const capture = JSON.parse(read("fixtures/measured-weapons.json"));
  const orb = {
    ...tome,
    id: 13385,
    name: "Spellpower Orb",
    restrictions: capture.records[capture.reference].off_hand.restrictions,
  };
  const dagger = { ...sword, id: 18372, name: "Precision Dagger" };
  // Isolate restrictions on the measured hands unless exercising the full loadout.
  if (!restrictedHelm) result.best.gear.find((i) => i.slot === "ItemSlotHead").restrictions = [];
  result.weapon_partners = capture;
  result.best.gear = [
    ...result.best.gear.filter((i) => i !== staff),
    { ...sword, enchant: 2504, enchant_name: "Spell Power" },
    orb,
  ];
  result.alternatives.ItemSlotMainHand.push(
    { item: staff, change, replaces_off_hand: true },
    { item: dagger, paired_with: tome, change },
  );
  return result;
}

test("Measured weapon leaders, exact enchant variants and faction counts from either hand", () => {
  const result = captureFixture();
  const { document, pick } = browser(result);
  assert.match(document.querySelector("[data-alternate-style]").textContent, /Vault Staff.*-2.00%/);
  const panel = (hand) => document.getElementById("measured-" + hand);
  const visible = (parent, selector) =>
    Array.from(parent.querySelectorAll(selector)).filter((el) => !el.hidden);
  const main = panel("main_hand"),
    off = panel("off_hand");
  const groups = (panel) => visible(panel, "[data-weapon]");
  const [sword, dagger] = groups(main);
  assert.equal(groups(main).length, 2);
  assert.match(
    sword.querySelector("summary").textContent,
    /Vault Sword.*2 measured partners.*Spellpower Orb · 100 DPS/s,
  );
  assert.match(
    dagger.querySelector("summary").textContent,
    /Precision Dagger.*Vault Tome · 99 DPS/s,
  );
  sword.setAttribute("open", "");
  const rows = visible(sword, "[data-request]");
  assert.equal(rows.length, 3);
  const [best, ax, variant] = rows;
  assert.equal(best.children[3].textContent, "100");
  assert.match(best.children[4].textContent, /^0\.00%/);
  assert.match(ax.textContent, /Spell Power #2504Effect #92997-3.00%/);
  assert.match(variant.textContent, /Effect #1900Effect #92996-4.00%/);
  assert.match(panel("two_hand").textContent, /Vault Staff.*98 DPS · -2.00% vs BiS/s);
  for (const row of [ax, variant]) {
    row.querySelector("button").click();
    const output = document.querySelector("[data-selected-setup]");
    assert.equal(output.dataset.requestId, row.dataset.request);
    const selected = output.textContent;
    const reciprocal = off.querySelector(`[data-request="${row.dataset.request}"]`);
    reciprocal.closest("details").setAttribute("open", "");
    reciprocal.querySelector("button").click();
    assert.equal(output.textContent, selected);
    assert.equal(output.dataset.requestId, row.dataset.request);
  }
  pick("faction", "Horde");
  assert.deepEqual(groups(main), [dagger, sword]);
  assert.match(
    sword.querySelector("summary").textContent,
    /1 measured partner.*Vault Tome · 97 DPS/s,
  );
  assert.equal(groups(off).length, 1);
  assert.equal(visible(sword, "[data-request]").length, 2);
  // Only the focal item's source is used for the source controls.
  pick("source", "dungeon");
  assert.equal(groups(main).length, 0);
  assert.match(groups(off)[0].textContent, /2 measured partners/);
  assert.equal(main.querySelector("[data-no-setups]").hidden, false);
});

test("Sparse capture omits missing context and never fills partners from slot rows", () => {
  const result = captureFixture(),
    c = result.weapon_partners;
  const single = Object.values(c.records).find((r) => r.metrics.dps.Mean === 99);
  for (const [id, row] of Object.entries(c.records)) {
    if (row !== single && id !== c.reference) row.context = "missing";
  }
  const { document, pick } = browser(result);
  const counts = () =>
    Array.from(
      document.querySelectorAll("[data-weapon]:not([hidden]) [data-partners]"),
      (el) => el.textContent,
    );
  assert.deepEqual(counts(), Array(4).fill("1 measured partner"));
  pick("faction", "Horde");
  assert.deepEqual(counts(), Array(2).fill("1 measured partner"));
  assert.equal(document.querySelector("#measured-two_hand [data-no-setups]").hidden, false);
  c.records[c.reference].context = "missing";
  assert.equal(browser(result).document.querySelector("[data-request]"), null);
});

test("Captured tank rows use the selected objective, exact crit evidence and its hard bound", () => {
  for (const list of ["tank-threat", "tank-survival"]) {
    const result = JSON.parse(read(`fixtures/with-tanks/specs/protection_warrior/${list}.json`));
    const c = JSON.parse(read("fixtures/measured-weapons.json"));
    c.scenario = result.spec + "/" + result.build;
    c.objective = list;
    result.weapon_partners = c;
    const threat = list === "tank-threat";
    const bound = result.best.constraints;
    for (const [id, r] of Object.entries(c.records)) {
      const n = r.metrics.dps.Mean;
      r.constraints = { ...bound };
      r.metrics.tmi = { Mean: threat ? bound.tmi_max : 200 - n, Error95: 0.2, Samples: 200 };
      r.metrics.tps = { Mean: threat ? n : bound.tps_min, Error95: 0.2, Samples: 200 };
      r.metrics.chance_of_death = 0;
      r.comparison = {
        candidate_mean: threat ? n : 200 - n,
        reference_mean: 100,
        delta: threat ? n - 100 : 100 - n,
        error95: 0.2,
      };
      if (n === 99) {
        if (threat) r.metrics.tmi.Mean++;
        else r.metrics.tps.Mean--;
      }
      if (n === 97) r.constraints.crit_immune = false;
      if (n === 96) delete r.constraints;
      if (id === c.reference) result.best.metrics = r.metrics;
    }
    const { document } = browser(result, "", result, {}, list);
    const rows = document.querySelectorAll("#measured-main_hand [data-request]");
    assert.equal(rows.length, 2);
    assert.match(rows[1].dataset.leader, threat ? /95 TPS · -5.00%/ : /105 TMI · \+5.00%/);
  }
});

test("Archived weapon alternatives still open and filter with their published partners", () => {
  const result = JSON.parse(read("../results/runs/50437318232/specs/mage/dps.json"));
  assert.equal(result.weapon_partners, undefined);
  const { document, visible, panel, pick } = browser(result);
  document.querySelector("#expand").click();
  assert.ok(panel("MainHand").hasAttribute("open"));
  assert.ok(visible("MainHand").length);
  pick("faction", "Horde");
  assert.ok(visible("MainHand").length);
  assert.equal(document.querySelector("#measured-weapons"), null);
  const recorded = result.alternatives.ItemSlotMainHand.map((row) => row.item.name);
  assert.ok(
    visible("MainHand").some((row) => recorded.some((name) => row.textContent.includes(name))),
  );
});

test("More than five focal items remain reachable and suffixes count separately", () => {
  const result = captureFixture();
  const c = result.weapon_partners,
    original = c.records[c.reference];
  for (let suffix = 1; suffix <= 5; suffix++) {
    const id = suffix.toString(16).padStart(64, "0");
    c.records[id] = { ...original, main_hand: { ...original.main_hand, suffix } };
    c.main_hands[`${original.main_hand.id}/${suffix}`] = [id];
    c.off_hands[`${original.off_hand.id}/0`].push(id);
  }
  const { document } = browser(result);
  const main = document.querySelector("#measured-main_hand");
  const count = () => main.querySelectorAll("[data-weapon]:not([hidden])").length;
  assert.equal(count(), 5);
  main.querySelector("[data-more-weapons]").click();
  assert.equal(count(), 7);
  assert.match(document.querySelector("#measured-off_hand").textContent, /7 measured partners/);
  main.querySelector("[data-more-weapons]").click();
  assert.equal(count(), 5);
});

test("A lone main hand stays accessible without becoming a measured partner", () => {
  const result = captureFixture(),
    c = result.weapon_partners;
  const id = "f".repeat(64),
    winner = c.records[c.reference];
  c.records[id] = {
    ...winner,
    style: "main_hand_only",
    off_hand: { id: 0, suffix: 0, enchant: 0 },
  };
  c.main_hands["22384/0"].push(id);
  const { document, pick } = browser(result);
  pick("faction", "Horde");
  const main = document.querySelector("#measured-main_hand");
  assert.equal(main.querySelectorAll("[data-weapon]").length, 2);
  const solo = main.querySelector(`[data-request="${id}"]`);
  assert.equal(solo.hidden, false);
  assert.match(solo.textContent, /Empty hand/);
  assert.match(
    solo.closest("details").querySelector("summary").textContent,
    /1 measured partner.*97 DPS/s,
  );
});

test("A faction restriction in fixed gear removes every measured weapon setup", () => {
  const { document, pick } = browser(captureFixture({ restrictedHelm: true }));
  const section = document.querySelector(".weapon-comparison");
  const summary = section.querySelector("[data-alternate-style]");
  pick("faction", "Horde");
  assert.equal(section.querySelectorAll("[data-request]:not([hidden])").length, 0);
  assert.equal(section.querySelectorAll("[data-weapon]:not([hidden])").length, 0);
  assert.equal(section.querySelectorAll("[data-no-setups]:not([hidden])").length, 3);
  assert.match(summary.textContent, /No measured alternate style/);
  pick("faction", "Alliance");
  assert.match(summary.textContent, /Vault Staff.*-2.00%/);
  assert.match(section.querySelector("[data-partners]").textContent, /2 measured partners/);
});

test("Alternate style compares pairs to two-handers even when a lone main hand ranks higher", () => {
  const result = captureFixture(),
    c = result.weapon_partners;
  const lone = "f".repeat(64),
    winner = c.records[c.reference];
  c.records[lone] = {
    ...winner,
    style: "main_hand_only",
    main_hand: { ...winner.main_hand, id: 12345 },
    off_hand: { id: 0, suffix: 0, enchant: 0 },
    metrics: { ...winner.metrics, dps: { ...winner.metrics.dps, Mean: 99.5 } },
    comparison: { ...winner.comparison, candidate_mean: 99.5, delta: -0.5 },
  };
  c.main_hands["12345/0"] = [lone];
  const pairView = browser(result);
  pairView.pick("faction", "Horde");
  assert.match(
    pairView.document.querySelector("[data-alternate-style]").textContent,
    /Vault Staff.*-2.00%/,
  );
  assert.equal(pairView.document.querySelector(`[data-request="${lone}"]`).hidden, false);

  const staffId = Object.keys(c.records).find((id) => c.records[id].style === "two_hand");
  c.reference = staffId;
  const staff = result.alternatives.ItemSlotMainHand.find((row) => row.replaces_off_hand).item;
  result.best.gear = [
    ...result.best.gear.filter(
      (item) => !["ItemSlotMainHand", "ItemSlotOffHand"].includes(item.slot),
    ),
    staff,
  ];
  c.records[staffId].metrics.dps.Mean = 101;
  result.best.metrics = c.records[staffId].metrics;
  for (const row of Object.values(c.records)) {
    row.comparison.reference_mean = 101;
    row.comparison.candidate_mean = row.metrics.dps.Mean;
    row.comparison.delta = 100 * (row.metrics.dps.Mean / 101 - 1);
  }
  const staffView = browser(result);
  staffView.pick("faction", "Horde");
  staffView.pick("source", "raid");
  assert.match(
    staffView.document.querySelector("[data-alternate-style]").textContent,
    /Precision Dagger \+ Vault Tome.*-1.98%/,
  );
});

test("A lone-hand BiS compares eligible pairs and two-handers against the same reference", () => {
  const result = captureFixture();
  const c = result.weapon_partners;
  const winner = c.records[c.reference];
  const offKey = `${winner.off_hand.id}/${winner.off_hand.suffix}`;
  c.off_hands[offKey] = c.off_hands[offKey].filter((id) => id !== c.reference);
  winner.style = "main_hand_only";
  winner.off_hand = { id: 0, suffix: 0, enchant: 0 };
  c.final_counts.pair--;
  c.final_counts.main_hand_only = 1;
  result.best.gear = result.best.gear.filter((item) => item.slot !== "ItemSlotOffHand");
  for (const row of Object.values(c.records)) {
    if (row.main_hand.id === 18372)
      row.main_hand.restrictions = [{ kind: "faction", faction: "Alliance" }];
  }

  const { document, pick } = browser(result);
  const summary = document.querySelector("[data-alternate-style]");
  assert.match(summary.textContent, /Precision Dagger \+ Vault Tome.*-1\.00%/);
  pick("faction", "Horde");
  assert.match(summary.textContent, /Vault Staff.*-2\.00%/);
  pick("source", "dungeon");
  assert.match(summary.textContent, /Vault Sword \+ Vault Tome.*-3\.00%/);
});
