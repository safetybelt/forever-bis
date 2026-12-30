import { execFileSync } from "node:child_process";
import { appendFileSync, cpSync, mkdirSync, existsSync, readFileSync, readdirSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import {taskID} from "./dps-target.mjs";
import {alternativesBudget,archivedReplay,singletonTimingBounds} from "./alternatives-budget.mjs";
import { durationTimes, frozenAudit, outstandingGroups, verifyTargetCoverage, workflowIntervals } from "./dps-segment.mjs";

import { dependencyDigest, handoffDir, nextTankPhase, restoreDependency, scenarios } from "./tank-publish.mjs";

const root = resolve(".build/acceptance");
const main = resolve(".build/main");
const output = join(main, "results");
const json = path => JSON.parse(readFileSync(path, "utf8"));
const gh = (...args) => execFileSync("gh", args, {encoding:"utf8"}).trim();
const git = (...args) => execFileSync("git", ["-C", main, ...args], {encoding:"utf8"}).trim();
const save = (path, data) => writeFileSync(path, JSON.stringify(data,null,2)+"\n");
const replayFile = "arms-weapon-replay.json";

export function publishedInputs(specs, available, published, pin, configChanges) {
  const carried = available.filter(spec => !specs.includes(spec));
  if (!carried.length) return {};
  const allowed = new Set(specs.map(spec => `config/scenarios/${spec}.json`));
  if (!published || published.status !== "complete" || published.upstream_commit !== pin ||
      configChanges.some(path => !allowed.has(path)) ||
      carried.some(spec => {
        const lists = published.specs[spec]?.lists;
        return !lists || !(lists.dps==="complete" || lists["tank-survival"]==="complete" && lists["tank-threat"]==="complete");
      })) {
    throw Error("Published results have incompatible settings, upstream pin or missing lists. Dispatch a full run.");
  }
  return Object.fromEntries(carried.map(spec => [spec,published.source_runs?.[spec] ?? published.run_id]));
}

function baseline(context) {
  const published = existsSync(join(output,"run.json")) ? json(join(output,"run.json")) : null;
  // Unrequested never-published tanks stay pending in a DPS-only or subset run.
  const available = scenarios().filter(s=>s.role==="dps" || context.specs.includes(s.spec) ||
    (published?.specs[s.spec] && published.specs[s.spec].status!=="pending")).map(s=>s.spec);
  const pin = readFileSync("go.mod","utf8").match(/github\.com\/wowsims\/forever .*?\/\/ (\w+)/)[1];
  let changes = [];
  if (published && available.some(spec=>!context.specs.includes(spec))) {
    // Read the write version from the frozen assembler, before diffing main.
    const version = readFileSync("results/model.go","utf8").match(/^const schemaVersion = (\d+)$/m);
    if (!version) throw Error("Cannot determine assembler schema version");
    if (published.schema_version !== Number(version[1])) {
      throw Error("Published schema version differs from the assembler. Dispatch all specs.");
    }
    try {
      changes = git("diff","--name-only","--no-renames",published.commit,context.revision,"--","config/").split("\n").filter(Boolean);
    } catch (err) { throw Error("Cannot compare the published settings. Dispatch the subset from main, or dispatch all specs.",{cause:err}); }
  }
  return {published, changedPin:!!published && published.upstream_commit!==pin, sourceRuns:publishedInputs(context.specs,available,published,pin,changes)};
}

export function measurements(report) {
  const work = row => Object.fromEntries(["wall_seconds","runner_seconds","sims_run","iterations","cache_hits"].map(key=>{
    if (!Number.isFinite(row[key])) throw Error("Missing "+key+" for "+(row.target_stage ?? row.target));
    return [key,row[key]];
  }));
  const targets = Object.fromEntries(report.targets.map(row=>[row.target,{...work(row),...(row.prior_comparison && {prior_comparison:row.prior_comparison}),...(row.pruning && {pruning:row.pruning}),...(row.alternatives_passes && {alternatives_passes:row.alternatives_passes}),stages:{}}]));
  for (const row of report.stages) {
    const split = row.target_stage.indexOf(" / ");
    const id = row.target_stage.slice(0,split);
    if (split<0 || !targets[id]) throw Error("Unknown stage "+row.target_stage);
    targets[id].stages[row.target_stage.slice(split+3)] = work(row);
  }
  return targets;
}

export function targetChecks(path,id) {
  const rows = json(join(path,"checks.json"));
  if (!Array.isArray(rows) || !rows.length || rows.some(c=>typeof c.passed!=="boolean" || (!c.numbers && !c.skipped))) {
    throw Error("Missing checks for "+id);
  }
  return rows.map(c=>({...c,id}));
}

export function verifyTankAudit(id,rows) {
  if (!rows.some(c=>c.name==="local optimum" && !c.skipped)) throw Error("Missing local optimum for "+id);
}

function winners(report,github,kind) {
  const records = new Map();
  for (const s of report.segments) if (s.winner) records.set(s.winner.id,s.winner);
  verifyTargetCoverage(records);
  const directory = join(root,"targets");
  const checks = [];
  for (const [id,row] of records) {
    if (kind && row.kind!==kind) continue;
    const name = "winner-"+report.run_id+"-"+id;
    const source = report.segments.findLast(s=>s.winner?.id===id);
    const run = source.workflow_run;
    if (!run) throw Error("Missing artifact "+name);
    const path = join(directory,id);
    github("run","download",run,"--name",name,"--dir",path);
    if (row.kind.startsWith("tank-") && (!row.completion || readFileSync(join(path,"done"),"utf8")!==row.completion)) throw Error("Incompatible completed tank target "+id);
    if (!report.targets.some(r=>r.target===id)) throw Error("Missing measurements for "+id);
    if (["build","race","tank-survival","tank-threat"].includes(row.kind)) {
      const rows = targetChecks(path,id);
      if (row.kind.startsWith("tank-")) verifyTankAudit(id,rows);
      checks.push(...rows);
    }
  }
  return {directory,checks};
}

export function findingCounts(audits,stages) {
  const builds={}, findings=new Map();
  for (const {spec,entries} of audits) for (const row of entries) {
    if (!row.origins && !(row.item && row.miss)) continue;
    const key=spec+"/"+row.build;
    const counts=builds[key] ??= {admitted:0,shared:0,resolved:0,outstanding:0,audit_executions:0,audit_runner_seconds:0};
    const piece=it=>it && [it.id,it.random_suffix_id ?? 0,it.enchant ?? 0];
    const id=JSON.stringify([key,row.slot,piece(row.item),piece(row.partner)]);
    const finding=findings.get(id) ?? {counts};
    finding.admitted ||= row.admitted;
    finding.shared ||= row.shared_sample;
    finding.outstanding ||= row.unresolved || row.miss;
    findings.set(id,finding);
  }
  for (const f of findings.values()) {
    if (f.admitted) f.counts.admitted++;
    if (f.shared) f.counts.shared++;
    f.counts[f.outstanding ? "outstanding":"resolved"]++;
  }
  for (const row of stages ?? []) {
    const id=row.target_stage.split(" / outstanding findings ")[1];
    if (builds[id]) {
      builds[id].audit_executions+=row.sims_run;
      builds[id].audit_runner_seconds+=row.runner_seconds;
    }
  }
  return builds;
}

export function carriedAudits(directory,published,sourceRuns,run) {
  const audits=[];
  for (const spec of Object.keys(sourceRuns).filter(spec=>run.specs[spec].role==="dps")) {
    const previous=frozenAudit(directory,published,spec);
    if (!previous) continue;
    const entries=previous.report.entries.filter(r=>r.item && (r.miss || r.unresolved)).map(r=>{
      const reason=r.skipped || "build carried over";
      const groups=outstandingGroups(r);
      for (const d of Object.values(groups)) d.reason ||= reason;
      return {build:r.build,slot:r.slot,item:r.item,partner:r.partner,origins:r.origins ?? [previous.run],objective:"dps",
        run:run.run_id,pin:run.upstream_commit,groups,miss:false,unresolved:true,skipped:"build carried over"};
    });
    audits.push({spec,entries,finding_policy:1});
  }
  return audits;
}

export function saveAudits(directory,audits) {
  save(join(directory,"audit.json"),audits);
  const replay = audits.find(a=>a.weapon_replay)?.weapon_replay;
  if (replay) save(join(directory,replayFile),replay);
}

const bisCommand = (...args) => execFileSync(resolve(".build/bis"),args,{stdio:"inherit"});

function preChangeCalibration(report, currentRun) {
  const builds=report.targets.map(t=>t.target).filter(id=>id.endsWith("-build")).sort();
  const archive=join(output,"runs");
  const candidates=readdirSync(archive,{withFileTypes:true}).filter(e=>e.isDirectory() && e.name!==currentRun &&
    existsSync(join(archive,e.name,"run.json")))
    .map(e=>json(join(archive,e.name,"run.json"))).filter(r=>r.status==="complete" && r.duration_runner_seconds)
    .sort((a,b)=>Date.parse(b.timestamp)-Date.parse(a.timestamp));
  return candidates.find(r=>{
    if (JSON.stringify(Object.keys(r.targets ?? {}).filter(id=>id.endsWith("-build")).sort())!==JSON.stringify(builds)) return false;
    const path=join(archive,r.run_id,"audit.json");
    return !existsSync(path) || !json(path).some(report=>report.finding_policy);
  });
}

export function publishBudget(report,calibration,saved,now=Date.now,singletonJobs=report.job_intervals) {
  if (saved && (saved.logical_run!==report.run_id || saved.revision!==report.revision ||
      saved.pin!==report.pin || saved.dispatch_at!==report.dispatch_at || !Number.isFinite(saved.publish_ready_ms)))
    throw Error("Conflicting frozen publish-ready evidence for "+report.run_id);
  const ready=saved ? saved.publish_ready_ms : now();
  const jobs=report.job_intervals ?? [];
  const replay=archivedReplay(report,jobs,ready);
  replay.publish_ready=true;
  const budget=alternativesBudget(report,calibration,jobs,ready,replay);
  if (report.segments.some(s=>s.singleton_evidence || s.singleton_coverage)) budget.singleton=singletonBudget({...report,job_intervals:saved?.singleton?.jobs ?? singletonJobs},calibration,ready);
  return {...budget,prerequisites_ready_ms:Date.parse(report.dispatch_at)+1000*report.wall_seconds,
    dispatch_to_prerequisites_ready_seconds:report.wall_seconds,publish_ready_ms:ready,
    dispatch_to_publish_ready_seconds:(ready-Date.parse(report.dispatch_at))/1000};
}

// Build a second counterfactual from the same target plan. Only the
// singleton admissions are disabled in these cached decision replays.
export function singletonBudget(report,calibration,ready) {
  const builds={}, executions=new Set();
  const unique=new Map(report.segments.map(s=>[[s.workflow_run,s.attempt,s.segment,s.target_id].join("/"),s]));
  const segments=[...unique.values()].map(segment=>{
    const id=segment.target_id, e=segment.singleton_evidence;
    if (segment.singleton_coverage || segment.singleton_calls?.length) {
      const build=builds[id] ??= {calls:[],cache_hits:0,executions:0,iterations:0};
      if (segment.singleton_coverage && (!build.finished || build.finished<=segment.segment_finished_ms)) {
        build.coverage=segment.singleton_coverage;
        build.finished=segment.segment_finished_ms;
      }
      for (const call of segment.singleton_calls ?? []) {
        if (call.hit) build.cache_hits++;
        else if (!executions.has(call.execution)) {
          executions.add(call.execution);
          build.executions++;
          build.iterations+=call.iterations;
        } else continue;
        build.calls.push(call);
      }
    }
    const winner=segment.winner && {...segment.winner};
    if (winner) {
      delete winner.policy_off_bonus_targets;
      if (e?.complete) winner.policy_off_bonus_targets=(e.off_bonuses ?? []).map(bonus=>taskID({kind:"bonus",input:id,bonus}));
    }
    return {...segment,winner,alternatives_evidence:e};
  });
  for (const build of Object.values(builds)) {
    const rows=Object.values(build.coverage?.selections ?? {});
    build.gaps_before=rows.filter(r=>r.before!=="measured pair").length;
    build.gaps_after=rows.filter(r=>r.after!=="measured pair").length;
    build.first_setups=rows.filter(r=>r.change==="first complete setup").length;
    build.additional_styles=rows.filter(r=>r.change==="additional weapon style").length;
    build.unconfirmed_dispatches=Object.values(build.coverage?.reservations ?? {}).filter(r=>r.status==="dispatch_unknown" && !build.calls.some(c=>!c.hit && c.request===r.request)).length;
    build.reservations=Object.keys(build.coverage?.reservations ?? {}).length;
    build.distinct_requests=new Set([...Object.values(build.coverage?.reservations ?? {}).map(r=>r.request),...build.calls.map(c=>c.request)]).size;
    build.reused_selections=rows.filter(r=>r.reused_request).length;
  }
  const input={...report,segments},jobs=input.job_intervals ?? [];
  const replay=archivedReplay(input,jobs,ready);
  replay.publish_ready=true;
  const baseline=alternativesBudget(input,calibration,jobs,ready,replay);
  // Receipt installation and discovery precede the first Go decision. They
  // cannot contribute to the elapsed prefix shared with singleton coverage off.
  const setup=segments.reduce((sum,s)=>sum+(s.singleton_setup_seconds ?? 0),0);
  if (setup>0 && Number.isFinite(baseline.additional_elapsed_upper_seconds)) {
    baseline.additional_elapsed_upper_seconds+=setup;
    if (baseline.additional_elapsed_upper_seconds>900) baseline.elapsed="inconclusive";
  }
  const bounds=singletonTimingBounds(input,jobs,ready,baseline);
  const result={...baseline,...bounds,policy:"singleton_weapon_coverage",builds};
  if (bounds.runner==="inconclusive" && baseline.runner==="pass") {
    result.runner="pass";
    result.policy_off_runner_lower_seconds=baseline.policy_off_runner_lower_seconds;
    result.additional_runner_upper_seconds=baseline.additional_runner_upper_seconds;
  }
  if (bounds.elapsed==="inconclusive" && baseline.elapsed==="pass") {
    result.elapsed="pass";
    result.additional_elapsed_upper_seconds=baseline.additional_elapsed_upper_seconds;
  }
  if (result.runner!=="inconclusive" && result.elapsed!=="inconclusive") result.missing=[];
  return result;
}

export function assemble(phaseOutput, bis=bisCommand, github=gh) {
  const report = json(join(root,"run.json"));
  if (!report.publish || report.status!=="complete") throw Error("Publish requires a completed logical run");
  const {published,sourceRuns,changedPin} = baseline(report);
  const {directory,checks} = winners(report,github,phaseOutput ? report.phase : undefined);
  const composed = join(root,"lists");
  const previous = {};
  let comparisonSeconds = 0;
  const selected = scenarios().filter(s=>report.specs.includes(s.spec));
  const dps = selected.filter(s=>s.role==="dps").map(s=>s.spec);
  const tanks = selected.filter(s=>s.role==="tank").map(s=>s.spec);
  if (phaseOutput && (report.phase==="tank-survival" || report.phase==="tank-threat")) {
    restoreDependency(report.dependency,{...report,logical:report.run_id},join(phaseOutput,"parent"),github);
    for (const s of selected.filter(s=>s.role==="tank")) for (const build of s.builds) {
      const id=[s.spec,build.id,report.phase].join("-");
      const dest=join(phaseOutput,"builds",id);
      mkdirSync(dest,{recursive:true});
      cpSync(join(directory,id,"result.json"),join(dest,"result.json"));
    }
    return;
  }
  if (phaseOutput && report.phase==="tank-survival-races") {
    for (const spec of tanks) {
      const source=join(directory,spec+"-"+report.phase,"specs",spec);
      cpSync(source,join(phaseOutput,"specs",spec),{recursive:true});
    }
    return;
  }
  const audits=dps.map(spec=>{
    const audit=json(join(directory,spec+"-audit","audit.json"));
    if (audit.spec!==spec || !Array.isArray(audit.entries) ||
        audit.entries.some(row=>typeof row.miss!=="boolean")) throw Error("Invalid search audit for "+spec);
    return audit;
  });
  // Historical comparisons run during timed preparation. Final assembly reuses
  // their report rows, including skips and failed checks, on every retry.
  for (const spec of dps) {
    bis("-compose",spec,"-targets",directory,"-output",composed,...(changedPin && phaseOutput ? ["-previous",output] : []));
    if (changedPin) {
      let rows = report.previous_comparisons?.[spec];
      if (phaseOutput) {
        const measurement = json(join(composed,"specs",spec,"previous.json"));
        if (!Number.isFinite(measurement.runner_seconds) || measurement.runner_seconds < 0) throw Error("Invalid previous-BiS timing for "+spec);
        comparisonSeconds += measurement.runner_seconds;
        rows = measurement.comparisons;
      }
      if (!Array.isArray(rows) || !rows.length || rows.some(row=>!row.source ||
          (!row.skipped && (typeof row.check?.passed!=="boolean" || !row.check.numbers)))) {
        throw Error("Missing or invalid previous-BiS comparisons for "+spec);
      }
      previous[spec] = rows;
      for (const row of previous[spec]) if (row.check) checks.push({...row.check,id:spec+" / "+row.source});
    }
  }
  const metadata = join(root,"metadata.json");
  const meta = {run_id:report.run_id,timestamp:report.as_of,commit:report.revision,upstream_commit:report.pin,
    status:report.status,wall_seconds:report.wall_seconds,runner_seconds:report.runner_seconds,
    continuations:report.continuation,duration_runner_seconds:report.duration_runner_seconds,
    targets:measurements(report),source_runs:sourceRuns};
  save(metadata,meta);
  const carried = Object.keys(sourceRuns).map(spec=>join(output,"specs",spec));
  if (phaseOutput) {
    if (!tanks.length) return {previous,comparisonSeconds};
    const interim = join(root,"canonical");
    bis("-assemble",metadata,"-output",interim,...(dps.length?[composed]:[]),...carried);
    bis("-tank-survival-floor",interim);
    const leader = json(join(interim,"tierlist.json")).dps.entries[0].spec;
    mkdirSync(join(phaseOutput,"specs",leader),{recursive:true});
    for (const file of ["run.json","tierlist.json",join("specs",leader,"dps.json")]) cpSync(join(interim,file),join(phaseOutput,file));
    return {previous,comparisonSeconds};
  }
  for (const spec of tanks) {
    for (const kind of ["tank-survival","tank-threat"]) {
      const file=join("specs",spec,kind+".json");
      mkdirSync(join(composed,"specs",spec),{recursive:true});
      cpSync(join(directory,spec+"-"+kind+"-races",file),join(composed,file));
    }
  }
  bis("-assemble",metadata,"-output",output,...(published?["-previous",output]:[]),composed,...carried);
  const run = json(join(output,"run.json"));
  const ranking = json(join(output,"tierlist.json"));
  const tiers = [...ranking.dps.entries,...(ranking.tank.entries ?? [])];
  const lists = Object.fromEntries(Object.entries(run.specs).filter(([,s]) => s.status !== "pending")
    .map(([spec]) => [spec,json(join(output,"specs",spec,run.specs[spec].role==="tank"?"tank-threat.json":"dps.json"))]));

  const carriedTanks = Object.keys(sourceRuns).filter(spec=>run.specs[spec].role==="tank");
  if (carriedTanks.length) {
    const floor = JSON.parse(execFileSync(resolve(".build/bis"),["-tank-survival-floor",output],{encoding:"utf8"}));
    for (const spec of carriedTanks) {
      const limits=json(join(output,"specs",spec,"tank-survival.json")).best.constraints;
      if (floor.tps_min!==limits.tps_min || floor.tps_rule!==limits.tps_rule) throw Error("Carried tank "+spec+" requires a new DPS floor. Include it in the run.");
    }
  }
  audits.push(...carriedAudits(output,published,sourceRuns,run));
  saveAudits(join(output,"runs",run.run_id),audits);
  const failed = checks.filter(c=>!c.passed);
  if (failed.length) {
    const lines = failed.map(failureLine);
    writeFileSync(join(output,"runs",run.run_id,"failed-checks.md"),["# Failed checks","",...lines,""].join("\n"));
  }

  if (dps.length) {
    const file=join("runs",run.run_id,"alternatives-budget.json");
    const calibration=preChangeCalibration(report,run.run_id);
    let saved=existsSync(join(output,file)) && json(join(output,file));
    // A delivery retry may start on a fresh runner after the result tree
    // was pushed. The baseline checkout fetches all branch refs.
    if (!saved && existsSync(join(main,".git"))) {
      const ref="refs/remotes/origin/results/"+run.run_id;
      if (git("for-each-ref","--format=%(refname)",ref).split("\n").includes(ref)) {
        git("restore","--source="+ref,"--worktree","--","results/"+file.replaceAll("\\","/"));
        saved=json(join(output,file));
      }
    }
    let jobs=report.job_intervals ?? [];
    if (!saved && process.env.GITHUB_RUN_ID && report.segments.some(s=>s.singleton_evidence)) {
      try {
        const latest=workflowIntervals(process.env.GITHUB_RUN_ID,github);
        const ids=new Set(latest.map(j=>j.id));
        jobs=[...jobs.filter(j=>!ids.has(j.id)),...latest];
      } catch(err) { console.warn("Publish job intervals unavailable: "+err.message); }
    }
    report.alternatives_budget=publishBudget(report,calibration,saved,Date.now,jobs);
    report.alternatives_budget.policy="outstanding_alternatives_407";
    report.alternatives_budget.checkpoint_donors=Object.fromEntries(report.segments.filter(s=>s.checkpoint_donor)
      .sort((a,b)=>a.segment_finished_ms-b.segment_finished_ms).map(s=>[s.target_id,s.checkpoint_donor]));
    report.alternatives_budget.baseline_donors=report.segments.filter(s=>s.baseline_donor).map(s=>s.baseline_donor);
    report.alternatives_budget.findings=findingCounts(audits,report.stages);
    save(join(output,file),report.alternatives_budget);
  }
  const {fullBody,...pr} = resultsPullRequest(run,report,lists,tiers,checks,sourceRuns,process.env.GITHUB_REPOSITORY,previous,audits);
  if (fullBody) writeFileSync(join(output,"runs",run.run_id,"publish-summary.md"),fullBody);
  save(join(root,"pull-request.json"),pr);
  if (report.alternatives_budget) {
    const budget=report.alternatives_budget, done=budget.publish_ready_ms, elapsed=budget.dispatch_to_publish_ready_seconds;
    const line="Final rollout budget: runner "+budget.runner+", elapsed "+budget.elapsed+
      (Number.isFinite(budget.additional_elapsed_upper_seconds)?" (upper bound "+budget.additional_elapsed_upper_seconds.toFixed(1)+" s)":"")+
      (budget.missing.length?". Evidence needed: "+budget.missing.join("; "):"")+". Publish-ready at "+new Date(done).toISOString()+"; dispatch-to-publish-ready "+elapsed.toFixed(1)+" seconds.";
    console.log(line);
    if (process.env.GITHUB_STEP_SUMMARY) appendFileSync(process.env.GITHUB_STEP_SUMMARY,line+"\n");
  }
}

// Publish the next phase only after composition and prerequisite validation.
export function advance(compose=assemble) {
  const started=Date.now();
  const path=join(root,"run.json");
  const report=json(path);
  const next=nextTankPhase(report);
  if (!next && !(report.publish && report.status==="complete" && !report.phase && report.compare_previous)) throw Error("No publish preparation due");
  const dir=join(root,"handoff");
  mkdirSync(dir,{recursive:true});
  try {
    const prepared=compose(dir);
    if (prepared) {
      report.previous_comparisons=prepared.previous;
      report.previous_comparison_runner_seconds=prepared.comparisonSeconds;
      report.duration_runner_seconds=durationTimes(report.targets,json("config/fight_profiles.json").raid,prepared.comparisonSeconds);
    }
  } catch (error) {
    const message="Failed prerequisite for "+(next?.phase ?? "DPS publish")+": "+error.message;
    save(path,{...report,status:"failure",failed:[...report.failed,message]});
    appendFileSync(process.env.GITHUB_STEP_SUMMARY,message+"\n");
    appendFileSync(process.env.GITHUB_OUTPUT,"failed=true\n");
    return;
  }
  const seconds=(Date.now()-started)/1000;
  report.handoff_seconds+=seconds;
  report.runner_seconds+=seconds;
  report.wall_seconds+=seconds;
  if (next) {
    const name="dependency-"+report.run_id+"-"+next.phase+"-"+process.env.GITHUB_RUN_ATTEMPT;
    const dependency={phase:next.phase,run:report.workflow_run,name,logical:report.run_id,revision:report.revision,
      pin:report.pin,baseline:report.published_baseline,as_of:report.as_of,digest:dependencyDigest(dir)};
    Object.assign(report,next,{advanced:true,dependency,status:"incomplete"});
    appendFileSync(process.env.GITHUB_OUTPUT,"name="+name+"\n");
  }
  save(path,report);
}

function failureLine(c) {
  return `- ${c.id} · ${c.name} · ${c.subject} · ${JSON.stringify(c.numbers)}`;
}

export function resultsPullRequest(run,report,lists,tiers,checks,sourceRuns,repository,previous = {},audits = []) {
  const failed = checks.filter(c=>!c.passed);
  const details = `https://github.com/${repository}/blob/results/${run.run_id}/results/runs/${run.run_id}`;
  const {body:audit,misses}=auditSummary(audits,details);
  const body = misses ? [...audit] : [];
  if (report.alternatives_budget) {
    const b=report.alternatives_budget;
    body.push("## Alternatives rollout budget","",
      `Additional runner time (3% limit): ${b.runner}. Attributable publish elapsed (15 min limit): ${b.elapsed}. [Evidence](${details}/alternatives-budget.json).`,"");
  }
  if (report.alternatives_budget?.singleton) {
    const b=report.alternatives_budget.singleton;
    body.push("## Singleton DPS weapon coverage","",
      "Incremental DPS runner time (3% budget) "+b.runner+". Attributable critical path (15-minute budget) "+b.elapsed+". [Per-build gaps, requests and executions]("+details+"/alternatives-budget.json).","");
  }
  const runURL = "https://github.com/"+repository+"/actions/runs/";
  if (failed.length) {
    const severity = c => Math.abs(c.numbers.change_pct ?? 0);
    const sample = failed.sort((a,b)=>severity(b)-severity(a)).slice(0,20);
    body.push("## Failed checks ("+failed.length+")","",
      `[All failed checks](${details}/failed-checks.md)`,"",
      ...sample.map(c=>failureLine(c).slice(0,1024)),"");
  }
  if (!misses) body.push(...audit);
  body.push("Run "+run.run_id+" at "+run.timestamp,"","Upstream pin `"+run.upstream_commit+"`. Frozen revision `"+run.commit+"`.","",
    "| Spec | Build | Race | Output ± error | Tier | Rank | Source |","|---|---|---|---:|---|---:|---|");
  for (const [spec,s] of Object.entries(run.specs)) {
    if (s.status==="pending") { body.push(`| ${spec} | Coming soon | | | | | Pending |`); continue; }
    const list = lists[spec];
    const tier = tiers.find(r=>r.spec===spec);
    body.push("| "+[spec,tier.build ?? list.build,tier.race ?? list.race,tier.value.toFixed(2)+" ± "+tier.error_95.toFixed(2)+" "+(s.role==="tank"?"TPS":"DPS"),tier.tier,tier.rank,sourceRuns[spec]?"Carried from "+sourceRuns[spec]:"Fresh"].join(" | ")+" |");
  }
  body.push("","## Checks","");
  if (Object.keys(previous).length) {
    body.push("| Spec | Reference | Our DPS | Reference DPS at new pin | Differing slots |","|---|---|---:|---|---|");
    for (const [spec,rows] of Object.entries(previous)) for (const row of rows) {
      body.push(`| ${spec} | ${row.source} | ${row.winner.toFixed(2)} | ${row.skipped || row.check.numbers.reference_dps.toFixed(2)} | ${row.slots.join(", ") || "None"} |`);
    }
    body.push("");
  }
  for (const name of new Set(checks.map(c=>c.name))) {
    const rows = checks.filter(c=>c.name===name && !c.skipped);
    for (const c of checks.filter(c=>c.name===name && c.skipped)) body.push(`- ${c.id} � ${name} skipped: ${c.skipped}.`);
    body.push(`- ${name} passed ${rows.filter(c=>c.passed).length} of ${rows.length} comparisons.`);
  }
  body.push("",`Wall hours ${(run.wall_seconds/3600).toFixed(2)} · Runner hours ${(run.runner_seconds/3600).toFixed(2)} · Continuations ${report.continuation}`,"");
  if (run.duration_runner_seconds) {
    body.push("| DPS work | Runner seconds |","|---|---:|");
    for (const [duration,seconds] of Object.entries(run.duration_runner_seconds)) {
      const kind = Number(duration) === Object.values(lists).find(list=>list.fight)?.fight.duration_seconds ? "canonical search" : "fixed gear";
      body.push(`| ${Number(duration)/60} min ${kind} | ${seconds.toFixed(2)} |`);
    }
    body.push("");
  }
  const runs = new Set([report.run_id,...report.segments.map(s=>s.workflow_run),report.workflow_run]);
  for (const id of runs) body.push(`[Workflow run ${id}](${runURL}${id})`);
  body.push("","Merging publishes to bis.safetybelt.dev through Vercel.");
  const prBody = body.join("\n");
  // Budget the entire payload, including skipped checks, tables and continuation links.
  const limit = 65_536;
  const pr = {title:(failed.length?"[checks failed] ":"")+(Object.values(run.specs).some(s=>s.role==="tank" && s.status==="complete")?"DPS and tank":"DPS")+" results for run "+run.run_id,
    head:"results/"+run.run_id,base:"main",draft:failed.length>0 || misses>0,body:prBody};
  if (prBody.length <= limit) return pr;
  const footer = `\n\n[Read the complete publish summary](${details}/publish-summary.md)`;
  const end = prBody.lastIndexOf("\n",limit-footer.length);
  return {...pr,body:prBody.slice(0,Math.max(0,end))+footer,fullBody:prBody};
}

export function openResultsPR(pr, gitCommand = git, github = gh, summary = line => appendFileSync(process.env.GITHUB_STEP_SUMMARY,line+"\n"), owner = process.env.GITHUB_REPOSITORY_OWNER) {
  const ref = "refs/heads/"+pr.head;
  gitCommand("add","--","results/");
  const tree = gitCommand("write-tree");
  if (gitCommand("ls-remote","--heads","origin",ref)) {
    gitCommand("fetch","--no-tags","origin",ref);
    if (gitCommand("rev-parse","FETCH_HEAD^{tree}") !== tree) {
      throw Error("Existing "+pr.head+" has a different tree. Inspect the results branch before retrying.");
    }
  } else {
    gitCommand("commit","-m",pr.title);
    gitCommand("push","--force-with-lease="+ref+":","origin","HEAD:"+ref);
  }
  const open = JSON.parse(github("pr","list","--state","open","--head",pr.head,"--base",pr.base,"--json","url,headRepositoryOwner"));
  const existing = open.find(p=>p.headRepositoryOwner.login.toLowerCase() === owner.toLowerCase());
  summary(existing?.url ?? github("api","repos/{owner}/{repo}/pulls","--input",join(root,"pull-request.json"),"--jq",".html_url"));
  try {
    github("workflow","run","ci.yml","--ref",pr.head);
  } catch (err) {
    summary("Warning: CI dispatch failed for "+pr.head+". Retry the CI workflow on this branch. "+err.message);
  }
}

if (process.argv[1] && import.meta.url===pathToFileURL(process.argv[1]).href) {
  if (process.argv[2]==="plan") {
    const context=JSON.parse(process.env.RUN_CONTEXT);
    if (context.publish) context.compare_previous=baseline(context).changedPin;
    const sha=git("rev-parse","HEAD");
    if (context.published_baseline && context.published_baseline!==sha) throw Error("Published baseline checkout differs from the original plan");
    appendFileSync(process.env.GITHUB_OUTPUT,"context="+JSON.stringify({...context,published_baseline:sha})+"\n");
  }
  else if (process.argv[2]==="advance") advance();
  else if (process.argv[2]==="assemble") assemble();
  else if (process.argv[2]==="open") openResultsPR(json(join(root,"pull-request.json")));
  else throw Error("Expected plan, assemble or open");
}
function auditItem(it) {
  return [it.id,it.random_suffix_id ?? 0,it.enchant].join("/");
}
function replayRow(row) {
  if (!row) return "absent";
  return auditItem(row.item)+(row.paired_with?" + "+auditItem(row.paired_with):"")+
    ", "+row.change.dps_pct+"%"+(row.change.tie_with_bis?" (tie)":"");
}
export function auditSummary(audits,details) {
  const body=[];
  const misses=audits.flatMap(a=>(a.entries ?? []).filter(e=>e.miss).map(e=>({spec:a.spec,...e})));
  if (misses.length) {
    body.push("## Search audit misses ("+misses.length+")","");
    const bis = misses.filter(e=>e.slot==="BiS");
    const alternatives = misses.filter(e=>e.slot!=="BiS");
    body.push(`**${bis.length} BiS misses and ${alternatives.length} alternative-row misses.**`,"");
    const sample = alternatives.slice(0,5);
    for (const e of [...bis,...sample]) {
      const item=e.item?" "+auditItem(e.item):"";
      const partner=e.partner?" with "+auditItem(e.partner):"";
      body.push("- "+e.spec+" / "+e.build+" / "+e.slot+item+partner+(e.left_pool?" (left_pool)":"")+
        ": original "+(e.original?.dps.Mean ?? "unavailable")+", optimized "+(e.optimized?.dps.Mean ?? "unavailable")+" DPS");
    }
    if (alternatives.length>sample.length) body.push(`Showing ${sample.length} of ${alternatives.length} alternative-row misses.`);
    body.push("");
  }
  if (audits.length) body.push(`[Full search audit](${details}/audit.json)`,"");
  for (const {weapon_replay:replay} of audits) {
    if (!replay) continue;
    body.push(`[Arms weapon replay](${details}/${replayFile})`,"");
    if (!replay.differences.length) {
      body.push("Arms weapon replay agreed on every row ("+replay.runner_seconds.toFixed(1)+" extra runner seconds).","");
      continue;
    }
    const promotions = replay.differences.filter(d=>d.promotion);
    body.push("## Arms weapon replay","",`${replay.differences.length} row differences, ${promotions.length} promotions above new BiS.`,"");
    for (const d of [...promotions,...replay.differences.filter(d=>!d.promotion)]) {
      body.push("- "+(d.promotion?"**Beats new BiS** - ":"")+d.slot+" / "+d.group+" #"+d.rank+": "+replayRow(d.old)+" to "+replayRow(d.new));
    }
    body.push("Extra runner seconds: "+replay.runner_seconds.toFixed(1)+".","");
  }
  return {body,misses:misses.length};
}
