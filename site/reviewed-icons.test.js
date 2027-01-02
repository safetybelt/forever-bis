import assert from "node:assert/strict";
import test from "node:test";
import { cpSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { parseHTML } from "linkedom";
import { build } from "./build.js";
import { fixtureIcons } from "./icons.js";
import { reviewIcon } from "./review-icon.js";
import reviews from "./reviewed-icons.json" with { type: "json" };

const pinA = "e9a5db42ee9843be35f5ce76a89b5a14b87a5e87",
  pinB = "b".repeat(40);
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
  assert.deepEqual(
    reviewIcon(helm, pinA, url, response, jpeg),
    reviews.find((e) => e.id === helm.id),
  );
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
