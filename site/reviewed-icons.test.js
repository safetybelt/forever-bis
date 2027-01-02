import assert from "node:assert/strict";
import test from "node:test";
import { runInNewContext } from "node:vm";
import { cpSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { parseHTML } from "linkedom";
import { build } from "./build.js";
import { fixtureIcons } from "./icons.js";
import { foreverTooltip } from "./reviewed-icons.js";
import { reviewIcon } from "./review-icon.js";
import reviews from "./reviewed-icons.json" with { type: "json" };

const pinA = "e9a5db42ee9843be35f5ce76a89b5a14b87a5e87",
  pinB = "b".repeat(40);
const newPin = "42da3818032aaf12d4391e0f897b075db0ad0c19";
const helm = { id: 280898, name: "Wildstalker's Helm", quality: "epic", icon: "" };
const helmIcon = "inv_helm_mail_raidhunterhyjalc60_d_01";
const shoulders = { id: 280876, name: "Grimstitch Spaulders", quality: "epic", icon: "" };
const shoulderIcon = "inv_shoulder_leather_raidroguehyjalc60_d_01";
const read = (path) => JSON.parse(readFileSync(path, "utf8"));
const write = (path, data) => writeFileSync(path, JSON.stringify(data));

test("Forever review requires the requested item to identify itself", () => {
  const url = "https://nether.wowhead.com/tooltip/item/280898?dataEnv=16&locale=0";
  const marker = "<!--i?280898:1:60:60-->";
  const response = { name: helm.name, quality: 4, icon: helmIcon, tooltip: marker };
  const jpeg = readFileSync(join(fixtureIcons, helmIcon + ".jpg"));
  assert.deepEqual(reviewIcon(helm, pinA, url, response, jpeg), {
    ...reviews.find((e) => e.id === helm.id),
    pins: [pinA],
  });
  for (const override of [
    { tooltip: "" },
    { tooltip: "<!--i?280876:1:60:60-->" },
    { tooltip: "<!--i?280876:1:60:60-->" + marker },
    { id: 280876 },
    { name: "Other" },
    { quality: 3 },
  ]) {
    assert.equal(reviewIcon(helm, pinA, url, { ...response, ...override }, jpeg), null);
  }
  assert.equal(reviewIcon(helm, pinA, url.replace("16", "1"), response, jpeg), null);
});

test("saved releases resolve their own reviewed artwork before local JPEG collection", async (t) => {
  const root = mkdtempSync(join(tmpdir(), "reviewed-icons-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const results = join(root, "results"),
    output = join(root, "site");
  cpSync(join(import.meta.dirname, "fixtures/with-tanks"), results, { recursive: true });
  const manifest = join(results, "run.json"),
    list = join(results, "specs/mage/dps.json");
  const run = read(manifest),
    data = read(list),
    item = data.best.gear[0];
  const a = reviews.find((e) => e.id === helm.id),
    b = { ...a, pins: [pinB], icon: "inv_helmet_03" };
  async function check(pin, identity, expected, iconReviews) {
    Object.assign(item, identity);
    run.upstream_commit = pin;
    write(manifest, run);
    write(list, data);
    await build({ results, output, iconSource: fixtureIcons, iconReviews });
    const html = readFileSync(join(output, "specs/mage/index.html"), "utf8");
    const { document } = parseHTML(html);
    const icon = document.querySelector('.gear tr[data-slot="ItemSlotHead"] td .item > i');
    assert.equal(icon.getAttribute("data-i"), expected);
    if (expected)
      assert.deepEqual(
        readFileSync(join(output, "icons", expected + ".jpg")),
        readFileSync(join(fixtureIcons, expected + ".jpg")),
      );
    assert.deepEqual(read(join(output, "results/specs/mage/dps.json")), read(list));
  }
  await check(newPin, shoulders, shoulderIcon);
  await check(newPin, helm, helmIcon);
  await check(pinA, shoulders, shoulderIcon);
  await check(pinA, helm, helmIcon);
  await check(pinB, helm, null, [a]);
  const both = [a, b];
  await check(pinB, helm, b.icon, both);
  await check(pinA, helm, helmIcon, both);
  await check("c".repeat(40), { ...helm, icon: "inv_helmet_41" }, "inv_helmet_41", both);
  await check(pinA, helm, helmIcon, both);
  await check(undefined, helm, null, both);
  await check(pinA, helm, null, [a, { ...b, pins: [pinA] }]);
  await check(pinA, helm, null, [{ ...a, returnedId: shoulders.id }]);
  await check(pinA, helm, null, [{ ...a, tooltipUrl: undefined }]);
  for (const override of [
    { id: 1 },
    { name: "Other" },
    { quality: "rare" },
    { quality: undefined },
  ]) {
    await check(pinA, { ...helm, ...override }, null, both);
  }
  await check(pinA, helm, null, [{ ...a, icon: "unavailable" }]);
});

test("Rogue crafted shoulders need their own review before sharing equipped artwork", async (t) => {
  const root = mkdtempSync(join(tmpdir(), "rogue-shoulders-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const results = join(root, "results");
  const output = join(root, "site");
  cpSync(join(import.meta.dirname, "fixtures/with-tanks"), results, { recursive: true });
  const list = join(results, "specs/rogue/dps.json");
  const data = read(list);
  const slot = "ItemSlotShoulder";
  const crafted = { ...shoulders, id: 273930 };
  data.best.gear.push({ ...shoulders, slot, sources: [{ category: "raid" }], restrictions: [] });
  data.alternatives[slot] = [
    {
      ...data.alternatives.ItemSlotHead[0],
      item: { ...crafted, slot, sources: [{ category: "crafted" }], restrictions: [] },
    },
  ];
  write(list, data);

  const equippedReview = reviews.find((entry) => entry.id === shoulders.id);
  const jpeg = readFileSync(join(fixtureIcons, shoulderIcon + ".jpg"));
  const response = read(join(import.meta.dirname, "fixtures/tooltip-273930.json"));
  const craftedReview = reviewIcon(crafted, newPin, foreverTooltip(crafted.id), response, jpeg);
  assert.ok(craftedReview);
  const savedReview = reviews.find((entry) => entry.id === crafted.id);
  assert.ok(savedReview.pins.includes(newPin));
  assert.ok(savedReview.pins.includes(pinA));
  assert.deepEqual(craftedReview, {
    ...savedReview,
    pins: [newPin],
  });

  const image = `url("/icons/${shoulderIcon}.jpg")`;
  for (const iconReviews of [[equippedReview], [equippedReview, craftedReview]]) {
    await build({ results, output, iconSource: fixtureIcons, iconReviews });
    const { document, window } = parseHTML(
      readFileSync(join(output, "specs/rogue/index.html"), "utf8"),
    );
    runInNewContext(readFileSync(join(output, "filter.js"), "utf8"), {
      document,
      window,
      location: new URL("https://fixture.test/specs/rogue/"),
      URL,
      URLSearchParams,
      atob,
      btoa,
    });
    const panel = document.getElementById("alt-" + slot);
    panel.open = true;
    panel.setAttribute("open", "");
    panel.dispatchEvent(new window.Event("toggle", { bubbles: true }));
    const equippedIcon = document.querySelector(
      `tr[data-slot="${slot}"] a[href$="item=280876"] > i`,
    );
    const craftedIcon = panel.querySelector(
      'tr[data-rank]:not([hidden]) td:first-child a[href$="item=273930"] > i',
    );
    assert.equal(equippedIcon.style.backgroundImage, image);
    assert.equal(
      craftedIcon.style.backgroundImage || null,
      iconReviews.includes(craftedReview) ? image : null,
    );
    assert.deepEqual(readFileSync(join(output, "icons", shoulderIcon + ".jpg")), jpeg);
  }
});
