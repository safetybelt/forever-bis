import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { runInNewContext } from "node:vm";
import { parseHTML } from "linkedom";
import { raceComparison } from "./comparisons.js";
import { renderList } from "./gear.js";
import weaponSelection from "./weapon-selection.cjs";
const { selectWeaponSetups } = weaponSelection;
import { weaponExample } from "./weapon-fixtures.js";
import { rankings } from "./pages.js";

const read = (path) => readFileSync(new URL(path, import.meta.url), "utf8");
const fixture = (spec = "mage") => JSON.parse(read(`fixtures/dps-only/specs/${spec}/dps.json`));
const pin = "9c28cd2e220fda3dd04c6506d3bd5140dc36827a";
function render(result, published = result) {
  return parseHTML(
    renderList(result, "dps", {
      pin,
      published,
      profile: "raid",
      issues: JSON.parse(read("fixtures/dps-only/warnings.json")).known_issues[result.spec],
    }),
  );
}
// LinkeDOM supplies DOM events and selectors. Model browser URL navigation
// separately so the actual deployed script can also handle history and deep links.
function browser(result, hash = "", published = result, navigator = {}) {
  const { window, document } = render(result, published);
  const location = new URL(`https://example.com/specs/mage/${hash}`);
  const history = {
    pushState(_state, _title, path) {
      location.href = new URL(path, location).href;
    },
  };
  for (const target of document.querySelectorAll("details")) target.scrollIntoView = () => {};
  runInNewContext(read("weapon-selection.cjs") + "\n" + read("filter.js"), {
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
  runInNewContext(read("weapon-selection.cjs") + "\n" + read("filter.js"), {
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

test("provisional audit uses the searched race measurement and item acquisition filters", () => {
  const result = fixture();
  const slot = "ItemSlotWaist";
  result.audit_panels = {
    [slot]: [
      {
        index: 109,
        item: {
          id: 12083,
          name: "Valconian Sash",
          sources: [{ category: "quest", quest: "A Taste of Flame", quest_id: 4024 }],
        },
        race: result.race,
        hands: [],
        professions: ["Engineering", "Tailoring"],
        sides: ["Alliance", "Horde"],
        metric: { Mean: 1053.3272074063602, Error95: 2.056468511510638, Samples: 2100 },
      },
    ],
  };
  const { panel, pick, document } = browser(result);
  pick("faction", "Alliance");
  pick("source", "quest");
  const row = document.querySelector("#audit-109");
  assert.ok(!row.hidden);
  assert.ok(panel("Waist").querySelector("[data-empty]").hidden);
  const fields = Array.from(row.children, (td) => td.textContent);
  assert.deepEqual(fields.slice(4), ["1053.33 ± 2.06", "2100", "", "", ""]);
  assert.doesNotMatch(panel("Waist").textContent, /Alternative ordering is provisional/);
  pick("source", "raid");
  assert.ok(row.hidden);
  assert.equal(panel("Waist").querySelector("[data-audit-empty]").hidden, false);
});

test("Alliance sees the ranked Sageblade with its measured Grimoire and link", () => {
  const { result, sword, tome, change } = weaponFixture();
  const archived = JSON.parse(read("../search/testdata/alternatives-51003459615.json")).sageblade;
  const focal = { ...sword, ...archived.ordinary.item, identical: [] };
  const partner = {
    ...tome,
    ...archived.historical_gear.find((i) => i.slot === tome.slot),
    enchant_name: "Grimoire enchant",
  };
  const y = {
    ...partner,
    id: 19366,
    name: "Horde partner",
    restrictions: [{ kind: "faction", faction: "Horde" }],
  };
  const row = (pair, gap, link) => ({
    item: focal,
    paired_with: pair,
    change: { ...change, dps_pct: gap, tie_with_bis: false },
    wowsims_link: link,
  });
  result.alternatives_policy = 1;
  const archivedLink = "https://wowsims.com/forever/warlock/dps/#R3JpbW9pcmU=";
  result.alternatives[focal.slot] = [
    row(y, -1, "https://wowsims.com/forever/warlock/dps/#WQ=="),
    row(partner, -2, archivedLink),
  ];
  const { pick, visible } = browser(result);
  pick("faction", "Alliance");
  pick("source", "crafted");
  const visibleRows = visible("MainHand");
  assert.equal(visibleRows.length, 1);
  assert.match(visibleRows[0].textContent, /Sageblade.*Ancient Cornerstone Grimoire/);
  assert.match(visibleRows[0].textContent, /Grimoire enchant/);
  assert.ok(Array.from(visibleRows[0].querySelectorAll("a")).some((a) => a.href === archivedLink));
});

const archivedMage = (run) => JSON.parse(read(`../results/runs/${run}/specs/mage/dps.json`));
const weaponRows = (document) =>
  [...document.querySelectorAll("[data-combination]")].filter((row) => !row.hidden);

test("Run #396 Mage pages rank all obtainable combinations against unrestricted BiS", () => {
  const published = archivedMage("51734524060");
  for (const [id, withoutRaidPvp, dungeon] of [
    ["fire", 84, 7],
    ["arcane", 71, 1],
    ["frost", 17, 7],
    ["arcane-fire", 7, 1],
  ]) {
    const build = published.talent_comparison.find((b) => b.id === id);
    const view =
      id === published.build
        ? published
        : {
            ...build,
            spec: "mage",
            race: published.race,
            build: id,
            talent_comparison: published.talent_comparison,
          };
    const { document, pick, location } = browser(view, "", published);
    const panel = document.getElementById("weapon-alternatives");
    const reference = panel.previousElementSibling;
    assert.doesNotMatch(displayedText(reference), /Spellblade/);
    assert.equal(panel.closest("tr").previousElementSibling.dataset.slot, "ItemSlotOffHand");
    assert.equal(document.querySelector("#alt-ItemSlotMainHand"), null);
    pick("faction", "Alliance");
    if (id === "arcane-fire") {
      assert.match(
        displayedText(reference),
        /Unrestricted BiS.*Premier High Warlord's Spellblade.*Revelation.*Ancient Cornerstone Grimoire.*Superior Intellect/,
      );
      const equipped = displayedText(document.querySelector('[data-slot="ItemSlotMainHand"] td'));
      assert.doesNotMatch(equipped, /Premier High Warlord/);
      assert.match(equipped, /Premier Grand Marshal's Mageblade/);
      assert.equal(reference.hidden, false);
    }
    panel.open = true;
    assert.equal(reference.hidden, false);
    for (const category of ["raid", "pvp"])
      document.querySelector(`[data-source="${category}"]`).click();
    assert.equal(Number(panel.dataset.qualifying), withoutRaidPvp, id);
    assert.equal(weaponRows(document).length, 5);
    pick("source", "dungeon");
    assert.equal(Number(panel.dataset.qualifying), dungeon, id);
    assert.equal(weaponRows(document).length, Math.min(dungeon, 3));
    assert.match(location.hash, /faction=alliance&hide=/);
    const drillDown = panel.querySelector("[data-hand-panel]");
    assert.equal(drillDown, null);
    if (id === "arcane-fire") {
      assert.match(displayedText(weaponRows(document)[0]), /Headmaster's Charge/);
      const restored = browser(view, location.hash, published);
      assert.deepEqual(
        weaponRows(restored.document).map(displayedText),
        weaponRows(document).map(displayedText),
      );
    }
  }
});

test("Legacy Mage keeps both ordinary weapon panels", () => {
  const result = archivedMage("50437318232");
  assert.equal(result.weapon_partners, undefined);
  assert.equal(result.alternatives.ItemSlotMainHand.length, 19);
  assert.equal(result.alternatives.ItemSlotOffHand.length, 17);
  const { document, panel, pick, visible } = browser(result, "#weapons=oh");
  assert.equal(document.querySelector("#weapon-alternatives"), null);
  assert.equal(document.querySelector("#weapon-mode"), null);
  pick("source", "dungeon");
  for (const slot of ["MainHand", "OffHand"]) {
    assert.ok(panel(slot));
    assert.ok(visible(slot).length <= 5);
  }
});

function measuredFixture() {
  const { result, staff } = weaponFixture();
  const dungeon = { category: "dungeon", npc: "Dungeon keeper" };
  for (const item of [
    ...result.best.gear,
    ...Object.values(result.alternatives)
      .flat()
      .flatMap((r) => [r.item, r.paired_with])
      .filter(Boolean),
  ]) {
    for (const member of [item, ...(item.identical ?? [])]) member.sources = [dungeon];
  }
  delete result.other_race_bis;
  delete result.long_cooldown_alternatives;
  const capture = {
    version: 1,
    mode: "capture",
    scenario: result.spec + "/" + result.build,
    objective: "dps",
    contexts: { fixed: {} },
    reference: "bis",
    records: {},
    main_hands: {},
    off_hands: {},
  };
  result.weapon_partners = capture;
  function add(id, mean, mh, oh, enchant = 0, suffix = 0) {
    const hand = (input) =>
      input
        ? { id: input[0], sources: input[1] || [dungeon], suffix: 0, enchant: 0 }
        : { id: 0, suffix: 0, enchant: 0 };
    const main = { ...hand(mh), suffix, enchant },
      off = hand(oh);
    capture.records[id] = {
      main_hand: main,
      off_hand: off,
      style: oh ? "pair" : "two_hand",
      context: "fixed",
      metrics: {
        dps: { Mean: mean, Samples: 100, Error95: 0.1 },
        tps: { Mean: 80, Error95: 0.1, Samples: 100 },
        mana_left: 0,
        mana_left_samples: 1,
        seconds_oom: 0,
        met_precision: true,
      },
      comparison: {
        candidate_mean: mean,
        reference_mean: 130,
        delta: -1.23,
        error95: 0.1,
        paired_samples: 100,
      },
    };
    for (const [index, item] of [
      [capture.main_hands, main],
      [capture.off_hands, off],
    ]) {
      if (!item.id) continue;
      const key = `${item.id}/${item.suffix}`;
      index[key] ??= [];
      index[key].push(id);
    }
  }
  add("bis", 130, [staff.id], null, staff.enchant || 0, staff.random_suffix_id || 0);
  add("bis-enchant", 129, [staff.id], null, 5);
  for (let i = 1; i <= 4; i++) add("staff" + i, 100 + i, [i]);
  return { result, add, dungeon };
}

test("One available chip caps Default and All at the same three complete setups", () => {
  const { result } = measuredFixture();
  const { document } = browser(result);
  assert.equal(document.querySelectorAll("[data-source]").length, 1);
  const ids = () => weaponRows(document).map((r) => r.dataset.combination);
  const expected = ["4/0+0/0", "3/0+0/0", "2/0+0/0"];
  assert.deepEqual(ids(), expected);
  document.querySelector("[data-none]").click();
  assert.equal(
    document.querySelector("[data-weapon-empty]").textContent,
    "Pick at least one source",
  );
  assert.deepEqual(ids(), []);
  document.querySelector("[data-all]").click();
  assert.deepEqual(ids(), expected);
});

test("Both routes must work for one faction before choosing partners and enchant variants", () => {
  const { result, add, dungeon } = measuredFixture();
  const raid = { category: "raid", side: "Alliance", npc: "Raid keeper" };
  const vendor = { category: "vendor", side: "Horde", npc: "Battleground supplier" };
  add("mixed", 125, [10, [dungeon]], [11, [raid]], 7);
  add("variant", 124, [10, [dungeon]], [11, [dungeon]], 8);
  add("other", 120, [10], [12]);
  add("raid-only-partner", 121, [10], [14, [raid]]);
  add("restricted", 126, [15], [16, [raid]]);
  result.weapon_partners.records.restricted.main_hand.restrictions = [
    { kind: "faction", faction: "Horde" },
  ];
  add("opposed", 127, [11, [raid]], [13, [vendor]]);
  add("reverse", 119, [12], [10]);
  add("suffix", 118, [10], [12], 0, 9);
  const { document, pick } = browser(result);
  const visible = () => weaponRows(document).map(displayedText);
  assert.doesNotMatch(visible().join(" "), /Battleground supplier/);
  pick("faction", "Alliance");
  const mixed = weaponRows(document)[0];
  assert.match(displayedText(mixed), /Dungeon keeper.*Raid keeper.*Alliance.*1.23%/);
  assert.equal(weaponRows(document).length, 5);
  pick("source", "dungeon");
  assert.match(visible()[0], /Enchant #8/);
  assert.deepEqual(
    weaponRows(document).map((r) => r.dataset.combination),
    ["10/0+11/0", "12/0+10/0", "10/9+12/0"],
  );
  pick("source", "vendor");
  assert.deepEqual(visible(), []);
  assert.equal(
    document.querySelector("[data-weapon-empty]").textContent,
    "No qualifying measured weapon alternatives were published for this selection.",
  );
});

test("A present empty export keeps the reference and both empty states", () => {
  const { result } = measuredFixture();
  result.weapon_partners.records = {};
  const { document } = browser(result);
  const panel = document.querySelector("#weapon-alternatives");
  assert.match(displayedText(panel.previousElementSibling), /Unrestricted BiS/);
  const empty = panel.querySelector("[data-weapon-empty]");
  assert.equal(empty.hidden, false);
  assert.match(empty.textContent, /No qualifying measured weapon alternatives/);
  document.querySelector("[data-none]").click();
  assert.equal(empty.textContent, "Pick at least one source");
});

test("Weapon ranking retains its searched race and suppresses changed challenger hands", () => {
  for (const changed of [null, "ItemSlotMainHand", "ItemSlotOffHand"]) {
    const result = archivedMage("51734524060");
    if (changed) {
      const hand = result.other_race_bis.best.gear.find((item) => item.slot === changed);
      hand.id += 1;
    }
    const { document, pick } = browser(result);
    const panel = document.querySelector("#weapon-alternatives");
    panel.open = true;
    pick("race", "undead");
    assert.equal(document.querySelector("#race-name").textContent, "Undead");
    assert.match(displayedText(panel.previousElementSibling), /Measured on Human/);
    assert.match(displayedText(panel.previousElementSibling), /Unrestricted BiS/);
    const ranking = panel.querySelector("[data-combination]");
    const drillDown = panel.querySelector("[data-hand-panel]");
    assert.equal(Boolean(ranking.parentElement.closest("[hidden]")), Boolean(changed));
    assert.equal(drillDown, null);
    if (changed) assert.match(displayedText(panel), /Alternatives were measured for the Human BiS/);
    pick("race", "human");
    assert.equal(panel.querySelector("[data-combination]").parentElement.closest("[hidden]"), null);

    assert.ok(weaponRows(document).length);
  }
});

test("Audited hand and original row links keep the selected faction and sources", () => {
  const { result } = measuredFixture();
  const slot = "ItemSlotMainHand";
  const item = result.best.gear.find((i) => i.slot === slot);
  const entry = {
    item,
    hands: [item],
    index: 109,
    sides: ["Alliance"],
    race: result.race,
    professions: [],
    metric: { Mean: 1000, Error95: 1, Samples: 100 },
  };
  result.audit_panels = {
    [slot]: [entry, { ...entry, item: { ...item, sources: [{ category: "raid" }] }, index: 110 }],
  };
  const { document, window, pick, location } = browser(result);
  pick("faction", "Alliance");
  pick("source", "dungeon");
  const filters = location.hash;
  const panel = document.querySelector("#weapon-alternatives");
  panel.open = true;
  const lookup = panel.querySelector("[data-audit-lookup]");
  lookup.closest("details").open = true;
  lookup.options[1].selected = true;
  lookup.dispatchEvent(new window.Event("change"));
  for (const [label, id] of [
    ["Audited main hand setups", "audit-ItemSlotMainHand"],
    ["Original audit row", "audit-109"],
  ]) {
    const anchor = [...panel.querySelectorAll("a")].find((a) => a.textContent === label);
    assert.equal(anchor.closest("[hidden]"), null);
    const target = document.getElementById(id);
    let scrolled = false;
    target.scrollIntoView = () => {
      scrolled = true;
    };
    anchor.click();
    assert.equal(location.hash, filters + "&slot=" + id);
    assert.equal(target.closest("details").open, true);
    assert.equal(scrolled, true);
    assert.equal(document.getElementById("audit-109").hidden, false);
    assert.equal(document.getElementById("audit-110").hidden, true);
  }
});

test("Horde PvP folds the four measured Fury two-handers and ranks an exact pair alongside", () => {
  const { published, view } = weaponExample("pvp");
  const { document, pick } = browser(view, "", published);
  pick("faction", "Horde");
  pick("source", "pvp");
  document.querySelector("#weapon-alternatives").open = true;
  const shown = weaponRows(document);
  const group = shown.find(
    (row) => row.querySelector("[data-identical] summary").textContent === "+3 identical",
  );
  assert.ok(group);
  assert.match(group.querySelector(".weapon-change").textContent, /−11.87% ± 0.27%/);
  const members = group.querySelector("[data-identical]");
  assert.ok(!members.open);
  members.open = true;
  assert.equal(group.querySelectorAll("[data-hand]").length, 4);
  for (const name of ["Battle Axe", "Pig Sticker", "Greatsword", "Pulverizer"])
    assert.match(displayedText(group), new RegExp(name + ".*PvP · Horde"));
  for (const line of group.querySelectorAll("[data-hand]")) {
    assert.match(line.querySelector(".weapon-enchant").textContent, /Crusader/);
  }
  assert.doesNotMatch(group.textContent, /Details|mean DPS|samples/);
  const pair = shown.find((row) => row.dataset.combination === "272592/0+272598/0");
  assert.ok(shown.indexOf(pair) > shown.indexOf(group));
  assert.match(
    displayedText(pair),
    /MH.*Cleaver.*PvP · Horde.*OH.*Left Claw.*PvP · Horde.*−12.50% ± 0.23%/,
  );
});

test("Dungeon choices show an exact pair, one empty state or one measured staff", () => {
  for (const example of ["dungeon-pair", "dungeon-empty", "dungeon-staff"]) {
    const { published, view } = weaponExample(example);
    if (example === "dungeon-empty")
      assert.equal(
        Object.values(view.weapon_partners.records).filter((r) => r.style === "pair").length,
        785,
      );
    const { document, pick } = browser(view, "", published);
    pick("source", "dungeon");
    const shown = weaponRows(document);
    if (example === "dungeon-empty") {
      assert.equal(shown.length, 0);
      assert.equal(document.querySelector("[data-weapon-list]").hidden, true);
      assert.equal(document.querySelector("[data-weapon-empty]").hidden, false);
    } else {
      assert.equal(shown.length, 1);
      assert.match(
        displayedText(shown[0]),
        example === "dungeon-pair"
          ? /Ironfoe.*Emperor Dagran Thaurissan.*Blackrock Depths.*Felstriker.*Warchief Rend Blackhand.*Blackrock Spire.*−7.25% ± 0.31%/
          : /Headmaster's Charge/,
      );
    }
  }
});

test("Alliance Quest Moonkin keeps the ID-only staff at its measured rank", () => {
  const { published, view } = weaponExample("quest");
  const { document, pick } = browser(view, "", published);
  pick("faction", "Alliance");
  pick("source", "quest");
  const row = weaponRows(document)[2];
  const link = row.querySelector("a.item");
  assert.equal(link.textContent, "Item #260214");
  assert.equal(link.href, "https://www.wowhead.com/forever/item=260214");
  assert.equal(link.querySelector("i").dataset.i, "");
  assert.match(
    displayedText(row),
    /Claws That Rend, Tusks that Gore.*Blackmaw Hold.*−5.67% ± 0.25%/,
  );
});

test("Identical members need exact comparison evidence with the same partner", () => {
  const { result, add } = measuredFixture();
  add("first", 125, [210], [310]);
  add("id-only", 125, [211], [310], 0, 8);
  add("rounded", 124.9999, [212], [310]);
  add("different-context", 125, [213], [310]);
  const c = result.weapon_partners;
  c.contexts.other = "another seed";
  c.records["different-context"].context = "other";
  const { document, pick } = browser(result);
  pick("source", "dungeon");
  const shown = weaponRows(document);
  assert.deepEqual(
    shown.map((r) => r.dataset.combination),
    ["210/0+310/0", "213/0+310/0", "212/0+310/0"],
  );
  const details = shown[0].querySelector("[data-identical]");
  details.open = true;
  assert.equal(details.querySelector("summary").textContent, "+1 identical");
  const member = details.querySelector("a.item");
  assert.equal(member.textContent, "Item #211 · suffix 8");
  assert.equal(member.href, "https://www.wowhead.com/forever/item=211");
  assert.equal(member.querySelector("i").dataset.i, "");
  assert.match(displayedText(details), /Item #211 · suffix 8.*Dungeon keeper/);
});

test("Exact enchant ties use MH then OH IDs, with full precision taking precedence", () => {
  const { result, add } = measuredFixture();
  add("a", 125, [310], [311], 21);
  add("z", 125, [310], [311], 20);
  add("b", 125, [310], [311], 20);
  const capture = result.weapon_partners;
  capture.records.z.off_hand.enchant = 2;
  capture.records.b.off_hand.enchant = 3;
  const enchants = () =>
    [
      ...weaponRows(browser(result).document)[0].querySelectorAll("[data-hands] .weapon-enchant"),
    ].map((e) => e.textContent);
  assert.deepEqual(enchants(), ["Enchant #20", "Enchant #2"]);
  capture.records.a.metrics.dps.Mean += 0.00001;
  assert.deepEqual(enchants(), ["Enchant #21", "No enchant"]);
});

test("Secondary estimates, error, sample count, enchants and paired evidence prevent false folds", () => {
  const { result, add } = measuredFixture();
  add("first", 124, [710], [810]);
  for (const mutate of [
    (r) => {
      r.metrics.tps.Mean++;
    },
    (r) => {
      r.metrics.dps.Error95 += 0.00001;
    },
    (r) => {
      r.metrics.dps.Samples++;
    },
    (r) => {
      r.metrics.met_precision = false;
    },
    (r) => {
      r.comparison.error95 += 0.00001;
    },
    (r) => {
      r.off_hand.enchant++;
    },
    (r) => {
      delete r.metrics.tps;
    },
  ]) {
    add("second", 124, [711], [810]);
    mutate(result.weapon_partners.records.second);
    const shown = weaponRows(browser(result).document);
    assert.deepEqual(
      shown.slice(0, 2).map((row) => row.dataset.combination),
      ["710/0+810/0", "711/0+810/0"],
    );
    assert.ok(shown.every((row) => !row.querySelector("[data-identical]")));
  }
});

test("Fury displays one change per complete setup alongside ordinary Ranged alternatives", () => {
  const { published, view } = weaponExample("dungeon-empty");
  const { document, pick } = browser(view, "", published);
  const panel = document.querySelector("#weapon-alternatives");
  panel.open = true;
  const ranged = document.querySelector("#alt-ItemSlotRanged");
  ranged.open = true;
  assert.equal(panel.closest("tbody").nextElementSibling, ranged.closest("tbody"));
  assert.equal(panel.querySelector(".weapon-control").textContent, "Alternatives (5)");
  assert.equal(displayedText(panel.previousElementSibling), "Unrestricted BiS · Measured on Orc");
  const [first, second] = weaponRows(document);
  assert.deepEqual(
    [...first.querySelectorAll(":scope > td > [data-hands] .item")].map((a) => a.textContent),
    ["Deathbringer", "Rumination"],
  );
  const value = first.querySelector(".weapon-dps");
  assert.equal(value.querySelector(".weapon-change").textContent, "−0.54% ± 0.27%");
  assert.equal(value.querySelector("em").textContent, "± 0.27%");
  assert.equal(first.querySelectorAll(":scope > .weapon-dps .loss").length, 1);
  assert.equal(first.querySelector(".weapon-chips").textContent, "+4 Attack Power");
  assert.doesNotMatch(first.textContent, /Details|mean DPS|samples/);
  const hands = [...first.querySelectorAll(":scope > td > [data-hands] [data-hand]")];
  for (const [i, hand] of hands.entries()) {
    assert.equal(
      hand.querySelector(".item").nextElementSibling.querySelector("a").href,
      "https://www.wowhead.com/forever/spell=20034",
    );
    assert.match(hand.querySelector(".weapon-enchant").textContent, /Crusader/);
    assert.match(
      hand.querySelector(".weapon-enchant").nextElementSibling.textContent,
      i ? /Vaelorian/ : /Onyxia/,
    );
  }
  assert.notEqual(second.querySelector("[data-hands] a").textContent, "Deathbringer");
  assert.ok(first.querySelector("[data-partners-list]"));
  pick("source", "dungeon");
  assert.equal(panel.querySelector(".weapon-control").textContent, "Alternatives (0)");
});

test("Rumination's expanded Fury partners share the leaders' visible DPS bar scale", () => {
  const { view, published } = weaponExample("dungeon-empty");
  const { document, window, pick } = browser(view, "", published);
  const panel = document.querySelector("#weapon-alternatives");
  panel.setAttribute("open", "");
  pick("weapon-mode", "oh");
  const leaders = [...panel.querySelectorAll("tr > .weapon-dps > .weapon-change")];
  assert.equal(leaders.length, 5);
  const amount = (bar) => Number(bar.style.getPropertyValue("--amount"));
  const scale = () => Number(panel.style.getPropertyValue("--largest"));
  const leaderScale = Math.max(...leaders.map(amount));
  assert.equal(scale(), leaderScale);
  const row = leaders[0].closest("tr");
  assert.match(row.querySelector("[data-hands]").textContent, /Deathbringer.*Rumination/);
  const partners = row.querySelector("[data-partners-list]");
  function disclose(open) {
    partners.toggleAttribute("open", open);
    partners.dispatchEvent(new window.Event("toggle", { bubbles: true }));
  }
  disclose(true);
  const visiblePartners = [...partners.children]
    .filter((child) => child.hasAttribute("data-setup"))
    .map((child) => child.querySelector(".weapon-change"));
  assert.equal(scale(), Math.max(leaderScale, ...visiblePartners.map(amount)));
  function fraction(name, label) {
    const bar = visiblePartners.find(
      (el) => el.closest("[data-setup]").querySelector("[data-hands] a").textContent === name,
    );
    assert.equal(bar.textContent, label);
    return amount(bar) / scale();
  }
  const rumination = fraction("Rumination", "−1.48% ± 0.28%");
  const longsword = fraction("Teebu's Blazing Longsword", "−2.18% ± 0.28%");
  assert.ok(rumination < longsword && longsword < 1);
  assert.ok(Math.abs(rumination / longsword - 1.48 / 2.18) < 0.002);
  assert.ok(amount(leaders[0]) / scale() < rumination);
  disclose(false);
  assert.equal(scale(), leaderScale);
});

test("Deathbringer shows the same five ranked Fury partners for Any and Alliance", () => {
  const { view, published } = weaponExample("dungeon-empty");
  const { document, pick } = browser(view, "", published);
  document.querySelector("[data-all]").click();
  for (const [side, count] of [
    ["Any", 136],
    ["Alliance", 131],
  ]) {
    pick("faction", side);
    const row = weaponRows(document)[0];
    assert.match(row.querySelector("[data-hands]").textContent, /Deathbringer.*Rumination/);
    const partners = row.querySelector("[data-partners-list]");
    assert.equal(
      partners.firstElementChild.textContent,
      `Other measured partners (top 5 of ${count})`,
    );
    assert.deepEqual(
      [...partners.querySelectorAll(":scope > [data-setup]")].map((el) => el.dataset.setup),
      [278224, 278220, 18202, 278447, 278555].map((id) => `17068/0+${id}/0`),
    );
  }
});

test("Each folded focal member caps its own partners and scales newly visible comparisons", () => {
  const { result, add, dungeon } = measuredFixture();
  for (const focal of [41, 42]) add("lead" + focal, 125, [focal], [91]);
  for (let n = 1; n <= 6; n++) {
    const route = n === 1 ? { category: "vendor", side: "Horde" } : dungeon;
    add("child" + n, 125 - n, [41], [100 + n, [route]]);
    result.weapon_partners.records["child" + n].comparison.delta = -n;
  }
  add("folded-child", 120, [42], [201, [{ category: "vendor", side: "Horde" }]]);
  const { document, pick, window } = browser(result);
  document.querySelector("[data-all]").click();
  const panel = document.querySelector("#weapon-alternatives");
  panel.setAttribute("open", "");
  function inspect(filtered) {
    const row = weaponRows(document)[0];
    const list = row.querySelector("[data-partners-list]");
    const folded = row.querySelector('[data-setup="42/0+91/0"] [data-partners-list]');
    assert.equal(
      folded?.firstElementChild.textContent,
      filtered ? undefined : "Other measured partners (1)",
    );
    assert.equal(
      list.firstElementChild.textContent,
      filtered ? "Other measured partners (5)" : "Other measured partners (top 5 of 6)",
    );
    const expected = filtered ? [102, 103, 104, 105, 106] : [101, 102, 103, 104, 105];
    assert.deepEqual(
      [...list.querySelectorAll(":scope > [data-setup]")].map((el) => el.dataset.setup),
      expected.map((id) => `41/0+${id}/0`),
    );
    for (const open of [true, false]) {
      list.toggleAttribute("open", open);
      list.dispatchEvent(new window.Event("toggle", { bubbles: true }));
      assert.equal(
        Number(panel.style.getPropertyValue("--largest")),
        open ? Math.max(...expected) - 100 : 1.23,
      );
    }
  }
  inspect(false);
  pick("faction", "Alliance");
  inspect(true);
});

test("Collapsed Weapons has a single counted header for one or two equipped hands", () => {
  for (const example of ["dungeon-empty", "quest"]) {
    const { published, view } = weaponExample(example);
    const { document } = browser(view, "", published);
    const group = document.querySelector(".weapon-group");
    const panel = group.querySelector("#weapon-alternatives");
    assert.ok(!panel.open);
    assert.equal(group.querySelectorAll(".weapon-control").length, 1);
    assert.match(panel.querySelector("summary").textContent, /WeaponsAlternatives \(5\)/);
    assert.deepEqual(
      [...group.querySelectorAll("[data-slot]")]
        .filter((row) => !row.hidden)
        .map((row) => row.querySelector("th").textContent),
      example === "quest" ? ["Two-hander"] : ["MH", "OH"],
    );
  }
});

test("Weapon chips require exact evidence for both hands, suffix and enchant", () => {
  const { view, published } = weaponExample("dungeon-empty");
  const c = view.weapon_partners,
    ref = c.records[c.reference];
  const [mh, oh] = ["ItemSlotMainHand", "ItemSlotOffHand"].map((slot) =>
    view.best.gear.find((i) => i.slot === slot),
  );
  const staff = {
    ...mh,
    id: 990501,
    random_suffix_id: 17,
    name: "Fixture staff",
    hand_type: "HandTypeTwoHand",
    stats: { StatAttackPower: 26 },
  };
  // Only this other build supplies metadata for the candidate suffix.
  published.best.gear.push(staff);
  const row = structuredClone(ref);
  row.main_hand = { ...ref.main_hand, id: staff.id, suffix: 17 };
  row.off_hand = { id: 0, suffix: 0, enchant: 0 };
  row.style = "two_hand";
  row.comparison = { ...row.comparison, delta: -1.67, error95: 0.22 };
  c.records = { [c.reference]: ref, alternative: row };
  const shown = () => weaponRows(browser(view, "", published).document)[0];
  const chips = () => shown().querySelector(".weapon-chips").textContent;

  // Dropping the OH Crusader would need its static contribution.
  assert.equal(chips(), "");
  ref.off_hand.enchant = 0;
  oh.enchant = 0;
  assert.equal(chips(), "+6 Attack Power");
  row.main_hand.suffix = 18;
  assert.equal(chips(), "");
  row.main_hand.suffix = 17;
  row.main_hand.enchant = 99011;
  const incomplete = shown();
  assert.equal(incomplete.querySelector(".weapon-chips").textContent, "");
  assert.equal(incomplete.querySelector(".weapon-enchant").textContent, "Enchant #99011");
  assert.match(displayedText(incomplete), /Onyxia.*−1.67% ± 0.22%/);

  row.main_hand.enchant = ref.main_hand.enchant;
  row.style = "pair";
  row.off_hand = { ...ref.off_hand, sources: [{ category: "dungeon", npc: "Fixture keeper" }] };
  staff.stats = { ...mh.stats };
  assert.equal(chips(), "Same stats");
  staff.stats = { StatIntellect: 9 };
  view.stat_weights = { dps: {} };
  assert.equal(chips(), "No change in stats that matter");
  delete staff.stats;
  assert.equal(chips(), "");
  staff.stats = {};
  delete staff.weapon;
  assert.equal(chips(), "");
});

test("Fire Mage groups saved Sageblade partners beside Ironbark and promotes the eligible Book", () => {
  for (const example of ["fire", "sageblade"]) {
    const { view, published } = weaponExample(example);
    const { document, location, pick, window } = browser(
      view,
      "#faction=alliance&hide=raid,pvp",
      published,
    );
    const panel = document.querySelector("#weapon-alternatives");
    const model = JSON.parse(panel.querySelector("script").textContent);
    const eligible = selectWeaponSetups(
      model,
      "Alliance",
      (s) => !["raid", "pvp"].includes(s),
      Infinity,
      "all",
      panel.querySelector("[data-weapon-results]").dataset,
    );
    const ids = eligible.groups.map((g) => g.rep.record.combination);
    const sage = ids.indexOf("22383/0+19311/0");
    assert.ok(sage >= 0 && sage < ids.indexOf("20069/0+0/0"));
    if (example === "fire") {
      assert.deepEqual(
        weaponRows(document).map((r) => r.dataset.combination),
        ids.slice(0, 5),
      );
      continue;
    }
    assert.equal(Object.keys(view.weapon_partners.records).length, 4);
    assert.deepEqual(ids, ["22383/0+19311/0", "20069/0+0/0"]);
    let first = weaponRows(document)[0];
    assert.match(first.querySelector(".weapon-dps").textContent, /−1.20% ± 0.27%/);
    const partners = first.querySelector("[data-partners-list]");
    partners.open = true;
    assert.match(displayedText(partners), /Sageblade.*Book of the Dead.*Balnazzar.*−1.45% ± 0.10%/);
    assert.equal(panel.querySelector("[data-weapon-count]").textContent, "2");
    assert.match(weaponRows(document)[1].textContent, /Ironbark Staff.*−1.82% ± 0.28%/);
    document.querySelector('[data-source="vendor"]').click();
    first = weaponRows(document)[0];
    assert.equal(first.dataset.combination, "22383/0+13353/0");
    assert.match(first.textContent, /−1.45% ± 0.10%/);
    assert.equal(first.querySelector("[data-partners-list]"), null);
    assert.match(displayedText(weaponRows(document)[1]), /Reputation/);
    const before = location.hash;
    pick("weapon-mode", "mh");
    assert.match(location.hash, /weapons=mh/);
    assert.equal(
      document.querySelector('[data-source="vendor"]').getAttribute("aria-pressed"),
      "false",
    );
    document.querySelector('[data-source="vendor"]').click();
    assert.equal(document.querySelector("#weapon-mode").value, "mh");
    location.hash = before;
    window.dispatchEvent(new window.Event("hashchange"));
    assert.equal(document.querySelector("#weapon-mode").value, "all");
    assert.deepEqual(
      weaponRows(document).map((r) => r.dataset.combination),
      ["22383/0+13353/0", "20069/0+0/0"],
    );
    assert.equal(panel.querySelector("[data-weapon-count]").textContent, "2");
  }
});

test("Fury replace modes exclude the reference base ID across suffixes and promote reciprocal partners", () => {
  const { view, published } = weaponExample("dungeon-empty");
  const c = view.weapon_partners,
    ref = c.records[c.reference],
    saved = Object.values(c.records);
  const match = saved.find(
    (r) => r.main_hand.id === ref.main_hand.id && r.comparison.delta.toFixed(2) === "-0.54",
  );
  const staff = saved.find(
    (r) => r.style === "two_hand" && r.main_hand.sources.some((s) => s.category === "pvp"),
  );
  const routes = [{ category: "dungeon", npc: "Fixture keeper" }];
  const other = {
    ...structuredClone(match),
    main_hand: { ...match.main_hand, id: 99401, sources: routes },
    off_hand: { ...match.off_hand, sources: routes },
  };
  other.metrics.dps.Mean -= 1;
  other.comparison.delta = -1.87;
  const retainedOH = { ...other, off_hand: { ...ref.off_hand, suffix: 9, sources: routes } };
  const changedSuffix = { ...match, main_hand: { ...match.main_hand, suffix: 7 } };
  c.records = {
    [c.reference]: ref,
    strong: { ...match, off_hand: other.off_hand },
    other,
    retainedOH,
    changedSuffix,
    staff,
  };
  const { document, pick, location } = browser(view, "", published);
  pick("weapon-mode", "mh");
  const allKeys = () =>
    [...document.querySelectorAll("[data-combination],[data-setup]")].map(
      (r) => r.dataset.combination || r.dataset.setup,
    );
  assert.ok(allKeys().every((k) => !k.startsWith(ref.main_hand.id + "/")));
  pick("weapon-mode", "oh");
  const rows = weaponRows(document);
  assert.ok(allKeys().every((k) => !k.includes("+" + ref.off_hand.id + "/")));
  const rumination = rows.find((r) =>
    r.dataset.combination.endsWith("+" + match.off_hand.id + "/0"),
  );
  assert.equal(rumination.dataset.combination.split("+")[0], ref.main_hand.id + "/0");
  assert.match(rumination.querySelector("[data-partners-list]").textContent, /−1.87%/);
  assert.match(
    rows.find((r) => r.dataset.combination.endsWith("+0/0")).textContent,
    /Switch to two-hander — replaces both hands.*Two-hander/,
  );
  pick("source", "dungeon");
  assert.equal(weaponRows(document)[0].dataset.combination, "99401/0+" + match.off_hand.id + "/0");
  const restored = browser(view, location.hash, published);
  assert.equal(restored.document.querySelector("#weapon-mode").value, "oh");
  assert.equal(
    weaponRows(restored.document)[0].dataset.combination,
    weaponRows(document)[0].dataset.combination,
  );
  const { view: moon, published: moonPub } = weaponExample("quest");
  const staffPage = browser(moon, location.hash, moonPub).document;
  assert.equal(staffPage.querySelector("#weapon-mode").value, "all");
  assert.ok(staffPage.querySelector('#weapon-mode option[value="oh"]').hasAttribute("disabled"));
  assert.match(
    staffPage.querySelector("[data-weapon-results]").textContent,
    /Unrestricted BiS has no off hand to replace/,
  );
});

test("Fold inherits the first eligible leader's entire key independently of the display member", () => {
  for (const mode of ["all", "mh", "oh"]) {
    const { result, add, dungeon } = measuredFixture();
    const c = result.weapon_partners;
    const ref = c.records.bis;
    const off = {
      ...result.best.gear.find((i) => i.slot === "ItemSlotMainHand"),
      slot: "ItemSlotOffHand",
      id: 9810,
      hand_type: "HandTypeOneHand",
      enchant: 0,
    };
    result.best.gear.push(off);
    ref.off_hand = { id: off.id, suffix: 0, enchant: 0, sources: [dungeon] };
    ref.style = "pair";
    c.records = { bis: ref };
    for (const [id, mean] of [
      [30, 123],
      [20, 123],
      [10, 123],
      [50, 125],
      [40, 126],
      [60, 122],
    ])
      add("s" + id, mean, [id]);
    c.records.s10.main_hand.restrictions = [{ kind: "faction", faction: "Horde" }];
    c.records.s20.metrics.tps.Mean++;
    add("variant", 122, [30], null, 18);
    add("vendor", 90, [71, [{ category: "vendor", side: "Alliance" }]]);
    const { document, pick } = browser(result, mode === "all" ? "" : "#weapons=" + mode);
    const ids = () => weaponRows(document).map((r) => r.dataset.combination);
    assert.equal(ids().length, 5);
    c.records = Object.fromEntries(Object.entries(c.records).reverse());
    const reordered = browser(result, mode === "all" ? "#weapons=unknown" : "#weapons=" + mode);
    assert.deepEqual(
      weaponRows(reordered.document).map((r) => r.textContent),
      weaponRows(document).map((r) => r.textContent),
    );
    pick("source", "dungeon");
    assert.deepEqual(ids(), ["40/0+0/0", "50/0+0/0", "30/0+0/0"]);
    assert.match(
      weaponRows(document)[2].querySelector("[data-identical]").textContent,
      /\+1 identical.*Item #10/,
    );
    pick("faction", "Alliance");
    assert.deepEqual(ids(), ["40/0+0/0", "50/0+0/0", "20/0+0/0"]);
    pick("faction", "Horde");
    pick("source", "vendor");
    assert.equal(ids().length, 0);
    assert.match(document.querySelector("[data-weapon-empty]").textContent, /No qualifying/);
    document.querySelector("[data-none]").click();
    assert.equal(
      document.querySelector("[data-weapon-empty]").textContent,
      "Pick at least one source",
    );
    assert.equal(document.querySelector("#weapon-mode").value, mode);
  }
});

test("Identical focal leaders keep each focal weapon's own measured partners", () => {
  const { result, add } = measuredFixture();
  for (const id of [41, 42]) {
    add("lead" + id, 125, [id], [91]);
    add("child" + id, 120, [id], [91 + id]);
  }
  add("twin-partner", 120, [41], [199]);
  const { document } = browser(result);
  const row = weaponRows(document)[0];
  const hashKeys = [
    row.dataset.combination,
    ...[...row.querySelectorAll("[data-setup]")].map((el) => el.dataset.setup),
  ];
  assert.deepEqual(
    hashKeys.sort(),
    ["41/0+91/0", "41/0+132/0", "41/0+199/0", "42/0+91/0", "42/0+133/0"].sort(),
  );
  const twin = row.querySelector('[data-setup="42/0+91/0"]');
  assert.ok(twin.querySelector('[data-partners-list] [data-setup="42/0+133/0"]'));
  assert.ok(row.querySelector('[data-partners-list] [data-identical] [data-setup="41/0+199/0"]'));
});
