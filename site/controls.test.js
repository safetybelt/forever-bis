import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { runInNewContext } from "node:vm";
import { parseHTML } from "linkedom";
import { renderList } from "./gear.js";
import { warnings } from "./pages.js";

const read = (path) => readFileSync(new URL(path, import.meta.url), "utf8");
const fixture = (spec = "mage") => JSON.parse(read(`fixtures/dps-only/specs/${spec}/dps.json`));
const pin = "9c28cd2e220fda3dd04c6506d3bd5140dc36827a";
function render(result, published = result) {
  return parseHTML(
    renderList(result, "dps", {
      pin,
      published,
      profile: "raid",
      warnings: warnings(
        result.spec,
        JSON.parse(read("fixtures/dps-only/warnings.json")),
        "dps",
        result.best,
      ),
    }),
  );
}
// LinkeDOM supplies DOM events and selectors. Model browser URL navigation
// separately so the actual deployed script can also handle history and deep links.
function browser(result, hash = "", published = result) {
  const { window, document } = render(result, published);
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
    URLSearchParams,
    atob,
    btoa,
  });
  const pick = (id, value) => {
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
      ["raid", 4],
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
  assert.match(off.querySelector(".reference").textContent, /Empty slot/);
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
    assert.match(
      displayedText(panel("OffHand").querySelector(".reference")),
      /Horde staff.*Power/s,
    );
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
  assert.equal(location.hash, "#faction=horde");
  assert.equal(button.getAttribute("aria-pressed"), "true");
  assert.equal(panel("Head").querySelector(".reference .loss, .tied.loss"), null);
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
  assert.deepEqual(names(), [vendor.item.name, "Silver helm", "Bronze helm"]);
  assert.equal(visible("OffHand").length, 0);
  assert.equal(
    panel("OffHand").querySelector("[data-empty]").textContent,
    "No Vendor option in this slot",
  );
  assert.match(panel("OffHand").querySelector(".reference").textContent, /Vault Staff/);
  assert.equal(panel("OffHand").querySelector(".reference").hidden, false);
  pick("faction", "Alliance");
  assert.equal(location.hash, "#faction=alliance");
  assert.deepEqual(names(), ["Silver helm", "Bronze helm", "Copper helm"]);
  pick("faction", "Horde");
  const gearRow = panel("Head").closest("tr").previousElementSibling;
  const displayed = () =>
    Array.from(gearRow.querySelectorAll("[data-view]"))
      .filter((el) => !el.hidden)
      .map((el) => el.textContent)
      .join(" ");
  assert.match(displayed(), /Warden's Cowl.*−1.50% ± 0.50%/);
  assert.doesNotMatch(displayed(), /Crown of the Owl/);
  assert.deepEqual(names(), [vendor.item.name, "Silver helm", "Bronze helm"]);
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
  assert.equal(location.hash, "#faction=horde&slot=alt-ItemSlotHead");
  assert.ok(!panel("OffHand").hasAttribute("open"));
  document.querySelector('a[href="#warnings"]').click();
  assert.ok(document.querySelector("#warnings").hasAttribute("open"));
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
  assert.match(callout.querySelector("summary").textContent, /1 unsimulated-effect item in BiS/);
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
    "−1 speed",
    "−10 min damage",
    "−10 max damage",
    "Tied with BiS",
  ])
    assert.ok(row.textContent.includes(expected), expected);
  assert.deepEqual(
    Array.from(document.querySelectorAll("script[src]"), (s) => s.getAttribute("src")),
    ["/filter.js"],
  );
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
  pick("faction", "Alliance");
  assert.equal(visible("Head").length, 0);
  pick("source", "");
  assert.match(shown(), /Keeper Cap/);
  assert.ok(head().querySelector(".identical").hidden);
  assert.doesNotMatch(displayedText(head()), /Scout Cap/);
  pick("faction", "Horde");
  assert.match(displayedText(gearRow), /Outrider Crown.*Identical/);
  assert.doesNotMatch(displayedText(gearRow), /%|Crown of the Owl/);
  assert.match(
    displayedText(panel("Head").querySelector(".reference")),
    /Outrider Crown.*Identical/,
  );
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
    heading.nextElementSibling.matches("p:not([hidden])")
      ? heading.nextElementSibling.textContent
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
