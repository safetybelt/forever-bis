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
function render(result) {
  return parseHTML(
    renderList(result, "dps", {
      pin,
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
function browser(result, hash = "") {
  const { window, document } = render(result);
  const location = new URL(`https://example.com/specs/mage/${hash}`);
  const history = {
    pushState(_state, _title, path) {
      location.href = new URL(path, location).href;
    },
  };
  for (const target of document.querySelectorAll("details")) target.scrollIntoView = () => {};
  runInNewContext(read("filter.js"), { window, document, location, history, URLSearchParams });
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
  const names = () => visible("Head").map((row) => row.querySelector(".item a").textContent);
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
  assert.ok(href(document.querySelector(".controls"), r.best.wowsims_link));
  assert.equal(href(document.querySelector(".controls"), "/methodology/").textContent, "raid");
  const callout = document.querySelector("#warnings");
  assert.match(callout.querySelector("summary").textContent, /1 unsimulated-effect item in BiS/);
  assert.ok(callout.nextElementSibling.matches(".build-panels"));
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
    Array.from(document.querySelectorAll("script"), (s) => s.getAttribute("src")),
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
