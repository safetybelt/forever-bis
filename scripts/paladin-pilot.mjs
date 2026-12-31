import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

import { validateAnswer } from "./target-checkpoint.mjs";

const baseline = "282cec15090cef7c1c118b4514816059728493b5";
const spec = "protection_paladin";
const builds = ["shieldsworn", "toughness"];
export const cutoff = Date.parse("2026-12-31T06:30:00Z");
const root = resolve(".build/paladin");
const json = path => JSON.parse(readFileSync(path, "utf8"));
const save = (path, data) => writeFileSync(path, JSON.stringify(data) + "\n");
const git = (...args) => execFileSync("git", args, { encoding: "utf8" }).trim();

export function windowAt(now, resume) {
  const hard = Math.min(cutoff, now + resume.segment_minutes * 60000);
  const soft = hard - resume.max_call_minutes * 60000;
  return now < soft ? { hard, soft } : null;
}

function validateBaseline() {
  assert.equal(git("diff", "--name-only", baseline, "HEAD", "--", "config", "results", "go.mod"), "");
  const run = json("results/run.json");
  assert.equal(run.run_id, "52706868382");
  assert.equal(run.status, "complete");
  assert.equal(run.schema_version, 8);
  assert.ok(readFileSync("go.mod", "utf8").includes("// " + run.upstream_commit));
  assert.equal(git("diff", "--name-only", run.commit, baseline, "--", "config"), "");
  assert.deepEqual(json("config/scenarios/" + spec + ".json").builds.map(b => b.id), builds);
  for (const [id, row] of Object.entries(run.specs)) {
    if (row.role === "dps") {
      assert.equal(row.lists.dps, "complete");
      assert.ok(existsSync("results/specs/" + id + "/dps.json"));
    }
  }
  // Require the archived leader measurement before invoking the floor reader,
  // which can otherwise simulate an older winner that lacks TPS samples.
  const leader = json("results/tierlist.json").dps.entries[0];
  const winner = json("results/specs/rogue/dps.json").other_race_bis;
  assert.deepEqual([leader.spec, leader.build, leader.race], ["rogue", winner.build, winner.race]);
  assert.equal(leader.wowsims_link, winner.best.wowsims_link);
  assert.ok(winner.best.metrics.tps.Samples > 0);
  const floor = JSON.parse(execFileSync(".build/bis", ["-tank-survival-floor", "results"]));
  assert.equal(floor.tps_rule, "melee_110");
  assert.equal(floor.tps_min, winner.best.metrics.tps.Mean / 1.1);
  return { baseline, revision: git("rev-parse", "HEAD"), run: run.run_id, pin: run.upstream_commit,
    floor, as_of: new Date().toISOString(), logical: process.env.GITHUB_RUN_ID, cutoff: new Date(cutoff).toISOString() };
}

export function checkpoint(dir, build) {
  const journal = readFileSync(join(dir, "calls.jsonl"), "utf8").trim().split("\n").map(line => JSON.parse(line));
  for (const key of new Set(journal.map(event => event.key).filter(Boolean))) {
    assert.match(key, /^[0-9a-f]{64}$/);
    validateAnswer(join(dir, "simulations"), key + ".sim", true);
  }
  if (build) {
    const progress = journal.findLast(row => row.survival_progress)?.survival_progress;
    assert.equal(progress?.build, spec + "/" + build);
    save(join(dir, "resumed-from.json"), { survival_progress: progress });
  }
}

function execute(args, soft, hard, logical) {
  return new Promise((accept, reject) => {
    // The Linux watchdog stays active even while Node verifies a sibling's checkpoint.
    const child = spawn("bash", ["scripts/paladin-watchdog.sh", String(soft), String(hard), ".build/bis", ...args], {
      stdio: "inherit", env: { ...process.env, LOGICAL: logical, SEGMENT_DEADLINE: new Date(soft).toISOString() }
    });
    child.once("error", reject);
    child.once("close", (code, signal) => {
      if (code === 75) accept(false);
      else if (code === 0) accept(true);
      else reject(Error("bis stopped: " + (signal || code)));
    });
  });
}

export async function pilot(metadata, dir, settings, run = execute, now = Date.now) {
  const lists = join(dir, "lists");
  const targets = join(dir, "targets");
  async function segment(id, args, build) {
    const limits = windowAt(now(), settings);
    if (!limits) return "declined";
    const work = join(dir, id);
    mkdirSync(work, { recursive: true });
    if (!await run([...args, "-dir", work, "-as-of", metadata.as_of], limits.soft, limits.hard, metadata.logical)) return "declined";
    if (existsSync(join(work, "incomplete"))) {
      checkpoint(work, build);
      return "unfinished";
    }
    return "complete";
  }
  const progress = {};
  for (const kind of ["tank-survival", "tank-threat"]) {
    const survival = kind === "tank-survival";
    const dependency = survival ? { DPSRun: "results" } : { SurvivalRun: lists };
    const jobs = await Promise.allSettled(builds.map(async build => {
      const id = [spec, build, kind].join("-");
      progress[id] = await segment(id, ["-target", JSON.stringify({ kind, spec, build, ...dependency })], survival && build);
      if (progress[id] === "complete") {
        const output = join(dir, id, "output");
        assert.ok(json(join(output, "checks.json")).some(c => c.name === "local optimum" && c.passed && !c.skipped));
        mkdirSync(join(targets, id), { recursive: true });
        copyFileSync(join(output, "result.json"), join(targets, id, "result.json"));
      }
    }));
    save(join(dir, "progress.json"), progress);
    for (const job of jobs) if (job.status === "rejected") throw job.reason;
    if (Object.values(progress).some(status => status !== "complete")) return "paused";
    const id = kind + "-races";
    progress[id] = await segment(id, ["-compose", spec, "-targets", targets, "-output", lists,
      survival ? "-dps-run" : "-survival-run", survival ? "results" : lists]);
    save(join(dir, "progress.json"), progress);
    if (progress[id] !== "complete") return "paused";
    json(join(lists, "specs", spec, kind + ".json"));
  }
  return "complete";
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const settings = json("config/settings.json").resume;
  mkdirSync(root);
  if (process.env.GITHUB_RUN_ATTEMPT !== "1" || !windowAt(Date.now(), settings)) {
    save(join(root, "outcome.json"), "declined");
  } else {
    const metadata = validateBaseline();
    save(join(root, "context.json"), metadata);
    const outcome = await pilot(metadata, root, settings);
    save(join(root, "outcome.json"), outcome);
  }
}
