import {execFileSync} from "node:child_process";
import {readFileSync, mkdtempSync, copyFileSync, writeFileSync, rmSync} from "node:fs";
import {basename, dirname, join} from "node:path";
import {pathToFileURL} from "node:url";

const gh=(...args)=>execFileSync("gh",args,{encoding:"utf8"});
export function receiptName(logical, task, sequence) {
  return ["singleton-v1",logical,task.spec,task.build,sequence].join("-");
}

// The nightly concurrency group serializes dispatches, including continuations.
// Finalized, immutable receipts form a contiguous sequence. Every receipt
// contains the cumulative target checkpoint, so recovery needs one download.
export async function restoreReceipts(env, path, github=gh, writer, put=upload) {
  const task=JSON.parse(env.TASK);
  const local=readCheckpoint(path);
  // Even the original attempt can restart locally. Check the artifact service
  // before issuing work, independently of ordinary target checkpoint discovery.
  const original=JSON.parse(github("api","repos/{owner}/{repo}/actions/runs/"+env.LOGICAL));
  const age=Date.now()-Date.parse(original.created_at);
  if (!(age>=0 && age<Number(env.GITHUB_RETENTION_DAYS)*86400000))
    throw Error("Singleton receipts outside guaranteed retention");
  let low=0, high=28, latest;
  while (low<high) {
    const sequence=Math.ceil((low+high)/2);
    const name=receiptName(env.LOGICAL,task,sequence);
    const match=findArtifact(env,name,github);
    if (!match) {high=sequence-1;continue;}
    latest=match;low=sequence;
  }
  if (local && local.receipt_sequence>low) {
    if (!writer || local.receipt_writer!==String(writer.id) || local.receipt_sequence!==low+1 ||
        local.logical_run!==env.LOGICAL || local.build!==task.spec+"/"+task.build) throw Error("Missing durable singleton receipt");
    // The writer checkpoint survived a failed acknowledgment. Reissue exactly
    // the persisted transition, even when the response to its upload was lost.
    await saveReceipt(env,path,github,put);
    return;
  }
  if (!latest) return;
  const tmp=mkdtempSync(join(dirname(path),".receipt-"));
  try {
    download(latest,tmp,github);
    const file=join(tmp,basename(path)), saved=readCheckpoint(file);
    if (saved?.receipt_sequence!==low || saved.logical_run!==env.LOGICAL || saved.build!==task.spec+"/"+task.build ||
        !saved.reservations || Object.keys(saved.reservations).length>14) throw Error("Invalid singleton receipt");
    if (local?.receipt_sequence===low && local.logical_run===saved.logical_run && local.build===saved.build &&
        Object.entries(saved.reservations).every(([key,r])=>local.reservations?.[key]?.request===r.request &&
          (r.status!=="dispatch_unknown" || local.reservations[key].status!=="reserved"))) return;
    copyFileSync(file,path);
  } finally {rmSync(tmp,{recursive:true,force:true});}
}

function findArtifact(env,name,github) {
  const pages=JSON.parse(github("api","--paginate","--slurp","--method","GET",
    "repos/{owner}/{repo}/actions/artifacts","-f","name="+name,"-f","per_page=100"));
  const matches=pages.flatMap(p=>p.artifacts).filter(a=>a.name===name && a.workflow_run?.head_branch===env.GITHUB_REF_NAME &&
    String(a.workflow_run.head_repository_id)===env.GITHUB_REPOSITORY_ID);
  if (!matches.length) return;
  if (matches.length!==1 || matches[0].expired) throw Error("Unavailable or conflicting singleton artifact "+name);
  return matches[0];
}

function download(artifact,dir,github) {
  const run=String(artifact.workflow_run.id);
  const source=JSON.parse(github("api","repos/{owner}/{repo}/actions/runs/"+run));
  if (source.event!=="workflow_dispatch" || source.path!==".github/workflows/dps-acceptance.yml")
    throw Error("Unexpected singleton receipt producer");
  github("run","download",run,"--name",artifact.name,"--dir",dir);
}

async function upload(name,path) {
  const {DefaultArtifactClient}=await import("@actions/artifact");
  const {id}=await new DefaultArtifactClient().uploadArtifact(name,[path],dirname(path));
  if(!id) throw Error("Unconfirmed singleton artifact "+name);
  return id;
}

// A transport error can follow finalization. Only an identical immutable
// artifact acknowledges a retry of the same transition.
export async function saveReceipt(env,path,github=gh,put=upload) {
  const state=readCheckpoint(path),task=JSON.parse(env.TASK);
  const name=receiptName(env.LOGICAL,task,state.receipt_sequence);
  let artifact=findArtifact(env,name,github);
  if(!artifact) {
    try {await put(name,path);return;}
    catch(err) {
      artifact=findArtifact(env,name,github);
      if(!artifact) throw err;
    }
  }
  const tmp=mkdtempSync(join(dirname(path),".ack-"));
  try {
    download(artifact,tmp,github);
    if(!readFileSync(join(tmp,basename(path))).equals(readFileSync(path))) throw Error("Conflicting singleton receipt "+name);
  } finally {rmSync(tmp,{recursive:true,force:true});}
}

function writerName(env,index) {
  const task=JSON.parse(env.TASK);
  return ["singleton-writer",env.LOGICAL,task.spec,task.build,index].join("-");
}

async function putMarker(path,name,value,put) {
  const tmp=mkdtempSync(join(dirname(path),".writer-"));
  try {
    const file=join(tmp,"writer.json");
    writeFileSync(file,JSON.stringify(value));
    return await put(name,file);
  } finally {rmSync(tmp,{recursive:true,force:true});}
}

// Every writer is registered before entering the simulator process. A clean
// exit transfers its exact ledger to the next writer. An interrupted writer
// may have spent a slot whose first upload never created a receipt.
export async function beginWriter(env,path,github=gh,put=upload) {
  let prior, predecessor, index=1;
  for (;;index++) {
    const marker=findArtifact(env,writerName(env,index),github);
    if (!marker) break;
    predecessor=prior;
    prior=marker;
  }
  // A writer's starting balance is also a lower bound after a crash, even
  // when the runner lost all local files and never uploaded its first receipt.
  if (predecessor && !readCheckpoint(path)) {
    if (!restoreHandoff(env,path,predecessor,github)) throw Error("Missing predecessor handoff");
  }
  await restoreReceipts(env,path,github,prior,put);
  if (prior) {
    if (!restoreHandoff(env,path,prior,github)) return {allowance:"unverified"};
  } else if (env.GITHUB_RUN_ID!==env.LOGICAL || env.GITHUB_RUN_ATTEMPT!=="1") {
    return {allowance:"unverified"};
  }
  const name=writerName(env,index);
  const id=await putMarker(path,name,{run:env.GITHUB_RUN_ID,attempt:env.GITHUB_RUN_ATTEMPT},put);
  return {allowance:"verified",name,id};
}

function restoreHandoff(env,path,writer,github) {
  const seal=findArtifact(env,writer.name+"-closed",github);
  if (!seal) return false;
  const tmp=mkdtempSync(join(dirname(path),".handoff-"));
  try {
    download(seal,tmp,github);
    const {writer:id,checkpoint}=readCheckpoint(join(tmp,"writer.json"));
    if (id!==writer.id || seal.workflow_run.id!==writer.workflow_run.id) throw Error("Conflicting singleton writer handoff");
    const local=readCheckpoint(path), reservations=checkpoint?.reservations ?? {};
    const task=JSON.parse(env.TASK);
    if ((checkpoint && (checkpoint.logical_run!==env.LOGICAL || checkpoint.build!==task.spec+"/"+task.build)) ||
        Object.keys(reservations).length>14 || (local?.receipt_sequence ?? 0)>(checkpoint?.receipt_sequence ?? 0) ||
        !Object.entries(local?.reservations ?? {}).every(([key,r])=>reservations[key]?.request===r.request &&
          (r.status!=="dispatch_unknown" || reservations[key].status!=="reserved")))
      throw Error("Stale or conflicting singleton writer handoff");
    if (checkpoint) writeFileSync(path,JSON.stringify(checkpoint));
    return true;
  } finally {rmSync(tmp,{recursive:true,force:true});}
}

export async function closeWriter(path,writer,put=upload) {
  if(writer.allowance==="verified") await putMarker(path,writer.name+"-closed",{writer:writer.id,checkpoint:readCheckpoint(path) ?? null},put);
}

function readCheckpoint(path) {
  try {return JSON.parse(readFileSync(path,"utf8"));} catch(e) {if(e.code!=="ENOENT")throw e;}
}

// Artifact deletion cannot erase a workflow job's execution history. A later
// segment may be the first to reach this spec's audit. Require positive evidence
// that its audit was skipped in every earlier eligible workflow attempt.
function unusedPrecisionAllowance(env,first,github) {
  const run=env.GITHUB_RUN_ID;
  if(run===env.LOGICAL && env.GITHUB_RUN_ATTEMPT==="1") return true;
  const api="repos/{owner}/{repo}/actions";
  const attemptNumber=Number(env.GITHUB_RUN_ATTEMPT);
  if(!Number.isSafeInteger(attemptNumber) || attemptNumber<1) return false;
  const current=JSON.parse(github("api",api+"/runs/"+run));
  const pages=(path,...filters)=>JSON.parse(github("api","--paginate","--slurp","--method","GET",
    path,"-f","per_page=100",...filters));
  const runs=pages(api+"/workflows/dps-acceptance.yml/runs","-f","created="+first.created_at+".."+current.created_at)
    .flatMap(p=>p.workflow_runs).filter(r=>r.run_number>=first.run_number && r.run_number<=current.run_number)
    .sort((a,b)=>a.run_number-b.run_number);
  if(String(runs[0]?.id)!==env.LOGICAL || String(runs.at(-1)?.id)!==run ||
      runs.length!==current.run_number-first.run_number+1) return false;
  const spec=JSON.parse(env.TASK).spec;
  const audit="fast-specs ("+spec+") / search-audit";
  for(const [index,r] of runs.entries()) {
    if(r.run_number!==first.run_number+index || !r.event || !r.head_branch) return false;
    if(r.event!=="workflow_dispatch" || r.head_branch!==env.GITHUB_REF_NAME) continue;
    if(!Number.isSafeInteger(r.run_attempt) || r.run_attempt<1) return false;
    const prior=String(r.id)===run ? attemptNumber-1 : r.run_attempt;
    for(let attempt=1;attempt<=prior;attempt++) {
      const jobs=pages(api+"/runs/"+r.id+"/attempts/"+attempt+"/jobs").flatMap(p=>p.jobs);
      const matches=jobs.filter(job=>job.name===audit || job.name===audit+" / target");
      if(matches.length!==1 || matches[0].conclusion!=="skipped") return false;
    }
  }
  return true;
}

// An audit can lose its runner after simulator dispatch but before the target
// checkpoint upload. Reserve the original request durably before allowing work.
export async function precisionReceipt(mode,env,path,github=gh,put=upload) {
  const base="challenger-precision-"+env.LOGICAL+"-"+basename(path,".json");
  if(mode==="restore") {
    const original=JSON.parse(github("api","repos/{owner}/{repo}/actions/runs/"+env.LOGICAL));
    const age=Date.now()-Date.parse(original.created_at);
    if (!(age>=0 && age<Number(env.GITHUB_RETENTION_DAYS)*86400000)) throw Error("Precision receipts outside guaranteed retention");
    for(const suffix of ["finish","cache-hit","reserve"]) {
      const artifact=findArtifact(env,base+"-"+suffix,github);
      if(!artifact) continue;
      const tmp=mkdtempSync(join(dirname(path),".restore-"));
      try {
        download(artifact,tmp,github);
        // A terminal local write may have survived a lost upload acknowledgment.
        const local=readCheckpoint(path);
        if(suffix==="finish" || !local || (suffix==="cache-hit" && local.status==="pending"))
          copyFileSync(join(tmp,basename(path)),path);
      } finally {rmSync(tmp,{recursive:true,force:true});}
      return;
    }
    if (!readCheckpoint(path) && !unusedPrecisionAllowance(env,original,github))
      throw Error("Precision attempt history unknown; follow-up allowance unverified");
    return;
  }
  if(mode!=="reserve" && mode!=="finish" && mode!=="cache-hit") throw Error("Unknown precision receipt operation");
  const name=base+"-"+mode;
  if(findArtifact(env,name,github)) throw Error("Precision receipt already exists");
  if(put===upload) {
    // Install the artifact client only on audits which actually need an upload.
    try {await import("@actions/artifact");}
    catch {execFileSync("npm",["ci","--ignore-scripts","--no-audit","--no-fund"],{cwd:import.meta.dirname});}
  }
  await put(name,path);
}

if (process.argv[1] && import.meta.url===pathToFileURL(process.argv[1]).href) {
  const [mode,path]=process.argv.slice(2);
  if(mode.startsWith("precision-")) await precisionReceipt(mode.slice(10),process.env,path);
  else if(mode==="restore") writeFileSync(process.argv[4],JSON.stringify(await beginWriter(process.env,path)));
  else if(mode==="close") await closeWriter(path,JSON.parse(process.env.SINGLETON_WRITER));
  else if(mode==="save") await saveReceipt(process.env,path);
  else throw Error("Unknown singleton receipt operation");
}
