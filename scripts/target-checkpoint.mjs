import {execFileSync} from "node:child_process";
import {createHash} from "node:crypto";
import {existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, renameSync, rmSync, writeFileSync} from "node:fs";
import {join} from "node:path";
import {gunzipSync} from "node:zlib";

const repo = "repos/{owner}/{repo}/actions";
const json = file => JSON.parse(readFileSync(file, "utf8"));

// Frozen collectors identify a checkpoint family. The transport assigns a new
// artifact name for this attempt and records that exact name in its marker.
export function packCheckpoint(root, base, env) {
  const name = base+"-attempt-"+env.GITHUB_RUN_ATTEMPT;
  const saved = join(root,"saved"), upload = join(root,"upload");
  mkdirSync(upload,{recursive:true});
  execFileSync("tar",["-czf","upload/checkpoint.tar.gz","--exclude=./checkpoint-producer.json","-C","saved","."],{cwd:root});
  const marker = "checkpoint-producer.json";
  rmSync(join(upload,marker),{force:true});
  if (existsSync(join(saved,marker))) {
    const producer = json(join(saved,marker));
    if (producer.checkpoint !== base || producer.workflow_run !== env.GITHUB_RUN_ID ||
        producer.attempt !== Number(env.GITHUB_RUN_ATTEMPT)) throw Error("Unexpected checkpoint producer at upload");
    writeFileSync(join(upload,marker),JSON.stringify({...producer,checkpoint:name}));
  }
  return name;
}

// The artifact-name API only supports exact names. Enumerate dispatches in
// this logical run's time window, then match exact families inside each run.
function* candidates(base, github, env) {
  const first = JSON.parse(github("api", repo+"/runs/"+env.LOGICAL));
  const rows = (path, query, ...filters) => github("api", "--paginate", "--method", "GET", path,
    "-f", "per_page=100", "--jq", query+" | @json", ...filters).trim().split("\n").filter(Boolean).map(JSON.parse);
  const current = env.LOGICAL === env.GITHUB_RUN_ID ? first : JSON.parse(github("api",repo+"/runs/"+env.GITHUB_RUN_ID));
  const runs = current === first ? [first] :
    rows(repo+"/workflows/dps-acceptance.yml/runs", ".workflow_runs[] | {id,event,path,head_branch,head_repository:{id:.head_repository.id}}",
      "-f", "branch="+env.GITHUB_REF_NAME, "-f", "event=workflow_dispatch", "-f", "created="+first.created_at+".."+current.created_at);
  const eligible = runs.filter(run => run.id >= Number(env.LOGICAL) && run.id <= Number(env.GITHUB_RUN_ID) &&
    run.event === "workflow_dispatch" && run.path === ".github/workflows/dps-acceptance.yml" &&
    run.head_branch === env.GITHUB_REF_NAME && String(run.head_repository?.id) === env.GITHUB_REPOSITORY_ID);
  for (const run of eligible.sort((a,b) => b.id-a.id)) {
    const artifacts = rows(repo+"/runs/"+run.id+"/artifacts", ".artifacts[] | {id,name,expired}");
    const matching = [];
    for (const artifact of artifacts) {
      if (artifact.expired) continue;
      const prefix = base+"-attempt-";
      const suffix = artifact.name.startsWith(prefix) && artifact.name.slice(prefix.length);
      if (artifact.name !== base && !/^[1-9][0-9]*$/.test(suffix)) continue;
      matching.push({name:artifact.name, run:String(run.id), attempt:Number(suffix), id:artifact.id});
    }
    yield* matching.sort((a,b) => b.attempt-a.attempt || b.id-a.id);
  }
}

// Read the few protobuf fields emitted by adapter.survivalBlock. Keep packed
// doubles as byte slices so comparisons preserve iteration order and float bits.
// Unmarked v1 entries are identifiable by their exact sample-only message shape.
function sampleFields(data, tags, allowMetadata) {
  if (!data) return [];
  let offset=0;
  function uint() {
    let value=0;
    for (let shift=0;shift<70 && offset<data.length;shift+=7) {
      const byte=data[offset++];
      value+=(byte&127)*2**shift;
      if (byte<128) return value;
    }
    return -1;
  }
  const fields=[];
  while (offset<data.length) {
    const tag=uint(), index=tags.indexOf(tag);
    if (tag<8 || (index<0 && !allowMetadata) || (index>=0 && fields[index]!==undefined)) return [];
    let value;
    if (tag%8===0) {
      value=uint();
      if (value<0) return [];
    } else {
      let size;
      switch (tag%8) {
        case 1: size=8; break;
        case 2: size=uint(); break;
        case 5: size=4; break;
        default: return [];
      }
      if (size<0 || size>data.length-offset) return [];
      value=data.subarray(offset,offset+size);
      offset+=size;
    }
    if (index>=0) fields[index]=value;
  }
  return fields;
}

function survivalVectors(bytes, marked) {
  // RaidSimResult.raid_metrics and iterations_done. An error result cannot
  // certify a range even if some metrics are present.
  const [raid,count,error]=sampleFields(bytes,[10,56,42],marked);
  if (error || !(count>0 && count<=0x7fffffff)) return;
  const [party]=sampleFields(raid,[18],marked);
  const [player]=sampleFields(party,[18],marked);
  const [threatMetric,tmiMetric]=sampleFields(player,[66,130],marked);
  const [threat]=sampleFields(threatMetric,[66],marked);
  const [tmi]=sampleFields(tmiMetric,[66],marked);
  if (threat?.length===count*8 && tmi?.length===count*8) return {threat,tmi,count};
}

export function validateAnswer(dir, file, inspectRanges, onHeader) {
  const bytes = readFileSync(join(dir,file));
  const end = bytes.indexOf(10);
  if (end < 0) throw Error("Missing cache header in "+file);
  const header = JSON.parse(bytes.subarray(0,end));
  const compressed = bytes.subarray(end+1);
  if (header.Key+".sim" !== file || !header.Created || !header.LastUsed || !(header.Duration > 0) ||
      createHash("sha256").update(compressed).digest("hex") !== header.Checksum)
    throw Error("Invalid cached answer "+file);
  const raw=gunzipSync(compressed);
  onHeader?.(header);
  if (!inspectRanges && header.SurvivalRange===undefined) return;
  const samples=survivalVectors(raw,header.SurvivalRange!==undefined);
  const id=header.SurvivalRange;
  if (id!==undefined && (!samples || !id || typeof id.Context!=="string" || !/^[0-9a-f]{64}$/.test(id.Context) ||
      !Number.isInteger(id.Start) || id.Start<0 || id.Count!==samples.count || id.Start+id.Count>0x7fffffff))
    throw Error("Invalid survival range in "+file);
  if (samples) return {...samples,id};
}

// A valid disagreement is an integrity failure. Stop both consumers before
// any rename or lineage write, including when an older artifact is available.
class RangeConflict extends Error {}

function checkCollision(cache,file,incoming) {
  if (!existsSync(join(cache,file))) return;
  let shared;
  try { shared=validateAnswer(cache,file,true); }
  catch (err) {
    if (err.syscall) throw err;
    return; // A valid checkpoint repairs an unreadable shared answer (#440).
  }
  if (!shared) return;
  // Both headers and the filename have already matched the complete request
  // key. New writers also expose the base context and interval explicitly.
  if (!incoming || (shared.id && incoming.id &&
      (shared.id.Context!==incoming.id.Context || shared.id.Start!==incoming.id.Start || shared.id.Count!==incoming.id.Count)) ||
      !shared.threat.equals(incoming.threat) || !shared.tmi.equals(incoming.tmi))
    throw new RangeConflict("Conflicting survival range "+file);
}

export function unpack(dir, candidate, target, task, logical, cache, onHeader) {
  const archive = join(dir,"checkpoint.tar.gz");
  const marker = join(dir,"checkpoint-producer.json");
  let producer;
  if (existsSync(marker)) {
    producer = json(marker);
    if (producer.workflow_run !== candidate.run || producer.target_id !== target ||
        producer.checkpoint !== candidate.name || (candidate.attempt && producer.attempt !== candidate.attempt))
      throw Error("Checkpoint producer identity mismatch");
    rmSync(marker);
  }
  let payload = dir;
  if (existsSync(archive)) {
    if (readdirSync(dir).length !== 1) throw Error("Unexpected files alongside checkpoint archive");
    if (onHeader) {
      // Donors may supply only flat answers and build metadata. Check names
      // before extraction so a malformed member cannot escape private staging.
      const names=execFileSync("tar",["-tzf",archive],{encoding:"utf8",maxBuffer:16*1024*1024})
        .trimEnd().split(/\r?\n/).filter(n=>n!=="./" && n!==".").map(n=>n.replace(/^\.\//,""));
      if (new Set(names).size!==names.length || names.some(n=>!/^([a-f0-9]{64}\.sim|singleton-coverage\.json)$/.test(n)))
        throw Error("Unexpected donor archive member");
    }
    payload = join(dir,"answers");
    mkdirSync(payload);
    execFileSync("tar",["-xzf",archive,"-C",payload]);
  }
  const files = readdirSync(payload,{withFileTypes:true});
  if (!files.length) throw Error("Empty checkpoint payload");
  for (const file of files) {
    if (!file.isFile()) throw Error("Unexpected checkpoint member "+file.name);
    if (/^[0-9a-f]{64}\.sim$/.test(file.name)) {
      const survival=task.kind==="tank-survival" || task.kind==="tank-survival-races";
      const incoming=validateAnswer(payload,file.name,survival,onHeader);
      if (incoming || survival) checkCollision(cache,file.name,incoming);
    } else if (file.name === "singleton-coverage.json" && task.kind === "build") {
      const coverage = json(join(payload,file.name));
      if (coverage.logical_run !== logical || coverage.build !== task.spec+"/"+task.build || !coverage.reservations)
        throw Error("Singleton checkpoint identity mismatch");
    } else throw Error("Unexpected checkpoint member "+file.name);
  }
  return {dir:payload,files,producer};
}

// Download and validate privately. A failed candidate cannot add answers to
// the shared cache or establish provenance for the continuation.
export function restoreCheckpoint(base, target, task, cache, reports, github, env, beforeInstall) {
  mkdirSync(cache,{recursive:true});
  mkdirSync(reports,{recursive:true});
  const handoff = join(reports,"resumed-from.json");
  rmSync(handoff,{force:true});
  for (const candidate of candidates(base,github,env)) {
    const staging = mkdtempSync(join(reports,"checkpoint-"));
    try {
      let payload;
      try {
        github("run","download",candidate.run,"--name",candidate.name,"--dir",staging);
        payload = unpack(staging,candidate,target,task,env.LOGICAL,cache);
      } catch (err) {
        if (err instanceof RangeConflict) throw err;
        console.warn("Skipping checkpoint "+candidate.name+" from run "+candidate.run+": "+err.message);
        continue;
      }
      beforeInstall?.(payload.files);
      for (const file of payload.files) renameSync(join(payload.dir,file.name),join(cache,file.name));
      // A null producer distinguishes restored markerless survival answers
      // from a fresh build, without attributing them to a known producer.
      if (payload.producer || task.kind==="tank-survival") writeFileSync(handoff,JSON.stringify(payload.producer ?? null));
      return true;
    } finally {
      rmSync(staging,{recursive:true,force:true});
    }
  }
  return false;
}
