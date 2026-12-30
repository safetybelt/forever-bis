import { createHash } from "node:crypto";
import { execFileSync, spawnSync } from "node:child_process";
import { appendFileSync, copyFileSync, existsSync, mkdirSync, readFileSync, readdirSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { frozenAudit, buildPrior, dispatchArtifactRuns, incompleteSegment, measure, segmentDeadline } from "./dps-segment.mjs";

import { packCheckpoint, restoreCheckpoint } from "./target-checkpoint.mjs";
import { openingDonor, restoreDonor } from "./baseline-donor.mjs";
import { handoffDir, restoreDependency } from "./tank-publish.mjs";

const env = process.env;
const root = resolve(".build/acceptance");
const state = join(root, "state");
const reports = join(root, "reports");
const winners = join(root, "winners");
const cache = resolve(".build/simulations");
const saved = join(root, "saved");
const comparison = resolve(".build/comparison");
const publishedResults = resolve(".build/main/results");
const json = path => JSON.parse(readFileSync(path, "utf8"));
const gh = (...args) => execFileSync("gh", args, {encoding:"utf8",maxBuffer:64*1024*1024,stdio:["ignore","pipe","pipe"]}).trim();
const out = (key,value) => appendFileSync(env.GITHUB_OUTPUT,key+"="+JSON.stringify(value)+"\n");
const outputName = id => "winner-"+env.LOGICAL+"-"+id;
const digest = s => createHash("sha256").update(s).digest("hex").slice(0,16);

export function taskID(task) {
  if (task.kind === "fixed") return [task.spec, "fixed", task.duration].join("-");
  if (task.kind === "bonus") return task.input+"-without-"+digest(task.bonus);
  if (task.kind === "race") return [task.spec,task.build,"race",task.referenceRace].join("-");
  return [task.spec, task.build, task.kind].filter(Boolean).join("-");
}

function task() { return JSON.parse(env.TASK); }
function priorInput(t) {
  if (t.kind==="audit" && existsSync(join(publishedResults,"run.json"))) {
    const audit=frozenAudit(publishedResults,json(join(publishedResults,"run.json")),t.spec);
    return audit ? {run:audit.run,audit_digest:audit.digest} : null;
  }
  return (env.PUBLISHED_BASELINE || env.PUBLISH==="true") && t.kind==="build" ? buildPrior(t) : null;
}

export function completionIdentity(t, baseline, prior) {
  if (t.dependency) return taskID(t)+"-"+digest(JSON.stringify([baseline,t.dependency]));
  const inputs=t.kind==="build" ? ["singleton-coverage-v1",baseline,prior] : [baseline,prior];
  return baseline || prior ? taskID(t)+"-"+digest(JSON.stringify(inputs)) : taskID(t);
}

function checkpoint() {
  const t=task();
  return "checkpoint-"+env.LOGICAL+"-"+completionIdentity(t,env.PUBLISHED_BASELINE,priorInput(t));
}

export function restoreWinner(github=gh) {
  for (const dir of [state,reports,saved,cache]) mkdirSync(dir,{recursive:true});
  const id = env.TARGET_ID || taskID(task());
  const family = env.CHECKPOINT_FAMILY || checkpoint();
  rmSync(join(reports,"resumed-from.json"),{force:true});
  const dest=join(reports,"output");
  for (const run of dispatchArtifactRuns(outputName(id),github)) {
    github("run","download",run,"--name",outputName(id),"--dir",dest);
    if (completed(task(),family)) break;
    rmSync(dest,{recursive:true,force:true});
  }
  const done=completed(task(),family);
  if (done) clearCheckpointMetadata();
  out("restored",done);
  return done;
}

function clearCheckpointMetadata() {
  rmSync(join(cache,"checkpoint-producer.json"),{force:true});
  rmSync(join(cache,"singleton-coverage.json"),{force:true});
}

export function restoreAnswers(github=gh) {
  if (openingDonor(env,task())) restoreDonor({checkout:resolve(".build/main"),cache,reports,gh:github});
  const overlay=files=>{
    clearCheckpointMetadata();
    const index=join(reports,"donor-executions.json");
    if (existsSync(index)) {
      const executions=json(index);
      for (const file of files) if (file.name.endsWith(".sim")) delete executions[file.name.slice(0,-4)];
      writeFileSync(index,JSON.stringify(executions));
    }
  };
  if (!restoreCheckpoint(env.CHECKPOINT_FAMILY || checkpoint(),env.TARGET_ID || taskID(task()),task(),cache,reports,github,env,overlay))
    clearCheckpointMetadata();
}

export function restore(github=gh) {
  if (!restoreWinner(github)) restoreAnswers(github);
}

export function restoreSharedCache(github=gh) {
  if (!restoreCheckpoint(env.CHECKPOINT_FAMILY,env.TARGET_ID,task(),cache,reports,github,env))
    throw Error("No usable checkpoint for "+env.CHECKPOINT_FAMILY);
}

function completed(t, family) {
  const marker=join(reports,"output","done");
  if (!existsSync(marker)) return false;
  const expected=family ? family.slice(("checkpoint-"+env.LOGICAL+"-").length) : completionIdentity(t,env.PUBLISHED_BASELINE,priorInput(t));
  if (expected===taskID(t) && !env.PUBLISHED_BASELINE && !t.dependency) return true;
  return readFileSync(marker,"utf8")===expected;
}

export function run(simulate = spawnSync, restoreSingleton) {
  const t = task();
  const id = taskID(t);
  const audit=existsSync(join(comparison,"audit.json")) ? json(join(comparison,"audit.json")) : null;
  const expected=audit?.targets.find(row=>row.id===id);
  if (!completed(t)) {
    // Reusing a working directory must not leave an old successful target
    // visible if its new search stops at a segment boundary.
    if (existsSync(join(reports,"output","done"))) {
      rmSync(join(reports,"output"),{recursive:true});
      rmSync(join(state,"complete"),{force:true});
    }
    const prior = priorInput(t);
    if (prior) {
      mkdirSync(join(reports,"input"),{recursive:true});
      writeFileSync(join(reports,"input","prior.json"),JSON.stringify(prior));
    }
    if (t.kind === "fixed" || t.kind === "audit") {
      const input = join(reports,"input");
      mkdirSync(input,{recursive:true});
      if (t.kind === "audit") {
        const previous = join(publishedResults,"specs",t.spec,"dps.json");
        const manifestFile=join(publishedResults,"run.json");
        const audit=existsSync(manifestFile) && frozenAudit(publishedResults,json(manifestFile),t.spec);
        writeFileSync(join(input,"audit.json"),JSON.stringify(audit ? [audit.report] : []));
        writeFileSync(join(input,"audit-runs.json"),JSON.stringify({previous:audit?.run,current:env.LOGICAL}));
        if (existsSync(previous)) {
          copyFileSync(previous,join(input,"previous.json"));
          const manifest = join(publishedResults,"run.json");
          const publication = existsSync(manifest) && json(manifest);
          const run = publication.source_runs?.[t.spec] ?? publication.run_id ?? "";
          const sidecar = join(publishedResults,"runs",run,"provisional-options.json");
          if (existsSync(sidecar)) copyFileSync(sidecar,join(input,"provisional-options.json"));
          else rmSync(join(input,"provisional-options.json"),{force:true});
        }
      }
      for (const name of readdirSync(winners)) {
        const prefix = outputName("");
        if (name.startsWith(prefix)) renameSync(join(winners,name),join(input,name.slice(prefix.length)));
      }
    }
    const scenario = json("config/scenarios/"+t.spec+".json");
    const job = {...t, build:t.build || scenario.builds[0].id};
    if (t.kind==="tank-survival") job.DPSRun=handoffDir;
    if (t.kind==="tank-threat") job.SurvivalRun=handoffDir;
    let reference = "";
    if (expected) {
      const dir=join(root,"reference");
      gh("run","download",expected.run,"--name",expected.artifact,"--dir",dir);
      reference=join(dir,t.kind==="bonus"?"bonus.json":"snapshot.json");
      if (!existsSync(reference)) throw Error("Missing fast winner for "+id);
      if (t.kind === "race" && json(reference).race !== t.referenceRace) throw Error("Wrong fast race for "+id);
    }

    const minutes = Number(env.MINUTES || json("config/settings.json").resume.segment_minutes);
    const publish = env.PUBLISH === "true";
    const binary = resolve(publish ? ".build/bis" : ".build/acceptance.test");
    const races = t.kind==="tank-survival-races" || t.kind==="tank-threat-races";
    const args = races ? ["-compose",t.spec,"-dir",reports,"-as-of",env.AS_OF,
      "-targets",join(handoffDir,"builds"),"-output",join(reports,"output"),
      t.kind==="tank-survival-races"?"-dps-run":"-survival-run",join(handoffDir,"parent")] : publish ? ["-target",JSON.stringify(job),"-dir",reports,"-as-of",env.AS_OF] :
      ["-test.v","-test.timeout=0","-test.run=^TestDPSAcceptance$"];
    let closeWriter;
    if (restoreSingleton && t.kind==="build") {
      const started=performance.now();
      try { closeWriter=restoreSingleton(join(cache,"singleton-coverage.json")); }
      finally { writeFileSync(join(reports,"singleton-setup.json"),JSON.stringify((performance.now()-started)/1000)); }
    }
    const result = simulate(binary,args,{
      cwd:publish ? "." : "search",stdio:"inherit",env:{...env,DPS_ACCEPTANCE_TASK:JSON.stringify(job),DPS_ACCEPTANCE_DIR:reports,
        SINGLETON_CHECKPOINT:join(cache,"singleton-coverage.json"),SIM_CACHE:cache,GAP_REFERENCE:reference,SEGMENT_DEADLINE:segmentDeadline(Number(env.SEGMENT_STARTED_MS),minutes)}
    });
    if (result.error || result.status !== 0) throw result.error || Error("Failed target "+id);
    if (closeWriter) {
      const started=performance.now();
      try { closeWriter(); }
      finally {
        const timing=join(reports,"singleton-setup.json");
        writeFileSync(timing,JSON.stringify(json(timing)+(performance.now()-started)/1000));
      }
    }
    if (incompleteSegment(reports,t.kind)) return;
    writeFileSync(join(reports,"output","done"),completionIdentity(t,env.PUBLISHED_BASELINE,prior));
  }
  writeFileSync(join(state,"complete"),id);
  const dir = join(reports,"output");
  if (t.kind === "build" || t.kind === "race") {
    const snap = json(join(dir,"snapshot.json"));
    const active=new Set(snap.bonuses || []);
    for (const row of audit?.targets || []) if (row.kind==="bonus" && row.input===id) active.add(row.bonus);
    const children=[...active].map(bonus=>({spec:t.spec,build:t.build,kind:"bonus",input:id,bonus}));
    out("bonuses",children);
    writeFileSync(join(dir,"children.json"), JSON.stringify(children.map(taskID)));
    out("children",children);
  }
  out("done",true);
}

// Cache writes from parallel targets are merged by one writer per spec. Keep
// every consumed answer in an unfinished target's checkpoint for exact replay.
function collect() {
  const events = join(reports,"calls.jsonl");
  const keys = new Set();
  let progress;
  if (existsSync(events)) for (const line of readFileSync(events,"utf8").trim().split("\n").filter(Boolean)) {
    const e = JSON.parse(line);
    if (e.key) keys.add(e.key);
    if (e.survival_progress) progress=e.survival_progress;
  }
  for (const key of keys) {
    const file = key+".sim";
    if (existsSync(join(cache,file))) copyFileSync(join(cache,file),join(saved,file));
  }
  const gap = join(reports,"output/gap.json");
  if (existsSync(gap)) copyFileSync(gap,join(reports,"gap.json"));
  if (existsSync(join(reports,"output/done"))) {
    const t = task();
    const required = [env.FULL_BUILDS, env.LOCAL_BUILDS, env.CHILD_TARGETS]
      .flatMap(value => JSON.parse(value || "[]")).map(taskID);
    let offBonuses;
    const oldResult=join(reports,"output","policy-off.json");
    if (t.kind==="build" && existsSync(oldResult)) {
      const old=json(oldResult);
      const bonuses=old.best?.set_bonuses;
      if (old.build!==t.build || !(bonuses===null || Array.isArray(bonuses) && bonuses.every(b=>typeof b==="string" && b.length)))
        throw Error("Invalid policy-off winner bonuses for "+taskID(t));
      offBonuses=[...new Set(bonuses)].map(bonus=>taskID({kind:"bonus",input:taskID(t),bonus}));
    }
    const manifest=JSON.stringify({kind:t.kind,spec:t.spec,build:t.build,required,policy_off_bonus_targets:offBonuses,
      ...(t.dependency && {completion:completionIdentity(t,env.PUBLISHED_BASELINE,null)}),
      race:t.referenceRace,bonus:t.bonus,id:taskID(t),input:t.input,mode:t.kind==="build"?(json(join(reports,"output/snapshot.json")).screened?"screened":"full"):t.kind==="screen"?"screen":"local"});
    writeFileSync(join(reports,"winner.json"),manifest);
    writeFileSync(join(reports,"output/winner.json"),manifest);
  }
  const coverage=join(cache,"singleton-coverage.json");
  if (existsSync(coverage) && task().kind==="build") {
    copyFileSync(coverage,join(saved,"singleton-coverage.json"));
    const {exact_requests,sample_blocks,...summary}=json(coverage);
    writeFileSync(join(reports,"singleton-coverage.json"),JSON.stringify(summary));
  }
  const entries=readdirSync(saved).length;
  if (entries && env.PUBLISH==="true" && existsSync(join(reports,"incomplete"))) {
    writeFileSync(join(saved,"checkpoint-producer.json"),JSON.stringify({workflow_run:env.GITHUB_RUN_ID,
      attempt:Number(env.GITHUB_RUN_ATTEMPT),segment:Number(env.SEGMENT),target_id:taskID(task()),checkpoint:checkpoint(),
      ...(progress && {survival_progress:progress})}));
  }
  out("entries",entries);
  out("incomplete",existsSync(join(reports,"incomplete")));
}

export function buildTasks(scenario, targets) {
  const tasks = scenario.builds.map(({id})=>({kind:"build",spec:scenario.spec,build:id}));
  const seconds = task => targets[taskID(task)]?.runner_seconds ?? -1;
  return tasks.sort((a,b)=>seconds(b)-seconds(a));
}

function plan() {
  const scenario = json("config/scenarios/"+env.SPEC+".json");
  const history = existsSync("results/run.json") ? json("results/run.json").targets : undefined;
  out("full", buildTasks(scenario, history ?? {}));
}

function select() {
  const spec = env.SPEC;
  const tasks = JSON.parse(env.BUILDS);
  const rows = tasks.map(t=>{
    const dir = join(winners,outputName(taskID(t)));
    const path = join(dir,"snapshot.json");
    return existsSync(path) ? {task:t,snap:json(path),children:json(join(dir,"children.json"))} : null;
  });
  if (!rows.length || rows.some(r=>!r)) return;
  const scenario=json("config/scenarios/"+spec+".json");
  const order=scenario.builds.map(b=>b.id);
  rows.sort((a,b)=>b.snap.metrics.dps.Mean-a.snap.metrics.dps.Mean || order.indexOf(a.task.build)-order.indexOf(b.task.build));
  const best = rows[0];
  if (env.PUBLISH === "true") {
    const profile=json("config/fight_profiles.json")[scenario.fight_profile];
    out("fixed",profile.fixed_tier_seconds.map(duration=>({spec,kind:"fixed",duration})));
  }
  out("best",taskID(best.task));
  out("complete",true);
  const races = [];
  if (best.snap.challenger_race) {
    races.push({spec,build:best.snap.build,kind:"race",input:taskID(best.task),referenceRace:best.snap.challenger_race});
  }
  const auditPath = join(comparison,"audit.json");
  if (env.PUBLISH !== "true" && existsSync(auditPath)) {
    for (const ref of json(auditPath).targets) {
      if (ref.kind !== "race") continue;
      const build = tasks.find(t => taskID(t) === ref.input);
      if (!build) continue;
      const task = {spec,build:build.build,kind:"race",input:ref.input,referenceRace:ref.race};
      if (!races.some(r => taskID(r) === taskID(task))) {
        races.push(task);
      }
    }
  }
  out("races",races);
}

if (process.argv[1] && import.meta.url===pathToFileURL(process.argv[1]).href) {
  const commands = {dependency:()=>restoreDependency(task().dependency,JSON.parse(env.RUN_CONTEXT)),plan,restore,restoreWinner,restoreAnswers,restoreSharedCache,run,collect,pack:()=>out("artifact",packCheckpoint(root,env.CHECKPOINT_FAMILY,env)),select,measure,identify:()=>{out("id",taskID(task())); out("checkpoint",checkpoint());}};
  commands[process.argv[2]]();
}
