import assert from "node:assert/strict";
import {execFileSync} from "node:child_process";
import {createHash} from "node:crypto";
import {cpSync,existsSync,mkdirSync,mkdtempSync,readFileSync,readdirSync,rmSync,writeFileSync} from "node:fs";
import {tmpdir} from "node:os";
import {join} from "node:path";
import test from "node:test";
import {gzipSync} from "node:zlib";
import {openingDonor,restoreDonor} from "./baseline-donor.mjs";
import {journalMeasurements} from "./dps-segment.mjs";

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
function answer(key,execution,creator="41") {
  const body=gzipSync(Buffer.from([8,1]));
  const header={Key:key,Checksum:digest(body),Created:creator,LastUsed:creator,Duration:123,
    Origin:{logical_run:creator,workflow_run:creator,upstream_pin:"a".repeat(40)},ExecutionID:execution};
  return Buffer.concat([Buffer.from(JSON.stringify(header)+"\n"),body]);
}

test("published donors are resolved, staged and measured at the restore boundary",async t=>{
  const dir=mkdtempSync(join(tmpdir(),"published-donor-")), checkout=join(dir,".build/main"),
    reports=join(dir,".build/acceptance/reports"), cache=join(dir,".build/simulations");
  t.after(()=>rmSync(dir,{recursive:true,force:true}));
  const runDir=join(checkout,"results/runs/41");
  mkdirSync(runDir,{recursive:true});
  const git=(...args)=>execFileSync("git",["-C",checkout,...args],{encoding:"utf8",stdio:["ignore","pipe","pipe"]}).trim();
  git("init","-q");git("-c","user.name=fixture","-c","user.email=fixture@example.org","-c","commit.gpgSign=false","-c","core.hooksPath=.no-hooks","commit","--allow-empty","-qm","baseline");
  const env={...opening,TASK:JSON.stringify(task),SIM_FINGERPRINT:"b".repeat(64),GITHUB_REPOSITORY_ID:"1",PUBLISHED_BASELINE:git("rev-parse","HEAD")};
  const source={run_id:"41",status:"complete",commit:"c".repeat(40),upstream_commit:"a".repeat(40),
    specs:{mage:{role:"dps",status:"complete"}},targets:{[target]:{}}};
  // The top-level publication carried Mage from its actual donor run.
  writeFileSync(join(checkout,"results/run.json"),JSON.stringify({run_id:"40",source_runs:{mage:"41"}}));
  writeFileSync(join(runDir,"run.json"),JSON.stringify(source));
  const family="checkpoint-41-mage-fire-build-0123456789abcdef";
  const receipt={name:family+"-attempt-1",run:"41",attempt:1,id:"123",fingerprint:env.SIM_FINGERPRINT};
  const interval={run:"41",attempt:1,target,task,started_ms:10000,completed_ms:20000};
  const budget={logical_run:"41",revision:source.commit,pin:source.upstream_commit,intervals:[interval],
    jobs:[{run:"41",attempt:1,id:17,name:"fast-specs (mage) / full-0 / target",conclusion:"success",
      started:new Date(9000).toISOString(),completed:new Date(21000).toISOString()}]};
  const first=digest("a"), second=digest("b"), original=answer(first,"old/1"), other=answer(second,"old/2");
  for (const scenario of ["valid","flat legacy","missing","expired","wrong fingerprint","wrong target",
    "wrong artifact run","interrupted","wrong key","corrupt second answer","truncated archive","collision"]) await t.test(scenario,()=>{
    rmSync(cache,{recursive:true,force:true});rmSync(reports,{recursive:true,force:true});
    mkdirSync(cache,{recursive:true});
    const donor={...receipt};
    if (scenario==="flat legacy") donor.name=family;
    if (scenario==="wrong fingerprint") donor.fingerprint="d".repeat(64);
    if (scenario==="wrong target") donor.name=donor.name.replace("mage-fire","mage-frost");
    writeFileSync(join(runDir,"alternatives-budget.json"),JSON.stringify({...budget,
      ...(scenario!=="flat legacy" && {checkpoint_donors:{[target]:donor}})}));
    let downloads=0;
    const gh=(cmd,...args)=>{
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
      assert.equal(cmd,"run");assert.deepEqual(args.slice(0,4),["download","41","--name",donor.name]);
      downloads++;
      const dest=args.at(-1);mkdirSync(dest);
      writeFileSync(join(dest,first+".sim"),original);
      if (scenario==="interrupted") throw Error("interrupted transfer");
      writeFileSync(join(dest,second+".sim"),scenario==="corrupt second answer"?Buffer.from("bad"):scenario==="wrong key"?original:other);
      writeFileSync(join(dest,"singleton-coverage.json"),JSON.stringify({logical_run:"41",build:"mage/fire",reservations:{}}));
      if (scenario!=="flat legacy") {
        const files=readdirSync(dest);
        execFileSync("tar",["-czf","checkpoint.tar.gz",...files],{cwd:dest});
        for (const name of files) rmSync(join(dest,name));
        if (scenario==="truncated archive") writeFileSync(join(dest,"checkpoint.tar.gz"),Buffer.from([31,139]));
      }
    };
    const record=restoreDonor({checkout,cache,reports,env,gh});
    assert.ok(downloads<=1);
    if (!["valid","flat legacy","collision"].includes(scenario)) {
      assert.equal(record.status,"unavailable");assert.deepEqual(readdirSync(cache),[]);
      assert.ok(!existsSync(join(reports,"donor-executions.json")));return;
    }
    assert.equal(record.installed,2);assert.equal(record.status,"restored");assert.equal(downloads,1);
    assert.deepEqual(readFileSync(join(cache,first+".sim")),original);
    assert.deepEqual(readdirSync(cache).sort(),[first+".sim",second+".sim"].sort());
    assert.ok(!existsSync(join(reports,"resumed-from.json")));
    if (scenario==="collision") {
      // Run the normal current-logical checkpoint consumer over the installed donor.
      const module=new URL("./dps-target.mjs",import.meta.url).href, current="checkpoint-42-mage-fire-build-0000000000000000";
      mkdirSync(join(dir,"config"),{recursive:true});cpSync("config/settings.json",join(dir,"config/settings.json"));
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
