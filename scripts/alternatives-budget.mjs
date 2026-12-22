import {readFileSync} from "node:fs";
import {pathToFileURL} from "node:url";

// A path contains executed attempts and dependencies for one selection policy.
// The same request may execute on two runners. Only an identical attempt ID
// is deduplicated. Waiting affects the critical path but consumes no DPS work.
export function pathTotals(jobs) {
  const complete = new Map(), executions = new Map();
  let runner = 0;
  for (const job of jobs) {
    if (complete.has(job.id) || !job.dependencies.every(id => complete.has(id)) ||
        !Number.isFinite(job.wait) || job.wait < 0 || !Number.isFinite(job.overhead) || job.overhead < 0)
      return {missing:"dependency or timing for "+job.id};
    let duration = job.overhead;
    if (job.dps) runner += job.overhead;
    for (const attempt of job.attempts) {
      if (!attempt.id || !Number.isFinite(attempt.seconds) || attempt.seconds < 0)
        return {missing:"execution timing for "+(attempt.id || job.id)};
      if (executions.has(attempt.id)) {
        if (executions.get(attempt.id)!==attempt.seconds) return {missing:"conflicting attempt timing for "+attempt.id};
        continue;
      }
      executions.set(attempt.id,attempt.seconds);
      duration += attempt.seconds;
      if (job.dps) runner += attempt.seconds;
    }
    complete.set(job.id, Math.max(0,...job.dependencies.map(id=>complete.get(id))) + job.wait + duration);
  }
  return {runner,elapsed:Math.max(0,...complete.values())};
}

function bound(low,high,limit) {
  if (!Number.isFinite(low) || !Number.isFinite(high) || low>high) return "inconclusive";
  return high<=limit ? "pass" : low>limit ? "miss" : "inconclusive";
}

export function comparePaths(on,off) {
  // Compatible stage rates can establish intervals for a mixed batch. An
  // absent duration on either branch remains a missing premise.
  const resolve=(path,edge)=>path.map(job=>({...job,attempts:job.attempts.map(a=>({...a,
    seconds:Array.isArray(a.seconds)?a.seconds[edge]:a.seconds}))}));
  const [a,b,c,d]=[pathTotals(resolve(on,0)),pathTotals(resolve(on,1)),pathTotals(resolve(off,0)),pathTotals(resolve(off,1))];
  const missing=[a,b,c,d].find(p=>p.missing)?.missing || (!(c.runner>0) && "policy-off DPS runner denominator");
  if (missing) return {runner:"inconclusive",elapsed:"inconclusive",missing};
  const runner=[a.runner-d.runner,b.runner-c.runner];
  const elapsed=[a.elapsed-d.elapsed,b.elapsed-c.elapsed];
  const pct=[100*runner[0]/d.runner,100*runner[1]/c.runner];
  const value=([lo,hi])=>lo===hi ? lo : [lo,hi];
  return {runner:bound(...pct,3),elapsed:bound(...elapsed,900),
    additional_runner_seconds:value(runner),policy_off_runner_seconds:value([c.runner,d.runner]),additional_elapsed_seconds:value(elapsed)};
}

// Resolve each dependent job from the saved decision samples for that branch.
// Job timing is keyed by prerequisite identity; a promoted winner cannot
// borrow timing from a different winner's downstream run.
export function replayPath(path) {
  const jobs=[];
  for (const job of path) {
    if (!job.decision) { jobs.push(job); continue; }
    const {reference,screen,samples}=job.decision;
    if (!screen || !Number.isInteger(screen.depth) || screen.depth<1 ||
        !screen.members.every(id=>Number.isFinite(screen.scores[id])))
      return {missing:"ordered screen samples for "+job.id};
    const candidates=screen.members.toSorted((a,b)=>screen.scores[b]-screen.scores[a]).slice(0,screen.depth);
    let winner=reference;
    for (const id of candidates) {
      const comparison=samples[id];
      if (!comparison || ![comparison.mean,comparison.delta,comparison.margin].every(Number.isFinite))
        return {missing:"deciding sample block "+id+" for "+job.id};
      if (comparison.delta>comparison.margin && (winner===reference || comparison.mean>samples[winner].mean))
        winner=id;
    }
    const timing=job.timings[winner];
    if (!timing) return {missing:"dependent timing for "+job.id+" with "+winner};
    jobs.push({...job,...timing});
  }
  return {jobs};
}

export function replayBudget(on,off) {
  const a=replayPath(on), b=replayPath(off);
  if (a.missing || b.missing) return {runner:"inconclusive",elapsed:"inconclusive",missing:a.missing ?? b.missing};
  return comparePaths(a.jobs,b.jobs);
}

export function alternativesBudget(report, publication, jobs, ready, replay) {
  const targets={}, missing=new Set();
  const segments=new Map(report.segments.map(s=>[[s.workflow_run,s.attempt,s.segment,s.target_id].join("/"),s]));
  const logicalRuns=new Set([...segments.values()].map(s=>String(s.workflow_run)));
  for (const [attempt,segment] of segments) {
    if (segment.task?.kind!=="build" && !segment.target_id?.endsWith("-build")) continue;
    const id=segment.target_id;
    const target=targets[id] ??= {attempts:[],on_execution_seconds:0,measured_off_seconds:0,ordinary_kept_calls:0,policy_only_calls:0,shared_calls:0};
    const e=segment.alternatives_evidence;
    target.attempts.push({attempt,started_ms:segment.segment_started_ms,finished_ms:segment.segment_finished_ms,
      predecessor:e?.predecessor,complete:e?.complete,missing:e?.missing});
    if (!e?.complete) missing.add(id+": "+(e?.missing ?? "completed policy-off decision samples"));
    if (!e) continue;
    if (e.dependencies_changed) missing.add(id+": old winner dependent target requests and timings");
    target.on_execution_seconds+=e.on_seconds;
    const onKeys=new Set(e.on.map(([key])=>key)), offKeys=new Set(e.off.map(([key])=>key));
    target.shared_calls+=e.on.filter(([key,,hit])=>!hit && offKeys.has(key)).length;
    if (e.complete) target.policy_only_calls+=e.on.filter(([key,,hit])=>!hit && !offKeys.has(key)).length;
    target.ordinary_kept_calls+=[...offKeys].filter(key=>!onKeys.has(key)).length;
    // Group replayed requests per runner attempt. An earlier cache lookup is
    // not evidence that executing the same request again was necessary.
    const seen=new Set();
    for (const [key,seconds,created] of e.off) {
      if (!seen.has(key) && logicalRuns.has(String(created))) target.measured_off_seconds+=seconds;
      seen.add(key);
    }
  }
  const dispatch=Date.parse(report.dispatch_at);
  const intervals=[...segments.values()].map(s=>({run:s.workflow_run,attempt:s.attempt,segment:s.segment,
    target:s.target_id,phase:s.phase,task:s.task,started_ms:s.segment_started_ms,completed_ms:s.segment_finished_ms}));
  if (!Object.keys(targets).length) missing.add("canonical DPS build journals");
  // Historical stages can calibrate rates. A changed ranking or queue cannot
  // be priced by subtracting two releases' totals.
  const calibration=publication && {run:publication.run_id,pin:publication.upstream_commit,
    revision:publication.commit,duration_runner_seconds:publication.duration_runner_seconds,
    pin_changed:publication.upstream_commit!==report.pin,build_plan:Object.keys(publication.targets ?? {}).filter(id=>id.endsWith("-build")),
    timing_comparability:"Historical calibration only; cache state, mode, requests and target dependencies require matching evidence."};
  if (!calibration) missing.add("comparable pre-change publish calibration");
  const actual=Number.isFinite(dispatch)?(ready-dispatch)/1000:null;
  const onRunner=report.duration_runner_seconds && Object.values(report.duration_runner_seconds).reduce((sum,v)=>sum+v,0);
  const classes={};
  for (const cls of ["hunter","warlock"]) {
    const selected=Object.entries(targets).filter(([id])=>id.startsWith(cls+"-"));
    classes[cls]={
      targets:selected.map(([id])=>id),
      measured_on_execution_seconds:selected.reduce((n,[,t])=>n+t.on_execution_seconds,0),
      measured_off_execution_seconds:selected.reduce((n,[,t])=>n+t.measured_off_seconds,0)
    };
  }
  // Supplementary replay must cover the logical workload and identify the
  // deciding evidence for each historically missing branch.
  const recovered=new Set(replay?.recovered_blocks ?? []);
  const workload=new Set(report.targets.map(t=>t.target));
  const planned=new Set([...(replay?.on ?? []),...(replay?.off ?? [])].map(t=>t.target ?? t.id));
  const verified=replay && replay.run===report.run_id && replay.revision===report.revision &&
    replay.pin===report.pin && replay.on?.length && replay.off?.length &&
    [...workload].every(id=>planned.has(id)) && [...missing].every(id=>recovered.has(id));
  const verdict = verified
    ? replayBudget(replay.on,replay.off)
    : {runner:"inconclusive",elapsed:"inconclusive",missing:"policy-off audit and downstream work or decision samples"};
  if (verdict.missing) missing.add(verdict.missing);
  if (!jobs.length || !Number.isFinite(dispatch)) {verdict.elapsed="inconclusive";missing.add("logical publish job intervals");}
  if (verdict.elapsed==="inconclusive") missing.add("counterfactual readiness, queue and handoff bounds for the logical publish");
  // Before the first expanded pass the two logical publishes have executed
  // identical work. Completed DPS jobs and their measured stages supply a
  // conservative lower bound for policy-off runner time. The common elapsed
  // prefix is shared across parallel jobs and is credited only once.
  const builds=[...segments.values()].filter(s=>s.task?.kind==="build" || s.target_id?.endsWith("-build"));
  const first=Math.min(...builds.map(s=>s.alternatives_evidence?.started_ms ?? Infinity));
  let bounds;
  if (builds.length && builds.every(s=>s.alternatives_evidence?.started_ms) && Number.isFinite(dispatch) && first>=dispatch && ready>=first) {
    const ordinary=[...segments.values()].filter(s=>s.segment_finished_ms<=first && s.task && !s.task.kind.startsWith("tank"));
    const floor=ordinary.reduce((sum,s)=>sum+s.targets.reduce((v,t)=>v+t.runner_seconds,0),0);
    bounds={common_elapsed_seconds:(first-dispatch)/1000,additional_elapsed_upper_seconds:(ready-first)/1000,
      policy_off_runner_lower_seconds:floor};
    if (floor>0 && onRunner>=floor) {
      bounds.additional_runner_upper_seconds=onRunner-floor;
      bounds.additional_runner_upper_pct=100*(onRunner-floor)/floor;
      if (bounds.additional_runner_upper_pct<=3) verdict.runner="pass";
    }
    // The final assembly job records the remaining interval. A pre-assembly
    // bound alone cannot certify the elapsed gate.
  }
  return {version:1,logical_run:report.run_id,revision:report.revision,pin:report.pin,
    predecessor:report.published_baseline,cache:{prior:report.prior_cache,relevance_filters:report.relevance_filters},
    settings:{as_of:report.as_of,specs:report.specs,mode:report.mode},calibration,
    targets,classes,bounds,observed_dps_runner_seconds:onRunner,intervals,jobs,dispatch_at:report.dispatch_at,prerequisites_ready_ms:ready,dispatch_to_prerequisites_ready_seconds:actual,
    ...verdict,missing:[...missing]};
}

// Re-evaluate archived evidence after the missing request blocks or dependent
// timings have been recovered. The original publish artifacts stay immutable.
if (process.argv[1] && import.meta.url===pathToFileURL(process.argv[1]).href) {
  const [report,publication,jobs,replay]=process.argv.slice(2).map(path=>JSON.parse(readFileSync(path)));
  if (!report || !publication || !jobs || !replay || !Number.isFinite(replay.publish_ready_ms))
    throw Error("Expected logical run report, calibration run, job intervals and replay evidence with publish_ready_ms");
  console.log(JSON.stringify(alternativesBudget(report,publication,jobs,replay.publish_ready_ms,replay),null,2));
}
