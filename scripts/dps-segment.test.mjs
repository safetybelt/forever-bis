import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { execFileSync } from "node:child_process";
import { cpSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import test from "node:test";
import { referenceTargets } from "./dps-reference.mjs";
import { taskID } from "./dps-target.mjs";
import { workflowIntervals, journalMeasurements, cacheListBackoffMs, cleanRemote, continuation, restoreTarget, resumeContext, segmentDeadline, specOutcomes, trim, verifyTargetCoverage } from "./dps-segment.mjs";

test("job interval collection uses gh-compatible paginated arguments and projects every page",()=>{
  const result=workflowIntervals("123",(...args)=>{
    assert.deepEqual(args,["api","--paginate","repos/{owner}/{repo}/actions/runs/123/jobs?filter=all&per_page=100",
      "--jq","[.jobs[] | {id,runner_name,run_attempt,name,created_at,started_at,completed_at,conclusion}] | @json"]);
    return [1,2].map(id=>JSON.stringify([{id,run_attempt:id,runner_name:"runner-"+id}])).join("\n");
  });
  assert.deepEqual(result.map(({run,id,attempt,runner})=>[run,id,attempt,runner]),
    [["123",1,1,"runner-1"],["123",2,2,"runner-2"]]);
});

test("the journal records calibration as post-restore evidence",t=>{
  const dir=mkdtempSync(join(tmpdir(),"cache-ready-"));
  t.after(()=>rmSync(dir,{recursive:true,force:true}));
  const file=join(dir,"calls.jsonl");
  writeFileSync(file,[{at:123,stage:"calibration"},{timestamp_ms:250,policy:{policy_version:1}}].map(JSON.stringify).join("\n"));
  assert.equal(journalMeasurements(file,"build").alternatives_evidence.cache_ready_by_ms,123);
});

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
  const answers = requests.map(key => key.repeat(3));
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
        ran = true;
      } else {
        assert.equal(readFileSync(path, "utf8").split("\n")[1], answers[index]);
      }
      writeFileSync(path, JSON.stringify({ LastUsed: String(segment) }) + "\n" + answers[index]);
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

test("cache cleanup confirms the save, retries twice, and continues past failed or already deleted entries", t => {
  const ref = "refs/heads/main", prefix = "sims-mage-";
  const previous = [process.env.GITHUB_REF,process.env.PREFIX,process.env.KEY];
  const keys = ["GITHUB_REF","PREFIX","KEY"];
  t.after(()=>keys.forEach((key,i)=>previous[i]===undefined ? delete process.env[key] : process.env[key]=previous[i]));
  Object.assign(process.env,{GITHUB_REF:ref,PREFIX:prefix,KEY:prefix+"5"});
  const attempts = [], warnings = t.mock.method(console,"warn",()=>{});
  const github = (...args) => {
    if (args.includes("GET")) return JSON.stringify([{actions_caches:[1,2,3,4,5,6].map(id=>({id,ref,key:prefix+id}))}]);
    assert.ok(args.includes("DELETE"));
    const id = Number(args.at(-1).split("/").pop());
    attempts.push(id);
    if (id===2) throw Object.assign(Error("gh failed"),{stderr:"gh: Not Found (HTTP 404)"});
    if (id===1 || (id===3 && attempts.filter(n=>n===3).length<3)) throw Error("transient failure");
  };
  cleanRemote(github);
  assert.deepEqual(attempts,[1,1,1,2,3,3,3,4]);
  assert.equal(warnings.mock.callCount(),1);
  assert.match(warnings.mock.calls[0].arguments[0],/warning.*cache 1/);
  process.env.KEY = prefix+"unconfirmed";
  const waits = [];
  cleanRemote(github, ms=>waits.push(ms));
  assert.deepEqual(waits,cacheListBackoffMs);
  assert.equal(attempts.length,8);
  assert.equal(warnings.mock.callCount(),2);
  assert.match(warnings.mock.calls[1].arguments[0],/warning.*did not show saved key.*skipping cleanup/);
});

test("cache cleanup waits for a lagging cache list to show the saved key before deleting older entries", t => {
  const ref = "refs/heads/main", prefix = "sims-hunter-";
  const previous = [process.env.GITHUB_REF,process.env.PREFIX,process.env.KEY];
  const keys = ["GITHUB_REF","PREFIX","KEY"];
  t.after(()=>keys.forEach((key,i)=>previous[i]===undefined ? delete process.env[key] : process.env[key]=previous[i]));
  Object.assign(process.env,{GITHUB_REF:ref,PREFIX:prefix,KEY:prefix+"3"});
  const warnings = t.mock.method(console,"warn",()=>{});
  let lookups = 0;
  const deleted = [], waits = [];
  const github = (...args) => {
    if (args.includes("DELETE")) { deleted.push(Number(args.at(-1).split("/").pop())); return ""; }
    lookups++;
    // The just-saved entry appears on the third lookup, on a later page.
    const visible = lookups < 3 ? [1,2] : [1,2,3];
    return JSON.stringify([{actions_caches:visible.slice(0,2).map(id=>({id,ref,key:prefix+id}))},{actions_caches:visible.slice(2).map(id=>({id,ref,key:prefix+id}))}]);
  };
  cleanRemote(github, ms=>waits.push(ms));
  assert.equal(lookups,3);
  assert.deepEqual(waits,cacheListBackoffMs.slice(0,2));
  assert.deepEqual(deleted,[1,2]);
  assert.equal(warnings.mock.callCount(),0);
});

test("parallel targets require progress at a sim limit and resume after a canonical dependency wait", async t => {
  const dir = mkdtempSync(join(tmpdir(), "bis-parallel-progress-"));
  const cwd = process.cwd(), originalEnv = process.env;
  t.after(() => {
    process.env = originalEnv;
    process.chdir(cwd);
    rmSync(dir, { recursive: true, force: true });
  });
  const reports = join(dir, ".build/acceptance/reports");
  mkdirSync(reports, { recursive: true });
  mkdirSync(join(dir, "config/scenarios"), { recursive: true });
  cpSync("config/scenarios/mage.json", join(dir, "config/scenarios/mage.json"));
  cpSync("config/settings.json",join(dir,"config/settings.json"));
  cpSync("go.mod",join(dir,"go.mod"));
  const retired = join(dir,".build/baseline-pr83/results/dps-build-mage-fire");
  mkdirSync(retired,{recursive:true});
  writeFileSync(join(retired,"snapshot.json"),"{}");
  process.chdir(dir);
  process.env = { ...originalEnv, TASK: JSON.stringify({kind:"build", spec:"mage", build:"fire"}),
    MINUTES:"30", SEGMENT_STARTED_MS:String(Date.now()) };
  const { run } = await import("./dps-target.mjs?parallel-progress");
  const blocking = "segment limit before bulk (estimated 5m)";
  const simulate = events => (_binary,_args,options) => {
    assert.equal(options.env.GAP_REFERENCE,"");
    writeFileSync(join(reports, "incomplete"), blocking);
    writeFileSync(join(reports, "calls.jsonl"), events.map(e => JSON.stringify(e)).join("\n"));
    return { status: 0 };
  };
  for (const events of [[], [{at:1}, {hit:true}]]) {
    assert.throws(() => run(simulate(events)), {message: "No completed call: " + blocking});
  }
  run(simulate([{hit:true}, {hit:false}]));
  const state = join(dir, ".build/acceptance/state");
  const complete = join(state,"complete");
  assert.equal(existsSync(complete), false);

  process.env.TASK = JSON.stringify({kind:"fixed", spec:"mage", duration:420});
  process.env.GITHUB_OUTPUT = join(dir,"outputs");
  mkdirSync(join(dir,".build/acceptance/winners"));
  mkdirSync(state);
  Object.assign(process.env,{SPEC:"mage",TARGET_ID:"mage-fixed-420",JOB_STATUS:"success",SEGMENT:"1",
    GITHUB_STEP_SUMMARY:join(dir,"summary")});
  const {measure} = await import("./dps-segment.mjs?fixed-wait");
  const outcomes = () => {
    measure();
    const report = JSON.parse(readFileSync(join(reports,"run.json")));
    return specOutcomes(["mage"],[report],[],()=>true);
  };
  run(() => {
    writeFileSync(join(reports,"incomplete"),"waiting for canonical winners");
    writeFileSync(join(reports,"calls.jsonl"),[ {stage:"fixed 420 seconds",at:1}, {stage:"",at:2} ].map(e=>JSON.stringify(e)).join("\n"));
    return {status:0};
  });
  assert.equal(existsSync(complete),false);
  assert.equal(existsSync(join(reports,"output/done")),false);
  assert.deepEqual(outcomes(),{pending:["mage"],failed:[]});
  assert.throws(() => run(simulate([{hit:true}])), {message:"No completed call: "+blocking});

  run(() => {
    rmSync(join(reports,"incomplete"));
    mkdirSync(join(reports,"output"));
    return {status:0};
  });
  assert.equal(readFileSync(complete,"utf8"),"mage-fixed-420");
  assert.equal(readFileSync(join(reports,"output/done"),"utf8"),"mage-fixed-420");
  assert.deepEqual(outcomes(),{pending:[],failed:[]});
});

for (const [name, logical, checkpointFilters, filters] of [
  ["fresh single-build dispatch rejects another logical run's checkpoint and answers", "100", true, true],
  ["continuation rejects a checkpoint made with different relevance filters", "101", true, false],
]) {
  test(name, async t => {
    const cwd = process.cwd(), originalEnv = process.env;
    const dir = mkdtempSync(join(tmpdir(), "bis-private-state-"));
    t.after(() => {
      process.env = originalEnv;
      process.chdir(cwd);
      rmSync(dir, { recursive: true, force: true });
    });
    mkdirSync(join(dir, "config"));
    cpSync("config/settings.json", join(dir, "config/settings.json"));
    process.chdir(dir);
    const fresh = logical === "100";
    process.env = { ...originalEnv, GITHUB_EVENT_NAME: "workflow_dispatch", GITHUB_RUN_ID: fresh ? "101" : "103",
      GITHUB_REF_NAME: "branch", GITHUB_REPOSITORY_ID: "1", GITHUB_OUTPUT: join(dir, "outputs"),
      LOGICAL: "101", PREVIOUS: fresh ? "" : "101", SPEC: "mage", BUILD: "frost", REVISION: "frozen",
      RELEVANCE_FILTERS: String(filters) };
    const run = fresh ? 100 : 102;
    const { restoreState } = await import("./dps-segment.mjs?private-" + run);
    const answer = "a".repeat(64) + ".sim";
    restoreState((...args) => {
      if (args.includes("repos/{owner}/{repo}/actions/artifacts")) {
        return JSON.stringify([{ artifacts: [{ id: run, workflow_run: {
          id: run, head_branch: "branch", head_repository_id: 1
        } }] }]);
      }
      if (args[0] === "api") return JSON.stringify({ event: "workflow_dispatch", path: ".github/workflows/dps-acceptance.yml" });
      const dest = args.at(-1);
      mkdirSync(join(dest, "active-answers"), { recursive: true });
      writeFileSync(join(dest, "context.json"), JSON.stringify({ logical, revision: "frozen", build: "frost", relevance_filters: checkpointFilters }));
      writeFileSync(join(dest, "active.json"), JSON.stringify({ id: "target", offset: 0 }));
      writeFileSync(join(dest, "active-answers", answer), "saved answer");
    });
    const state = join(dir, ".build/acceptance/state");
    assert.equal(existsSync(join(state, "active.json")), false);
    assert.equal(existsSync(join(state, "active-answers", answer)), false);
    assert.deepEqual(JSON.parse(readFileSync(join(state, "context.json"))), {
      revision: "frozen", logical: "101", build: "frost", relevance_filters: filters
    });
  });
}

test("recovery replays moved answers from a cancelled continuation newer than its handoff", async t => {
  const dir = mkdtempSync(join(tmpdir(), "bis-checkpoint-"));
  const cwd = process.cwd();
  const originalEnv = process.env;
  t.after(() => {
    process.env = originalEnv;
    process.chdir(cwd);
    rmSync(dir, { recursive: true, force: true });
  });
  mkdirSync(join(dir, "config"));
  cpSync("config/settings.json", join(dir, "config/settings.json"));
  process.chdir(dir);
  const context = { logical: "100", revision: "frozen", build: "frost", relevance_filters: true };
  const handoff = { ...context, run_id: "100", workflow_run: "100", spec: "mage", pending: ["mage"], continuation: 0 };
  const resumed = resumeContext({ logical: "104" }, handoff);
  process.env = { ...originalEnv, GITHUB_RUN_ID: "104", GITHUB_REPOSITORY_ID: "1",
    GITHUB_REF_NAME: "branch", GITHUB_EVENT_NAME: "workflow_dispatch", GITHUB_OUTPUT: join(dir, "outputs"),
    SPEC: resumed.spec, BUILD: resumed.build, LOGICAL: resumed.logical, REVISION: resumed.revision, PREVIOUS: resumed.previous };

  const cache = join(dir, "cache");
  mkdirSync(cache);
  const keys = ["a".repeat(64), "b".repeat(64)];
  const executed = [];
  function replay(key, run) {
    const file = join(cache, key + ".sim");
    if (!existsSync(file)) {
      executed.push(key);
      writeFileSync(file, JSON.stringify({ LastUsed: run }) + "\nanswer for " + key);
    }
    return readFileSync(file, "utf8").split("\n")[1];
  }
  const answers = run => join(dir, run, "active-answers");
  function checkpoint(run, keys) {
    mkdirSync(join(dir, run), { recursive: true });
    writeFileSync(join(dir, run, "context.json"), JSON.stringify(context));
    writeFileSync(join(dir, run, "active.json"), JSON.stringify({ id: "target", offset: 0 }));
    for (const key of keys) replay(key, run);
    trim(cache, run, { keep_runs: 2, max_mb_per_spec: 0 }, answers(run), new Set(keys));
  }
  checkpoint("100", keys.slice(0, 1));
  cpSync(answers("100"), answers("101"), { recursive: true });
  restoreTarget(answers("101"), cache);
  checkpoint("101", keys); // B saves state and is cancelled before publishing a report.
  cpSync(join(dir, "101"), join(dir, "102"), { recursive: true });
  writeFileSync(join(dir, "102/context.json"), JSON.stringify({ ...context, logical: "102" }));
  const name = "state-mage-" + createHash("sha256").update(JSON.stringify(["frozen", "frost"])).digest("hex").slice(0, 24);
  const downloads = [];
  const { restoreState } = await import("./dps-segment.mjs?checkpoint-test");
  restoreState((...args) => {
    if (args.includes("repos/{owner}/{repo}/actions/artifacts")) {
      assert.ok(args.includes("name=" + name));
      return JSON.stringify([{ artifacts: [100, 102, 101].map(id => ({
        id, workflow_run: { id, head_branch: "branch", head_repository_id: 1 }
      })) }]);
    }
    if (args[0] === "api") return JSON.stringify({ event: "workflow_dispatch", path: ".github/workflows/dps-acceptance.yml" });
    const [, , run, , artifact, , dest] = args;
    assert.equal(artifact, name);
    downloads.push(run);
    cpSync(join(dir, run), dest, { recursive: true });
  });
  assert.deepEqual(downloads, ["102", "101"]);
  restoreTarget(join(dir, ".build/acceptance/state/active-answers"), cache);
  for (const key of keys) assert.equal(replay(key, "104"), "answer for " + key);
  assert.deepEqual(executed, keys);
});

test("partial failure continues only unfinished healthy specs, including after a lost dispatch", () => {
  const outcomes = specOutcomes(["warrior", "warlock", "hunter", "mage"], [
    { spec: "warrior", status: "failure" }, { spec: "warlock", status: "incomplete" },
    { spec: "hunter", segment: 1, status: "incomplete" }, { spec: "hunter", segment: 2, status: "complete" }
  ]);
  assert.deepEqual(outcomes, { pending: ["warlock"], failed: ["warrior", "mage"] });
  const report = { ...outcomes, run_id: "1", workflow_run: "2", revision: "old", spec: "warlock", build: "destruction", continuation: 1, minutes: "120" };
  const fresh = { logical: "4", revision: "new", spec: "", build: "", previous: "", minutes: "", continuation: 0 };
  assert.deepEqual(resumeContext(fresh, report), {
    logical: "1", revision: "old", previous: "2", spec: "warlock", build: "destruction", minutes: "120", continuation: 2, pending: ["warlock"]
  });
  assert.equal(resumeContext(fresh, { ...report, pending: [] }), fresh);
});

test("a newer Mage dispatch supersedes a delayed all-spec continuation", () => {
  const request = { logical: "A", previous: "100", mode: "fast", spec: "", build: "" };
  const report = { run_id: "B", mode: "fast", spec: "mage", build: "", pending: ["mage"] };
  assert.deepEqual(resumeContext(request, report), { ...request, pending: [] });

  const fresh = { ...request, logical: "C", previous: "" };
  assert.equal(resumeContext(fresh, report), fresh);
});

function finishFixture(t, measurements, prepareMeasurements, overrides = {}) {
  const dir = mkdtempSync(join(tmpdir(), "bis-partial-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  mkdirSync(join(dir, "config"));
  cpSync("config/fight_profiles.json",join(dir,"config/fight_profiles.json"));
  writeFileSync(join(dir, "config/settings.json"), readFileSync("config/settings.json"));
  writeFileSync(join(dir, "go.mod"), readFileSync("go.mod"));
  const context = { logical: "100", revision: "frozen", continuation: 0, minutes: "", spec: "", build: "", pending: ["mage", "warlock"], ...overrides };
  const root = join(dir, ".build/acceptance");
  for (const [spec, segment, attempt, status, iterations, target = spec] of measurements) {
    const path = join(root, "measurements", `measurements-${target}-${attempt}-${segment}`);
    mkdirSync(path, { recursive: true });
    const stages = [{ target: spec, target_stage: spec + " pruning", iterations, runner_seconds: 2 }];
    writeFileSync(join(path, "run.json"), JSON.stringify({ spec, segment, target_id: target, status, stages }));
  }
  if (prepareMeasurements) prepareMeasurements(dir, root);
  const outputs = join(dir, "outputs");
  const script = new URL("./dps-segment.mjs", import.meta.url).href;
  const run = (code, extra = {}) => execFileSync(process.execPath, ["--input-type=module", "-e",
    "import {finish, dispatch} from " + JSON.stringify(script) + "; " + code], { cwd: dir, encoding: "utf8",
    env: { ...process.env, RUN_CONTEXT: JSON.stringify(context), GITHUB_OUTPUT: outputs, GITHUB_STEP_SUMMARY: join(dir,"summary"), GITHUB_RUN_ID: "101", ...extra } });
  run("finish(() => JSON.stringify({created_at: new Date().toISOString()}))");
  const report = JSON.parse(readFileSync(join(root, "run.json"), "utf8"));
  return { report, outputs, run, root };
}

test("serial segment preserves each completed target's pruning counts through finish", t => {
  const builds = ["fire", "frost"];
  const { report } = finishFixture(t, [], (dir, root) => {
    const reports = join(root, "reports");
    mkdirSync(reports, { recursive: true });
    const events = builds.map((Build, i) => {
      const snapshot = join(root, "state", "dps-build-mage-" + Build);
      mkdirSync(snapshot, { recursive: true });
      writeFileSync(join(snapshot, "snapshot.json"), JSON.stringify({ pruning: [{ head: { effect: { kept: 1, dropped: 2, confirmed: i + 1, passed: i } } }] }));
      return { target: { Spec: "mage", Build, Kind: "build" }, stage: "pruning", hit: false, iterations: 100 };
    });
    writeFileSync(join(reports, "calls.jsonl"), events.map(e => JSON.stringify(e)).join("\n"));
    execFileSync(process.execPath, [resolve("scripts/dps-segment.mjs"), "measure"], {
      cwd: dir, env: { ...process.env, TARGET_ID: "", SPEC: "mage", SEGMENT: "1", JOB_STATUS: "success", GITHUB_STEP_SUMMARY: join(dir, "summary") }
    });
    cpSync(reports, join(root, "measurements/measurements-mage-1-1"), { recursive: true });
  }, { pending: ["mage"] });
  assert.deepEqual(report.targets.map(row => [row.target, row.pruning]), builds.map((b, i) =>
    ["mage / " + b + " / build", [{ head: { effect: { kept: 1, dropped: 2, confirmed: i + 1, passed: i } } }]]));
});

test("a failed checkpoint upload reaches the final report even when simulation completed", t => {
  const workflow = readFileSync(".github/workflows/dps-acceptance-spec.yml", "utf8");
  const steps = workflow.split(/^      - /m).slice(1);
  const checkpoint = steps.findIndex(step => step.includes("path: .build/acceptance/state"));
  const measure = steps.findIndex(step => step.includes("run: node scripts/dps-segment.mjs measure"));
  const upload = steps.findIndex(step => step.includes("name: measurements-"));
  assert.ok(checkpoint >= 0 && measure >= 0 && upload > measure);
  assert.match(steps[checkpoint], /uses: actions\/upload-artifact@/);
  assert.doesNotMatch(steps[checkpoint], /continue-on-error: true/);
  for (const step of [steps[measure], steps[upload]]) assert.match(step, /if: always\(\)\s*$/m);
  assert.ok(steps[measure].includes("JOB_STATUS: ${{ job.status }}"));

  const { report } = finishFixture(t, [["warlock", 1, 1, "incomplete", 100]], (dir, root) => {
    mkdirSync(join(root, "state"));
    writeFileSync(join(root, "state/complete"), "");
    // Actions exposes the failed upload in job.status only to subsequent steps.
    execFileSync(process.execPath, [resolve("scripts/dps-segment.mjs"), "measure"], {
      cwd: dir, env: { ...process.env, JOB_STATUS: checkpoint < measure ? "failure" : "success",
        SPEC: "mage", SEGMENT: "1", GITHUB_STEP_SUMMARY: join(dir, "summary") }
    });
    cpSync(join(root, "reports"), join(root, "measurements/measurements-mage-1-1"), { recursive: true });
  });
  assert.equal(report.segments.find(row => row.spec === "mage").status, "failure");
  assert.equal(report.status, "failure");
  assert.deepEqual(report.failed, ["mage"]);
  assert.deepEqual(report.pending, ["warlock"]);
});

test("finish writes partial measurements and dispatches the frozen run after a sibling failure", t => {
  const { report, outputs, run } = finishFixture(t, [["mage", 1, 1, "failure", 100], ["warlock", 1, 1, "incomplete", 7900]]);
  assert.equal(report.status, "failure");
  assert.deepEqual(report.pending, ["warlock"]);
  assert.deepEqual(report.failed, ["mage"]);
  assert.equal(report.stages.find(row => row.target_stage === "warlock pruning").iterations, 7900);
  assert.match(readFileSync(outputs, "utf8"), /next=dispatch/);
  const args = JSON.parse(run("dispatch((...args) => console.log(JSON.stringify(args)))", { NEXT: "dispatch", DISPATCH_REF: "branch" }));
  assert.deepEqual(args, ["workflow", "run", "dps-acceptance.yml", "--ref", "branch", "-f", "spec=", "-f", "build=",
    "-f", "minutes=", "-f", "revision=frozen", "-f", "logical=100", "-f", "previous=101", "-f", "continuation=1"]);
});

test("only reference audits file gaps, and repeat gaps and overruns update open automated issues", t => {
  const { root, run, report } = finishFixture(t, [["mage",1,1,"complete",100]],markMageFinished,
    {parallel:true,pending:["mage"],mode:"fast"});
  const results = [["gain",1.2],["at-threshold",-1],["loss",-1.2]].map(([id,gap_pct]) =>
    ({id,gap:{gap_pct,margin_pct:0.1,samples:100}}));
  writeFileSync(join(root,"gaps.json"),JSON.stringify({results}));
  const dispatch = existing => JSON.parse(run(`
    const calls = [];
    dispatch((...args) => {
      calls.push(args);
      if (args[1] === "list") return JSON.stringify(${JSON.stringify(existing)});
    });
    console.log(JSON.stringify(calls));
  `,{NEXT:"complete",GITHUB_REPOSITORY:"owner/repo"}));
  assert.deepEqual(dispatch([]),[]);
  const save = () => writeFileSync(join(root,"run.json"),JSON.stringify(report));
  report.mode = "exhaustive";
  save();
  assert.deepEqual(dispatch([]),[]);
  Object.assign(report,{reference:"98",wall_seconds:32000});
  save();
  const first = dispatch([]);
  assert.deepEqual(first.map(a=>a[1]),["list","create","list","create"]);
  const open = first.filter(a=>a[1]==="create").map((args,i)=>({number:i+1,title:args[args.indexOf("--title")+1]}));
  assert.deepEqual(open.map(i=>i.title),["Fast search gap for loss at frozen","DPS acceptance 100 exceeded 8 hours"]);
  Object.assign(report,{revision:"another",run_id:"102",workflow_run:"103"});
  save();
  const second = dispatch([{number:3,title:"Fast search gap for loss-extra at frozen"},...open]);
  assert.deepEqual(second.map(a=>a[1]),["list","comment","list","comment"]);
  for (const args of second.filter(a=>a[1]==="list")) {
    assert.equal(args[args.indexOf("--state")+1],"open");
    assert.equal(args[args.indexOf("--label")+1],"type:automated");
  }
  for (const [i,args] of second.filter(a=>a[1]==="comment").entries()) {
    assert.equal(args[2],String(i+1));
    assert.match(args.at(-1),/another/);
    assert.match(args.at(-1),/owner\/repo\/actions\/runs\/103/);
    assert.match(args.at(-1),i===0 ? /-1\.200%/ : /8\.89 hours/);
  }
});

test("finish uses each segment's latest attempt for status and every attempt for cost", t => {
  const { report } = finishFixture(t, [
    ["mage", 1, 2, "failure", 100], ["mage", 1, 10, "complete", 200],
    ["warlock", 1, 1, "incomplete", 300], ["warlock", 2, 1, "failure", 400],
    ["warlock", 2, 2, "incomplete", 500]
  ]);
  assert.equal(report.status, "incomplete");
  assert.deepEqual(report.failed, []);
  assert.deepEqual(report.pending, ["warlock"]);
  assert.equal(report.segments.length, 5);
  assert.equal(report.runner_seconds, 10);
  assert.equal(report.targets.find(row => row.target === "mage").iterations, 300);
  assert.equal(report.stages.find(row => row.target_stage === "warlock pruning").iterations, 1200);
});


function markMageFinished(dir, root) {
  const marker = join(root, "measurements/finished-mage");
  mkdirSync(marker);
  writeFileSync(join(marker, "complete"), "");
}

test("acceptance and target workflows never download the retired release", () => {
  for (const name of ["dps-acceptance","dps-target"]) {
    const workflow = readFileSync(".github/workflows/"+name+".yml","utf8");
    assert.doesNotMatch(workflow,/baseline-pr83|gh release download|\.baseline\b/);
  }
});

test("finish without a reference completes without baseline coverage or a gap table", t => {
  for (const spec of ["", "mage"]) {
    const { report, root } = finishFixture(t, [["mage", 1, 1, "complete", 100]], markMageFinished,
      { parallel: true, mode: "fast", pending: ["mage"], spec, baseline: "baseline-pr83" });
    assert.equal(report.status, "complete");
    assert.equal(report.comparison_reference, null);
    assert.equal(existsSync(join(root, "gaps.md")), false);
  }
});

test("an exhaustive reference produces the paired gap table in the workflow summary", t => {
  const winner = {id:"mage-fire-build",spec:"mage",build:"fire",kind:"build"};
  const gap = {fast_dps:99,reference_dps:100,gap_pct:-1,margin_pct:0.1,samples:100};
  const {root,report} = finishFixture(t,[["mage",1,1,"complete",100,winner.id]],(dir,root)=>{
    markMageFinished(dir,root);
    mkdirSync(join(dir,".build/comparison"));
    writeFileSync(join(dir,".build/comparison/audit.json"),JSON.stringify({targets:[winner],policy:{}}));
    const target = join(root,"measurements","measurements-"+winner.id+"-1-1");
    writeFileSync(join(target,"winner.json"),JSON.stringify(winner));
    writeFileSync(join(target,"gap.json"),JSON.stringify(gap));
  },{parallel:true,mode:"exhaustive",reference:"98",pending:["mage"]});
  assert.equal(report.comparison_reference,"98");
  const table = readFileSync(join(root,"gaps.md"),"utf8");
  assert.match(table,/fast workflow 98/);
  assert.match(table,/mage-fire-build \| 99\.00 \| 100\.00 \| -1\.000%/);
  assert.ok(readFileSync(join(root,"../../summary"),"utf8").includes(table));
});

test("parallel finish uses the latest attempt per target and counts all costs", t => {
  const { report } = finishFixture(t, [
    ["mage", 1, 1, "failure", 100, "mage-fire-build"], ["mage", 1, 2, "complete", 200, "mage-fire-build"],
    ["mage", 1, 1, "incomplete", 300, "mage-frost-build"], ["mage", 1, 2, "complete", 400, "mage-frost-build"],
    ["warlock", 1, 1, "failure", 500, "warlock-a-build"], ["warlock", 1, 2, "complete", 600, "warlock-b-build"]
  ], markMageFinished, { parallel: true });
  assert.deepEqual(report.failed, ["warlock"]);
  assert.deepEqual(report.pending, []);
  assert.equal(report.segments.length, 6);
  assert.equal(report.runner_seconds, 12);
  assert.equal(report.targets.find(row => row.target === "mage").iterations, 1000);
});

test("only final selection schedules the best-mean build’s challenger", t => {
  const dir = mkdtempSync(join(tmpdir(), "bis-races-"));
  t.after(() => rmSync(dir, {recursive:true, force:true}));
  mkdirSync(join(dir,"config"));
  cpSync("config/settings.json", join(dir,"config/settings.json"));
  const builds = [{spec:"mage", build:"fire", kind:"build", leader:true}, {spec:"mage", build:"frost", kind:"build"}];
  mkdirSync(join(dir,"config/scenarios"));
  writeFileSync(join(dir,"config/scenarios/mage.json"),JSON.stringify({builds:builds.map(task=>({id:task.build}))}));
  const race = {spec:"mage", build:"frost", kind:"race", input:taskID(builds[1]), referenceRace:9};
  const script = resolve("scripts/dps-target.mjs");
  const output = join(dir,"outputs");
  const run = (command, extra) => execFileSync(process.execPath, [script,command], {cwd:dir, env:{
    ...process.env, GITHUB_OUTPUT:output, LOGICAL:"1", SPEC:"mage", ...extra
  }});
  const source = join(dir,".build/acceptance/reports/output");
  mkdirSync(source,{recursive:true});
  mkdirSync(join(dir,".build/acceptance/state"));
  writeFileSync(join(source,"done"), "");
  const comparison = join(dir,".build/comparison");
  mkdirSync(comparison,{recursive:true});
  writeFileSync(join(comparison,"audit.json"), JSON.stringify({policy:{},targets:[{...race,id:taskID(race),race:9}]}));
  for (const task of builds) {
    const snapshot = {build:task.build, metrics:{dps:{Mean:task.leader ? 100 : 100.01, Error95:0.1}}, challenger_race:9};
    writeFileSync(join(source,"snapshot.json"), JSON.stringify(snapshot));
    run("run", {TASK:JSON.stringify(task)});
    assert.deepEqual(JSON.parse(readFileSync(join(source,"children.json"))),[]);
    cpSync(source,join(dir,".build/acceptance/winners/winner-1-"+taskID(task)),{recursive:true});
  }
  function selected() {
    writeFileSync(output,"");
    run("select", {BUILDS:JSON.stringify(builds)});
    return JSON.parse(readFileSync(output,"utf8").match(/^races=(.*)$/m)[1]);
  }
  assert.deepEqual(selected(), [race]);
  const path = join(dir,".build/acceptance/winners/winner-1-mage-frost-build/snapshot.json");
  const snapshot = JSON.parse(readFileSync(path));
  writeFileSync(path,JSON.stringify({...snapshot,challenger_race:4}));
  const scheduled = selected();
  assert.deepEqual(scheduled, [{...race,referenceRace:4}, race]);
  const segments = scheduled.map(t=>({winner:{...t,id:taskID(t)},gap:t.referenceRace===9 ?
    {fast_dps:99,reference_dps:100,gap_pct:1,margin_pct:0.1,samples:100} : null}));
  cpSync("go.mod",join(dir,"go.mod"));
  const moduleURL = new URL("./dps-segment.mjs",import.meta.url).href;
  execFileSync(process.execPath,["--input-type=module","-e",
    "import {gapReport} from "+JSON.stringify(moduleURL)+"; gapReport(JSON.parse(process.argv[1]),{reference:'1'},true)",JSON.stringify(segments)],
    {cwd:dir,env:{...process.env,GITHUB_STEP_SUMMARY:join(dir,"summary")}});
  const gaps=JSON.parse(readFileSync(join(dir,".build/acceptance/gaps.json"),"utf8"));
  assert.equal(gaps.results.find(t=>t.id===taskID(race)).gap.samples,100);
  writeFileSync(path,JSON.stringify({...snapshot,challenger_race:0}));
  assert.deepEqual(selected(),[race]);
  writeFileSync(path,JSON.stringify({...snapshot,metrics:{dps:{Mean:98}}}));
  assert.deepEqual(selected(),[{...race,build:"fire",input:taskID(builds[0])},race]);
  rmSync(join(comparison,"audit.json"));
  assert.deepEqual(selected(),[{...race,build:"fire",input:taskID(builds[0])}]);
});

test("exhaustive audits match fast winners by build, race and bonus across continuations",()=>{
  const build={spec:"warlock",build:"destruction",kind:"build"};
  const race={...build,kind:"race",referenceRace:4,input:taskID(build)};
  const bonus={...build,kind:"bonus",bonus:"Fixture (2pc)",input:taskID(build)};
  const otherBonus={...bonus,input:taskID(race)};
  assert.notEqual(taskID(bonus),taskID(otherBonus));
  const results=[build,race,bonus,otherBonus].map(t=>({...t,id:taskID(t)}));
  const report={run_id:"100",status:"complete",mode:"fast",pin:"pin",revision:"rev",
    segments:results.map((t,i)=>({target_id:t.id,winner:t,workflow_run:String(100+i)}))};
  const gaps={results,pin:"pin",revision:"rev"};
  const targets=referenceTargets(report,gaps,"pin","warlock");
  assert.equal(targets[3].artifact,"winner-100-"+taskID(otherBonus));
  assert.equal(targets[3].run,"103");
  assert.throws(()=>referenceTargets(report,gaps,"another pin","warlock"));
  assert.throws(()=>referenceTargets({...report,status:"incomplete"},gaps,"pin","warlock"));
  assert.throws(()=>referenceTargets({...report,segments:[]},gaps,"pin","warlock"));
});

test("all full slots depend only on planning and the final race waits for their winner", () => {
  const workflow = readFileSync(".github/workflows/dps-fast-spec.yml","utf8").replaceAll("\r\n","\n");
  for (let i=0;i<4;i++) assert.ok(workflow.includes("  full-"+i+":\n    needs: plan"));
  assert.ok(workflow.includes("needs: [plan,full-0,full-1,full-2,full-3]"));
  assert.ok(workflow.includes("  final-race:\n    needs: winner"));
  assert.doesNotMatch(workflow,/^  (screen|best-full|local-\d+):/m);
});

test("completion requires screened builds and every scheduled race and bonus winner", () => {
  const records = [
    {id: "screen", required: ["leader", "screened"]},
    {id: "leader", required: ["race"]},
    {id: "screened", required: ["build-bonus"]},
    {id: "race", required: ["race-bonus"]},
    {id: "build-bonus"},
    {id: "race-bonus"}
  ];
  const winners = new Map(records.map(row => [row.id, row]));
  verifyTargetCoverage(winners);
  for (const row of records.slice(1)) {
    const incomplete = new Map(winners);
    incomplete.delete(row.id);
    assert.throws(() => verifyTargetCoverage(incomplete), new RegExp("completed winner for " + row.id));
  }
});
import { cacheNamespace, measurementInputs } from "./dps-segment.mjs";

test("measurement settings isolate a logical run and reject unfiltered publication", () => {
  assert.throws(() => measurementInputs("true","false",true,"fast"), /non-publishing fast/);
  const cold = measurementInputs("false","false",false,"fast");
  const prefix = logical => cacheNamespace({...cold,logical})+"-mage-fingerprint-";
  const shared = cacheNamespace({prior_cache:true,logical:"101"})+"-mage-fingerprint-";
  const saved = [shared+"1",prefix("10")+"1",prefix("101")+"2"];
  assert.deepEqual(saved.filter(key=>key.startsWith(prefix("101"))),[prefix("101")+"2"]);
  assert.ok(!saved[2].startsWith(shared));
  for (const name of ["dps-acceptance-spec","dps-target"]) {
    const workflow = readFileSync(new URL("../.github/workflows/"+name+".yml",import.meta.url),"utf8");
    assert.match(workflow,/fromJSON\(inputs.context\).cache_namespace/);
    assert.doesNotMatch(workflow,/sims-v1-/);
  }
});

test("recovery overlays the acknowledged dispatch on a missing or older ordinary checkpoint",async t=>{
  const {receiptName,restoreReceipts}=await import("../.github/actions/dps-target/receipts.mjs");
  const dir=mkdtempSync(join(tmpdir(),"singleton-recovery-"));
  t.after(()=>rmSync(dir,{recursive:true,force:true}));
  const file=join(dir,"singleton-coverage.json"), task={spec:"mage",build:"fire"};
  const env={TASK:JSON.stringify(task),LOGICAL:"42",GITHUB_REF_NAME:"main",GITHUB_REPOSITORY_ID:"7",GITHUB_RETENTION_DAYS:"90"};
  const saved={logical_run:"42",build:"mage/fire",receipt_sequence:2,reservations:{dungeon:{request:"exact",status:"dispatch_unknown"}}};
  const github=(...args)=>{
    if(args[0]==="run"){
      assert.equal(args[4],receiptName("42",task,2));
      writeFileSync(join(args.at(-1),"singleton-coverage.json"),JSON.stringify(saved));
      return "";
    }
    if(args.includes("--paginate")){
      const name=args.find(x=>x.startsWith("name=")).slice(5);
      return JSON.stringify([{artifacts:[1,2].map(n=>({name:receiptName("42",task,n),workflow_run:{id:"42",head_branch:"main",head_repository_id:7}})).filter(a=>a.name===name)}]);
    }
    return JSON.stringify({created_at:new Date(Date.now()-10000).toISOString(),event:"workflow_dispatch",path:".github/workflows/dps-acceptance.yml"});
  };
  for(const local of [undefined,{...saved,receipt_sequence:1,reservations:{}},{...saved,reservations:{dungeon:{request:"exact",status:"reserved"}}}]){
    if(local)writeFileSync(file,JSON.stringify(local));
    await restoreReceipts(env,file,github);
    assert.deepEqual(JSON.parse(readFileSync(file)),saved);
  }
});
test("precision receipts survive runner loss before and after the terminal outcome", async t => {
  const {precisionReceipt} = await import("../.github/actions/dps-target/receipts.mjs");
  const dir = mkdtempSync(join(tmpdir(),"audit-precision-"));
  t.after(() => rmSync(dir,{recursive:true,force:true}));
  const file = join(dir,"request.json");
  const receipts = new Map();
  const env = {LOGICAL:"42",GITHUB_REF_NAME:"main",GITHUB_REPOSITORY_ID:"7",GITHUB_RETENTION_DAYS:"90"};
  const github = (...args) => {
    if (args[0] === "run") {
      writeFileSync(join(args.at(-1),"request.json"),receipts.get(args[4]));
      return "";
    }
    if (args.includes("--paginate")) {
      const name = args.find(arg => arg.startsWith("name=")).slice(5);
      return JSON.stringify([{artifacts:receipts.has(name) ? [{name,workflow_run:{id:"42",head_branch:"main",head_repository_id:7}}] : []}]);
    }
    return JSON.stringify({created_at:new Date().toISOString(),event:"workflow_dispatch",path:".github/workflows/dps-acceptance.yml"});
  };
  const put = async (name,path) => receipts.set(name,readFileSync(path));
  for (const [mode,status] of [["reserve","pending"],["finish","accepted"]]) {
    writeFileSync(file,JSON.stringify({status}));
    await precisionReceipt(mode,env,file,github,put);
    rmSync(file);
    await precisionReceipt("restore",env,file,github,put);
    assert.deepEqual(JSON.parse(readFileSync(file)),{status});
    await assert.rejects(precisionReceipt(mode,env,file,github,put),/already exists/);
  }
});
test("unused precision allowance on a continuation requires a complete history of skipped audits",async t=>{
  const {precisionReceipt}=await import("../.github/actions/dps-target/receipts.mjs");
  const dir=mkdtempSync(join(tmpdir(),"precision-history-"));
  t.after(()=>rmSync(dir,{recursive:true,force:true}));
  const env={LOGICAL:"101",GITHUB_RUN_ID:"105",GITHUB_RUN_ATTEMPT:"1",GITHUB_REF_NAME:"main",
    GITHUB_RETENTION_DAYS:"90",TASK:JSON.stringify({spec:"dps_warrior",kind:"audit"})};
  const runs=[101,103,105].map((id,i)=>({id,run_number:i+10,run_attempt:1,event:"workflow_dispatch",head_branch:"main",created_at:new Date().toISOString()}));
  const skipped={name:"fast-specs (dps_warrior) / search-audit / target",conclusion:"skipped"};
  let jobs=[skipped], history=runs;
  const github=(...args)=>{
    if(args.some(arg=>arg.startsWith("name="))) return JSON.stringify([{artifacts:[]}]);
    if(args.some(arg=>arg.endsWith("/jobs"))) return JSON.stringify([{jobs}]);
    if(args.includes("--paginate")) return JSON.stringify([{workflow_runs:history}]);
    return JSON.stringify(runs.find(r=>args.at(-1).endsWith("/"+r.id)));
  };
  const restore=()=>precisionReceipt("restore",env,join(dir,"missing.json"),github);
  await restore();
  for(const prior of [[],[{...skipped,conclusion:"failure"}],[{...skipped,conclusion:"success"}]]) {
    jobs=prior;
    await assert.rejects(restore(),/history unknown/);
  }
  jobs=[skipped];
  history=[runs[0],runs[2]];
  await assert.rejects(restore(),/history unknown/);
});
