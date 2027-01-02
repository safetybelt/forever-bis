import assert from "node:assert/strict";
import {
  cpSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  statSync,
  writeFileSync,
} from "node:fs";
import { parseHTML } from "linkedom";
import { tmpdir } from "node:os";
import { join, sep } from "node:path";
import test from "node:test";
import { runInNewContext } from "node:vm";
import { fixtureIcons } from "./icons.js";
import { build } from "./build.js";
import { renderList } from "./gear.js";
import { specs, upstream } from "./html.js";
import settings from "../config/settings.json" with { type: "json" };
import { source } from "./items.js";
import { changes, mainTrees, provenance, rankings } from "./pages.js";

const site = import.meta.dirname;
const config = join(site, "../config");
const fixture = (name) => join(site, "fixtures", name);
const read = (path) => readFileSync(path, "utf8");
const json = (path) => JSON.parse(read(path));

test("change rows identify the challenger race alongside its slot", () => {
  const report = json(join(fixture("with-tanks"), "changes.json"));
  const list = report.changes[0];
  const item = list.items[0];
  list.items.push({ ...item, race: "RaceNightElf" });
  const { document } = parseHTML(changes(report));
  const rows = [...document.querySelectorAll("tbody tr")];
  assert.deepEqual(
    rows.slice(0, 2).map((row) => [row.children[0].textContent, row.children[1].textContent]),
    [
      ["Head", "BiS"],
      ["Head", "Night Elf · BiS"],
    ],
  );
});

function scratch(t) {
  const root = mkdtempSync(join(tmpdir(), "forever-site-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  return root;
}
function contains(html, text) {
  assert.ok(html.includes(text), `Missing ${text}`);
}
const allPages = (output) =>
  readdirSync(output, { recursive: true }).filter((p) => p.endsWith("index.html"));

for (const name of ["dps-only", "with-tanks"])
  test(`Every route in ${name} renders with provenance and working links`, async (t) => {
    const output = join(scratch(t), "dist"),
      results = fixture(name);
    await build({ iconSource: fixtureIcons, results, output, environment: "production" });
    const run = json(join(results, "run.json"));
    const page = (route) => read(join(output, route, "index.html"));
    const pages = allPages(output);
    const tankIDs = Object.keys(run.specs).filter((id) => run.specs[id].role === "tank");
    assert.equal(
      pages.filter((p) => !p.split(/[\\\\/]/).includes("builds")).length,
      6 + Object.keys(run.specs).length + 2 * tankIDs.length,
    );
    for (const p of pages) {
      const html = read(join(output, p));
      for (const text of [
        `href="${upstream}"`,
        `href="${upstream}/commit/${run.upstream_commit}"`,
        run.upstream_commit.slice(0, 7),
        run.run_id,
        run.timestamp.slice(0, 10),
        "raid-v2",
      ])
        contains(html, text);
      assert.doesNotMatch(html, /Sample data|undefined|\bNaN\b/);
      for (const [, url] of html.matchAll(/href="([^"]+)"/g)) {
        if (url.startsWith("#")) contains(html, `id="${url.slice(1)}"`);
        if (url.startsWith("/")) {
          const { pathname } = new URL(url, "https://fixture.test");
          assert.ok(
            existsSync(join(output, pathname, pathname.endsWith("/") ? "index.html" : "")),
            `${p} links to ${url}`,
          );
        }
      }
    }
    const mage = page("specs/mage");
    for (const [id, spec] of Object.entries(run.specs)) {
      if (spec.role === "dps")
        assert.doesNotMatch(page(`specs/${id}`).replace(/<[^>]*>/g, ""), /\bTPS\b/);
    }
    contains(
      page("specs/enhancement_shaman"),
      "This version of wowsims does not simulate dual wield for Enhancement.",
    );
    if (name === "dps-only") {
      contains(mage, "Two-hander equipped");
      contains(mage, "<summary>Alternatives (<span>1</span>)</summary>");
      assert.match(
        mage,
        /item=22384"><i[^>]*><\/i>Vault Sword<\/a>.*? \+ .*?item=19366"><i[^>]*><\/i>Vault Tome<\/a>/,
      );
      assert.doesNotMatch(mage, /class="reference"/);
    } else {
      contains(mage, "Two-hander, replaces off hand");
    }
    const notices = json(join(results, "warnings.json")).known_issues.mage;
    for (const msg of notices) contains(mage, msg);
    assert.ok(mage.indexOf(notices[0]) < mage.indexOf(notices[1]));
    for (const text of [
      "Scenario base · presets",
      `${upstream}/blob/${run.upstream_commit}/ui/specs/mage/dps/`,
      "Arcane ·",
      "Best race",
      "Tied BiS set",
      "Screened · shorter gear search",
      'href="#alt-ItemSlotHead"',
      "Requires Tailoring 300",
      "Alliance only",
      "Horde vendor",
      "Alliance quest",
      "Best without restriction",
      "Engineering, Enchanting",
      "Without Vault Regalia",
      "Lost · Vault Regalia",
      "−1.50% ± 0.50%",
      'href="/methodology/#unsimulated-effects"',
      'data-sources="dungeon world_drop"',
    ])
      contains(mage.replace(/<\/?em>/g, ""), text);
    for (const text of [
      "Raid · Keeper · Vault",
      "Dungeon · Warden · Lower Vault",
      "World drop · Winterspring",
      "Crafted · Tailoring · BoP",
      "Quest · The Lost Scout · Alliance",
      "Vendor · Quartermaster · Orgrimmar",
      "Reputation · Argent Dawn · Revered",
      "PvP",
      "Source unknown",
    ])
      contains(mage.replace(/<[^>]+>/g, ""), text);
    assert.doesNotMatch(page("specs/protection_paladin"), /Scenario base/);
    const home = parseHTML(page("")).document;
    for (const [id, spec] of Object.entries(run.specs)) {
      assert.ok(
        [...home.querySelectorAll("main a")].some((a) => {
          const target = new URL(a.href, "https://fixture.test").pathname;
          return (
            target ===
            `/specs/${id}/${spec.role === "tank" && spec.status === "complete" ? "tank-threat/" : ""}`
          );
        }),
        id,
      );
    }
    for (const id of tankIDs)
      for (const list of ["tank-threat", "tank-survival"]) {
        const dir = parseHTML(page(`specs/${id}`)).document;
        const href = `/specs/${id}/${list}/`;
        assert.ok(dir.querySelector(`.directory a[href="${href}"]`));
        const html = page(href);
        const status = name === "with-tanks" ? "complete" : "pending";
        assert.equal(run.specs[id].status, status);
        assert.equal(run.specs[id].lists[list], status);
        contains(html, "Threat partly unverified");
        if (name === "dps-only") {
          contains(html, "Coming soon");
          contains(page(`specs/${id}`), "Coming soon");
        } else {
          const doc = parseHTML(html).document;
          const metrics = doc.querySelectorAll(".actions .metric");
          assert.deepEqual(
            Array.from(metrics, (el) => el.querySelector("small").textContent),
            list === "tank-threat"
              ? ["TPS", "TMI", "DPS", "Chance of death"]
              : ["TMI", "TPS", "DPS", "Chance of death"],
          );
          assert.equal(metrics[3].textContent, "Chance of death 0.20%");
          const constraint = doc.querySelector("#tank-constraints");
          assert.ok(!constraint.hidden);
          contains(constraint.textContent, "Crit immune");
          contains(
            constraint.textContent,
            list === "tank-threat"
              ? "TMI ceiling 46.0 (15.00% margin)"
              : "TPS floor 150.0 (110.00% melee)",
          );
        }
      }
    const changes = page("changes");
    if (name === "dps-only") {
      contains(changes, "First published run, no changes");
      contains(page(""), 'Tank ranking</h2><p class="pending">Coming soon</p>');
    } else {
      contains(changes, "Compared with sample-dps-only");
      contains(changes, "Lesser Arcanum of Constitution");
      contains(changes, "Lesser Arcanum of Tenacity");
      contains(mage, "Lesser Arcanum of Tenacity");
      contains(mage, 'class="item q4 new"');
    }
    const method = page("methodology");
    contains(method, 'id="long-cooldown-trinkets"');
    contains(method, "20 minutes or more");
    contains(
      method,
      name === "with-tanks"
        ? "Older lists in these results"
        : "These results predate the long-cooldown rule",
    );
    if (method.includes("Arcanite Dragonling") !== (name === "with-tanks"))
      throw new Error("unexpected methodology trinkets");
    for (const text of [
      name === "with-tanks" ? "300 ± 15 seconds · 1 target" : "raid-v4",
      "180 ± 15 seconds · 1 target",
      "Arcane Intellect",
      "standard-raid-v2",
      "95% confidence",
      "No world buffs",
    ])
      contains(method, text);
  });
test("Empty cooldown alternatives still identify lists that applied the rule", async (t) => {
  const root = scratch(t);
  const results = join(root, "results");
  cpSync(fixture("dps-only"), results, { recursive: true });
  for (const file of readdirSync(join(results, "specs"), { recursive: true }).filter((path) =>
    path.endsWith("dps.json"),
  )) {
    const path = join(results, "specs", file);
    const list = json(path);
    for (const view of [
      list,
      ...list.talent_comparison.filter((b) => b.id !== list.build && b.race_comparison),
    ]) {
      view.long_cooldown_alternatives = { ItemSlotTrinket1: [], ItemSlotTrinket2: [] };
    }
    writeFileSync(path, JSON.stringify(list));
  }
  const output = join(root, "site");
  await build({ results, output, iconSource: fixtureIcons });
  contains(
    read(join(output, "methodology/index.html")),
    "These lists measure such trinkets as alternatives and exclude them from BiS.",
  );
});

test("Off-site navigation on every page type uses markup or an unmodified primary click", async (t) => {
  const output = join(scratch(t), "dist");
  await build({ fixture: true, output });
  for (const route of [
    "",
    "specs/mage",
    "specs/mage/builds/fire",
    "specs/protection_warrior/tank-threat",
    "changes",
    "methodology",
  ]) {
    const { document, window } = parseHTML(read(join(output, route, "index.html")));
    const scripts = [...document.querySelectorAll("script[src]")];
    assert.deepEqual(
      scripts.map((s) => s.getAttribute("src")),
      ["/filter.js"],
      route,
    );
    const location = new URL(route + "/", "https://fixture.test");
    const attributes = (a) => [a.getAttribute("target"), a.getAttribute("rel")];
    const click = (el, options = {}) =>
      el.dispatchEvent(
        Object.assign(new window.Event("click", { bubbles: true }), { button: 0, ...options }),
      );
    for (const anchor of document.querySelectorAll("a[href]")) {
      const url = new URL(anchor.getAttribute("href"), location);
      if (url.host === location.host || url.host === "www.wowhead.com") {
        assert.deepEqual(attributes(anchor), [null, null], url.href);
      } else {
        assert.deepEqual(attributes(anchor), ["_blank", "noopener"], url.href);
      }
    }
    runInNewContext(read(join(output, "filter.js")), {
      document,
      window,
      location,
      URL,
      URLSearchParams,
      atob,
      btoa,
    });
    // Tier list and methodology have no item rows. Exercise the same delegated
    // handler there with a newly inserted anchor, just like a picker replacement.
    const anchor = document.querySelector('a[href*="wowhead.com"]') ?? document.createElement("a");
    if (!anchor.parentElement) {
      anchor.href = "https://www.wowhead.com/forever/item=1";
      document.body.append(anchor);
    }
    const child = anchor.firstElementChild ?? anchor;
    for (const mod of [
      { ctrlKey: true },
      { metaKey: true },
      { shiftKey: true },
      { altKey: true },
      { button: 1 },
    ]) {
      click(child, mod);
      assert.deepEqual(attributes(anchor), [null, null], route);
    }
    click(child);
    assert.deepEqual(attributes(anchor), ["_blank", "noopener"], route);
    for (const repeated of document.querySelectorAll('a[href*="wowhead.com/forever/"]')) {
      click(repeated);
      assert.deepEqual(attributes(repeated), ["_blank", "noopener"], repeated.href);
    }
    for (const local of document.querySelectorAll("a.brand,a.skip")) {
      click(local);
      assert.deepEqual(attributes(local), [null, null]);
    }
    if (route === "methodology") assert.ok(document.querySelector("#unsimulated-effects"));
  }
});
test("Preview uses samples until publication and production clears a previous preview", async (t) => {
  const root = scratch(t),
    results = join(root, "results"),
    output = join(root, "dist");
  mkdirSync(results);
  await build({ iconSource: fixtureIcons, results, output, environment: "preview" });
  for (const p of allPages(output))
    contains(read(join(output, p)), "Sample data, not real results");
  await build({ iconSource: fixtureIcons, results, output, environment: "production" });
  assert.deepEqual(readdirSync(output).sort(), ["filter.js", "index.html", "style.css"]);
  contains(read(join(output, "index.html")), "No results published yet");
  assert.doesNotMatch(read(join(output, "index.html")), /sample|fixture/i);
  await assert.rejects(
    () =>
      build({
        iconSource: fixtureIcons,
        results,
        output,
        environment: "production",
        fixture: true,
      }),
    /disabled/,
  );
  cpSync(fixture("dps-only"), results, { recursive: true });
  for (const path of ["runs/old", "state", "schemas", "specs/mage", "specs/feral_bear_druid"])
    mkdirSync(join(results, path), { recursive: true });
  for (const path of [
    "runs/old/run.json",
    "state/a.json",
    "schemas/list.schema.json",
    "assemble.go",
    "specs/mage/private.json",
    "specs/feral_bear_druid/tank-threat.json",
  ])
    writeFileSync(join(results, path), "unpublished");
  const bytes = await build({ iconSource: fixtureIcons, results, output, environment: "preview" });
  assert.doesNotMatch(read(join(output, "index.html")), /Sample data/);
  const files = readdirSync(output, { recursive: true }).filter((p) =>
    statSync(join(output, p)).isFile(),
  );
  assert.equal(
    bytes,
    files.reduce((a, p) => a + statSync(join(output, p)).size, 0),
  );
  assert.deepEqual(
    readdirSync(join(output, "results"), { recursive: true }).sort(),
    readdirSync(fixture("dps-only"), { recursive: true }).sort(),
  );
});
test("Profile mismatch stops the build for either profile kind", async (t) => {
  const root = scratch(t);
  const profiles = join(root, "profiles");
  mkdirSync(profiles);
  for (const kind of ["fight", "buff"]) {
    for (const file of ["fight_profiles.json", "buff_profiles.json"])
      cpSync(join(config, file), join(profiles, file));
    const file = join(profiles, `${kind}_profiles.json`),
      data = json(file);
    Object.values(data)[0].version = "different";
    writeFileSync(file, JSON.stringify(data));
    await assert.rejects(
      () =>
        build({
          iconSource: fixtureIcons,
          results: fixture("dps-only"),
          output: join(root, "dist"),
          config: profiles,
        }),
      new RegExp(`${kind} profile version mismatch`),
    );
  }
});

test("Methodology retains the inputs used by the previous published pin", async (t) => {
  const root = scratch(t);
  const results = join(root, "results");
  cpSync(fixture("dps-only"), results, { recursive: true });
  const path = join(results, "run.json");
  const run = json(path);
  run.fight_profile_versions = { raid: "raid-v1" };
  run.buff_profile_versions["standard-raid"] = "standard-raid-v1";
  writeFileSync(path, JSON.stringify(run));
  const output = join(root, "dist");
  await build({ iconSource: fixtureIcons, results, output });
  const html = read(join(output, "methodology/index.html"));
  contains(html, "ui/specs/paladin/protection/defaults.siml");
  contains(html, "20749");
  assert.doesNotMatch(html, /Default\/Raid Target/);
});
test("All configured specs have a name and class color", () => {
  const css = read(join(site, "style.css"));
  for (const file of readdirSync(join(config, "scenarios")).filter((f) => f.endsWith(".json"))) {
    const [name, color] = specs[json(join(config, "scenarios", file)).spec];
    assert.ok(name);
    assert.match(css, new RegExp(`\\.${color}\\s*\\{[^}]*color:`));
  }
});
test("Item sources show conditions and optional details", () => {
  const [drop] = json(fixture("conditioned-alternative.json")).item.sources;
  assert.equal(source(drop), "Dungeon · Hurley Blackbreath · Guzzler · Blackrock Depths");
  for (const [category, expected] of [
    ["raid", "Raid · Hurley Blackbreath · Guzzler · Blackrock Depths"],
    ["vendor", "Vendor · Hurley Blackbreath · Guzzler · Blackrock Depths"],
    ["world_drop", "World drop · Hurley Blackbreath · Guzzler · Blackrock Depths"],
  ])
    assert.equal(source({ ...drop, category }), expected);
  assert.equal(source({ category: "pvp" }), "PvP");
  assert.equal(
    source({ category: "world_drop", npc_id: 11, zone: "Darkshore" }),
    "World drop · Darkshore",
  );
  assert.equal(source({ category: "pvp", pvp_rank: "Marshal" }), "PvP · Marshal");
  assert.equal(
    source({ category: "crafted", profession: "Tailoring", binding: "unknown" }),
    "Crafted · Tailoring",
  );
  assert.equal(
    source({ category: "crafted", profession: "Tailoring", binding: "BoE" }),
    "Crafted · Tailoring · BoE",
  );
});
test("Base notes omit build labels for empty file lists and disappear for siml", () => {
  const base = { source: "build", upstream_files: ["file.build.json"] };
  const note = provenance(base, "abc");
  contains(note, `${upstream}/blob/abc/file.build.json`);
  for (const files of [null, []])
    assert.equal(
      provenance({ ...base, build_upstream_files: { fire: files } }, "abc", { build: "fire" }),
      note,
    );
  assert.equal(
    provenance({ ...base, source: "siml", build_upstream_files: { fire: ["fire.json"] } }, "abc", {
      build: "fire",
    }),
    "",
  );
});
test("Alternative change cells show mana left and time out of mana", () => {
  const result = json(join(fixture("with-tanks"), "specs/mage/dps.json"));
  const alternative = json(fixture("conditioned-alternative.json"));
  result.alternatives[alternative.item.slot] = [alternative];
  contains(renderList(result, "dps"), "Mana left -20 · Time out of mana 3.5 s");
  alternative.change.mana_left_pct = -10;
  alternative.change.seconds_oom_pct = 25;
  contains(renderList(result, "dps"), "Mana left -10.00% · Time out of mana 25.00%");
});
test("Scenario notes link the base files and each list's winning build files", async (t) => {
  const root = scratch(t);
  const results = join(root, "results");
  const output = join(root, "dist");
  cpSync(fixture("with-tanks"), results, { recursive: true });
  function setWinner(spec, list, id, name) {
    const path = join(results, "specs", spec, `${list}.json`);
    const result = json(path);
    result.build = id;
    Object.assign(result.talent_comparison[0], { id, name });
    writeFileSync(path, JSON.stringify(result));
  }
  setWinner("mage", "dps", "fire", "Fire");
  setWinner("protection_warrior", "tank-threat", "offensive", "Offensive");
  const tankBasePath = join(results, "specs/protection_warrior/base.json");
  const tankBase = json(tankBasePath);
  tankBase.build_upstream_files = { balanced: ["balanced.json"], offensive: ["offensive.json"] };
  writeFileSync(tankBasePath, JSON.stringify(tankBase));
  await build({ iconSource: fixtureIcons, results, output, environment: "production" });
  const page = (route) => read(join(output, "specs", route, "index.html"));
  const pin = json(join(results, "run.json")).upstream_commit;
  const href = (file) => `href="${upstream}/blob/${pin}/${file}"`;
  const mage = page("mage");
  contains(mage, "Fire build");
  for (const file of [
    "gear_sets/preraid.gear.json",
    "apls/arcane.apl.json",
    "apls/deepFire.apl.json",
    "gear_sets/preraidFire.gear.json",
  ])
    contains(mage, href(`ui/specs/mage/dps/${file}`));
  assert.doesNotMatch(mage, /frost\.apl\.json/);
  for (const [route, winner, other] of [
    ["tank-threat", "offensive", "balanced"],
    ["tank-survival", "balanced", "offensive"],
  ]) {
    const html = page(`protection_warrior/${route}`);
    contains(html, href(`${winner}.json`));
    assert.ok(!html.includes(href(`${other}.json`)));
  }
  const index = page("protection_warrior");
  for (const file of tankBase.upstream_files) contains(index, href(file));
  assert.doesNotMatch(index, /balanced\.json|offensive\.json/);
});
test("Tier lanes retain published ranks and ties in best-tier order without a tie marker", () => {
  const tiers = json(join(fixture("with-tanks"), "tierlist.json"));
  tiers.dps.entries = [
    { spec: "mage", rank: 8, tier: "B", tie: true, value: 600, error_95: 1 },
    { spec: "rogue", rank: 2, tier: "A", tie: false, value: 900, error_95: 2 },
  ];
  const html = rankings(tiers, { specs: {} });
  // Tied builds share a rank and tier; the card shows no "Tie" marker (#300).
  contains(html, 'class="rank">8</span>');
  assert.doesNotMatch(html, />Tie</);
  contains(html, "Specs within each other's 95% error margin share a rank and tier.");
  contains(html, 'class="tier">B');
  assert.ok(html.indexOf("/specs/rogue/") < html.indexOf("/specs/mage/"));
});

test("Tier chips name each ranked build and open its built page on the ranked race", async (t) => {
  const output = scratch(t);
  const archive = join(site, "../results/runs/49049353616");
  // Serve a file for every spec icon so each card keeps its data-i name.
  const iconSource = scratch(t);
  cpSync(fixtureIcons, iconSource, { recursive: true });
  const treeIconNames = Object.values(settings.tree_icons.value).flatMap(Object.values);
  for (const icon of [...Object.values(settings.spec_icons.value), ...treeIconNames])
    cpSync(join(fixtureIcons, "inv_helmet_41.jpg"), join(iconSource, icon + ".jpg"));
  for (const results of [fixture("with-tanks"), fixture("dps-only"), archive]) {
    await build({ results, output, iconSource });
    const html = read(join(output, "index.html"));
    const { document } = parseHTML(html);
    const note =
      "Each tier is a row of cards. Each card is a talent build on its best race; open a card to see the race.";
    assert.equal(html.includes(note), results !== archive);
    // No user-visible text calls a build card a "row" (#299), and no card shows ± (#303).
    const main = document.querySelector("main");
    assert.doesNotMatch(main.textContent.replace(note, ""), /\brows?\b/i);
    for (const card of document.querySelectorAll(".chip"))
      assert.doesNotMatch(card.textContent, /±/);
    const tiers = json(join(results, "tierlist.json"));
    if (results === fixture("with-tanks")) {
      assert.equal(tiers.tank.status, "complete");
      assert.deepEqual(
        tiers.tank.entries.map((e) => [e.rank, e.spec, e.build, e.race, e.value]),
        [
          [1, "protection_paladin", "shieldsworn", "RaceDwarf", 172],
          [2, "feral_bear_druid", "defensive", "RaceNightElf", 168],
          [3, "protection_warrior", "offensive", "RaceDwarf", 165],
          [4, "protection_warrior", "balanced", "RaceOrc", 160],
          [5, "feral_bear_druid", "offensive", "RaceTauren", 155.2],
          [5, "protection_paladin", "toughness", "RaceHuman", 155.2],
        ],
      );
      const paladin = json(join(results, "specs/protection_paladin/tank-threat.json"));
      const toughness = paladin.talent_comparison.find((build) => build.id === "toughness");
      const human = toughness.race_comparison.find((row) => row.race === "RaceHuman");
      assert.equal(human.change.tps_pct, 0);
      assert.ok(Math.abs(human.change_from_bis.tps_pct + 3) < 1e-12);
      const warrior = json(join(results, "specs/protection_warrior/tank-threat.json"));
      const failed = warrior.race_comparison.find((row) => row.race === "RaceHuman").set;
      assert.deepEqual(
        [
          failed.metrics.tps.Mean,
          failed.metrics.tmi.Mean,
          failed.constraints.tmi_max,
          failed.constraints.tmi_excess,
        ],
        [180, 48, 46, 2],
      );
    }
    // Expected card icon: the build's main tree icon for tree_icons scenarios, else
    // upstream's spec icon (#301).
    const expectedIcon = (e) => {
      const path = join(results, "specs", e.spec, "dps.json");
      const build =
        settings.tree_icons.value[e.spec] && existsSync(path)
          ? json(path).talent_comparison?.find((b) => b.id === e.build)
          : undefined;
      const points = build?.talents.trees ?? [];
      const most = Math.max(...points.map((t) => t.points));
      const main = points.filter((t) => t.points === most);
      return (
        (main.length === 1 && settings.tree_icons.value[e.spec][main[0].name]) ||
        settings.spec_icons.value[e.spec]
      );
    };
    for (const [index, role] of ["dps", "tank"].entries()) {
      const { entries, status } = tiers[role];
      const section = document.querySelectorAll("main > section:not(.hero)")[index];
      const chips = [...section.querySelectorAll(".chip")];
      assert.equal(chips.length, entries.length);
      if (status === "pending")
        assert.equal(section.querySelector(".pending").textContent, "Coming soon");
      if (results === archive) assert.equal(chips.length, new Set(entries.map((e) => e.spec)).size);
      for (const [i, e] of entries.entries()) {
        const chip = chips[i];
        const [fullName, color] = specs[e.spec];
        // DPS rankings drop a leading "DPS "; the tank ranking keeps full names (#301).
        const name = role === "dps" ? fullName.replace(/^DPS /, "") : fullName;
        assert.ok(chip.matches(`a.${color}`));
        assert.equal(chip.querySelector(".spec").textContent, name);
        if (role === "dps") assert.doesNotMatch(name, /^DPS/);
        // A decorative spec icon sits between the rank and the name.
        const specIcon = chip.querySelector(".rank + i.spec-icon");
        assert.ok(specIcon, chip.outerHTML);
        assert.equal(specIcon.getAttribute("aria-hidden"), "true");
        assert.equal(specIcon.textContent, "");
        assert.equal(specIcon.getAttribute("data-i"), expectedIcon(e));
        assert.equal(chip.closest(".lane").querySelector(".tier").textContent, e.tier);
        const variant =
          entries.filter((row) => row.spec === e.spec).length > 1 ? " · " + e.build_name : "";
        // Check the entire visible label, including the absence of race names.
        const metric = chip.querySelector("small").textContent;
        const decimal = (v) =>
          v.toLocaleString("en-US", { minimumFractionDigits: 1, maximumFractionDigits: 1 });
        assert.equal(metric, decimal(e.value));
        const icon = chip.querySelector(".screened");
        assert.equal(
          chip.textContent.replaceAll(/\s/g, ""),
          `${e.rank}${name}${variant}${metric}`.replaceAll(/\s/g, ""),
        );
        // Screened is an icon with an accessible label and title, not a text pill (#302).
        const meaning = "Screened: gear found by a shorter search; may be slightly low";
        assert.equal(icon?.getAttribute("title") ?? null, e.screened ? meaning : null);
        assert.equal(icon?.getAttribute("aria-label") ?? null, e.screened ? meaning : null);
        if (icon) assert.equal(icon.getAttribute("role"), "img");
        assert.equal(
          chip.querySelector(".badge")?.textContent ?? null,
          e.gear_source === "pinned_preset" ? "Upstream preset" : null,
        );
        const base = `/specs/${e.spec}/${role === "tank" && e.build ? "tank-threat/" : ""}`;
        const path = e.build && !e.published_build ? `${base}builds/${e.build}/` : base;
        const key = e.race !== e.searched_race ? e.race.slice(4).toLowerCase() : "";
        assert.equal(chip.href, path + (key ? "#race=" + key : ""));
        const location = new URL(chip.href, "https://fixture.test");
        const { document: target, window } = parseHTML(
          read(join(output, location.pathname, "index.html")),
        );
        if (role === "tank" && e.build) {
          runInNewContext(read(join(output, "filter.js")), {
            document: target,
            window,
            location,
            URL,
            URLSearchParams,
            atob,
            btoa,
          });
          assert.equal(target.querySelector("h1").textContent, fullName + " · Tank threat");
          assert.equal(target.querySelector("#build option[selected]").textContent, e.build_name);
          assert.equal(
            target.querySelector("#race-name").textContent,
            e.race.slice(4).replace(/([a-z])([A-Z])/g, "$1 $2"),
          );
          const metrics = target.querySelectorAll(".actions .metric");
          assert.equal(
            metrics[0].textContent,
            `TPS ${decimal(e.value)} ± ${e.error_95.toFixed(1)}`,
          );
          const result = json(join(results, "specs", e.spec, "tank-threat.json"));
          const build = result.talent_comparison.find((b) => b.id === e.build);
          const rows = e.published_build ? result.race_comparison : build.race_comparison;
          const set =
            e.race === e.searched_race ? build.best : rows.find((row) => row.race === e.race).set;
          assert.equal(
            metrics[3].textContent,
            `Chance of death ${(100 * set.metrics.chance_of_death).toFixed(2)}%`,
          );
          const constraint = target.querySelector("#tank-constraints");
          assert.ok(!constraint.hidden);
          contains(constraint.textContent, "Crit immune · TMI ceiling 46.0");
          assert.ok(target.querySelector(`main a.spec[href="/specs/${e.spec}/"]`));
        }
        if (key) assert.ok(target.querySelector(`#race option[value="${key}"]`), chip.href);
      }
    }
    if (results !== archive) contains(html, "No build in this tier");
    // The legend states the error margin once per ranking, and the screened icon's
    // meaning whenever a ranking has a screened card.
    for (const [index, role] of ["dps", "tank"].entries()) {
      const { entries, status } = tiers[role];
      if (status === "pending") continue;
      const section = document.querySelectorAll("main > section:not(.hero)")[index];
      const legend = section.querySelector(".legend").textContent;
      contains(legend, "within each other's 95% error margin share a rank and tier.");
      const screened = entries.some((e) => e.screened);
      assert.equal(
        legend.includes("Screened: gear found by a shorter search; may be slightly low."),
        screened,
      );
      assert.equal(Boolean(section.querySelector(".legend .screened[aria-hidden]")), screened);
    }
  }
});

test("Merged-DPS classes show their build's main talent tree icon; other specs keep the spec icon", () => {
  const tiers = json(join(fixture("with-tanks"), "tierlist.json"));
  const trees = (assassination, combat, subtlety) => ({
    talents: {
      trees: [
        { name: "Assassination", points: assassination },
        { name: "Combat", points: combat },
        { name: "Subtlety", points: subtlety },
      ],
    },
  });
  const results = {
    rogue: {
      talent_comparison: [
        { id: "combat", ...trees(16, 35, 0) },
        { id: "sub", ...trees(14, 6, 31) },
        { id: "tied", ...trees(20, 20, 11) },
      ],
    },
    // Upstream gives Priest a spec icon, so its builds never use tree icons.
    dps_priest: { talent_comparison: [{ id: "shadow", ...trees(14, 3, 34) }] },
  };
  const entry = (spec, build, rank) => ({
    spec,
    build,
    build_name: build,
    rank,
    tier: "A",
    value: 1,
    race: "RaceHuman",
    searched_race: "RaceHuman",
  });
  tiers.dps.entries = [
    entry("rogue", "combat", 1),
    entry("rogue", "sub", 2),
    entry("rogue", "tied", 3),
    entry("rogue", "unpublished", 4),
    entry("dps_priest", "shadow", 5),
  ];
  const { document } = parseHTML(
    `<main>${rankings(tiers, { specs: {} }, undefined, tiers.dps, undefined, mainTrees(results))}</main>`,
  );
  const icons = Array.from(
    document.querySelectorAll("main > section")[0].querySelectorAll(".chip i.spec-icon"),
    (i) => i.dataset.i,
  );
  assert.deepEqual(icons, [
    "ability_backstab",
    "ability_stealth",
    "classicon_rogue",
    "classicon_rogue",
    "spell_shadow_shadowwordpain",
  ]);
});

test("Every DPS duration drops the DPS prefix and missing spec icons show the placeholder", async (t) => {
  const output = scratch(t);
  await build({ results: fixture("with-tanks"), output, iconSource: fixtureIcons });
  for (const route of ["", "duration/180/", "duration/420/"]) {
    const { document } = parseHTML(read(join(output, route, "index.html")));
    const [dps, tank] = document.querySelectorAll("main > section:not(.hero)");
    const names = (section) =>
      Array.from(section.querySelectorAll(".chip .spec"), (s) => s.textContent);
    assert.ok(names(dps).includes("Warrior") && names(dps).includes("Priest"), route);
    assert.ok(
      names(dps).every((name) => !name.startsWith("DPS")),
      route,
    );
    assert.ok(names(tank).includes("Protection Warrior"), route);
    // The fixture icons hold no spec icons, so every card keeps the bare placeholder.
    const chips = document.querySelectorAll(".chip");
    assert.equal(document.querySelectorAll(".chip i.spec-icon:not([data-i])").length, chips.length);
  }
  // Spec pages keep the full name.
  contains(read(join(output, "specs/dps_warrior/index.html")), "DPS Warrior");
});

test("Build pages, comparison links and the no-script picker follow available results", async (t) => {
  const output = scratch(t);
  for (const results of [
    fixture("dps-only"),
    fixture("with-tanks"),
    join(site, "../results/runs/49049353616"),
  ]) {
    await build({ output, results, iconSource: fixtureIcons });
    const paths = allPages(output).map((p) => p.split(sep).join("/"));
    const buildPages = paths.filter((p) => p.includes("/builds/"));
    if (
      results === join(site, "../results/runs/49049353616") &&
      !json(join(results, "specs/mage/dps.json")).talent_comparison.some((b) => b.race_comparison)
    ) {
      assert.equal(buildPages.length, 0);
      const { document } = parseHTML(read(join(output, "specs/mage/index.html")));
      assert.ok(document.querySelector('#race option[value="orc"]'));
      continue;
    }
    const pathsExpected = [
      "specs/mage/builds/fire/index.html",
      "specs/mage/builds/frost/index.html",
    ];
    if (results === fixture("with-tanks"))
      for (const list of ["tank-threat", "tank-survival"])
        for (const [spec, build] of [
          ["protection_warrior", "offensive"],
          ["protection_paladin", "toughness"],
          ["feral_bear_druid", "offensive"],
        ])
          pathsExpected.push(`specs/${spec}/${list}/builds/${build}/index.html`);
    if (results === fixture("dps-only")) {
      const home = parseHTML(read(join(output, "index.html"))).document;
      for (const [spec, id, name] of [
        ["warlock", "affliction-wrack", "Affliction Wrack"],
        ["rogue", "subtlety-death-mark", "Subtlety Death Mark"],
        ["rogue", "assassination-mutilate", "Assassination Mutilate"],
      ]) {
        const path = `specs/${spec}/builds/${id}/`;
        pathsExpected.push(path + "index.html");
        const chip = home.querySelector(`a.chip[href="/${path}"]`);
        assert.ok(chip, `Missing tier-list link for ${name}`);
        contains(chip.textContent, name);
      }
    }
    assert.deepEqual(buildPages.sort(), pathsExpected.sort());
    for (const [route, chip] of [
      ["specs/mage", "+3 Stamina"],
      ["specs/mage/builds/frost", "+8 Crit"],
    ]) {
      const { document } = parseHTML(read(join(output, route, "index.html")));
      const row = Array.from(document.querySelectorAll("#alt-ItemSlotHead [data-sources]")).find(
        (el) => el.firstElementChild.textContent.includes("Runesilk Hood"),
      );
      assert.deepEqual(
        Array.from(row.querySelectorAll(".stats li"), (el) => el.textContent),
        [chip],
      );
    }
    for (const path of [...buildPages, "specs/mage/index.html"]) {
      const { document } = parseHTML(read(join(output, path)));
      const build = document.querySelector("#build");
      const race = document.querySelector("#race");
      const options = Array.from(build.options, (o) => o.value);
      assert.equal(build.value, "/" + path.replace("index.html", ""));
      assert.equal(race.value, race.dataset.searched);
      assert.equal(document.querySelector(".race-mark"), null);
      assert.deepEqual(
        Array.from(document.querySelectorAll("noscript a"), (a) => a.href),
        options,
      );
      assert.ok(document.querySelector('th a[href="' + options[0] + '"]'));
      assert.ok(document.querySelector('tr[aria-current="page"] a[href="' + build.value + '"]'));
      assert.equal(
        document.querySelector(".hero .build-panels details summary").textContent,
        "Talents",
      );
      if (path.includes("/frost/")) {
        assert.match(build.querySelector("option[selected]").textContent, /Frost \(screened\)/);
        assert.match(
          document.querySelector(".hero").textContent,
          /Screened.*Gear found by a shorter search from Arcane's gear/s,
        );
      }
    }
  }
});

test("Archived tier pages expose only the recorded duration and row destinations", async (t) => {
  for (const id of ["49049353616", "49947875972"]) {
    const output = join(scratch(t), "legacy");
    await build({ results: join(site, "../results/runs", id), output, iconSource: fixtureIcons });
    const html = read(join(output, "index.html"));
    contains(html, "180 ± 15 seconds");
    assert.deepEqual(readdirSync(join(output, "duration")), ["180"]);
    assert.equal(read(join(output, "duration/180/index.html")), html);
    const { document } = parseHTML(html);
    assert.equal(document.querySelector(".duration-picker, .tier-entry"), null);
    assert.ok(document.querySelector(".chip[href]"));
  }
});

for (const [name, canonical, firstFixed, gear] of [
  ["dps-only", 180, 300, "three-minute BiS gear"],
  ["with-tanks", 300, 180, "five-minute BiS gear"],
])
  test(`Tier duration links and gear labels match the recorded ${name} rankings`, async (t) => {
    const output = join(scratch(t), "duration-site");
    await build({ iconSource: fixtureIcons, results: fixture(name), output });
    const tiers = json(join(fixture(name), "tierlist.json"));
    const open = (href) => {
      const html = read(join(output, href, "index.html"));
      return parseHTML(html).document;
    };
    const home = open("/");
    assert.equal(tiers.dps.duration_seconds, canonical);
    assert.equal(
      read(join(output, "duration", String(canonical), "index.html")),
      read(join(output, "index.html")),
    );
    assert.deepEqual(
      Array.from(home.querySelectorAll(".duration-picker a"), (a) => a.textContent),
      ["3 min", "5 min", "7 min"],
    );
    const explanation = `Each build compares its ${gear} with its eligible upstream preset at this fight length. Cards without the Upstream preset label use ${gear}.`;
    for (const view of [tiers.dps, ...tiers.fixed_dps]) {
      const label = view.duration_seconds / 60 + " min";
      const target = [...home.querySelectorAll(".duration-picker a")].find(
        (a) => a.textContent === label,
      );
      const href = view === tiers.dps ? "/" : `/duration/${view.duration_seconds}/`;
      assert.equal(target.getAttribute("href"), href);
      const page = open(href);
      const paragraphs = Array.from(page.querySelectorAll("main p"), (p) => p.textContent);
      assert.equal(
        paragraphs.filter((text) => text === explanation).length,
        view === tiers.dps ? 0 : 1,
      );
      assert.equal(page.querySelector(".duration-picker [aria-current]").textContent, label);
      const rows = [...page.querySelectorAll(".tier-entry")];
      assert.equal(rows.length, view.entries.length);
      assert.equal(
        (
          page
            .querySelector("main")
            .textContent.match(/Cards without the Upstream preset label/g) ?? []
        ).length,
        view === tiers.dps ? 0 : 1,
      );
      for (const [i, e] of view.entries.entries()) {
        assert.equal(
          rows[i].querySelector(".rank").textContent.trim().split(" ")[0],
          String(e.rank),
        );
        assert.equal(rows[i].querySelector("a:last-child").getAttribute("href"), e.wowsims_link);
        assert.equal(
          rows[i].textContent.includes("Upstream preset"),
          e.gear_source === "pinned_preset",
        );
        const path = e.published_build
          ? `/specs/${e.spec}/`
          : `/specs/${e.spec}/builds/${e.build}/`;
        assert.equal(
          rows[i].querySelector(".chip").getAttribute("href"),
          path + (e.race === e.searched_race ? "" : "#race=" + e.race.slice(4).toLowerCase()),
        );
      }
    }
    assert.ok(
      tiers.fixed_dps
        .find((v) => v.duration_seconds === 420)
        .entries.some((e) => e.gear_source === "pinned_preset"),
    );
    assert.equal(
      tiers.fixed_dps
        .find((v) => v.duration_seconds === firstFixed)
        .entries.filter((e) => e.gear_source === "pinned_preset").length,
      0,
    );
  });

test("A 210-second canonical fight builds its alias and labels both fixed views", async (t) => {
  const root = scratch(t);
  const results = join(root, "results");
  cpSync(fixture("dps-only"), results, { recursive: true });
  const path = join(results, "tierlist.json");
  const tiers = json(path);
  tiers.dps.duration_seconds = 210;
  writeFileSync(path, JSON.stringify(tiers));
  const output = join(root, "dist");
  await build({ results, output, iconSource: fixtureIcons });
  const home = read(join(output, "index.html"));
  contains(home, "210 ± 15 seconds");
  assert.equal(read(join(output, "duration/210/index.html")), home);
  for (const duration of [300, 420])
    contains(read(join(output, "duration", String(duration), "index.html")), "210-second BiS gear");

  tiers.dps.duration_seconds = 0;
  writeFileSync(path, JSON.stringify(tiers));
  await assert.rejects(
    build({ results, output, iconSource: fixtureIcons }),
    /duration must be positive/,
  );
});
test("Standalone Mage tier chips open the ranked build in the generated site", async (t) => {
  const root = scratch(t);
  const results = join(root, "results");
  const output = join(root, "dist");
  cpSync(fixture("dps-only"), results, { recursive: true });
  const magePath = join(results, "specs/mage/dps.json");
  const mage = json(magePath);
  for (const build of mage.talent_comparison) delete build.race_comparison;
  writeFileSync(magePath, JSON.stringify(mage));
  const tierPath = join(results, "tierlist.json");
  const tiers = json(tierPath);
  const routes = [
    "",
    ...[tiers.dps, ...tiers.fixed_dps].map((view) => "duration/" + view.duration_seconds),
  ];
  for (const view of [tiers.dps, ...tiers.fixed_dps]) {
    for (const entry of view.entries) {
      if (entry.spec === "mage" && !entry.published_build) entry.race = entry.searched_race;
    }
  }
  writeFileSync(tierPath, JSON.stringify(tiers));
  await build({ results, output, iconSource: fixtureIcons });
  for (const route of routes) {
    const { document } = parseHTML(read(join(output, route, "index.html")));
    const chips = Array.from(document.querySelectorAll("a.chip")).filter(
      (chip) => chip.querySelector(".spec").textContent === "Mage",
    );
    assert.equal(chips.length, 3);
    for (const name of ["Arcane", "Frost", "Fire"]) {
      const chip = chips.find((chip) => chip.textContent.includes(name));
      assert.ok(chip, route + " missing " + name);
      const url = new URL(chip.getAttribute("href"), "https://fixture.test");
      const dest = parseHTML(read(join(output, url.pathname, "index.html"))).document;
      const row =
        name === "Arcane"
          ? dest.querySelector('tr[aria-current="page"]')
          : dest.getElementById(url.hash.slice(1));
      assert.equal(row?.querySelector("th")?.firstChild.textContent, name);
    }
  }
});
