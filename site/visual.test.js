import assert from "node:assert/strict";
import {
  copyFileSync,
  existsSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  statSync,
  mkdirSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { gunzipSync } from "node:zlib";
import test from "node:test";
import { parseHTML } from "linkedom";
import { build } from "./build.js";
import { copyIcons, fixtureIcons } from "./icons.js";
import { itemLink } from "./items.js";
import { PAGE_LIMIT_BYTES } from "./page-limit.js";

const site = import.meta.dirname;
const read = (path) => readFileSync(path, "utf8");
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
function scratch(t) {
  const root = mkdtempSync(join(tmpdir(), "armory-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  return root;
}
test("Every rendered item uses its quality and a local icon or placeholder", async (t) => {
  const root = scratch(t),
    results = join(site, "fixtures/with-tanks");
  let requests = 0;
  await build({
    results,
    output: root,
    iconSource: fixtureIcons,
    fetchIcon: () => {
      requests++;
      throw Error("unexpected request");
    },
  });
  assert.equal(requests, 0);
  const art = new Map();
  function collect(obj) {
    if (!obj || typeof obj !== "object") return;
    if (obj.id && obj.quality) art.set(obj.id, obj);
    for (const v of Object.values(obj)) collect(v);
  }
  for (const path of readdirSync(results, { recursive: true }).filter((p) => p.endsWith(".json")))
    collect(JSON.parse(read(join(results, path))));
  const used = new Set(),
    colors = new Set();
  for (const path of readdirSync(root, { recursive: true }).filter((p) => p.endsWith(".html"))) {
    const { document } = parseHTML(read(join(root, path)));
    const names = document.querySelectorAll(
      'a[href*="wowhead.com/forever/item="],a[href^="#alt-"]',
    );
    assert.equal(names.length, document.querySelectorAll(".item > i").length, path);
    for (const link of names) {
      const item = link.href.startsWith("#")
        ? [...art.values()].find((i) => i.name === link.textContent)
        : art.get(Number(link.href.split("=").at(-1)));
      assert.ok(item, link.outerHTML);
      const quality = "q" + qualities.indexOf(item.quality);
      const icon = link.firstElementChild;
      assert.ok(link.classList.contains(quality) && icon.matches("i"), link.outerHTML);
      assert.equal(icon.textContent, "");
      colors.add(quality);
      const available = ["inv_helmet_41", "inv_helmet_03"].includes(item.icon);
      assert.equal(icon.getAttribute("data-i"), available ? item.icon : null);
      if (available) used.add(item.icon + ".jpg");
    }
    for (const resource of document.querySelectorAll("script[src],img[src],link[rel=stylesheet]"))
      assert.match(resource.getAttribute("src") ?? resource.getAttribute("href"), /^\/(?!\/)/);
  }
  assert.equal(colors.size, 8);
  assert.deepEqual(readdirSync(join(root, "icons")).sort(), [...used].sort());
  const { document } = parseHTML(read(join(root, "index.html")));
  const ranks = JSON.parse(read(join(results, "tierlist.json")));
  const sections = document.querySelectorAll("main>section:not(.hero)");
  assert.equal(sections.length, 2);
  for (const [i, role] of ["dps", "tank"].entries()) {
    const section = sections[i];
    const chips = [...section.querySelectorAll(".chip")];
    assert.deepEqual(
      chips.map((c) => c.href.split("/")[2]),
      ranks[role].entries.map((e) => e.spec),
    );
    for (const chip of chips) assert.match(chip.querySelector("small").textContent, /^[\d,]+\.\d$/);
  }
});
test("Published and fixture spec pages stay below the page size limit", async (t) => {
  const output = scratch(t);
  for (const results of [
    join(site, "../results"),
    join(site, "fixtures/dps-only"),
    join(site, "fixtures/with-tanks"),
  ]) {
    // A checkout before the first publication has no actual spec pages.
    await build({ results, output, iconSource: fixtureIcons });
    for (const path of readdirSync(output, { recursive: true }).filter(
      (p) => p.startsWith("specs") && p.endsWith("index.html"),
    )) {
      const bytes = statSync(join(output, path)).size;
      assert.ok(bytes < PAGE_LIMIT_BYTES, `${results}/${path}: ${bytes} bytes`);
    }
  }
});
test("Full-size spec pages with identical groups and all available icons stay below the page size limit", async (t) => {
  // Saved run 49692453810 with #236's measured alternatives, including Moonkin back and legs.
  // The fixture retains the full DPS lists and the warnings rendered on these three pages.
  const docs = JSON.parse(gunzipSync(readFileSync(join(site, "fixtures/identical-size.json.gz"))));
  const root = scratch(t),
    results = join(root, "results"),
    iconSource = join(root, "icons"),
    output = join(root, "dist");
  const iconsByID = new Map();
  function collect(value) {
    if (!value || typeof value !== "object") return;
    if (value.id && value.icon) iconsByID.set(value.id, value.icon);
    for (const child of Object.values(value)) collect(child);
  }
  for (const [name, doc] of Object.entries(docs)) {
    const file = join(results, name);
    mkdirSync(dirname(file), { recursive: true });
    writeFileSync(file, JSON.stringify(doc));
    collect(doc);
  }
  mkdirSync(iconSource);
  for (const name of new Set(iconsByID.values())) {
    assert.match(name, /^[a-z0-9_-]+$/);
    copyFileSync(join(fixtureIcons, "inv_helmet_41.jpg"), join(iconSource, name + ".jpg"));
  }
  await build({ results, output, iconSource });
  for (const spec of Object.keys(docs["run.json"].specs)) {
    const html = read(join(output, "specs", spec, "index.html"));
    const { document } = parseHTML(html);
    assert.ok(document.querySelector(".identical li"), spec);
    for (const item of document.querySelectorAll('a[href*="wowhead.com/forever/item="]')) {
      const icon = iconsByID.get(Number(item.href.split("=").at(-1)));
      assert.equal(item.firstElementChild.getAttribute("data-i"), icon ?? null, item.href);
    }
    const bytes = Buffer.byteLength(html);
    assert.ok(bytes < PAGE_LIMIT_BYTES, `${spec}: ${bytes} bytes`);
  }
});
test("Full-size build pages retain identical groups, icons and compact race data", async (t) => {
  const docs = JSON.parse(gunzipSync(readFileSync(join(site, "fixtures/identical-size.json.gz"))));
  const root = scratch(t),
    results = join(root, "results"),
    output = join(root, "out");
  // Put the full-sized published rows on another build, too, to exercise that route at scale.
  const spec = "dps_warrior";
  const list = docs[`specs/${spec}/dps.json`];
  const other = list.talent_comparison.find((b) => b.id !== list.build);
  Object.assign(other, {
    best: list.best,
    alternatives: list.alternatives,
    alternative_slots: list.alternative_slots,
    restricted_alternatives: list.restricted_alternatives,
    race_comparison: list.race_comparison.map((row) => ({ ...row, change_from_bis: row.change })),
  });
  for (const [name, doc] of Object.entries(docs)) {
    const path = join(results, name);
    mkdirSync(dirname(path), { recursive: true });
    writeFileSync(path, JSON.stringify(doc));
  }
  const icons = join(root, "icons");
  mkdirSync(icons);
  for (const [, icon] of JSON.stringify(docs).matchAll(/"icon":"([a-z0-9_-]+)"/g))
    if (!existsSync(join(icons, icon + ".jpg")))
      copyFileSync(join(fixtureIcons, "inv_helmet_41.jpg"), join(icons, icon + ".jpg"));
  await build({ results, output, iconSource: icons });
  for (const path of [`specs/${spec}`, `specs/${spec}/builds/${other.id}`]) {
    const html = read(join(output, path, "index.html"));
    const { document } = parseHTML(html);
    assert.ok(document.querySelector(".identical li [data-i]"));
    const bytes = Buffer.byteLength(html);
    assert.ok(bytes < PAGE_LIMIT_BYTES, `${path}: ${bytes} bytes`);
    assert.ok(Buffer.byteLength(document.querySelector("#race-data").outerHTML) <= 20000);
  }
});
test("Only valid, rendered icon names are fetched, retried and cached", async (t) => {
  const root = scratch(t),
    output = join(root, "dist"),
    cache = join(root, "cache");
  mkdirSync(output);
  const pages = () =>
    new Map([
      [
        "gear",
        ["../escape", "never", "valid", "valid", "retry"]
          .map((icon) => itemLink({ id: 1, name: "Example", quality: "epic", icon }))
          .join(""),
      ],
    ]);
  const calls = [];
  const jpg = readFileSync(join(fixtureIcons, "inv_helmet_41.jpg"));
  const options = {
    cache,
    fetchIcon: async (url, { signal }) => {
      assert.ok(signal instanceof AbortSignal);
      calls.push(url);
      if (
        url.endsWith("never.jpg") ||
        (url.endsWith("retry.jpg") && calls.filter((s) => s === url).length === 1)
      )
        throw Error("offline");
      return new Response(jpg);
    },
  };
  const first = pages();
  await copyIcons(first, output, options);
  const url = (name) => "https://wow.zamimg.com/images/wow/icons/medium/" + name + ".jpg";
  assert.deepEqual(calls.sort(), ["never", "never", "retry", "retry", "valid"].map(url));
  assert.deepEqual(readdirSync(join(output, "icons")).sort(), ["retry.jpg", "valid.jpg"]);
  const { document } = parseHTML(first.get("gear"));
  assert.deepEqual(
    Array.from(document.querySelectorAll("[data-i]"), (icon) => icon.dataset.i),
    ["valid", "valid", "retry"],
  );
  calls.length = 0;
  await copyIcons(pages(), output, options);
  assert.deepEqual(calls, [url("never"), url("never")]);
  for (const item of [{}, { quality: "rare" }, { icon: "valid" }]) {
    const pages = new Map([["old", itemLink({ id: 1, name: "Old", ...item })]]);
    await copyIcons(pages, output, { iconSource: fixtureIcons });
    assert.match(pages.get("old"), /class="item q1".*<i><\/i>/);
    assert.doesNotMatch(pages.get("old"), /data-i=/);
  }
});

// Use the actual stylesheet, including the darkest text and the lightest
// background of each gradient. Relative luminance uses linear sRGB.
test("Armory text colors have at least 4.5:1 contrast on their surfaces", () => {
  const css = read(join(site, "style.css"));
  const variables = new Map(
    [...css.matchAll(/(--[\w-]+):\s*(#[a-f0-9]{6})/gi)].map((m) => [m[1], m[2]]),
  );
  function rgb(hex) {
    return hex
      .slice(1)
      .match(/../g)
      .map((x) => Number.parseInt(x, 16) / 255);
  }
  function luminance(rgb) {
    return rgb
      .map((c) => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4))
      .reduce((n, c, i) => n + c * [0.2126, 0.7152, 0.0722][i], 0);
  }
  const variable = (name) => rgb(variables.get("--" + name));
  const blend = (fg, bg, p) => fg.map((c, i) => p * c + (1 - p) * bg[i]);
  function check(fg, bg, label, minimum = 4.5) {
    const a = luminance(fg) + 0.05,
      b = luminance(bg) + 0.05;
    assert.ok(Math.max(a, b) / Math.min(a, b) >= minimum, label);
  }
  function color(value) {
    return value.startsWith("#") ? rgb(value) : variable(value.match(/var\(--([\w-]+)\)/)[1]);
  }
  const surfaces = ["ground", "surface", "reference", "control"].map(variable);
  for (const m of css.matchAll(/(?:^|[;{\s])color:\s*(#[a-f0-9]{6}|var\(--[\w-]+\))/gim)) {
    if (["var(--dark)", "var(--class-color)"].includes(m[1])) continue;
    for (const bg of surfaces) check(color(m[1]), bg, m[0]);
  }
  for (const [, hex] of css.matchAll(/--class-color:\s*(#[a-f0-9]{6})/gi)) {
    const fg = rgb(hex),
      tint = blend(fg, variable("surface"), 0.1);
    for (const bg of [...surfaces, tint]) check(fg, bg, hex);
    for (const c of ["ink", "muted", "gold"]) check(variable(c), tint, c + " on " + hex);
    check(variable("dark"), fg, "button " + hex);
  }
  for (const m of css.matchAll(/\.tier\s*\{[^}]*background:\s*(#[a-f0-9]{6})/gi))
    check(variable("dark"), rgb(m[1]), "tier " + m[1]);
  for (const m of css.matchAll(
    /\.(raid|dungeon|crafted|quest|vendor|reputation|world_drop|pvp|unknown)\s*\{\s*color:\s*([^;}]+)/g,
  )) {
    const fg = color(m[2].trim());
    check(fg, blend(fg, variable("ground"), 0.1), m[1]);
    // An on source chip is tinted 18% with its tag color over the surface; its
    // text and check mark are ink and its dot is the tag color (3:1 for graphics).
    const chip = blend(fg, variable("surface"), 0.18);
    check(variable("ink"), chip, "ink on " + m[1] + " chip");
    check(fg, chip, m[1] + " dot", 3);
    // An off chip has no fill: hollow dot on the page ground, muted text.
    check(fg, variable("ground"), m[1] + " hollow dot", 3);
  }
  check(variable("muted"), variable("ground"), "off chip text");
});

test("Source chips keep their width and show the check mark only when on", () => {
  const css = read(join(site, "style.css"));
  const rule = (selector) => {
    const at = css.indexOf(selector + " {");
    assert.ok(at >= 0, selector);
    return css.slice(at, css.indexOf("}", at));
  };
  assert.match(rule(".sources .check"), /display:\s*inline-block/);
  assert.match(rule(".sources .check"), /width:\s*[\d.]+rem/);
  // Hidden with visibility, never display: none, so the reserved space stays.
  assert.match(rule('.sources button[aria-pressed="false"] .check'), /visibility:\s*hidden/);
  assert.doesNotMatch(css, /\.check[^{]*\{[^}]*display:\s*none/);
  assert.match(rule('.sources button[aria-pressed="false"] i'), /background:\s*transparent/);
  assert.match(
    rule('.sources button[aria-pressed="false"] i'),
    /box-shadow:\s*inset[^;]*var\(--tag\)/,
  );
  assert.match(rule('.sources button[aria-pressed="true"]'), /border-color:\s*var\(--tag\)/);
  assert.match(rule('.sources button[aria-pressed="false"]'), /border-color:\s*var\(--line\)/);
  assert.match(rule(".source-summary:empty"), /display:\s*none/);
});
