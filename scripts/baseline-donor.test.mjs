import assert from "node:assert/strict";
import {execFileSync} from "node:child_process";
import {createHash} from "node:crypto";
import {cpSync,existsSync,mkdirSync,mkdtempSync,readFileSync,readdirSync,rmSync,writeFileSync} from "node:fs";
import {tmpdir} from "node:os";
import {join,resolve} from "node:path";
import test from "node:test";
import {gzipSync} from "node:zlib";
import {openingDonor,restoreDonor} from "./baseline-donor.mjs";

const workflow=readFileSync(new URL("../.github/workflows/dps-target.yml",import.meta.url),"utf8");
const task={spec:"mage",build:"fire",kind:"build"}, target="mage-fire-build";
const opening={PUBLISH:"true",PUBLISH_CONTINUATION:"0",CACHE_NAMESPACE:"sims-v1",LOGICAL:"42",GITHUB_RUN_ID:"42",GITHUB_RUN_ATTEMPT:"1",SHARED_CACHE_MISS:"true"};
test("only an opening published DPS build can use a complete restore miss",()=>{
  assert.match(workflow,/SHARED_CACHE_MISS: .*steps\.shared\.outcome == 'success' && steps\.shared\.outputs\.cache-hit == ''/);
  assert.ok(openingDonor(opening,task));
  for (const change of [{SHARED_CACHE_MISS:"false"},{PUBLISH:"false"},{CACHE_NAMESPACE:"sims-private-42"},
    {PUBLISH_CONTINUATION:"1"},{GITHUB_RUN_ID:"43"},{GITHUB_RUN_ATTEMPT:"2"}]) assert.ok(!openingDonor({...opening,...change},task));
  for (const kind of ["audit","fixed","race","bonus","tank-survival"]) assert.ok(!openingDonor(opening,{...task,kind}));
});

const digest=bytes=>createHash("sha256").update(bytes).digest("hex");
function answer(key,execution,creator="41",protobuf=[56,1]) {
  const body=gzipSync(Buffer.from(protobuf));
  const header={Key:key,Checksum:digest(body),Created:creator,LastUsed:creator,Duration:123,
    Origin:{logical_run:creator,workflow_run:creator,upstream_pin:"a".repeat(40)},ExecutionID:execution};
  return Buffer.concat([Buffer.from(JSON.stringify(header)+"\n"),body]);
}

test("published donors are resolved, staged and measured at the restore boundary",async t=>{
  const dir=mkdtempSync(join(tmpdir(),"published-donor-")), checkout=join(dir,".build/main"),
    reports=join(dir,".build/acceptance/reports"), cache=join(dir,".build/simulations");
  const repository=process.cwd();
  t.after(()=>{process.chdir(repository);rmSync(dir,{recursive:true,force:true});});
  const runDir=join(checkout,"results/runs/41");
  mkdirSync(runDir,{recursive:true});
  const git=(...args)=>execFileSync("git",["-C",checkout,...args],{encoding:"utf8",stdio:["ignore","pipe","pipe"]}).trim();
  git("init","-q");git("-c","user.name=fixture","-c","user.email=fixture@example.org","-c","commit.gpgSign=false","-c","core.hooksPath=.no-hooks","commit","--allow-empty","-qm","baseline");
  const env={...opening,TASK:JSON.stringify(task),SIM_FINGERPRINT:"b".repeat(64),GITHUB_REPOSITORY_ID:"1",PUBLISHED_BASELINE:git("rev-parse","HEAD")};
  execFileSync("go",["build","-tags=with_db","-o",join(dir,".build",process.platform==="win32"?"bis.exe":"bis"),"./cmd/bis"],
    {env:{...process.env,GOWORK:resolve(".build/go.work")}});
  mkdirSync(join(dir,"config"));
  cpSync("config/settings.json",join(dir,"config/settings.json"));
  cpSync("go.mod",join(dir,"go.mod"));
  process.chdir(dir);
  const {restoreAnswers}=await import("./dps-target.mjs");
  const {measure,journalMeasurements}=await import("./dps-segment.mjs");
  const source={run_id:"41",status:"complete",commit:"c".repeat(40),upstream_commit:"a".repeat(40),
    specs:{mage:{role:"dps",status:"complete"}},targets:{[target]:{}}};
  // The top-level publication carried Mage from its actual donor run.
  writeFileSync(join(checkout,"results/run.json"),JSON.stringify({run_id:"40",source_runs:{mage:"41"}}));
  writeFileSync(join(runDir,"run.json"),JSON.stringify(source));
  const family="checkpoint-41-mage-fire-build-0123456789abcdef";
  const receipt={name:family+"-attempt-1",run:"41",attempt:1,id:"123",fingerprint:env.SIM_FINGERPRINT};
  const interval={run:"41",attempt:1,segment:3,target,task,started_ms:10000,completed_ms:20000};
  const budget={logical_run:"41",revision:source.commit,pin:source.upstream_commit,intervals:[interval],
    jobs:[{run:"41",attempt:1,id:17,name:"fast-specs (mage) / full-0 / target",conclusion:"success",
      started:new Date(9000).toISOString(),completed:new Date(21000).toISOString()}]};
  const first=digest("b"), second=digest("a"), original=answer(first,"old/1"), other=answer(second,"old/2");
  for (const scenario of ["valid","flat legacy","missing","expired","wrong fingerprint","wrong target",
    "wrong artifact run","interrupted","wrong key","corrupt second answer","truncated archive","collision",
    "truncated protobuf","truncated protobuf with existing cache","missing result type","conflicting result types"]) await t.test(scenario,t=>{
    rmSync(cache,{recursive:true,force:true});rmSync(reports,{recursive:true,force:true});
    mkdirSync(cache,{recursive:true});
    const donor={...receipt};
    if (scenario==="flat legacy") donor.name=family;
    if (scenario==="wrong fingerprint") donor.fingerprint="d".repeat(64);
    if (scenario==="wrong target") donor.name=donor.name.replace("mage-fire","mage-frost");
    writeFileSync(join(runDir,"alternatives-budget.json"),JSON.stringify({...budget,
      ...(scenario!=="flat legacy" && {checkpoint_donors:{[target]:donor}})}));
    let downloads=0, currentCheckpointLookups=0;
    const truncated=scenario.startsWith("truncated protobuf");
    const existing=digest("existing")+".sim", existingBytes=answer(existing.slice(0,-4),"existing/1");
    if (scenario==="truncated protobuf with existing cache") writeFileSync(join(cache,existing),existingBytes);
    const gh=(cmd,...args)=>{
      if (cmd==="api" && args[0]?.endsWith("/runs/42"))
        return JSON.stringify({id:42,event:"workflow_dispatch",path:".github/workflows/dps-acceptance.yml",head_branch:"main",head_repository:{id:1}});
      if (cmd==="api" && args.includes("--paginate")) {
        assert.ok(args.includes("repos/{owner}/{repo}/actions/runs/42/artifacts"));
        currentCheckpointLookups++;
        return ""; // No current-logical checkpoint.
      }
      if (cmd==="api" && args[0].endsWith("/jobs/17/logs")) return [
        "  TARGET_ID: "+target,"  LOGICAL: 41","  REVISION: "+source.commit,"  PUBLISH: true",
        "  SIM_FINGERPRINT: "+env.SIM_FINGERPRINT,"Artifact winner-41-"+target+".zip successfully finalized. Artifact ID 125","Artifact "+family+".zip successfully finalized. Artifact ID 123",
      ].map(line=>"2026-12-29T12:00:00.0000000Z "+line).join("\n");
      if (cmd==="api") {
        assert.ok(args[0].endsWith("/artifacts/123"));
        if (scenario==="missing") throw Error("missing artifact");
        return JSON.stringify({name:donor.name,id:123,expired:scenario==="expired",
          workflow_run:{id:scenario==="wrong artifact run"?39:41,head_repository_id:1}});
      }
      assert.equal(cmd,"run");
      if (args[3]==="measurements-"+target+"-1-3") {
        assert.deepEqual(args.slice(0,3),["download","41","--name"]);
        const rows=[{key:first,kind:"raid"}];
        if (scenario!=="missing result type") rows.push({key:second,kind:"raid"});
        if (scenario==="conflicting result types") rows.push({key:second,kind:"bulk"});
        mkdirSync(args.at(-1));
        writeFileSync(join(args.at(-1),"calls.jsonl"),rows.map(row=>JSON.stringify(row)).join("\n"));
        return;
      }
      assert.deepEqual(args.slice(0,4),["download","41","--name",donor.name]);
      downloads++;
      const dest=args.at(-1);mkdirSync(dest);
      writeFileSync(join(dest,first+".sim"),original);
      if (scenario==="interrupted") throw Error("interrupted transfer");
      // Complete outer RaidSimResult field with a truncated tag inside RaidMetrics.
      const secondAnswer=truncated?answer(second,"old/2","41",[10,1,128]):other;
      writeFileSync(join(dest,second+".sim"),scenario==="corrupt second answer"?Buffer.from("bad"):scenario==="wrong key"?original:secondAnswer);
      writeFileSync(join(dest,"singleton-coverage.json"),JSON.stringify({logical_run:"41",build:"mage/fire",reservations:{}}));
      if (scenario!=="flat legacy") {
        const files=readdirSync(dest);
        execFileSync("tar",["-czf","checkpoint.tar.gz",...files],{cwd:dest});
        for (const name of files) rmSync(join(dest,name));
        if (scenario==="truncated archive") writeFileSync(join(dest,"checkpoint.tar.gz"),Buffer.from([31,139]));
      }
    };
    if (truncated) {
      const fixtureEnv={...env,TARGET_ID:target,CHECKPOINT_FAMILY:"checkpoint-42-"+target,GITHUB_REF_NAME:"main",
        GITHUB_STEP_SUMMARY:join(dir,"summary"),SPEC:task.spec,SEGMENT:"1",JOB_STATUS:"success"};
      for (const [key,value] of Object.entries(fixtureEnv)) {
        const previous=process.env[key];
        process.env[key]=value;
        t.after(()=>{if (previous===undefined) delete process.env[key]; else process.env[key]=previous;});
      }
      restoreAnswers(gh);
      assert.equal(downloads,1);
      assert.equal(currentCheckpointLookups,1);
      const populated=scenario==="truncated protobuf with existing cache";
      assert.deepEqual(readdirSync(cache),populated?[existing]:[]);
      if (populated) assert.deepEqual(readFileSync(join(cache,existing)),existingBytes);
      assert.ok(!existsSync(join(reports,"donor-executions.json")));
      assert.ok(!existsSync(join(reports,"resumed-from.json")));
      // The ordinary build can now miss the valid sibling and record fresh work.
      writeFileSync(join(reports,"calls.jsonl"),JSON.stringify({key:first,kind:"raid",stage:"gear",
        execution_id:"42/1",created_run:"42",hit:false,iterations:1,seconds:1}));
      measure();
      const measured=JSON.parse(readFileSync(join(reports,"run.json")));
      assert.equal(measured.targets[0].sims_run,1);
      assert.equal(measured.targets[0].cache_hits,0);
      assert.equal(measured.baseline_donor.status,"unavailable");
      assert.match(measured.baseline_donor.reason,new RegExp("invalid raid donor answer "+second));
      for (const field of ["installed","hits","distinct_keys"]) assert.equal(measured.baseline_donor[field],0);
      return;
    }
    const record=restoreDonor({checkout,cache,reports,env,gh});
    assert.ok(downloads<=1);
    if (!["valid","flat legacy","collision"].includes(scenario)) {
      assert.equal(record.status,"unavailable");assert.deepEqual(readdirSync(cache),[]);
      if (scenario==="missing result type") assert.match(record.reason,/unknown donor result type/);
      if (scenario==="conflicting result types") assert.match(record.reason,/conflicting donor result types/);
      assert.ok(!existsSync(join(reports,"donor-executions.json")));return;
    }
    assert.equal(record.installed,2);assert.equal(record.status,"restored");assert.equal(downloads,1);
    assert.deepEqual(readFileSync(join(cache,first+".sim")),original);
    assert.deepEqual(readFileSync(join(cache,second+".sim")),other);
    assert.deepEqual(readdirSync(cache).sort(),[first+".sim",second+".sim"].sort());
    assert.ok(!existsSync(join(reports,"resumed-from.json")));
    if (scenario==="collision") {
      // Run the normal current-logical checkpoint consumer over the installed donor.
      const module=new URL("./dps-target.mjs",import.meta.url).href, current="checkpoint-42-mage-fire-build-0000000000000000";
      const script=`import {restoreAnswers} from ${JSON.stringify(module)};
        import {mkdirSync,writeFileSync} from "node:fs";import {join} from "node:path";
        restoreAnswers((cmd,...args)=>{
          if(cmd==="run"){const dest=args.at(-1);mkdirSync(dest,{recursive:true});writeFileSync(join(dest,"${first}.sim"),Buffer.from("${answer(first,"new/1","42").toString("base64")}","base64"));return;}
          if(args[0].endsWith("/42")) return JSON.stringify({id:42,event:"workflow_dispatch",path:".github/workflows/dps-acceptance.yml",head_branch:"main",head_repository:{id:1}});
          return JSON.stringify({name:"${current}",id:124});
        });`;
      execFileSync(process.execPath,["--input-type=module","-e",script],{cwd:dir,env:{...process.env,...env,
        TARGET_ID:target,CHECKPOINT_FAMILY:current,GITHUB_REF_NAME:"main",SHARED_CACHE_MISS:"false"}});
      assert.deepEqual(readFileSync(join(cache,first+".sim")),answer(first,"new/1","42"));
    }
    const executions=JSON.parse(readFileSync(join(reports,"donor-executions.json")));
    const path=join(reports,"calls.jsonl");
    const events=[[first,"old/1",true],[second,"old/2",true],[second,"old/2",true],[second,"other/2",true],[second,"old/2",false]]
      .map(([key,execution_id,hit])=>({key,execution_id,hit,stage:"gear",created_run:"41",iterations:0,seconds:0}));
    writeFileSync(path,events.map(e=>JSON.stringify(e)).join("\n"));
    const stats=journalMeasurements(path,target,undefined,{executions,record}).baseline_donor;
    assert.equal(stats.hits,scenario==="collision"?2:3);assert.equal(stats.distinct_keys,scenario==="collision"?1:2);
  });
});
