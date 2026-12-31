import { createHash } from "node:crypto";
import { gzipSync } from "node:zlib";
import test from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { checkpoint, cutoff, pilot, windowAt } from "./paladin-pilot.mjs";
import { resumeContext } from "./dps-segment.mjs";

const settings = { segment_minutes: 320, max_call_minutes: 30 };
const admission = Date.parse("2027-01-01T06:00:00Z");
const context = { as_of: "2027-01-01T01:00:00Z", logical: "42" };
const json = path => JSON.parse(readFileSync(path));
function temp(t) {
  const dir = mkdtempSync(join(tmpdir(), "paladin-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  return dir;
}

test("a delayed pilot declines both builds, and ordinary DPS starts independently", async t => {
  const dir = temp(t);
  assert.equal(cutoff, Date.parse("2027-01-01T06:30:00Z"));
  assert.equal(windowAt(admission, settings), null);
  assert.equal(windowAt(cutoff - 30 * 60000 - 1, settings).hard, cutoff);
  assert.equal(await pilot(context, dir, settings, () => assert.fail("started late"), () => admission + 1), "paused");
  assert.deepEqual(Object.values(json(join(dir, "progress.json"))), ["declined", "declined"]);
  const workflow = readFileSync(".github/workflows/dps-acceptance.yml", "utf8").replaceAll("\r\n", "\n");
  const job = workflow.split("  paladin-pilot:\n")[1].split("  labeled:\n")[0];
  assert.match(workflow, /&& !inputs\.paladin_pilot/);
  assert.ok(job.includes("2027-01-01 06:00:00Z"));
  assert.match(job, /actions: read/);
  assert.doesNotMatch(job, /run-measurements|gh workflow|actions: write/);
  const dps = { logical: "43", specs: ["rogue"], publish: true };
  assert.deepEqual(resumeContext(dps, undefined), dps);
});

test("survival winners at admission close cannot start race composition or threat", async t => {
  const dir = temp(t);
  const tasks = [];
  const run = async (args, soft, hard) => {
    assert.equal(soft, admission);
    assert.equal(hard, cutoff);
    assert.equal(args[0], "-target");
    const task = JSON.parse(args[1]);
    assert.equal(task.kind, "tank-survival");
    tasks.push(task.build);
    const output = join(args[args.indexOf("-dir") + 1], "output");
    mkdirSync(output);
    writeFileSync(join(output, "result.json"), JSON.stringify({ build: task.build }));
    writeFileSync(join(output, "checks.json"), '[{"name":"local optimum","passed":true}]');
    return true;
  };
  assert.equal(await pilot(context, dir, settings, run, () => tasks.length < 2 ? admission - 1 : admission), "paused");
  assert.deepEqual(tasks, ["shieldsworn", "toughness"]);
  assert.equal(json(join(dir, "progress.json"))["tank-survival-races"], "declined");
});

test("a cutoff during survival preserves one winner and a restorable frontier", async t => {
  const dir = temp(t);
  const key = "a".repeat(64);
  const compressed = gzipSync(Buffer.from([8, 1]));
  const header = { Key: key, Checksum: createHash("sha256").update(compressed).digest("hex"), Duration: 1, Created: "42", LastUsed: "42" };
  const answer = Buffer.concat([Buffer.from(JSON.stringify(header) + "\n"), compressed]);
  const progress = { build: "protection_paladin/toughness", furthest: { completed: 2, planned: 5 } };
  const tasks = [];
  const run = async (args, soft, hard) => {
    assert.equal(hard, cutoff);
    assert.equal(soft, cutoff - 30 * 60000);
    const task = JSON.parse(args[1]);
    tasks.push(task);
    const work = args[args.indexOf("-dir") + 1];
    if (task.build === "toughness") {
      mkdirSync(join(work, "simulations"));
      writeFileSync(join(work, "simulations", key + ".sim"), answer);
      writeFileSync(join(work, "calls.jsonl"), JSON.stringify({ key }) + "\n" + JSON.stringify({ survival_progress: progress }));
      writeFileSync(join(work, "incomplete"), "segment limit");
    } else {
      mkdirSync(join(work, "output"));
      writeFileSync(join(work, "output", "result.json"), '{"build":"shieldsworn"}');
      writeFileSync(join(work, "output", "checks.json"), '[{"name":"local optimum","passed":true}]');
    }
    return true;
  };
  assert.equal(await pilot(context, dir, settings, run, () => cutoff - 31 * 60000), "paused");
  assert.deepEqual(tasks.map(t => t.kind), ["tank-survival", "tank-survival"]);
  const work = join(dir, "protection_paladin-toughness-tank-survival");
  assert.deepEqual(json(join(work, "resumed-from.json")), { survival_progress: progress });
  assert.deepEqual(readFileSync(join(work, "simulations", key + ".sim")), answer);
  writeFileSync(join(work, "simulations", key + ".sim"), answer.subarray(0, -2));
  assert.throws(() => checkpoint(work, "toughness"), /Invalid cached answer/);
  assert.ok(existsSync(join(dir, "targets", "protection_paladin-shieldsworn-tank-survival", "result.json")));
});

test("the independent watchdog refuses a late process and interrupts a running fixture", () => {
  const invoke = (admit, hard, ...args) => spawnSync("bash",
    ["scripts/paladin-watchdog.sh", String(admit), String(hard), ...args], { encoding: "utf8", timeout: 10000 });
  assert.equal(invoke(1, 2, "echo", "ran").status, 75);
  const now = Date.now();
  const result = invoke(now + 3000, now + 4000, "bash", "-c", "echo started; sleep 7; echo escaped");
  assert.ifError(result.error);
  assert.equal(result.stdout.trim(), "started");
  assert.notEqual(result.status, 0);
  assert.ok(Date.now() < now + 6500);
});

test("recovering an unfinished threat target skips completed survival work and validates both lists", async t => {
  const dir = temp(t);
  const prefix = "protection_paladin-";
  const progress = { "tank-survival-races": "complete" };
  for (const build of ["shieldsworn", "toughness"]) {
    for (const kind of ["tank-survival", "tank-threat"]) {
      const id = prefix + build + "-" + kind;
      const output = join(dir, id, "output");
      mkdirSync(output, { recursive: true });
      writeFileSync(join(output, "checks.json"), '[{"name":"local optimum","passed":true}]');
      writeFileSync(join(output, "result.json"), "{}");
      progress[id] = build === "toughness" && kind === "tank-threat" ? "unfinished" : "complete";
    }
  }
  writeFileSync(join(dir, "progress.json"), JSON.stringify(progress));
  const lists = join(dir, "lists", "specs", "protection_paladin");
  mkdirSync(lists, { recursive: true });
  writeFileSync(join(lists, "tank-survival.json"), "{}");
  const calls = [];
  const run = async args => {
    calls.push(args.slice(0, 2));
    if (args[0] === "-compose") writeFileSync(join(lists, "tank-threat.json"), "{}");
    return true;
  };
  assert.equal(await pilot(context, dir, settings, run, () => cutoff - 6000000), "complete");
  assert.equal(calls.length, 2);
  assert.deepEqual(JSON.parse(calls[0][1]).build, "toughness");
  assert.deepEqual(calls[1], ["-compose", "protection_paladin"]);
});
