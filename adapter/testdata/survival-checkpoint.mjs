// The Go fixture writes these files with the production range and cache codecs.
import assert from "node:assert/strict";
import {execFileSync} from "node:child_process";
import {cpSync, existsSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync} from "node:fs";
import {join} from "node:path";
import {fileURLToPath} from "node:url";

const cli = new URL("../../scripts/dps-target.mjs",import.meta.url);
const project = fileURLToPath(new URL("../../",import.meta.url));
const root = process.argv[2];
process.chdir(root);
const cache = ".build/simulations", reports = ".build/acceptance/reports";
const saved = ".build/acceptance/saved", upload = ".build/acceptance/upload";
for (const dir of [cache,reports,saved,"config"]) mkdirSync(dir,{recursive:true});
for (const file of ["go.mod","config/settings.json"]) cpSync(join(project,file),file);
const env=process.env;
Object.assign(env,{TASK:JSON.stringify({kind:"tank-survival",spec:"protection_paladin",build:"toughness"}),
  TARGET_ID:"protection_paladin-toughness-tank-survival",LOGICAL:"42",PUBLISH:"true",SEGMENT:"2",
  GITHUB_RUN_ID:"42",GITHUB_RUN_ATTEMPT:"1",GITHUB_REF_NAME:"main",GITHUB_REPOSITORY_ID:"1",
  GITHUB_OUTPUT:join(root,"output"),GITHUB_STEP_SUMMARY:join(root,"summary")});
const invoke=command=>execFileSync(process.execPath,[fileURLToPath(cli),command],{stdio:"pipe"});
invoke("identify");
const family=JSON.parse(readFileSync(env.GITHUB_OUTPUT,"utf8").match(/^checkpoint=(.*)$/m)[1]);
env.CHECKPOINT_FAMILY=family;
const {restoreAnswers,restoreSharedCache}=await import(cli);
const github=(cmd,...args)=>{
  if (cmd==="run") {cpSync(upload,args.at(-1),{recursive:true});return;}
  if (args.includes("repos/{owner}/{repo}/actions/runs/42"))
    return JSON.stringify({id:42,event:"workflow_dispatch",path:".github/workflows/dps-acceptance.yml",head_branch:"main",head_repository:{id:1}});
  assert.ok(args.includes("repos/{owner}/{repo}/actions/runs/42/artifacts"));
  return JSON.stringify({id:1,name:family+"-attempt-1"});
};
function header(bytes) {return JSON.parse(bytes.subarray(0,bytes.indexOf(10)));}
function editHeader(bytes,change) {
  const h=header(bytes);
  change(h);
  return Buffer.concat([Buffer.from(JSON.stringify(h)),bytes.subarray(bytes.indexOf(10))]);
}
const files=readdirSync("shared");
const suffix=files.find(file=>header(readFileSync(join("incoming",file))).SurvivalRange.Start===100);
assert.ok(suffix);
const extra=readdirSync("incoming").find(file=>!files.includes(file));
assert.ok(extra<suffix);
for (const mode of ["TPS conflict","TMI order conflict","range identity conflict","legacy range conflict","matching vectors","corrupt shared"]) {
  const conflict=mode.includes("conflict");
  cpSync("incoming",cache,{recursive:true});
  if (mode==="legacy range conflict") for (const f of files) {
    const path=join(cache,f);
    writeFileSync(path,editHeader(readFileSync(path),h=>{delete h.SurvivalRange;}));
  }
  writeFileSync(join(reports,"calls.jsonl"),[extra,...files].map(file=>JSON.stringify({stage:"search",key:file.slice(0,-4)})).join("\n"));
  writeFileSync(join(reports,"incomplete"),"boundary");
  invoke("collect");
  invoke("pack");
  const producer=JSON.parse(readFileSync(join(upload,"checkpoint-producer.json")));
  for (const restore of [restoreAnswers,restoreSharedCache]) {
    rmSync(cache,{force:true,recursive:true});
    const sources={"TMI order conflict":"tmi-conflict","TPS conflict":"shared","legacy range conflict":"shared","matching vectors":"matching"};
    cpSync(sources[mode] || "incoming",cache,{recursive:true});
    rmSync(join(cache,extra),{force:true});
    const before=new Map();
    for (const file of files) {
      const path=join(cache,file);
      let bytes=editHeader(readFileSync(path),h=>{
        h.LastUsed="previous";
        if (mode==="legacy range conflict") delete h.SurvivalRange;
        if (mode==="range identity conflict" && file===suffix) h.SurvivalRange.Start=0;
      });
      if (mode==="corrupt shared" && file===suffix) bytes[bytes.length-1]^=1;
      writeFileSync(path,bytes);
      before.set(file,bytes);
    }
    const marker=join(reports,"resumed-from.json");
    writeFileSync(marker,'{"stale":true}');
    if (conflict) {
      const metadata=join(cache,"checkpoint-producer.json");
      writeFileSync(metadata,"existing cache metadata");
      assert.throws(()=>restore(github),err=>err.message==="Conflicting survival range "+suffix);
      assert.deepEqual(readdirSync(cache).sort(),[...files,"checkpoint-producer.json"].sort());
      assert.equal(readFileSync(metadata,"utf8"),"existing cache metadata");
      for (const [file,bytes] of before) assert.deepEqual(readFileSync(join(cache,file)),bytes);
      assert.equal(existsSync(marker),false);
    } else {
      restore(github);
      assert.deepEqual(JSON.parse(readFileSync(marker)),producer);
      for (const f of [extra,...files]) assert.deepEqual(readFileSync(join(cache,f)),readFileSync(join(saved,f)));
    }
    invoke("measure");
    assert.deepEqual(JSON.parse(readFileSync(join(reports,"run.json"))).resumed_from,conflict ? undefined : producer);
    assert.ok(!readdirSync(reports).some(f=>f.startsWith("checkpoint-")));
    console.log(restore.name+": "+mode+" passed");
  }
}
