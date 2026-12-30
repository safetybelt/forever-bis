import assert from "node:assert/strict";
import {execFileSync} from "node:child_process";
import {createHash, randomBytes} from "node:crypto";
import {cpSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync} from "node:fs";
import {tmpdir} from "node:os";
import {join} from "node:path";
import {fileURLToPath} from "node:url";
import test from "node:test";
import {gzipSync} from "node:zlib";

const workflow = readFileSync(new URL("../.github/workflows/dps-target.yml",import.meta.url),"utf8").replaceAll("\r\n","\n");
const target = new URL("./dps-target.mjs",import.meta.url);
const cli = fileURLToPath(target);
const task = {spec:"protection_warrior",build:"offensive",kind:"tank-survival",dependency:{run:"41"}};
const id = "protection_warrior-offensive-tank-survival";
const hash = bytes => createHash("sha256").update(bytes).digest("hex");

function answer(label) {
  const key = hash(label);
  const compressed = gzipSync(Buffer.from([8,label.length]));
  const header = {Key:key,Checksum:hash(compressed),Created:"42",LastUsed:"42",Duration:1};
  return {key,file:key+".sim",bytes:Buffer.concat([Buffer.from(JSON.stringify(header)+"\n"),compressed])};
}

test("the checkpoint upload is immutable per attempt and both consumers select by the frozen family",()=>{
  const [producer,cache] = workflow.split(/^  cache:$/m);
  const upload = producer.split(/^      - /m).find(s=>s.includes("path: .build/acceptance/upload"));
  assert.ok(upload.includes("name: ${{ fromJSON(steps.pack.outputs.artifact) }}"));
  assert.doesNotMatch(upload,/overwrite: true/);
  assert.match(producer,/CHECKPOINT_FAMILY: .*steps\.name\.outputs\.checkpoint/);
  assert.match(producer,/run: node "\$RECOVERY_SCRIPT" restore\n/);
  assert.match(cache,/CHECKPOINT_FAMILY: .*needs\.target\.outputs\.checkpoint/);
  assert.match(cache,/run: node "\$RECOVERY_SCRIPT" restoreSharedCache\s+- run: node scripts\/dps-segment\.mjs trim/);
});

test("both recovery entry points select usable checkpoints before committing answers and lineage",async t=>{
  const dir = mkdtempSync(join(tmpdir(),"tank-checkpoint-"));
  t.after(()=>rmSync(dir,{recursive:true,force:true}));
  mkdirSync(join(dir,"config"));
  for (const file of ["config/settings.json","go.mod"]) cpSync(file,join(dir,file));
  const env = {...process.env,TASK:JSON.stringify(task),LOGICAL:"42",PUBLISH:"true",TARGET_ID:id,
    GITHUB_RUN_ID:"42",GITHUB_RUN_ATTEMPT:"2",SEGMENT:"7",GITHUB_REF_NAME:"main",GITHUB_REPOSITORY_ID:"1",
    GITHUB_OUTPUT:join(dir,"outputs"),GITHUB_STEP_SUMMARY:join(dir,"summary")};
  const acceptance = join(dir,".build/acceptance"), reports = join(acceptance,"reports");
  const cache = join(dir,".build/simulations"), saved = join(acceptance,"saved"), upload = join(acceptance,"upload");
  for (const sub of [reports,cache,saved]) mkdirSync(sub,{recursive:true});
  const prior = answer("prior"), newer = answer("newer"), unrelated = answer("unrelated");
  const invoke = (...args)=>execFileSync(process.execPath,args,{cwd:dir,env,encoding:"utf8",stdio:["ignore","pipe","pipe"]});
  invoke(cli,"identify");
  const family = JSON.parse(readFileSync(env.GITHUB_OUTPUT,"utf8").match(/^checkpoint=(.*)$/m)[1]);
  env.CHECKPOINT_FAMILY=family;
  function collect(entry,attempt) {
    env.GITHUB_RUN_ATTEMPT=String(attempt);
    rmSync(saved,{recursive:true,force:true});
    mkdirSync(saved);
    writeFileSync(join(reports,"incomplete"),"boundary");
    writeFileSync(join(reports,"calls.jsonl"),JSON.stringify({stage:"search",key:entry.key,hit:false}));
    writeFileSync(join(cache,entry.file),entry.bytes);
    invoke(cli,"collect");
    invoke(cli,"pack");
    const name = JSON.parse(readFileSync(env.GITHUB_OUTPUT,"utf8").trim().split("\n").at(-1).slice("artifact=".length));
    return {name,marker:JSON.parse(readFileSync(join(upload,"checkpoint-producer.json")))};
  }
  const {marker,name:oldName} = collect(prior,2);
  assert.equal(marker.checkpoint,oldName);
  assert.equal(oldName,family+"-attempt-2");
  const earlier = join(dir,"earlier"), legacy = join(dir,"legacy"), replacement = join(dir,"replacement");
  cpSync(upload,earlier,{recursive:true});
  cpSync(saved,legacy,{recursive:true});
  const {marker:newMarker,name:newName} = collect(newer,10);
  assert.equal(newName,family+"-attempt-10");
  cpSync(upload,replacement,{recursive:true});
  const durable=join(dir,"artifacts");
  const fixture = `
    import {restore,restoreSharedCache} from ${JSON.stringify(target.href)};
    import {appendFileSync,cpSync,readdirSync} from "node:fs";
    import {join} from "node:path";
    const durable=${JSON.stringify(durable)};
    function github(cmd,...args) {
      if(cmd==="run") {
        appendFileSync("downloads",args[1]+"/"+args[3]+"\\n");
        cpSync(join(durable,args[1],args[3]),args.at(-1),{recursive:true});
        return;
      }
      if(args.some(a=>a.startsWith("name=winner-"))) return '[{"artifacts":[]}]';
      const runInfo=id=>({id,created_at:"2026-12-22T18:00:00Z",event:"workflow_dispatch",
        path:".github/workflows/dps-acceptance.yml",head_branch:"main",head_repository:{id:1}});
      for (const id of [42,43]) if(args.includes("repos/{owner}/{repo}/actions/runs/"+id)) return JSON.stringify(runInfo(id));
      if(args.includes("repos/{owner}/{repo}/actions/workflows/dps-acceptance.yml/runs"))
        return readdirSync(durable).map(run=>JSON.stringify(runInfo(Number(run)))).join("\\n");
      const route=args.find(a=>a.endsWith("/artifacts"));
      if(!route) throw Error("Unexpected GitHub call "+args);
      const names=readdirSync(join(durable,route.split("/").at(-2)));
      return names.map((name,i)=>JSON.stringify({id:i+1,name})).join("\\n");
    }
    (process.env.CONSUMER==="cache" ? restoreSharedCache : restore)(github);
  `;
  for (const scenario of ["truncated","marker only","failed upload","successful replacement","wrong marker","wrong answer key","packed legacy","flat legacy","markerless legacy","markerless packed"]) {
    await t.test(scenario,()=>{
      rmSync(durable,{recursive:true,force:true});
      const sameRun = ["failed upload","successful replacement"].includes(scenario);
      env.GITHUB_RUN_ID=sameRun ? "42" : "43";
      const old=join(durable,"42",oldName), latest=join(durable,env.GITHUB_RUN_ID,newName);
      cpSync(earlier,old,{recursive:true});
      // A different frozen dependency must never enter the candidate set.
      cpSync(replacement,join(durable,"42",family+"-other-attempt-11"),{recursive:true});
      let expected=prior, producer={...marker,checkpoint:oldName};
      if (scenario==="failed upload") {
        // Only finalized artifacts enter the run listing. Opening a new upload
        // under its own name leaves attempt 2 intact when the transfer fails.
        assert.notEqual(latest,old);
        const inflight=join(dir,"inflight",newName);
        mkdirSync(inflight,{recursive:true});
        cpSync(join(replacement,"checkpoint-producer.json"),join(inflight,"checkpoint-producer.json"));
        // Transfer stops here, before the archive and service finalization.
        rmSync(inflight,{recursive:true});
        assert.deepEqual(readdirSync(old).sort(),["checkpoint-producer.json","checkpoint.tar.gz"]);
      } else if (scenario.includes("legacy")) {
        const flat=join(durable,"43",family);
        cpSync(scenario==="packed legacy" ? earlier : legacy,flat,{recursive:true});
        producer={...marker,workflow_run:"43",checkpoint:family};
        writeFileSync(join(flat,"checkpoint-producer.json"),JSON.stringify(producer));
        if (scenario==="markerless legacy") {rmSync(join(flat,"checkpoint-producer.json"));producer=undefined;}
      } else {
        cpSync(replacement,latest,{recursive:true});
        const current={...newMarker,workflow_run:env.GITHUB_RUN_ID};
        writeFileSync(join(latest,"checkpoint-producer.json"),JSON.stringify(current));
        const archive=join(latest,"checkpoint.tar.gz");
        if (scenario==="truncated") {
          // A complete first answer can be extracted before tar encounters
          // the truncated second member. Neither may leak into the cache.
          writeFileSync(join(dir,newer.file),newer.bytes);
          writeFileSync(join(dir,"tail"),randomBytes(64*1024));
          execFileSync("tar",["-czf",archive,newer.file,"tail"],{cwd:dir});
          writeFileSync(archive,readFileSync(archive).subarray(0,4096));
        } else if (scenario==="marker only") rmSync(archive);
        else if (scenario==="wrong answer key") {
          rmSync(archive);
          writeFileSync(join(latest,newer.file),prior.bytes);
        } else if (scenario==="wrong marker")
          writeFileSync(join(latest,"checkpoint-producer.json"),JSON.stringify({...current,target_id:"another-build"}));
        else {
          expected=newer;
          producer={...current,checkpoint:newName};
          if (scenario==="markerless packed") {rmSync(join(latest,"checkpoint-producer.json"));producer=undefined;}
        }
      }
      for (const consumer of ["continuation","cache"]) {
        env.CONSUMER=consumer;
        rmSync(cache,{recursive:true,force:true});
        mkdirSync(cache);
        if (consumer==="cache") writeFileSync(join(cache,unrelated.file),unrelated.bytes);
        writeFileSync(join(reports,"resumed-from.json"),'{"stale":true}');
        writeFileSync(join(dir,"downloads"),"");
        invoke("--input-type=module","-e",fixture);
        const downloads=readFileSync(join(dir,"downloads"),"utf8").trim().split("\n");
        if (scenario.includes("legacy")) assert.deepEqual(downloads,["43/"+family]);
        else if (scenario==="failed upload") assert.deepEqual(downloads,["42/"+oldName]);
        else if (expected===newer) assert.deepEqual(downloads,[env.GITHUB_RUN_ID+"/"+newName]);
        else assert.deepEqual(downloads,[env.GITHUB_RUN_ID+"/"+newName,"42/"+oldName]);
        const entries=consumer==="cache" ? [unrelated,expected] : [expected];
        assert.deepEqual(readdirSync(cache).sort(),entries.map(e=>e.file).sort());
        for (const entry of entries) assert.deepEqual(readFileSync(join(cache,entry.file)),entry.bytes);
        invoke(cli,"measure");
        assert.deepEqual(JSON.parse(readFileSync(join(reports,"run.json"))).resumed_from,producer);
        assert.ok(!readdirSync(reports).some(name=>name.startsWith("checkpoint-")));
      }
    });
  }
});
