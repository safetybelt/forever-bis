// A local artifact transport for the survival progress fixtures. All collection,
// measurement, archive validation and installation use the production commands.
import assert from "node:assert/strict";
import {execFileSync} from "node:child_process";
import {createHash} from "node:crypto";
import {cpSync, existsSync, mkdirSync, readFileSync, rmSync, writeFileSync} from "node:fs";
import {join, resolve} from "node:path";
import {fileURLToPath} from "node:url";
import {gzipSync} from "node:zlib";

const cli = new URL("../../scripts/dps-target.mjs", import.meta.url);
const json = path => JSON.parse(readFileSync(path, "utf8"));
const progress = json(0);
const task = {kind:"tank-survival", spec:"protection_paladin", build:"toughness"};
const root = resolve(".build/acceptance"), cache = resolve(".build/simulations");
const reports = join(root,"reports"), saved = join(root,"saved"), upload = join(root,"upload");
for (const dir of [cache,reports,saved,"config"]) mkdirSync(dir,{recursive:true});
for (const file of ["config/settings.json","go.mod"]) cpSync(new URL("../../"+file,import.meta.url),file);
const attempt = existsSync(join(reports,"resumed-from.json")) ? json(join(reports,"resumed-from.json")).attempt+1 : 1;
Object.assign(process.env,{
  TASK:JSON.stringify(task), TARGET_ID:"protection_paladin-toughness-tank-survival",
  LOGICAL:"42", PUBLISH:"true", SEGMENT:String(attempt), GITHUB_RUN_ID:"42", GITHUB_RUN_ATTEMPT:String(attempt),
  GITHUB_REF_NAME:"main", GITHUB_REPOSITORY_ID:"1", GITHUB_OUTPUT:resolve("outputs"), GITHUB_STEP_SUMMARY:resolve("summary")
});
const invoke = command => execFileSync(process.execPath,[fileURLToPath(cli),command],{stdio:"pipe"});
const hash = bytes => createHash("sha256").update(bytes).digest("hex");
const key = hash("cached answer"), compressed = gzipSync(Buffer.from([8,1]));
const answer = Buffer.concat([Buffer.from(JSON.stringify({Key:key,Checksum:hash(compressed),Created:"42",LastUsed:"42",Duration:1})+"\n"),compressed]);
const file = join(cache,key+".sim");
if (attempt===1) writeFileSync(file,answer);
assert.deepEqual(readFileSync(file),answer);
const journal = [{stage:"search",key,hit:attempt>1,iterations:1}];
if (progress) journal.push({survival_progress:progress});
writeFileSync(join(reports,"calls.jsonl"),journal.map(row=>JSON.stringify(row)).join("\n"));
writeFileSync(join(reports,"incomplete"),"segment boundary");
invoke("identify");
process.env.CHECKPOINT_FAMILY = JSON.parse(readFileSync(process.env.GITHUB_OUTPUT,"utf8").match(/^checkpoint=(.*)$/m)[1]);
invoke("collect");
invoke("measure");
invoke("pack");
const producer = json(join(upload,"checkpoint-producer.json"));
assert.deepEqual(json(join(reports,"run.json")).survival_progress,progress ?? undefined);
assert.deepEqual(producer.survival_progress,progress ?? undefined);
rmSync(file);
const {restoreAnswers} = await import(cli);
restoreAnswers((command,...args)=>{
  if (command==="run") return cpSync(upload,args.at(-1),{recursive:true});
  if (args.includes("repos/{owner}/{repo}/actions/runs/42"))
    return JSON.stringify({id:42,event:"workflow_dispatch",path:".github/workflows/dps-acceptance.yml",head_branch:"main",head_repository:{id:1}});
  assert.ok(args.includes("repos/{owner}/{repo}/actions/runs/42/artifacts"));
  return JSON.stringify({id:attempt,name:producer.checkpoint});
});
assert.deepEqual(json(join(reports,"resumed-from.json")),producer);
assert.deepEqual(readFileSync(file),answer);
