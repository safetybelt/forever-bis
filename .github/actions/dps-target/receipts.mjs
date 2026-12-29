import {execFileSync} from "node:child_process";
import {readFileSync, mkdtempSync, copyFileSync, rmSync} from "node:fs";
import {basename, dirname, join} from "node:path";
import {pathToFileURL} from "node:url";

const gh=(...args)=>execFileSync("gh",args,{encoding:"utf8"});
export function receiptName(logical, task, sequence) {
  return ["singleton-v1",logical,task.spec,task.build,sequence].join("-");
}

// The nightly concurrency group serializes dispatches, including continuations.
// Finalized, immutable receipts form a contiguous sequence. Every receipt
// contains the cumulative target checkpoint, so recovery needs one download.
export async function restoreReceipts(env, path, github=gh) {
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
    const pages=JSON.parse(github("api","--paginate","--slurp","--method","GET",
      "repos/{owner}/{repo}/actions/artifacts","-f","name="+name,"-f","per_page=100"));
    const matches=pages.flatMap(p=>p.artifacts).filter(a=>a.name===name && a.workflow_run?.head_branch===env.GITHUB_REF_NAME &&
      String(a.workflow_run.head_repository_id)===env.GITHUB_REPOSITORY_ID);
    if (!matches.length) {high=sequence-1;continue;}
    if (matches.length!==1 || matches[0].expired) throw Error("Unavailable or conflicting singleton receipt "+name);
    latest=matches[0];low=sequence;
  }
  if (local && local.receipt_sequence>low) throw Error("Missing durable singleton receipt");
  if (!latest) return;
  const run=String(latest.workflow_run.id);
  const source=JSON.parse(github("api","repos/{owner}/{repo}/actions/runs/"+run));
  if (source.event!=="workflow_dispatch" || source.path!==".github/workflows/dps-acceptance.yml") throw Error("Unexpected singleton receipt producer");
  const tmp=mkdtempSync(join(dirname(path),".receipt-"));
  try {
    github("run","download",run,"--name",latest.name,"--dir",tmp);
    const file=join(tmp,basename(path)), saved=readCheckpoint(file);
    if (saved?.receipt_sequence!==low || saved.logical_run!==env.LOGICAL || saved.build!==task.spec+"/"+task.build ||
        !saved.reservations || Object.keys(saved.reservations).length>14) throw Error("Invalid singleton receipt");
    if (local?.receipt_sequence===low && local.logical_run===saved.logical_run && local.build===saved.build &&
        Object.entries(saved.reservations).every(([key,r])=>local.reservations?.[key]?.request===r.request &&
          (r.status!=="dispatch_unknown" || local.reservations[key].status!=="reserved"))) return;
    copyFileSync(file,path);
  } finally {rmSync(tmp,{recursive:true,force:true});}
}

function readCheckpoint(path) {
  try {return JSON.parse(readFileSync(path,"utf8"));} catch(e) {if(e.code!=="ENOENT")throw e;}
}

if (process.argv[1] && import.meta.url===pathToFileURL(process.argv[1]).href) {
  const [mode,path]=process.argv.slice(2);
  if(mode==="restore") await restoreReceipts(process.env,path);
  else if(mode==="save") {
    const {DefaultArtifactClient}=await import("@actions/artifact");
    const state=readCheckpoint(path),task=JSON.parse(process.env.TASK);
    const name=receiptName(process.env.LOGICAL,task,state.receipt_sequence);
    const {id}=await new DefaultArtifactClient().uploadArtifact(name,[path],dirname(path));
    if(!id) throw Error("Unconfirmed singleton receipt "+name);
  } else throw Error("Unknown singleton receipt operation");
}
