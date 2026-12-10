import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import test from "node:test";
import { continuation, restoreTarget, resumeContext, segmentDeadline, specOutcomes, trim } from "./dps-segment.mjs";

test("unfinished final segment dispatches; the continuation limit retains work for manual resume", () => {
  assert.equal(continuation(false, 0, 3), "dispatch");
  assert.equal(continuation(false, 2, 3), "dispatch");
  assert.equal(continuation(false, 3, 3), "issue");
  assert.equal(continuation(true, 3, 3), "complete");
});

test("trim expires unused runs then removes oldest use until under budget", t => {
  const dir = mkdtempSync(join(tmpdir(),"bis-cache-"));
  t.after(() => rmSync(dir,{recursive:true,force:true}));
  writeFileSync(join(dir,"runs.json"), JSON.stringify(["old","prior"]));
  for (const [id,bytes] of [["old",10],["prior",600000],["current",600000]]) {
    writeFileSync(join(dir,id+".sim"), JSON.stringify({LastUsed:id})+"\n"+"x".repeat(bytes));
  }
  trim(dir,"current",{keep_runs:2,max_mb_per_spec:1});
  assert.deepEqual(readdirSync(dir).sort(), ["current.sim","runs.json"]);
});

test("unfinished target finishes across segments with room for less than one answer", t => {
  const dir = mkdtempSync(join(tmpdir(), "bis-resume-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const cache = join(dir, ".build/simulations");
  const state = join(dir, ".build/acceptance/state");
  const reports = join(dir, ".build/acceptance/reports");
  for (const path of [cache, state, reports, join(dir, "config")]) mkdirSync(path, { recursive: true });
  const budget = 128;
  writeFileSync(join(dir, "config/settings.json"), JSON.stringify({ cache: { keep_runs: 2, max_mb_per_spec: budget / 2**20 } }));
  const requests = ["a", "b", "c"].map(id => id.repeat(64));
  const executed = [];
  const answers = requests.map(key => JSON.stringify({ LastUsed: "first" }) + "\n" + key.repeat(3));
  // Each runner has time for one new call. On the fourth pass the target
  // must reach its final snapshot entirely through replay.
  for (let segment = 0; segment <= requests.length; segment++) {
    restoreTarget(join(state, "active-answers"), cache);
    const journal = [];
    let ran = false;
    for (const [index, key] of requests.entries()) {
      const path = join(cache, key + ".sim");
      if (!existsSync(path)) {
        if (ran) break;
        executed.push(key);
        writeFileSync(path, answers[index]);
        ran = true;
      }
      assert.equal(readFileSync(path, "utf8"), answers[index]);
      journal.push(JSON.stringify({ key }));
    }
    assert.equal(journal.length, Math.min(segment + 1, requests.length));
    writeFileSync(join(state, "active.json"), JSON.stringify({ id: "target", offset: 0 }));
    writeFileSync(join(reports, "calls.jsonl"), journal.join("\n") + "\n");
    execFileSync(process.execPath, [resolve("scripts/dps-segment.mjs"), "trim"], {
      cwd: dir, env: { ...process.env, GITHUB_RUN_ID: String(segment) }
    });
    const bytes = readdirSync(cache).reduce((sum, file) => sum + statSync(join(cache, file)).size, 0);
    assert.ok(bytes <= budget);
  }
  assert.deepEqual(executed, requests);
});

test("segment clock includes setup and restore", () => {
  const start = Date.parse("2026-12-10T00:00:00Z");
  const simulateStarts = start + 20 * 60000;
  assert.equal(Date.parse(segmentDeadline(start, 320)) - simulateStarts, 300 * 60000);
});

test("partial failure continues only unfinished healthy specs, including after a lost dispatch", () => {
  const outcomes = specOutcomes(["warrior", "warlock", "hunter", "mage"], [
    { spec: "warrior", status: "failure" }, { spec: "warlock", status: "incomplete" },
    { spec: "hunter", status: "incomplete" }, { spec: "hunter", status: "complete" }
  ]);
  assert.deepEqual(outcomes, { pending: ["warlock"], failed: ["warrior", "mage"] });
  const report = { ...outcomes, run_id: "1", workflow_run: "2", revision: "old", continuation: 1, minutes: "120" };
  const fresh = { logical: "4", revision: "new", previous: "", minutes: "", continuation: 0 };
  assert.deepEqual(resumeContext(fresh, report), {
    logical: "1", revision: "old", previous: "2", minutes: "120", continuation: 2, pending: ["warlock"]
  });
  assert.equal(resumeContext(fresh, { ...report, pending: [] }), fresh);
});
