import {execFileSync} from "node:child_process";
import {closeSync, existsSync, mkdirSync, mkdtempSync, openSync, readFileSync, readdirSync, renameSync, rmdirSync, rmSync, writeFileSync} from "node:fs";
import {join, resolve} from "node:path";
import {unpack} from "./target-checkpoint.mjs";

const actions="repos/{owner}/{repo}/actions";
const json=file=>JSON.parse(readFileSync(file,"utf8"));
const decimal=value=>/^[1-9]\d*$/.test(String(value));
const sha=value=>/^[a-f0-9]{40}$/.test(value);
const hash=value=>/^[a-f0-9]{64}$/.test(value);

export function openingDonor(env,task) {
  return env.SHARED_CACHE_MISS==="true" && env.PUBLISH==="true" && env.CACHE_NAMESPACE==="sims-v1" &&
    env.PUBLISH_CONTINUATION==="0" && env.LOGICAL===env.GITHUB_RUN_ID && env.GITHUB_RUN_ATTEMPT==="1" && task.kind==="build" &&
    !task.input && !task.dependency;
}

// Older publications have no compact receipt. Their frozen timeline identifies
// the workflow/attempt. The producing job records the fingerprint and upload ID.
export function legacyReceipt(budget, target, task, gh) {
  const intervals=budget.intervals.filter(i=>i.target===target && i.task.kind==="build" &&
    i.task.spec===task.spec && i.task.build===task.build);
  const last=intervals.sort((a,b)=>b.completed_ms-a.completed_ms)[0];
  if (!last) throw Error("Missing published target interval");
  const receipts=[];
  for (const job of budget.jobs) {
    if (job.run!==last.run || job.attempt!==last.attempt || job.conclusion!=="success" ||
        !job.name.startsWith("fast-specs ("+task.spec+") / full-") || !/\/ full-\d+ \/ target$/.test(job.name) ||
        !(Date.parse(job.started)<=last.started_ms && Date.parse(job.completed)+1000>=last.completed_ms)) continue;
    const endpoint=actions+"/jobs/"+job.id+"/logs";
    let log;
    try {
      log=gh("api",endpoint,"--allow-escape-sequences");
    } catch (err) {
      // Older gh versions already return the raw log when stdout is a pipe.
      if (!String(err.stderr).includes("unknown flag: --allow-escape-sequences")) throw err;
      log=gh("api",endpoint);
    }
    const lines=log.split(/\r?\n/).map(line=>line.replace(/^\S+Z /,""));
    if (!lines.includes("  TARGET_ID: "+target) || !lines.includes("  LOGICAL: "+budget.logical_run) ||
        !lines.includes("  REVISION: "+budget.revision) || !lines.includes("  PUBLISH: true")) continue;
    const fingerprints=new Set(lines.filter(l=>l.startsWith("  SIM_FINGERPRINT: ")).map(l=>l.trim().split(": ")[1]));
    if (fingerprints.size!==1) throw Error("Ambiguous producer fingerprint");
    const winner="Artifact winner-"+budget.logical_run+"-"+target+".zip successfully finalized. Artifact ID ";
    if (!lines.some(line=>line.startsWith(winner) && decimal(line.slice(winner.length)))) continue;
    const prefix="checkpoint-"+budget.logical_run+"-"+target+"-";
    for (const line of lines) {
      const m=/^Artifact (\S+)\.zip successfully finalized\. Artifact ID (\d+)$/.exec(line);
      if (m && m[1].startsWith(prefix)) receipts.push({run:last.run,attempt:last.attempt,name:m[1],id:m[2],fingerprint:[...fingerprints][0]});
    }
  }
  if (receipts.length!==1) throw Error("Missing or ambiguous published checkpoint receipt");
  return receipts[0];
}

function publishedCheckpoint(checkout, task, target, record, env, gh) {
  if (!sha(env.PUBLISHED_BASELINE) ||
      execFileSync("git",["-C",checkout,"rev-parse","HEAD"],{encoding:"utf8"}).trim()!==env.PUBLISHED_BASELINE)
    throw Error("Frozen baseline checkout mismatch");
  const results=join(checkout,"results"), manifest=json(join(results,"run.json"));
  const logical=manifest.source_runs?.[task.spec] ?? manifest.run_id;
  if (!decimal(logical)) throw Error("Invalid published logical run");
  record.logical_run=logical;
  // A carried spec's source publication can be outside the sparse checkout.
  const archived=name=>{
    const path=join(results,"runs",logical,name);
    if (existsSync(path)) return json(path);
    return JSON.parse(execFileSync("git",["-C",checkout,"show","HEAD:results/runs/"+logical+"/"+name],
      {encoding:"utf8",maxBuffer:256*1024*1024}));
  };
  const source=logical===manifest.run_id ? manifest : archived("run.json");
  const budget=archived("alternatives-budget.json");
  if (source.run_id!==logical || source.status!=="complete" || source.specs?.[task.spec]?.role!=="dps" ||
      source.specs[task.spec].status!=="complete" || !source.targets?.[target] || budget.logical_run!==logical || budget.revision!==source.commit ||
      budget.pin!==source.upstream_commit) throw Error("Published build context mismatch");
  const donor=budget.checkpoint_donors?.[target] ?? legacyReceipt(budget,target,task,gh);
  const recorded=budget.intervals.filter(i=>i.run===donor.run && i.attempt===donor.attempt &&
    i.target===target && i.task?.kind==="build" && i.task.spec===task.spec && i.task.build===task.build);
  if (recorded.length!==1 || !Number.isSafeInteger(recorded[0].segment) || recorded[0].segment<0)
    throw Error("Missing or ambiguous donor segment");
  const prefix="checkpoint-"+logical+"-"+target+"-";
  const family=donor.name.split("-attempt-")[0];
  if (!decimal(donor.run) || !decimal(donor.id) || !decimal(donor.attempt) || !donor.name.startsWith(prefix) ||
      !/^[0-9a-f]{16}$/.test(family.slice(prefix.length)) ||
      (donor.name!==family && donor.name!==family+"-attempt-"+donor.attempt) ||
      !hash(donor.fingerprint) || donor.fingerprint!==env.SIM_FINGERPRINT)
    throw Error("Incompatible published checkpoint");
  Object.assign(record,{workflow_run:donor.run,artifact_id:donor.id,artifact:donor.name});
  return {...donor,segment:recorded[0].segment};
}

function verifyArtifact(donor, env, gh) {
  const endpoint=actions+"/artifacts/"+donor.id;
  const meta=JSON.parse(gh("api",endpoint));
  if (meta.expired || meta.name!==donor.name || String(meta.id)!==String(donor.id) ||
      String(meta.workflow_run?.id)!==donor.run || String(meta.workflow_run?.head_repository_id)!==env.GITHUB_REPOSITORY_ID)
    throw Error("Expired or mismatched published artifact");
}

export function restoreDonor({checkout,cache,reports,env=process.env,gh}) {
  const task=JSON.parse(env.TASK), target=[task.spec,task.build,"build"].join("-");
  const record={target,status:"unavailable",installed:0};
  mkdirSync(reports,{recursive:true});
  const staging=mkdtempSync(join(reports,"baseline-"));
  try {
    const donor=publishedCheckpoint(checkout,task,target,record,env,gh);
    verifyArtifact(donor,env,gh);
    const download=join(staging,"download");
    gh("run","download",donor.run,"--name",donor.name,"--dir",download);
    verifyArtifact(donor,env,gh); // The name-based download must still refer to the immutable ID.
    const answers=join(staging,"answers"), executions={};
    mkdirSync(answers);
    const payload=unpack(download,donor,target,task,record.logical_run,cache,h=>{
      if (h.SurvivalRange || !h.ExecutionID || !h.Origin?.logical_run || !sha(h.Origin.upstream_pin) ||
          !h.Origin.workflow_run) throw Error("Missing DPS answer provenance");
      executions[h.Key]=h.ExecutionID;
    });
    const keys=Object.keys(executions);
    for (const key of keys) renameSync(join(payload.dir,key+".sim"),join(answers,key+".sim"));
    if (!keys.length) throw Error("No simulation answers");
    const measurements=join(staging,"measurements");
    gh("run","download",donor.run,"--name",`measurements-${target}-${donor.attempt}-${donor.segment}`,"--dir",measurements);
    const journal=openSync(join(measurements,"calls.jsonl"),"r");
    try {
      execFileSync(resolve(".build/bis"),["-validate-dps-donor",answers],{stdio:[journal,"ignore","pipe"]});
    } catch (err) {
      throw Error(err.stderr?.toString().trim() || err.message,{cause:err});
    } finally {
      closeSync(journal);
    }
    if (existsSync(cache) && readdirSync(cache).length) throw Error("Opening cache is populated");
    writeFileSync(join(reports,"donor-executions.json"),JSON.stringify(executions));
    if (existsSync(cache)) rmdirSync(cache);
    renameSync(answers,cache); // Commit the entire validated directory on the same filesystem.
    record.status="restored";
    record.installed=keys.length;
  } catch (err) {
    rmSync(join(reports,"donor-executions.json"),{force:true});
    record.reason=err.status!==undefined ? "Donor metadata or archive unavailable" : err.message;
  } finally {
    rmSync(staging,{recursive:true,force:true});
    mkdirSync(cache,{recursive:true});
  }
  writeFileSync(join(reports,"donor-restore.json"),JSON.stringify(record));
  return record;
}
