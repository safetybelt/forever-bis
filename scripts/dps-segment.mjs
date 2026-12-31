import { createHash } from "node:crypto";
import { execFileSync, spawnSync } from "node:child_process";
import { appendFileSync, closeSync, copyFileSync, existsSync, mkdirSync, openSync, readFileSync, readSync, readdirSync, renameSync, rmSync, statSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

import { nextTankPhase, scenarios, stagePlan } from "./tank-publish.mjs";

const settings = JSON.parse(readFileSync("config/settings.json"));
const env = process.env;
const root = resolve(".build/acceptance");
const state = join(root, "state");
const reports = join(root, "reports");
const journal = join(reports, "calls.jsonl");
const cache = resolve(".build/simulations");
const json = path => JSON.parse(readFileSync(path, "utf8"));
const readPin = () => readFileSync("go.mod", "utf8").match(/github\.com\/wowsims\/forever .*?\/\/ (\w+)/)[1];
const save = (path, value) => writeFileSync(path, JSON.stringify(value, null, 2) + "\n");
const output = (key, value) => appendFileSync(env.GITHUB_OUTPUT, key + "=" + value + "\n");
const gh = (...args) => execFileSync("gh", args, { encoding: "utf8" }).trim();
const plan = (stage, spec) => JSON.parse(execFileSync("node", ["scripts/dps-acceptance-matrix.mjs", stage, state, spec], { encoding: "utf8" }).trim().slice("tasks=".length));

// A subset publication may carry a spec's gear from an older release.
export function frozenAudit(results,manifest,spec) {
  for (const run of new Set([manifest?.run_id,manifest?.source_runs?.[spec]].filter(Boolean))) {
    if (!/^[a-zA-Z0-9_-]+$/.test(run)) throw Error("Invalid frozen run ID");
    const dir=join(results,"runs",run), checkout=resolve(results,"..");
    if (!existsSync(dir) && existsSync(join(checkout,".git","info","sparse-checkout")) &&
        execFileSync("git",["-C",checkout,"ls-tree","HEAD","results/runs/"+run+"/audit.json"],{encoding:"utf8"}).trim())
      execFileSync("git",["-C",checkout,"sparse-checkout","add","results/runs/"+run]);
    const path=join(dir,"audit.json");
    if (!existsSync(path)) continue;
    const bytes=readFileSync(path);
    const report=JSON.parse(bytes).find(a=>a.spec===spec);
    if (report) return {run,report,digest:createHash("sha256").update(bytes).digest("hex")};
  }
}

// Match the audit reader's outstanding() migration. Before #424 a weapon
// could be marked resolved against a different weapon's cutoff.
export function outstandingGroups(row) {
  const groups={};
  const weapon=["ItemSlotMainHand","ItemSlotOffHand"].includes(row.slot);
  for (const name of Object.keys(row.intersection_cutoffs ?? {})) {
    if (!Object.hasOwn(row.groups ?? {},name)) groups[name]={status:"outstanding"};
  }
  for (const [name,d] of Object.entries(row.groups ?? {})) {
    if (["outstanding","miss"].includes(d.status)) groups[name]={...d,status:"outstanding"};
    else if (weapon && !d.comparator && ["resolved","represented"].includes(d.status))
      groups[name]={status:"outstanding",origins:d.origins};
  }
  return groups;
}

export function buildPrior(t, results = resolve(".build/main/results")) {
  const run = join(results,"run.json");
  const list = join(results,"specs",t.spec,"dps.json");
  const manifest = existsSync(run) && json(run);
  const prior = {run:manifest ? manifest.source_runs?.[t.spec] ?? manifest.run_id : null,gear:null};
  const audit=frozenAudit(results,manifest,t.spec);
  if (audit) {
    prior.audit_digest=audit.digest;
    prior.audit_run=audit.run;
    const findings=audit.report.entries.filter(row=>row.build===t.build && row.item && (row.miss || row.unresolved));
    if (findings.length) {
      const piece=({id,random_suffix_id=0,enchant=0})=>({id,random_suffix_id,enchant});
      prior.findings=findings.map(row=>({build:row.build,slot:row.slot,objective:row.objective,
        item:piece(row.item),partner:row.partner ? piece(row.partner) : null,origins:row.origins,unresolved:true,
        groups:Object.fromEntries(Object.keys(outstandingGroups(row)).map(g=>[g,{status:"outstanding"}]))}));
    }
  }
  if (!existsSync(list)) return prior;
  const bytes=readFileSync(list);
  const published = JSON.parse(bytes);
  if (!prior.run || published.spec !== t.spec) throw Error("Invalid published baseline for "+t.spec);
  const build = published.build === t.build ? published : published.talent_comparison.find(b=>b.id===t.build);
  if (build) {
    if (!build.best?.gear?.length) throw Error("Missing published gear for "+t.spec+"/"+t.build);
    prior.gear = build.best.gear.map(({slot,id,random_suffix_id=0,enchant=0})=>({slot,id,random_suffix_id,enchant}));
    const sidecar = join(results,"runs",prior.run,"provisional-options.json");
    const key = t.spec+"/"+t.build;
    const identity = (item) => item && ({id:item.id,random_suffix_id:item.random_suffix_id ?? item.random_suffix ?? 0,enchant:item.enchant ?? 0});
    const alternatives = {};
    for (const [slot,rows] of Object.entries(build.alternatives ?? {})) {
      const other = slot==="ItemSlotMainHand" ? "ItemSlotOffHand" : slot==="ItemSlotOffHand" ? "ItemSlotMainHand" : null;
      for (const row of rows) {
        const partner = other && (row.paired_with ?? (row.empty_partner || row.replaces_off_hand || row.item.hand_type==="HandTypeTwoHand" ? null : build.best.gear.find(i=>i.slot===other)));
        for (const member of [row.item,...(row.item.identical ?? [])]) {
          (alternatives[slot] ??= []).push({item:identity({...member,enchant:row.item.enchant}),...(other && {partner:identity(partner) ?? null}),origin:"ordinary"});
        }
      }
    }
    const checkout=resolve(results,"..");
    if (!existsSync(sidecar) && existsSync(join(checkout,".git","info","sparse-checkout"))) {
      if (!/^[a-zA-Z0-9_-]+$/.test(prior.run)) throw Error("Invalid frozen run ID");
      execFileSync("git",["-C",checkout,"sparse-checkout","add","results/runs/"+prior.run]);
    }
    if (existsSync(sidecar)) {
      const bytes = readFileSync(sidecar);
      prior.provisional_digest = createHash("sha256").update(bytes).digest("hex");
      for (const [slot,rows] of Object.entries(JSON.parse(bytes)[key] ?? {})) {
        const index = slot==="ItemSlotMainHand" ? 15 : slot==="ItemSlotOffHand" ? 14 : -1;
        for (const row of rows) {
          if (index>=0 && (!Array.isArray(row.setup) || row.setup.length<=index)) throw Error("Missing provisional hand setup for "+key);
          (alternatives[slot] ??= []).push({item:identity(row.item),...(index>=0 && {partner:row.setup[index]?.id ? identity(row.setup[index]) : null}),origin:"provisional"});
        }
      }
    }
    if (build.alternatives) prior.list_digest=createHash("sha256").update(bytes).digest("hex");
    if (Object.keys(alternatives).length) prior.alternatives = alternatives;
  }
  return prior;
}

export function continuation(complete, used, limit) {
  if (complete) return "complete";
  return used < limit ? "dispatch" : "issue";
}

// The active target replays deterministic requests. Only its evicted answers
// travel in the state artifact, which is discarded when its snapshot is ready.
export function trim(directory, run, limits, checkpoint, keys = new Set()) {
  // The checkpoint download in the cache writer includes the producer marker.
  rmSync(join(directory,"checkpoint-producer.json"),{force:true});
  rmSync(join(directory,"singleton-coverage.json"),{force:true});
  const historyPath = join(directory, "runs.json");
  const history = existsSync(historyPath) ? json(historyPath) : [];
  const recent = [...history.filter(id => id !== run), run].slice(-limits.keep_runs);
  save(historyPath, recent);
  let bytes = statSync(historyPath).size;
  const entries = [];
  for (const file of readdirSync(directory)) {
    const path = join(directory, file);
    if (file.startsWith(".call-")) { rmSync(path); continue; }
    if (!file.endsWith(".sim")) continue;
    const fd = openSync(path, "r");
    const buffer = Buffer.alloc(1024);
    let end;
    try {
      const size = readSync(fd, buffer);
      end = buffer.subarray(0, size).indexOf(10);
    } finally { closeSync(fd); }
    let used;
    try {
      if (end < 0) throw Error("missing header");
      used = JSON.parse(buffer.toString("utf8", 0, end)).LastUsed;
    } catch (err) { console.warn("Invalid cache entry", file, err.message); }
    const age = recent.indexOf(used);
    const size = statSync(path).size;
    entries.push({ file, path, age, size });
    bytes += size;
  }
  entries.sort((a,b) => a.age - b.age || a.path.localeCompare(b.path));
  for (const entry of entries) {
    if (entry.age >= 0 && bytes <= limits.max_mb_per_spec * 1024 * 1024) break;
    if (checkpoint && keys.has(entry.file.slice(0, -4))) {
      mkdirSync(checkpoint, { recursive: true });
      renameSync(entry.path, join(checkpoint, entry.file));
    } else {
      rmSync(entry.path);
    }
    bytes -= entry.size;
  }
}

export function restoreTarget(checkpoint, directory) {
  if (!existsSync(checkpoint)) return;
  for (const file of readdirSync(checkpoint)) {
    if (/^[a-f0-9]{64}\.sim$/.test(file)) renameSync(join(checkpoint, file), join(directory, file));
  }
}

function trimSegment() {
  const active = join(state, "active.json");
  if (!existsSync(active)) return trim(cache, env.GITHUB_RUN_ID, settings.cache);
  const { offset } = json(active);
  const keysFile = join(state, "active-keys.json");
  const keys = new Set(existsSync(keysFile) ? json(keysFile) : []);
  if (existsSync(journal)) {
    const lines = readFileSync(journal).subarray(offset).toString("utf8").split("\n").filter(Boolean);
    for (const line of lines) {
      const event = JSON.parse(line);
      if (event.key) keys.add(event.key);
    }
  }
  save(keysFile, [...keys]);
  trim(cache, env.GITHUB_RUN_ID, settings.cache, join(state, "active-answers"), keys);
}

export function segmentDeadline(started, minutes) {
  if (!Number.isSafeInteger(started) || started <= 0 || !Number.isInteger(minutes) || minutes < 1) throw Error("Invalid segment clock");
  return new Date(started + 60000 * minutes).toISOString();
}

function setup() {
  const segments = settings.resume.segments_per_run;
  output("segments", JSON.stringify(Array.from({ length: segments }, (_, i) => i + 1)));
  const context = jsonContext();
  if (context.pin && context.pin!==readPin()) throw Error("Continuation simulator pin differs from original run");
  const available = plan("specs", context.spec);
  const specs = context.pending ?? context.specs ?? available.map(s => s.spec);
  if (context.build && (!context.spec || !available[0].builds.some(b => b.build === context.build))) throw Error("Unknown build");
  const minutes = Number(context.minutes || settings.resume.segment_minutes);
  if (!Number.isInteger(minutes) || minutes < 1 || minutes > settings.resume.segment_minutes) throw Error("Invalid segment duration");
  const stage = context.publish ? stagePlan(context) : {dps:specs,tasks:[]};
  output("specs", JSON.stringify(stage.dps));
  output("tank_tasks", JSON.stringify(stage.tasks));
  output("active", String(!context.pending || context.pending.length>0));
}

const jsonContext = () => JSON.parse(env.RUN_CONTEXT);
const reportName = "run-measurements";
// Artifact lookup uses the spec, revision, build and mode. restoreState checks
// the logical run and its relevance filters before reusing private answers.
const stateName = () => "state-" + env.SPEC + "-" + createHash("sha256")
  .update(JSON.stringify([env.REVISION, env.BUILD || "", ...(env.SEARCH_MODE ? [env.SEARCH_MODE] : []), ...(env.PUBLISHED_BASELINE ? [env.PUBLISHED_BASELINE] : [])])).digest("hex").slice(0, 24);

function previousReport(run, dir = join(root, "previous"), github = gh) {
  github("run", "download", run, "--name", reportName, "--dir", dir);
  return json(join(dir, "run.json"));
}

// Cross-run reports and checkpoints must come from this branch's dispatch workflow.
export function* dispatchArtifactRuns(name, github, excludeRun, minimumRun) {
  const pages = JSON.parse(github("api", "--paginate", "--slurp", "--method", "GET",
    "repos/{owner}/{repo}/actions/artifacts", "-f", "name=" + name, "-f", "per_page=100"));
  for (const artifact of pages.flatMap(page => page.artifacts).sort((a,b) => b.id - a.id)) {
    const run = artifact.workflow_run;
    if (artifact.expired || !run || String(run.id) === excludeRun || run.head_branch !== env.GITHUB_REF_NAME || String(run.head_repository_id) !== env.GITHUB_REPOSITORY_ID) continue;
    if (minimumRun && BigInt(run.id) < BigInt(minimumRun)) continue;
    const source = JSON.parse(github("api", "repos/{owner}/{repo}/actions/runs/" + run.id));
    if (source.event === "workflow_dispatch" && source.path === ".github/workflows/dps-acceptance.yml") yield String(run.id);
  }
}

function* dispatchReports(previous) {
  for (const run of dispatchArtifactRuns(reportName, gh, env.GITHUB_RUN_ID, previous)) {
    yield previousReport(run, join(root, "previous", run));
  }
}

export function selectReport(request, reports) {
  let latest;
  for (const report of reports) {
    if (!request.previous) return report;
    if (report.run_id === request.logical && (!latest || BigInt(report.workflow_run) > BigInt(latest.workflow_run))) latest = report;
  }
  if (latest) return latest;
  if (request.previous) throw Error("Missing continuation handoff " + request.previous);
}

export function resumeContext(request, report, requestedRevision) {
  if (!Array.isArray(report?.pending)) {
    if (request.previous) throw Error("Missing continuation state for "+request.previous);
    return request;
  }
  // A newer segment may already have consumed this handoff.
  if (request.previous) {
    if (request.logical !== report.run_id) return { ...request, pending: [] };
    const found = BigInt(report.workflow_run);
    const previous = BigInt(request.previous);
    if (found < previous) throw Error("Missing continuation handoff " + request.previous);
    if (found > previous) return { ...request, pending: [] };
  }
  if (!request.previous && (request.spec || request.explicitSpecs || request.as_of)) return request;
  if ((request.prior_cache ?? true) !== (report.prior_cache ?? true) ||
      (request.relevance_filters ?? true) !== (report.relevance_filters ?? true) || !!request.publish !== !!report.publish ||
      JSON.stringify(request.specs) !== JSON.stringify(report.specs) ||
      (request.previous && request.as_of && request.as_of !== report.as_of)) {
    if (request.previous) throw Error("Continuation selection differs from the original request");
    return request;
  }
  if (requestedRevision && requestedRevision !== report.revision) {
    if (request.previous) throw Error("Continuation revision differs from the original request");
    return request;
  }
  if (request.mode && ((request.reference || "") !== (report.reference || "") || request.mode !== (report.mode || "fast") || request.spec !== report.spec || request.build !== report.build)) return request;
  if (!request.previous && (!report.pending.length || report.publish && report.status==="failure")) return request;
  return { ...request, ...(report.publish ? {as_of:report.as_of} : {}), ...(report.published_baseline && {published_baseline:report.published_baseline}), logical: report.run_id, revision: report.revision, previous: report.workflow_run,
    spec: report.spec, build: report.build, minutes: request.minutes || report.minutes, continuation: report.continuation + 1,
    ...(report.publish && {phase_continuations:report.advanced ? 0 : (report.phase_continuations ?? report.continuation)+1,
      phase:report.phase, dependency:report.dependency, pin:report.pin}), pending: report.pending };
}

export function measurementInputs(prior, filters, publish, mode) {
  if (filters === "false" && (publish || mode !== "fast")) throw Error("Disabled relevance filters require a non-publishing fast run");
  return {prior_cache:prior !== "false",relevance_filters:filters !== "false"};
}

export function cacheNamespace(context) {
  return context.prior_cache === false ? "sims-private-"+context.logical : "sims-v1";
}

function resolveRun() {
  if (env.REFERENCE_RUN && (env.SEARCH_MODE !== "exhaustive" || !/^[0-9]+$/.test(env.REFERENCE_RUN) || env.BUILD)) {
    throw Error("An exhaustive audit requires a numeric fast workflow run ID and a whole spec or all specs");
  }
  const request = { reference:env.REFERENCE_RUN || "",parallel: env.GITHUB_EVENT_NAME === "workflow_dispatch" && (env.SEARCH_MODE === "fast" || !!env.REFERENCE_RUN) && !env.BUILD, mode: env.SEARCH_MODE || "fast", logical: env.LOGICAL, revision: env.REVISION, previous: env.PREVIOUS || "",
    spec: env.SPEC || "", build: env.BUILD || "", minutes: env.MINUTES || "", continuation: Number(env.CONTINUATION || 0) };
  Object.assign(request,measurementInputs(env.PRIOR_CACHE,env.RELEVANCE_FILTERS,env.PUBLISH === "true",request.mode));
  if (env.PUBLISH === "true") {
    if (request.mode !== "fast" || request.build || request.spec || request.reference) throw Error("Publish uses the fast plan and the specs input");
    const available = scenarios().map(row => row.spec).sort();
    const specs = env.SPECS ? env.SPECS.split(",").map(s=>s.trim()).sort() : available;
    if (!specs.every(s=>available.includes(s)) || new Set(specs).size!==specs.length) throw Error("Expected unique configured spec IDs");
    if (env.AS_OF && (!/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d)$/.test(env.AS_OF) || !Number.isFinite(Date.parse(env.AS_OF)))) throw Error("Invalid as_of timestamp");
    Object.assign(request,{publish:true,parallel:true,specs,explicitSpecs:!!env.SPECS,as_of:env.AS_OF || ""});
  } else if (env.SPECS || env.AS_OF) throw Error("specs and as_of require publish");
  const explicit = !request.prior_cache || !request.relevance_filters || request.explicitSpecs || request.spec || request.as_of;
  const lookup = env.GITHUB_EVENT_NAME === "workflow_dispatch" && (!explicit || request.previous);
  const report = selectReport(request, lookup ? dispatchReports(request.previous) : []);
  const context = resumeContext(request, report, env.REQUESTED_REVISION);
  if (context.publish && !context.as_of) {
    context.as_of = JSON.parse(gh("api","repos/{owner}/{repo}/actions/runs/"+context.logical)).created_at;
  }
  context.cache_namespace = cacheNamespace(context);
  output("context", JSON.stringify(context));
}

function* checkpointRuns(name, github) {
  if (env.GITHUB_EVENT_NAME === "workflow_dispatch") {
    yield* dispatchArtifactRuns(name, github, undefined, env.LOGICAL);
  } else {
    const id = env.GITHUB_RUN_ID;
    const page = JSON.parse(github("api", "--method", "GET", "repos/{owner}/{repo}/actions/runs/" + id + "/artifacts", "-f", "name=" + name));
    if (page.artifacts.some(a => !a.expired)) yield id;
  }
}

export function restoreState(github = gh) {
  mkdirSync(root, { recursive: true });
  const name = stateName();
  output("artifact", name);
  // Checkpoint uploads can be newer than the last published report.
  const dir = join(root, "recovered");
  const relevanceFilters = env.RELEVANCE_FILTERS !== "false";
  for (const id of checkpointRuns(name, github)) {
    github("run", "download", id, "--name", name, "--dir", dir);
    const meta = json(join(dir, "context.json"));
    const sameTarget = meta.revision === env.REVISION && meta.build === env.BUILD;
    if (sameTarget && meta.logical === env.LOGICAL && meta.relevance_filters === relevanceFilters) {
      renameSync(dir, state);
      break;
    }
    if (id === env.GITHUB_RUN_ID) throw Error("Checkpoint run, revision, target or relevance filters do not match");
    rmSync(dir, { recursive: true });
  }
  mkdirSync(state, { recursive: true });
  save(join(state, "context.json"), { revision: env.REVISION, logical: env.LOGICAL, build: env.BUILD, relevance_filters: relevanceFilters });
  output("done", String(existsSync(join(state, "complete"))));
}

export function incompleteSegment(directory, kind) {
  const marker = join(directory, "incomplete");
  if (!existsSync(marker)) return false;
  const reason = readFileSync(marker, "utf8");
  // Fixed targets cannot start measuring until the canonical jobs upload their winners.
  if (kind === "fixed" && reason === "waiting for canonical winners") return true;
  const path = join(directory, "calls.jsonl");
  const events = existsSync(path) ? readFileSync(path, "utf8").split("\n").filter(Boolean) : [];
  if (!events.some(line => JSON.parse(line).hit === false)) {
    throw Error("No completed call: " + reason);
  }
  return true;
}

function simulate() {
  mkdirSync(reports, { recursive: true });
  mkdirSync(cache, { recursive: true });
  const minutes = Number(env.MINUTES || settings.resume.segment_minutes);
  const deadline = segmentDeadline(Number(env.SEGMENT_STARTED_MS), minutes);
  const builds = plan("specs", env.SPEC)[0].builds.filter(b => !env.BUILD || env.BUILD === b.build);
  for (const stage of ["builds", ...(env.BUILD ? [] : ["races", "bonuses"])]) {
    const tasks = stage === "builds" ? builds : plan(stage, env.SPEC);
    for (const task of tasks) {
      const prior = task.kind==="build" && env.PUBLISHED_BASELINE ? buildPrior(task) : null;
      const id = createHash("sha256").update(JSON.stringify(prior ? ["singleton-coverage-v1",task,prior] : task)).digest("hex");
      const marker = join(state, id + ".done");
      if (existsSync(marker)) continue;
      const active = join(state, "active.json");
      if (existsSync(active) && json(active).id !== id) throw Error("Unfinished target changed");
      save(active, { id, offset: existsSync(journal) ? statSync(journal).size : 0 });
      restoreTarget(join(state, "active-answers"), cache);
      if (prior) {
        mkdirSync(join(reports,"input"),{recursive:true});
        save(join(reports,"input/prior.json"),prior);
      }
      if (task.checkpoint) {
        mkdirSync(join(reports, "input"), { recursive: true });
        copyFileSync(join(state, task.checkpoint, "snapshot.json"), join(reports, "input/snapshot.json"));
      }
      const proc = spawnSync(resolve(".build/acceptance.test"), ["-test.v", "-test.timeout=0", "-test.run=^TestDPSAcceptance$"], {
        cwd: "search", stdio: "inherit", env: { ...env, DPS_ACCEPTANCE_TASK: JSON.stringify(task), DPS_ACCEPTANCE_DIR: reports, SINGLETON_CHECKPOINT:join(state,id+"-singleton.json"), SIM_CACHE: cache, SEGMENT_DEADLINE: deadline }
      });
      if (proc.error || proc.status !== 0) throw proc.error || Error("Acceptance failed for " + task.name);
      if (incompleteSegment(reports)) return;
      if (task.kind === "bonus") {
        copyFileSync(join(reports,"output/bonus.json"), join(state,id+"-bonus.json"));
      } else {
        const snapshot = join(state, ["dps",task.kind,task.spec,task.build].join("-"));
        mkdirSync(snapshot, { recursive: true });
        copyFileSync(join(reports, "output/snapshot.json"), join(snapshot, "snapshot.json"));
        copyFileSync(join(reports, "output/result.json"), join(snapshot, "result.json"));
      }
      writeFileSync(marker, "");
      rmSync(active);
      rmSync(join(state, "active-keys.json"), { force: true });
      rmSync(join(state, "active-answers"), { force: true, recursive: true });
    }
  }
  writeFileSync(join(state, "complete"), "");
}

// Sum serial work at either the target or the stage level. Pipeline target
// labels include the source snapshot for default- and challenger-race bonuses.
function totals(rows, field) {
  const groups = new Map();
  for (const row of rows) {
    const label = row[field];
    const total = groups.get(label) || { [field]: label };
    for (const [name, value] of Object.entries(row)) {
      if (typeof value === "number") total[name] = (total[name] || 0) + value;
    }
    groups.set(label, total);
  }
  return [...groups.values()].sort((a,b) => b.runner_seconds - a.runner_seconds);
}

export function durationTimes(targets, profile, comparisonSeconds = 0) {
  const totals = Object.fromEntries([profile.duration_seconds,...profile.fixed_tier_seconds].map(d=>[d,0]));
  totals[profile.duration_seconds] = comparisonSeconds;
  for (const target of targets) {
    if (/-tank-(survival|threat)(-races)?$/.test(target.target)) continue;
    const match = target.target.match(/-fixed-(\d+)$/);
    const duration = match ? Number(match[1]) : profile.duration_seconds;
    if (!(duration in totals)) throw Error("Unexpected duration for "+target.target);
    totals[duration] += target.runner_seconds;
  }
  return totals;
}

export function journalMeasurements(path, targetID, snapshotFor, donor) {
  const reusedDonorKeys=new Set();
  let donorHits=0;
  const snapshots = new Map();
  const stages = new Map();
  let policy, singleton, coverage, survivalProgress;
  const singletonCalls=[];
  // A collision can withhold credit for an execution, never invent credit.
  const ordinaryKeys=Buffer.alloc(8192);
  let ordinarySeconds=0, validKeys=true, observedCalls=false;
  let comparing=false;
  let prefixSeconds=0, cacheReady;
  let replaying=false;
  let active, started;
  if (existsSync(path)) {
    for (const line of readFileSync(path, "utf8").trim().split("\n").filter(Boolean)) {
      const e = JSON.parse(line);
      if (e.survival_progress) {survivalProgress=e.survival_progress; continue;}
      // Calibration begins in the simulator process after cache and checkpoint restoration.
      if (e.stage==="calibration" && Number.isFinite(e.at)) cacheReady=e.at;
      if (e.policy) {
        if (e.policy.policy_version) {
          policy={version:e.policy.policy_version, build:e.policy.build, spec:e.policy.spec, predecessor:e.policy.prior?.run,
            cache_ready_by_ms:cacheReady, prefix_seconds:prefixSeconds, started_ms:e.timestamp_ms, on_seconds:0, on_executions:0, on_hits:0, off:[], on:[]};
          if (e.policy.mode===0 && e.policy.policy_version===2 && e.policy.build) singleton={...policy,on:[],off:[]};
          comparing=true;
        }
        if (e.policy.singleton_coverage) coverage=e.policy.singleton_coverage;
        const off=e.policy.singleton_off;
        if (singleton && off) {
          if (off.request) singleton.off.push([off.request,off.execution_seconds,off.created_run,off.execution_id]);
          if (Object.hasOwn(off,"complete")) Object.assign(singleton,off,{finished_ms:e.timestamp_ms});
        }
        if (policy && e.policy.branch==="off") {
          replaying=true;
          if (e.policy.request) policy.off.push([e.policy.request,e.policy.execution_seconds,e.policy.created_run,e.policy.execution_id]);
          if (Object.hasOwn(e.policy,"complete")) {
            Object.assign(policy,{complete:e.policy.complete,missing:e.policy.missing,dependencies_changed:e.policy.dependencies_changed,
              finished_ms:e.timestamp_ms});
            comparing=false;
            replaying=false;
          }
        }
        continue;
      }
      if (e.key) {
        if (donor && e.hit && e.execution_id && donor.executions[e.key]===e.execution_id) {
          donorHits++;
          reusedDonorKeys.add(e.key);
        }
        observedCalls=true;
        if (!e.stage?.startsWith("singleton pair ")) {
          if (!/^[0-9a-f]{64}$/.test(e.key)) validKeys=false;
          const bit=parseInt(e.key.slice(0,4),16);
          ordinaryKeys[bit>>3]|=1<<(bit&7);
          if (!e.hit) ordinarySeconds+=e.seconds;
        }
      }
      if (e.key && e.stage?.startsWith("singleton pair ")) {
        singletonCalls.push({request:e.stage.slice("singleton pair ".length),key:e.key,execution:e.execution_id,hit:e.hit,iterations:e.iterations,seconds:e.seconds});
      }
      if (singleton && !Object.hasOwn(singleton,"complete") && e.key) {
        singleton.on.push([e.key,e.seconds,e.hit,e.created_run,e.execution_id]);
        if (!e.hit) singleton.on_seconds+=e.seconds;
      }
      if (!policy && e.key && !e.hit) prefixSeconds+=e.seconds;
      if (policy && comparing && !replaying && e.key) {
        if (e.hit) policy.on_hits++;
        else {policy.on_executions++;policy.on_seconds+=e.seconds;}
        policy.on.push([e.key,e.seconds,e.hit,e.created_run,e.execution_id]);
      }
      const target = targetID || [e.target.Spec,e.target.Build,e.target.Kind,e.target.Bonus,e.target.Checkpoint].filter(Boolean).join(" / ");
      if (snapshotFor && !snapshots.has(target)) snapshots.set(target, snapshotFor(e.target));
      const id = target + " / " + e.stage;
      if (e.at && active) active.wall_seconds += (e.at - started) / 1000;
      if (!e.stage) { active = undefined; continue; }
      if (!stages.has(id)) stages.set(id, { target, target_stage: id, wall_seconds: 0, runner_seconds: 0, sims_run: 0, iterations: 0, cache_hits: 0, prior_run_hits: 0 });
      const row = stages.get(id);
      if (e.at) { active = row; started = e.at; continue; }
      if (e.hit) { row.cache_hits++; if (e.created_run !== env.GITHUB_RUN_ID) row.prior_run_hits++; }
      else { row.sims_run++; row.iterations += e.iterations; }
    }
    if (active) active.wall_seconds += Math.max(0, Date.now()-started)/1000;
  }
  // One target occupies this runner at a time.
  for (const row of stages.values()) row.runner_seconds = row.wall_seconds;
  const targets = totals(stages.values(), "target");
  for (const row of targets) {
    const snapshot = snapshots.get(row.target);
    if (snapshot && existsSync(snapshot)) Object.assign(row, searchMeasurements(json(snapshot)));
  }
  return {targets, stages: [...stages.values()], ...(donor && {baseline_donor:{...donor.record,hits:donorHits,distinct_keys:reusedDonorKeys.size}}), ...(survivalProgress && {survival_progress:survivalProgress}), ...(observedCalls && validKeys && {singleton_ordinary:{seconds:ordinarySeconds,keys:ordinaryKeys.toString("base64")}}), ...(policy && {alternatives_evidence:policy}), ...(singleton && {singleton_evidence:singleton}), ...(coverage && {singleton_coverage:coverage}), ...(singletonCalls.length && {singleton_calls:singletonCalls})};
}

function searchMeasurements(snapshot) {
  const {pruning, alternatives_passes, prior_comparison} = snapshot;
  return {...(prior_comparison && {prior_comparison}), ...(pruning && {pruning}), ...(alternatives_passes && {alternatives_passes})};
}

export function measure() {
  mkdirSync(reports, { recursive: true });
  const status = env.JOB_STATUS === "success" ? (existsSync(join(state,"complete")) ? "complete" : "incomplete") : env.JOB_STATUS;
  const snapshotFor = task => {
    if (task.Kind === "build" || task.Kind === "race") {
      return join(state, ["dps", task.Kind, task.Spec, task.Build].join("-"), "snapshot.json");
    }
  };
  const donorRecord=join(reports,"donor-restore.json"), donorIndex=join(reports,"donor-executions.json");
  const donor=existsSync(donorRecord) && {record:json(donorRecord),executions:existsSync(donorIndex)?json(donorIndex):{}};
  const report = { ...(env.PUBLISH==="true" && {job_id:env.GITHUB_JOB,runner:env.RUNNER_NAME,attempt:Number(env.GITHUB_RUN_ATTEMPT),phase:env.PHASE,task:env.TASK && JSON.parse(env.TASK),segment_started_ms:Number(env.SEGMENT_STARTED_MS)||undefined,segment_finished_ms:Date.now()}), target_id:env.TARGET_ID, run_id: env.LOGICAL, workflow_run: env.GITHUB_RUN_ID, revision: env.REVISION, pin: readPin(), spec: env.SPEC, segment: Number(env.SEGMENT), status, ...journalMeasurements(journal, env.TARGET_ID, env.TARGET_ID ? undefined : snapshotFor, donor) };
  if (report.task?.kind==="build" && status==="complete" && env.ANSWER_ARTIFACT_ID && env.ANSWER_ARTIFACT_NAME) {
    report.checkpoint_donor={run:report.workflow_run,attempt:report.attempt,name:env.ANSWER_ARTIFACT_NAME,
      id:env.ANSWER_ARTIFACT_ID,fingerprint:env.SIM_FINGERPRINT};
  }
  if (existsSync(join(reports,"singleton-setup.json"))) {
    const seconds=json(join(reports,"singleton-setup.json"));
    const row={target:report.target_id,target_stage:report.target_id+" / singleton receipt setup",wall_seconds:seconds,
      runner_seconds:seconds,sims_run:0,iterations:0,cache_hits:0,prior_run_hits:0};
    report.stages.push(row);
    report.targets=totals(report.stages,"target").map(t=>({...report.targets.find(r=>r.target===t.target),...t}));
    report.singleton_setup_seconds=seconds;
  }
  if (existsSync(join(reports,"singleton-coverage.json"))) report.singleton_coverage=json(join(reports,"singleton-coverage.json"));
  if (existsSync(join(reports,"resumed-from.json"))) report.resumed_from=json(join(reports,"resumed-from.json")) ?? undefined;
  const snapshot = join(reports, "output", "snapshot.json");
  if (env.TARGET_ID && status === "complete" && existsSync(snapshot)) Object.assign(report, searchMeasurements(json(snapshot)));
  save(join(reports, "run.json"), report);
  const lines = ["### " + env.SPEC + " segment " + env.SEGMENT + " (" + status + ")",
    "| Target and stage | Wall s | Runner s | Sims run | Iterations | Cache hits | Prior-run hits |", "|---|---:|---:|---:|---:|---:|---:|"];
  for (const r of [...report.targets,...report.stages]) lines.push("| "+[r.target_stage || r.target,r.wall_seconds.toFixed(2),r.runner_seconds.toFixed(2),r.sims_run,r.iterations,r.cache_hits,r.prior_run_hits].join(" | ")+" |");
  console.log(lines.join("\n"));
  appendFileSync(env.GITHUB_STEP_SUMMARY, lines.join("\n")+"\n");
}

const sleepSync = ms => Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms);
// Waits between cache list lookups. The list endpoint is eventually
// consistent, so a key saved moments ago can be missing at first (#391).
export const cacheListBackoffMs = [1000, 2000, 4000, 8000, 16000];

// Runs only after actions/cache/save reported success, so a key the list
// never shows is still a saved entry: warn and leave older entries for the
// next save's cleanup instead of failing the job.
export function cleanRemote(github = gh, sleep = sleepSync) {
  const endpoint = "repos/{owner}/{repo}/actions/caches";
  let entries, saved;
  for (let lookup = 0; ; lookup++) {
    const pages = JSON.parse(github("api","--paginate","--slurp","--method","GET",endpoint,"-f","ref="+env.GITHUB_REF,"-f","key="+env.PREFIX,"-f","per_page=100"));
    entries = pages.flatMap(page => page.actions_caches ?? []).filter(c => c.ref === env.GITHUB_REF && c.key.startsWith(env.PREFIX));
    saved = entries.find(c => c.key === env.KEY);
    if (saved || lookup === cacheListBackoffMs.length) break;
    sleep(cacheListBackoffMs[lookup]);
  }
  if (!saved) {
    console.warn("::warning::Cache list did not show saved key " + env.KEY + " after " + (cacheListBackoffMs.length + 1) + " lookups; skipping cleanup of superseded entries");
    return;
  }
  for (const entry of entries.filter(c => c.id < saved.id)) {
    for (let attempt = 1; attempt <= 3; attempt++) {
      try {
        github("api","--method","DELETE",endpoint+"/"+entry.id);
        break;
      } catch (err) {
        if (/\bHTTP 404\b/i.test(err.stderr ?? err.message)) break;
        if (attempt === 3) console.warn("::warning::Could not delete superseded cache " + entry.id + " after three attempts: " + err.message);
      }
    }
  }
}

export function specOutcomes(specs, segments, previousFailures = [], finished) {
  const pending = [], failed = [...previousFailures];
  for (const spec of specs) {
    const latest = new Map();
    for (const row of segments.filter(s => s.spec === spec)) {
      const key = finished ? row.target_id : row.segment;
      if (!latest.has(key) || row.attempt > latest.get(key).attempt) latest.set(key, row);
    }
    const rows = [...latest.values()];
    if (!rows.length || rows.some(s => !["incomplete", "complete"].includes(s.status))) failed.push(spec);
    else {
      const complete = finished
        ? finished(spec) && rows.every(s => s.status === "complete")
        : rows.some(s => s.status === "complete");
      if (!complete) pending.push(spec);
    }
  }
  return { pending, failed };
}

export function workflowIntervals(workflow, github=gh) {
  const pages=github("api","--paginate","repos/{owner}/{repo}/actions/runs/"+workflow+"/jobs?filter=all&per_page=100",
    "--jq","[.jobs[] | {id,runner_name,run_attempt,name,created_at,started_at,completed_at,conclusion}] | @json");
  return pages.trim().split("\n").flatMap(page=>JSON.parse(page)).map(j=>({run:workflow,id:j.id,runner:j.runner_name,
    attempt:j.run_attempt,name:j.name,created:j.created_at,started:j.started_at,completed:j.completed_at,conclusion:j.conclusion}));
}

export function finish(github = gh) {
  const context = jsonContext();
  const previous = context.previous && context.pending ? previousReport(context.previous,undefined,github) : undefined;
  const stage = context.publish && stagePlan(context);
  const tankStage = stage && context.phase?.startsWith("tank-");
  const activeSpecs = stage && [...stage.dps,...new Set(stage.tasks.map(t=>t.spec))];
  const specs = activeSpecs ?? context.pending ?? context.specs ?? plan("specs", context.spec).map(s => s.spec);
  const dir = join(root, "measurements");
  const current = [];
  for (const name of existsSync(dir) ? readdirSync(dir) : []) {
    const path = join(dir, name, "run.json");
    if (!name.startsWith("measurements-") || !existsSync(path)) continue;
    // The artifact name also identifies attempts from before retry reporting.
    const [, attempt] = name.match(/^measurements-.+-(\d+)-\d+$/);
    const optional = file => existsSync(join(dir,name,file)) ? json(join(dir,name,file)) : undefined;
    current.push({ ...json(path), attempt: Number(attempt), gap: optional("gap.json"), winner: optional("winner.json") });
  }
  if (context.pin && context.pin!==readPin()) throw Error("Frozen simulator pin differs from checkout");
  // Every planned tank build has its own measurement. Its winner manifest is
  // mandatory on completion; "incomplete" alone requests another segment.
  const finished = context.parallel ? spec=>tankStage || existsSync(join(dir,"finished-"+spec,"complete")) : undefined;
  const { pending, failed } = specOutcomes(specs, current, previous?.failed, finished);
  if (tankStage) {
    for (const task of stage.tasks) {
      const id = [task.spec,task.build,task.kind].filter(Boolean).join("-");
      const latest=current.filter(row=>row.target_id===id).sort((a,b)=>b.attempt-a.attempt)[0];
      if (!latest) throw Error("Missing tank target measurement "+id);
      if (latest.status==="complete" && latest.winner?.id!==id) throw Error("Missing completed tank winner "+id);
    }
  }
  if (tankStage && env.TANK_RESULT==="failure" && !failed.length) failed.push(...specs);
  if (context.publish && env.FAST_RESULT === "failure" && !failed.length) failed.push(...specs);
  const segments = [...new Map([...(previous?.segments ?? []), ...current].map(s=>[
    JSON.stringify([s.workflow_run,s.attempt,s.segment,s.spec,s.target_id]),s
  ])).values()];
  const original = JSON.parse(github("api","repos/{owner}/{repo}/actions/runs/"+context.logical));
  let jobIntervals=previous?.job_intervals ?? [];
  if (context.publish) {
    for (const workflow of new Set([previous?.workflow_run,env.GITHUB_RUN_ID].filter(Boolean))) try {
      jobIntervals.push(...workflowIntervals(workflow,github));
      jobIntervals=[...new Map(jobIntervals.map(j=>[j.id,j])).values()];
    } catch (err) {console.warn("Missing job intervals for "+workflow+": "+err.message);}
  }
  const wall = (Date.now()-Date.parse(original.created_at))/1000;
  const rows = segments.flatMap(segment => segment.stages);
  const targets = totals(rows, "target");
  const measurements = new Map();
  for (const segment of segments) {
    // Parallel segments have one target, including restorations with no new journal.
    if (segment.prior_comparison || segment.pruning || segment.alternatives_passes) measurements.set(segment.target_id, searchMeasurements(segment));
    for (const row of segment.targets ?? []) {
      if (row.prior_comparison || row.pruning || row.alternatives_passes) measurements.set(row.target, searchMeasurements(row));
    }
  }
  for (const row of targets) Object.assign(row, measurements.get(row.target));
  const slowest = totals(rows, "target_stage");
  mkdirSync(root, { recursive: true });
  save(join(root,"run.json"), {
    run_id: context.logical, workflow_run: env.GITHUB_RUN_ID, revision: context.revision, pin: readPin(),
    prior_cache:context.prior_cache,relevance_filters:context.relevance_filters,
    dispatch_at:original.created_at, job_intervals:jobIntervals, phase:context.phase, phase_continuations:context.phase_continuations, dependency:context.dependency, handoff_seconds:previous?.handoff_seconds ?? 0,
    compare_previous:context.compare_previous, previous_comparisons:previous?.previous_comparisons,
    previous_comparison_runner_seconds:previous?.previous_comparison_runner_seconds,
    publish:context.publish, published_baseline:context.published_baseline, specs:context.specs, as_of:context.as_of, explicitSpecs:context.explicitSpecs,
    reference:context.reference, comparison_reference: context.reference || null, parallel:context.parallel, mode: context.mode, pending, failed, spec: context.spec, build: context.build, minutes: context.minutes, continuation: context.continuation,
    status: failed.length ? "failure" : pending.length ? "incomplete" : "complete",
    wall_seconds: wall, runner_seconds: targets.reduce((sum,r) => sum+r.runner_seconds,0)+(previous?.handoff_seconds ?? 0),
    ...(context.publish && {duration_runner_seconds:durationTimes(targets,json("config/fight_profiles.json").raid,previous?.previous_comparison_runner_seconds)}),
    targets: targets.map(r=>({...r,next_estimate_seconds:r.runner_seconds})), stages: slowest, segments
  });
  if (context.publish && failed.length) {
    const failures = current.filter(s=>failed.includes(s.spec) && !["complete","incomplete"].includes(s.status)).map(s=>s.target_id || s.spec);
    appendFileSync(env.GITHUB_STEP_SUMMARY,"Failed specs: "+failed.join(", ")+"\n\nFailed targets: "+failures.join(", ")+"\n");
  }
  if (context.publish && !pending.length && !failed.length) verifyTargetCoverage(new Map(segments.filter(s=>s.winner).map(s=>[s.winner.id,s.winner])));
  if (!context.publish && context.parallel) gapReport(segments,context,!pending.length && !failed.length);
  const report=json(join(root,"run.json"));
  // A DPS-only pin change also needs its historical sims in the frozen report.
  output("prepare", String(!!nextTankPhase(report) || report.status==="complete" && !report.phase && report.compare_previous===true));
  output("failed", String(failed.length > 0));
  output("next", continuation(!pending.length,context.phase_continuations ?? context.continuation,context.mode === "exhaustive" ? settings.resume.exhaustive_max_continuations : settings.resume.max_continuations));
}

export function verifyTargetCoverage(targets) {
  for (const winner of targets.values()) {
    for (const id of winner.required || []) {
      if (!targets.has(id)) throw Error(winner.id + " requires a completed winner for " + id);
    }
  }
}

export function gapReport(segments,context,complete) {
  const targets = new Map();
  for (const s of segments) {
    if (s.winner) targets.set(s.winner.id,{...s.winner,gap:s.gap});
  }
  if (complete) verifyTargetCoverage(targets);
  const results = [...targets.values()].filter(r=>r.kind!=="screen").sort((a,b)=>a.id.localeCompare(b.id));
  const compared = results.filter(r=>r.gap);
  if (context.reference && complete) {
    for (const t of json(".build/comparison/audit.json").targets) if (!targets.get(t.id)?.gap) throw Error("Missing audit comparison for "+t.id);
  }
  const reference=context.reference ? "fast workflow "+context.reference+" and exhaustive winners" : null;
  const policy = Object.fromEntries(["pruning","ranking","long_cooldown_trinkets","search","local_search","exhaustive","resume","nightly"].map(name=>[name,settings[name]]));
  const fastPolicy=context.reference ? json(".build/comparison/audit.json").policy : policy;
  save(join(root,"gaps.json"),{reference,pin:readPin(),revision:context.revision,policy:fastPolicy,results});
  // Keep the winner manifest for a later exhaustive audit at this pin.
  if (!reference) return;
  const lines = ["# Gear gaps against "+reference,"","| Target | Fast DPS | Reference DPS | Gap | Paired 95% margin | Samples |",
    "|---|---:|---:|---:|---:|---:|"];
  for (const {id,gap:g} of compared) lines.push("| "+[id,g.fast_dps.toFixed(2),g.reference_dps.toFixed(2),g.gap_pct.toFixed(3)+"%",g.margin_pct.toFixed(3)+"%",g.samples].join(" | ")+" |");
  lines.push("","## Exhaustive targets without a fast reference","",...results.filter(r=>!r.gap).map(r=>"- "+r.id+(r.bonus?" ("+r.bonus+")":"")),
    "","## Search settings","","```json",JSON.stringify(fastPolicy,null,2),"```","");
  writeFileSync(join(root,"gaps.md"),lines.join("\n"));
  appendFileSync(env.GITHUB_STEP_SUMMARY,lines.join("\n"));
}

function reportIssue(github, search, matches, title, body) {
  const issues = JSON.parse(github("issue","list","--state","open","--label","type:automated",
    "--search",search+" in:title","--json","number,title","--limit","1000"));
  const existing = issues.find(issue => matches(issue.title));
  if (existing) github("issue","comment",String(existing.number),"--body",body);
  else github("issue","create","--label","type:automated","--title",title,"--body",body);
}

export function dispatch(github = gh) {
  const report = json(join(root, "run.json"));
  if (report.publish && report.status==="failure") return;
  const source = "Commit `"+report.revision+"` · [Workflow run "+report.workflow_run+"](https://github.com/"+env.GITHUB_REPOSITORY+"/actions/runs/"+report.workflow_run+").";
  if (!report.publish && report.mode === "exhaustive" && report.reference && existsSync(join(root,"gaps.json"))) {
    for (const row of json(join(root,"gaps.json")).results) {
      if (!(row.gap?.gap_pct < -settings.exhaustive.alert_pct)) continue;
      const prefix = "Fast search gap for "+row.id;
      reportIssue(github, '"'+prefix+'"', title => title === prefix || title.startsWith(prefix+" at "),
        prefix+" at "+report.revision.slice(0,12),source+"\n\nPaired gap "+row.gap.gap_pct.toFixed(3)+"% ±"+
        row.gap.margin_pct.toFixed(3)+"% on "+row.gap.samples+" iterations.");
    }
  }
  if (!report.publish && report.wall_seconds > settings.nightly.target_hours*3600) {
    const limit = "exceeded "+settings.nightly.target_hours+" hours";
    const matches = title => title.startsWith("DPS acceptance ") && title.endsWith(" "+limit);
    const rows = [...report.targets.slice(0,5),...report.stages.slice(0,5)];
    reportIssue(github, '"DPS acceptance" "'+limit+'"', matches, "DPS acceptance "+report.run_id+" "+limit,
      [source, "Elapsed: "+(report.wall_seconds/3600).toFixed(2)+" hours.", ...rows.map(r=>(r.target_stage || r.target)+" — "+r.runner_seconds.toFixed(1)+" runner seconds")].join("\n"));
  }
  if (env.NEXT === "complete") return;
  if (env.NEXT === "issue") {
    github("issue","create","--label","type:automated","--title","DPS acceptance "+report.run_id+" needs more segments","--body","Incomplete targets for "+report.revision+": "+report.pending.join(", ")+". The simulation caches are available to a manual run.");
    return;
  }
  github("workflow","run","dps-acceptance.yml","--ref",env.DISPATCH_REF,...(report.prior_cache === false ? ["-f","prior_cache=false"] : []),...(report.relevance_filters === false ? ["-f","relevance_filters=false"] : []),...(report.reference ? ["-f","reference_run="+report.reference] : []),...(report.publish ? ["-f","publish=true","-f","specs="+(report.explicitSpecs ? report.specs.join(",") : "" ),"-f","as_of="+report.as_of] : report.mode ? ["-f","mode="+report.mode] : []),"-f","spec="+report.spec,"-f","build="+report.build,"-f","minutes="+report.minutes,"-f","revision="+report.revision,"-f","logical="+report.run_id,"-f","previous="+report.workflow_run,"-f","continuation="+(report.continuation+1));
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const commands = { resolveRun, setup, restoreState, simulate, measure, trim: trimSegment, cleanRemote, finish, dispatch };
  commands[process.argv[2]]();
}
