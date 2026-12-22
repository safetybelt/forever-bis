import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { cpSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import test from "node:test";
import { compareResults } from "./compare-results.mjs";
import { measurements, openResultsPR, publishedInputs, resultsPullRequest } from "./dps-publish.mjs";
import { resumeContext, selectReport } from "./dps-segment.mjs";

test("an explicit spec selection starts fresh while a matching handoff is pending", () => {
  const request={logical:"new",publish:true,specs:["mage"],explicitSpecs:true};
  const report={run_id:"old",workflow_run:"100",specs:["mage"],publish:true,pending:["mage"],as_of:"2026-12-13T00:00:00Z",continuation:0};
  assert.equal(resumeContext(request,report),request);
  const continuation={...request,previous:"100",logical:"old",as_of:report.as_of};
  assert.equal(resumeContext(continuation,report).as_of,report.as_of);
  for (const mismatch of [{publish:false},{specs:["hunter"]},{as_of:"2026-12-14T00:00:00Z"}]) {
    assert.throws(()=>resumeContext({...continuation,...mismatch},report),/differs/);
  }
  const acceptance={spec:"mage",logical:"new"};
  assert.equal(resumeContext(acceptance,{...report,spec:"mage",publish:false}),acceptance);
});

const fullRequest = { logical: "A", previous: "200", publish: true, specs: ["hunter", "mage"], as_of: "" };
const fullHandoff = {
  run_id: "A", workflow_run: "200", publish: true, specs: ["hunter", "mage"], pending: ["hunter"],
  as_of: "2026-12-13T00:00:00Z", continuation: 1
};
const subsetReport = {
  run_id: "B", workflow_run: "201", publish: true, specs: ["mage"], explicitSpecs: true, pending: [],
  as_of: "2026-12-13T01:00:00Z", continuation: 0
};

test("a full publish continuation resumes its handoff after an interleaved subset publish", () => {
  const report = selectReport(fullRequest, [subsetReport, fullHandoff]);
  const context = resumeContext(fullRequest, report);
  assert.deepEqual(context.pending, ["hunter"]);
  assert.equal(context.publish, true);
  assert.deepEqual(context.specs, ["hunter", "mage"]);
  assert.equal(context.as_of, fullHandoff.as_of);
});

test("a newer handoff for the same logical run supersedes the continuation before selection validation", () => {
  const newer = { ...fullHandoff, workflow_run: "1000", continuation: 2 };
  const report = selectReport(fullRequest, [fullHandoff, subsetReport, newer]);
  assert.equal(report.workflow_run, "1000");
  assert.deepEqual(resumeContext(fullRequest, report).pending, []);
  assert.deepEqual(resumeContext({ ...fullRequest, specs: ["mage"] }, report).pending, []);
});

test("an older handoff for the same logical run cannot supersede the requested handoff", () => {
  const older = { ...fullHandoff, workflow_run: "99", continuation: 0 };
  assert.throws(() => resumeContext(fullRequest, selectReport(fullRequest, [older])), /Missing continuation handoff 200/);
});

test("a continuation with only other logical runs fails with a missing handoff", () => {
  assert.throws(() => selectReport(fullRequest, [subsetReport]), /Missing continuation handoff 200/);
});

test("a hand-typed continuation cannot restore winners from a different revision", () => {
  const handoff = {...fullHandoff, revision:"original"};
  assert.throws(()=>resumeContext(fullRequest,handoff,"different"),/Continuation revision differs/);
  assert.equal(resumeContext(fullRequest,handoff,"original").revision,"original");
});

test("subset runs require the published settings and retain original list provenance",()=>{
  const published=JSON.parse(readFileSync("site/fixtures/with-tanks/run.json"));
  published.source_runs={hunter:"original-hunter"};
  const specs=["mage"], available=["hunter","mage","warlock"];
  const check=(changes,pin=published.upstream_commit)=>publishedInputs(specs,available,published,pin,changes);
  assert.deepEqual(check(["config/scenarios/mage.json"]),{hunter:"original-hunter",warlock:published.run_id});
  for(const path of ["config/scenarios/hunter.json","config/settings.json","config/fight_profiles.json"])
    assert.throws(()=>check([path]),/full run/);
  assert.throws(()=>check([],"other pin"),/full run/);
  assert.throws(()=>publishedInputs(specs,available,null,"pin",[]),/full run/);
  assert.deepEqual(publishedInputs(available,available,null,"pin",[]),{});
});

test("publish plan rejects a stale schema before diffing, and explains an unreachable revision", t => {
  const dir = mkdtempSync(join(tmpdir(),"publish-plan-"));
  t.after(()=>rmSync(dir,{recursive:true,force:true}));
  const results = join(dir,".build/main/results");
  mkdirSync(results,{recursive:true});
  mkdirSync(join(dir,"results"));
  cpSync("results/model.go",join(dir,"results/model.go"));
  cpSync("go.mod",join(dir,"go.mod"));
  cpSync("config",join(dir,"config"),{recursive:true});
  const published = JSON.parse(readFileSync("site/fixtures/with-tanks/run.json"));
  const main=join(dir,".build/main");
  const git=(...args)=>execFileSync("git",["-C",main,...args],{encoding:"utf8"}).trim();
  git("init","-q");
  git("-c","user.name=Fixture","-c","user.email=fixture@example.com","commit","--allow-empty","-qm","published baseline");
  const sha=git("rev-parse","HEAD");
  const output=join(dir,"plan-output");
  const plan = (specs, extra={}) => execFileSync(process.execPath,[resolve("scripts/dps-publish.mjs"),"plan"],{cwd:dir,stdio:"pipe",
    env:{...process.env,GITHUB_OUTPUT:output,RUN_CONTEXT:JSON.stringify({specs,publish:true,revision:"unreachable",...extra})}});
  writeFileSync(join(results,"run.json"),JSON.stringify({...published,schema_version:0,upstream_commit:"older-pin"}));
  assert.throws(()=>plan(["mage"]),/schema version.*Dispatch all specs/);
  const all = Object.keys(published.specs);
  plan(all);
  const context=JSON.parse(readFileSync(output,"utf8").trim().slice("context=".length));
  assert.equal(context.published_baseline,sha);
  assert.equal(context.compare_previous,true);
  const handoff={publish:true,pending:all,specs:all,revision:"unreachable",run_id:"42",workflow_run:"100",published_baseline:sha};
  assert.equal(resumeContext({specs:all,publish:true,logical:"42",previous:"100"},handoff).published_baseline,sha);
  git("-c","user.name=Fixture","-c","user.email=fixture@example.com","commit","--allow-empty","-qm","newer main");
  assert.throws(()=>plan(all,{published_baseline:sha}),/differs from the original plan/);
  git("checkout","--detach",sha);
  plan(all,{published_baseline:sha});
  published.upstream_commit = readFileSync("go.mod","utf8").match(/github\.com\/wowsims\/forever .*?\/\/ (\w+)/)[1];
  writeFileSync(join(results,"run.json"),JSON.stringify(published));
  assert.throws(()=>plan(["mage"]),/Dispatch the subset from main/);
});

test("results PR summarizes the first ranked row for each spec", () => {
  const fixture = "site/fixtures/with-tanks";
  const mage = JSON.parse(readFileSync(join(fixture,"specs/mage/dps.json")));
  const tiers = JSON.parse(readFileSync(join(fixture,"tierlist.json"))).dps.entries;
  const summary = (rows, featured = mage) => resultsPullRequest({specs:{mage:{}},wall_seconds:0,runner_seconds:0},
    {segments:[],continuation:0},{mage:featured},rows,[],{},"owner/repo").body;
  assert.equal(mage.race,"RaceHuman");
  const rankedMage = "| mage | arcane | RaceTroll | 104.00 ± 0.50 DPS | A | 4 | Fresh |";
  for (const featured of [mage, {...mage, build:"frost"}]) {
    assert.deepEqual(summary(tiers,featured).split("\n").filter(line=>line.startsWith("| mage |")), [rankedMage]);
  }
  const legacy = [{spec:"mage",value:100,error_95:0.5,tier:"A",rank:4}];
  assert.match(summary(legacy),/\| mage \| arcane \| RaceHuman \| 100\.00 ± 0\.50/);
});

test("results PRs list bounded failures first, mark drafts, and identify carried lists", () => {
  const run = {run_id:"7",specs:{mage:{},hunter:{}},wall_seconds:0,runner_seconds:0};
  run.duration_runner_seconds={"300":25,"180":82,"420":30};
  const report = {run_id:"7",workflow_run:"9",segments:[],continuation:1};
  const lists = {mage:{build:"frost",race:"gnome"},hunter:{build:"marksman",race:"orc"}};
  const tiers = Object.keys(lists).map(spec=>({spec,value:100,error_95:0.1,tier:"A",rank:1}));
  const check = {id:"mage-frost",name:"local optimum",subject:"ring",numbers:{change_pct:0.5},passed:true};
  const pr = checks => resultsPullRequest(run,report,lists,tiers,checks,{hunter:"5"},"owner/repo");
  lists.mage.fight={duration_seconds:180};
  const passing = pr([check]);
  assert.match(passing.body,/3 min canonical search \| 82.00/);
  assert.match(passing.body,/5 min fixed gear \| 25.00/);
  assert.match(passing.body,/7 min fixed gear \| 30.00/);
  const previous = {...check,name:"previous BiS",passed:false,numbers:{winner_dps:100,reference_dps:105}};
  const comparisons = {mage:[
    {source:"main",winner:100,check:previous,slots:["ItemSlotHead"]},
    {source:"relevance",winner:100,skipped:"unavailable enchant 9",slots:[]},
  ]};
  const compared = resultsPullRequest(run,report,lists,tiers,[previous],{},"owner/repo",comparisons);
  assert.equal(compared.draft,true);
  assert.match(compared.body,/main \| 100\.00 \| 105\.00 \| ItemSlotHead/);
  assert.match(compared.body,/relevance \| 100\.00 \| unavailable enchant 9 \| None/);
  assert.equal(passing.draft,false);
  assert.doesNotMatch(passing.title,/checks failed/);
  const failures = Array.from({length:400},(_,i)=>({...check,passed:false,subject:"Item "+i+" "+ "x".repeat(240),numbers:{change_pct:-i}}));
  for (const failed of [failures.slice(1,2),failures]) {
    const result = pr([check,...failed]);
    assert.equal(result.draft,true);
    assert.match(result.title,/^\[checks failed\]/);
    assert.ok(result.body.startsWith("## Failed checks ("+failed.length+")"));
    assert.ok(result.body.includes("owner/repo/blob/results/7/results/runs/7/failed-checks.md"));
    assert.ok(result.body.includes(failed.at(-1).subject));
    assert.ok(result.body.length < 65536);
    assert.match(result.body,/Source \|/);
    assert.match(result.body,/hunter .*Carried from 5/);
    assert.match(result.body,/mage .*Fresh/);
    assert.ok(result.body.includes("passed 1 of "+(failed.length+1)));
  }
});

test("publish retries reuse an identical remote tree and its PR after a partial failure", t => {
  const dir = mkdtempSync(join(tmpdir(),"publish-tail-"));
  t.after(()=>rmSync(dir,{recursive:true,force:true}));
  const remote = join(dir,"remote.git"), work = join(dir,"work");
  const git = (...args)=>execFileSync("git",["-C",work,...args],{encoding:"utf8",stdio:"pipe"}).trim();
  execFileSync("git",["init","--bare",remote],{stdio:"pipe"});
  execFileSync("git",["init","-b","main",work],{stdio:"pipe"});
  git("config","user.email","test@example.org");
  git("config","user.name","Test");
  git("config","commit.gpgsign","false");
  git("config","core.hooksPath",join(dir,"no-hooks"));
  git("remote","add","origin",remote);
  git("commit","--allow-empty","-m","base");
  const base = git("rev-parse","HEAD");
  mkdirSync(join(work,"results"));
  const path = join(work,"results/run.json");
  const pr = {head:"results/7",base:"main",title:"DPS results for run 7"};
  const owner = process.env.GITHUB_REPOSITORY_OWNER ?? "test";
  let created = 0;
  const url = "https://github.com/"+owner+"/repo/pull/10", messages = [];
  function github(command) {
    if (command==="pr") return JSON.stringify(created===2 ? [{url,headRepositoryOwner:{login:owner}}] : []);
    if (command==="api") {
      if (++created===1) throw Error("PR unavailable");
      return url;
    }
    if (command==="workflow") throw Error("HTTP 422");
    throw Error(command);
  }
  const retry = () => {
    git("switch","--detach",base);
    mkdirSync(join(work,"results"),{recursive:true});
    writeFileSync(path,"{}");
    openResultsPR(pr,git,github,line=>messages.push(line),owner);
  };
  assert.throws(retry,/PR unavailable/);
  const head = git("ls-remote","origin","refs/heads/results/7");
  retry();
  retry();
  assert.equal(created,2);
  assert.equal(git("ls-remote","origin","refs/heads/results/7"),head);
  assert.equal(messages.filter(m=>m===url).length,2);
  assert.equal(messages.filter(m=>m.includes("CI dispatch failed")).length,2);
  writeFileSync(path,"different");
  assert.throws(()=>openResultsPR(pr,git,github),/different tree/);
});

test("comparison excludes only current run identity and timing, and checks the archive",t=>{
  const root=mkdtempSync(join(tmpdir(),"compare-bis-"));
  t.after(()=>rmSync(root,{recursive:true,force:true}));
  const [a,b]=["100","200"].map(id=>{
    const dir=join(root,id);
    const manifest={run_id:id,timestamp:id,targets:{mage:{wall_seconds:Number(id),runner_seconds:Number(id),cache_hits:4}}};
    const archive=join(dir,"runs",id);
    mkdirSync(archive,{recursive:true});
    for(const path of [dir,archive]) {
      writeFileSync(join(path,"run.json"),JSON.stringify(manifest));
      writeFileSync(join(path,"dps.json"),'{"dps":20}\n');
    }
    return dir;
  });
  assert.deepEqual(compareResults(a,b),[]);
  const file=join(b,"run.json"), original=readFileSync(file,"utf8");
  writeFileSync(file,original.replace('"cache_hits":4','"cache_hits":5'));
  assert.deepEqual(compareResults(a,b),["run.json"]);
  writeFileSync(file,original+" ");
  assert.deepEqual(compareResults(a,b),["run.json"]);
  writeFileSync(file,original);
  writeFileSync(join(b,"runs","200","dps.json"),'{"dps":21}\n');
  assert.deepEqual(compareResults(a,b),["runs/<current>/dps.json"]);
  cpSync(join(a,"runs","100","dps.json"),join(b,"runs","200","dps.json"));
  rmSync(join(b,"dps.json"));
  assert.deepEqual(compareResults(a,b),["dps.json"]);
});

test("published target measurements retain each pruning round by slot", () => {
  const pruning = [{"0": {weapon: {kept: 24, dropped: 30}, effect: {kept: 26, dropped: 28, confirmed: 5, passed: 2}}}];
  const row = {target: "mage-arcane-build", wall_seconds: 1, runner_seconds: 1, sims_run: 1, iterations: 1, cache_hits: 0, pruning};
  assert.deepEqual(measurements({targets: [row], stages: []})[row.target].pruning, pruning);
});

test("runner seconds separate canonical and fixed targets across segments", async()=>{
  const {durationTimes}=await import("./dps-segment.mjs");
  const report={targets:[{target:"mage-frost-build",runner_seconds:70},{target:"mage-frost-race-9",runner_seconds:12},
    {target:"mage-fixed-300",runner_seconds:15},{target:"rogue-fixed-300",runner_seconds:10},{target:"mage-fixed-420",runner_seconds:30}]};
  assert.deepEqual(durationTimes(report.targets,{duration_seconds:180,fixed_tier_seconds:[300,420]}),{"300":25,"180":82,"420":30});
});

test("published target accounting retains prior decisions, measurement time, cache hits and promoted passes",()=>{
  const target="mage-frost-build";
  const work={wall_seconds:0,runner_seconds:0,sims_run:0,iterations:0,cache_hits:0};
  const prior={run:"50437318232",compared:true,measurement_hit:false,promoted:true};
  const row={target,...work,prior_comparison:prior};
  const stages=[
    {target_stage:target+" / prior comparison",...work,cache_hits:1},
    {target_stage:target+" / promoted prior alternatives",...work,runner_seconds:12}
  ];
  const published=measurements({targets:[row],stages})[target];
  assert.deepEqual(published.prior_comparison,prior);
  assert.equal(published.stages["prior comparison"].cache_hits,1);
  assert.equal(published.stages["promoted prior alternatives"].runner_seconds,12);
});
