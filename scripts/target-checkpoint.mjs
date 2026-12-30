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

function validateAnswer(dir, file) {
  const bytes = readFileSync(join(dir,file));
  const end = bytes.indexOf(10);
  if (end < 0) throw Error("Missing cache header in "+file);
  const header = JSON.parse(bytes.subarray(0,end));
  const compressed = bytes.subarray(end+1);
  if (header.Key+".sim" !== file || !header.Created || !header.LastUsed || !(header.Duration > 0) ||
      createHash("sha256").update(compressed).digest("hex") !== header.Checksum)
    throw Error("Invalid cached answer "+file);
  gunzipSync(compressed);
}

function unpack(dir, candidate, target, task, logical) {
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
    payload = join(dir,"answers");
    mkdirSync(payload);
    execFileSync("tar",["-xzf",archive,"-C",payload]);
  }
  const files = readdirSync(payload,{withFileTypes:true});
  if (!files.length) throw Error("Empty checkpoint payload");
  for (const file of files) {
    if (!file.isFile()) throw Error("Unexpected checkpoint member "+file.name);
    if (/^[0-9a-f]{64}\.sim$/.test(file.name)) validateAnswer(payload,file.name);
    else if (file.name === "singleton-coverage.json" && task.kind === "build") {
      const coverage = json(join(payload,file.name));
      if (coverage.logical_run !== logical || coverage.build !== task.spec+"/"+task.build || !coverage.reservations)
        throw Error("Singleton checkpoint identity mismatch");
    } else throw Error("Unexpected checkpoint member "+file.name);
  }
  return {dir:payload,files,producer};
}

// Download and validate privately. A failed candidate cannot add answers to
// the shared cache or establish provenance for the continuation.
export function restoreCheckpoint(base, target, task, cache, reports, github, env) {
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
        payload = unpack(staging,candidate,target,task,env.LOGICAL);
      } catch (err) {
        console.warn("Skipping checkpoint "+candidate.name+" from run "+candidate.run+": "+err.message);
        continue;
      }
      for (const file of payload.files) renameSync(join(payload.dir,file.name),join(cache,file.name));
      if (payload.producer) writeFileSync(handoff,JSON.stringify(payload.producer));
      return true;
    } finally {
      rmSync(staging,{recursive:true,force:true});
    }
  }
  return false;
}
