import {readFileSync} from "node:fs";
import {pathToFileURL} from "node:url";

// A path contains executed attempts and dependencies for one selection policy.
// The same request may execute on two runners. Only an identical attempt ID
// is deduplicated. Waiting affects the critical path but consumes no DPS work.
export function pathTotals(jobs, checkTiming) {
  const complete = new Map(), executions = new Map();
  let runner = 0;
  for (const job of jobs) {
    const elapsedOnly=job.elapsed_only_seconds ?? 0;
    if (!Number.isFinite(elapsedOnly) || elapsedOnly<0 || !Array.isArray(job.attempts) ||
        complete.has(job.id) || !Array.isArray(job.dependencies) || !job.dependencies.every(id => complete.has(id)) ||
        !Number.isFinite(job.wait) || job.wait < 0 || !Number.isFinite(job.overhead) || job.overhead < 0)
      return {missing:"dependency or timing for "+job.id};
    let duration = job.overhead;
    for (const attempt of job.attempts) {
      if (!attempt.id || !Number.isFinite(attempt.seconds) || attempt.seconds < 0)
        return {missing:"execution timing for "+(attempt.id || job.id)};
      if (executions.has(attempt.id)) {
        if (executions.get(attempt.id)!==attempt.seconds) return {missing:"conflicting attempt timing for "+attempt.id};
        continue;
      }
      executions.set(attempt.id,attempt.seconds);
      duration += attempt.seconds;
    }
    const start=Math.max(0,...job.dependencies.map(id=>complete.get(id)))+job.wait;
    const finish=start+duration+elapsedOnly;
    const work=job.dps ? duration : 0;
    const missing=checkTiming?.(job,start,finish,work);
    if (missing) return {missing};
    runner+=work;
    complete.set(job.id,finish);
  }
  return {runner,elapsed:Math.max(0,...complete.values())};
}

function bound(low,high,limit) {
  if (!Number.isFinite(low) || !Number.isFinite(high) || low>high) return "inconclusive";
  return high<=limit ? "pass" : low>limit ? "miss" : "inconclusive";
}

function resolveDurations(path,edge) {
  return path.map(job=>({...job,attempts:Array.isArray(job.attempts) ? job.attempts.map(a=>({...a,
    seconds:Array.isArray(a.seconds)?a.seconds[edge]:a.seconds})) : undefined}));
}

export function comparePaths(on,off,sharedRunnerSeconds=0) {
  // Compatible stage rates can establish intervals for a mixed batch. An
  // absent duration on either branch remains a missing premise.
  const untimed=[...on,...off].find(job=>!Array.isArray(job.attempts));
  if (untimed) return {runner:"inconclusive",elapsed:"inconclusive",missing:"execution timings for "+untimed.id};
  const [a,b,c,d]=[pathTotals(resolveDurations(on,0)),pathTotals(resolveDurations(on,1)),
    pathTotals(resolveDurations(off,0)),pathTotals(resolveDurations(off,1))];
  // Previous-BiS comparisons run outside target segments under both policies.
  const offLow=c.runner+sharedRunnerSeconds, offHigh=d.runner+sharedRunnerSeconds;
  const missing=[a,b,c,d].find(p=>p.missing)?.missing || (!(offLow>0) && "policy-off DPS runner denominator");
  if (missing) return {runner:"inconclusive",elapsed:"inconclusive",missing};
  const runner=[a.runner-d.runner,b.runner-c.runner];
  const elapsed=[a.elapsed-d.elapsed,b.elapsed-c.elapsed];
  const pct=[100*runner[0]/offHigh,100*runner[1]/offLow];
  const value=([lo,hi])=>lo===hi ? lo : [lo,hi];
  return {runner:bound(...pct,3),elapsed:bound(...elapsed,900),
    additional_runner_seconds:value(runner),policy_off_runner_seconds:value([offLow,offHigh]),additional_elapsed_seconds:value(elapsed)};
}

// Resolve each dependent job from the saved decision samples for that branch.
// Job timing is keyed by prerequisite identity; a promoted winner cannot
// borrow timing from a different winner's downstream run.
export function replayPath(path) {
  const jobs=[];
  for (const job of path) {
    if (!job.decision) { jobs.push(job); continue; }
    const {reference,screen,samples}=job.decision;
    if (!screen || !Number.isInteger(screen.depth) || screen.depth<1 || !Array.isArray(screen.members) ||
        !screen.members.every(id=>Number.isFinite(screen.scores?.[id])))
      return {missing:"ordered screen samples for "+job.id};
    const candidates=screen.members.toSorted((a,b)=>screen.scores[b]-screen.scores[a]).slice(0,screen.depth);
    let winner=reference;
    for (const id of candidates) {
      const comparison=samples?.[id];
      if (!comparison || ![comparison.mean,comparison.delta,comparison.margin].every(Number.isFinite))
        return {missing:"deciding sample block "+id+" for "+job.id};
      if (comparison.delta>comparison.margin && (winner===reference || comparison.mean>samples[winner].mean))
        winner=id;
    }
    const timing=job.timings?.[winner];
    if (!timing) return {missing:"dependent timing for "+job.id+" with "+winner};
    jobs.push({...job,...timing,selected:timing.targets});
  }
  return {jobs};
}

export function replayBudget(on,off,sharedRunnerSeconds=0) {
  const a=replayPath(on), b=replayPath(off);
  if (a.missing || b.missing) return {runner:"inconclusive",elapsed:"inconclusive",missing:a.missing ?? b.missing};
  return comparePaths(a.jobs,b.jobs,sharedRunnerSeconds);
}

// Recover target prerequisites from the frozen task inputs, child manifests,
// per-spec winner selection, and ordered tank phase joins.
function targetPlan(report) {
  const plan=new Map(report.targets.map(row=>[row.target,{kind:row.kind,spec:row.spec,explicit:Array.isArray(row.dependencies),parents:new Set(row.dependencies ?? [])}]));
  for (const segment of report.segments) {
    const node=plan.get(segment.target_id);
    if (!node) continue;
    const task=segment.task ?? segment.winner ?? {};
    node.kind=task.kind ?? node.kind;
    node.spec=task.spec ?? segment.spec ?? node.spec;
    if (task.input) node.parents.add(task.input);
    for (const child of segment.winner?.required ?? []) plan.get(child)?.parents.add(segment.target_id);
  }
  const phases=["tank-survival","tank-survival-races","tank-threat","tank-threat-races"];
  for (const [id,node] of plan) for (const [parent,prior] of plan) {
    if (parent===id) continue;
    const phase=phases.indexOf(node.kind);
    if ((phase===0 && !phases.includes(prior.kind)) || (phase>0 && phases[phase-1]===prior.kind)) node.parents.add(parent);
    if (prior.spec!==node.spec) continue;
    if ((["race","audit","fixed"].includes(node.kind) && prior.kind==="build") ||
        (node.kind==="fixed" && ["bonus","race"].includes(prior.kind))) node.parents.add(parent);
  }
  return plan;
}

// The same key identifies executions in the archived budget's attempts table.
const executionId=s=>[s.workflow_run,s.attempt,s.segment,s.target_id].join("/");

// A cache lookup has its own duration, even when several lookups refer to
// the same creating execution. Older journals also lack execution IDs.
function journalAttempts(segment) {
  return (segment.alternatives_evidence?.on ?? []).map(([,seconds,hit,,origin],index)=>({
    id:(!hit && origin) || executionId(segment)+"/on/"+index,seconds,...(hit && {hit:true})
  }));
}

function observedCallGap(segment, job, owners) {
  const expected=journalAttempts(segment);
  if (!expected.length) return;
  const supplied=new Map((Array.isArray(job.attempts)?job.attempts:[]).map(a=>[a.id,a]));
  const seen=new Set();
  for (const {id,seconds} of expected) {
    if (seen.has(id)) return "ambiguous observed call "+id+" in "+executionId(segment);
    seen.add(id);
    const attempt=supplied.get(id);
    if (!attempt) return "on path omits observed call "+id+" in "+executionId(segment);
    const duration=attempt.seconds;
    if (!Number.isFinite(seconds) || seconds<0 || !(duration===seconds ||
        Array.isArray(duration) && duration.length===2 && duration[0]===seconds && duration[1]===seconds))
      return "on path disagrees with observed call duration for "+id+" in "+executionId(segment);
    if (owners.get(id)!==job.id || job.dps!==true)
      return "on path misattributes observed DPS call "+id+" in "+executionId(segment);
  }
}

function conditionalChildren(report) {
  const conditional=new Map();
  for (const s of report.segments) {
    const task=s.task ?? s.winner;
    if (!task) continue;
    const children=conditional.get(s.target_id) ?? new Set();
    for (const child of s.winner?.required ?? []) children.add(child);
    conditional.set(s.target_id,children);
    if (["bonus","race"].includes(task.kind) && task.input) {
      if (!conditional.has(task.input)) conditional.set(task.input,new Set());
      conditional.get(task.input).add(s.target_id);
    }
  }
  return conditional;
}

function measuredRunner(segment) {
  if (!Array.isArray(segment.targets)) return NaN;
  return segment.targets.reduce((sum,row)=>row.target===segment.target_id &&
    Number.isFinite(row.runner_seconds) && row.runner_seconds>=0 ? sum+row.runner_seconds : NaN,0);
}

function isDPSSegment(segment) {
  return !(segment.task?.kind ?? segment.winner?.kind ?? "").startsWith("tank-") &&
    !/-tank-(survival|threat)(-races)?$/.test(segment.target_id);
}

// The clocks have millisecond precision. Allow only floating-point noise
// from summing seconds, including separate calls within the same segment.
const sameSeconds=(a,b)=>Number.isFinite(a) && Number.isFinite(b) && Math.abs(a-b)<1e-6;

function hasJobInterval(intervals,s) {
  return intervals.some(j=>String(j.run)===String(s.workflow_run) && j.attempt===s.attempt &&
    j.runner && j.runner===s.runner && Date.parse(j.started)<=s.segment_started_ms &&
    Date.parse(j.completed)+1000>=s.segment_finished_ms);
}

function observedTimingGap(report,jobs,segments,intervals,ready,archivedRunner) {
  const dispatch=Date.parse(report.dispatch_at);
  // Pin-change preparation measures previous-BiS work outside target jobs.
  const comparisonSeconds=report.previous_comparison_runner_seconds ?? 0;
  if (!Number.isFinite(comparisonSeconds) || comparisonSeconds<0) return "invalid archived previous-BiS runner seconds";
  const check=(job,start,finish,runner)=>{
    const s=segments.get(job.id), id=executionId(s);
    if (!hasJobInterval(intervals,s)) return "missing completed runner interval for "+id;
    if (s.segment_finished_ms>ready || !sameSeconds(start,(s.segment_started_ms-dispatch)/1000) ||
        !sameSeconds(finish,(s.segment_finished_ms-dispatch)/1000))
      return "on path disagrees with archived segment interval for "+id;
    if (job.dps!==isDPSSegment(s) || !sameSeconds(runner,job.dps ? measuredRunner(s) : 0))
      return "on path disagrees with archived runner seconds for "+id;
  };
  for (const edge of [0,1]) {
    const totals=pathTotals(resolveDurations(jobs,edge),check);
    if (totals.missing) return totals.missing;
    if (!sameSeconds(totals.runner+comparisonSeconds,archivedRunner)) return "on path disagrees with archived logical DPS runner seconds";
  }
}

function workloadGap(report, replay, intervals, ready, archivedRunner) {
  const plan=targetPlan(report);
  const executions=new Map(report.segments.map(s=>[executionId(s),s]));
  const conditional=conditionalChildren(report);
  const winners=new Map(report.segments.filter(s=>s.winner).map(s=>[s.target_id,s.winner]));
  const oldBonuses=new Map();
  const offOnly=[];
  for (const [parent,winner] of winners) {
    if (!Array.isArray(winner.policy_off_bonus_targets)) continue;
    oldBonuses.set(parent,new Set(winner.policy_off_bonus_targets));
    for (const id of winner.policy_off_bonus_targets) {
      if (!plan.has(id)) offOnly.push({target:id,kind:"bonus",spec:winner.spec,dependencies:[parent]});
    }
  }
  const offPlan=offOnly.length ? targetPlan({...report,targets:[...report.targets,...offOnly]}) : plan;
  const canSchedule=(branch,parent,child)=>{
    if (branch==="off" && oldBonuses.has(parent) && offPlan.get(child)?.kind==="bonus")
      return oldBonuses.get(parent).has(child);
    return (!plan.has(child) || ["race","bonus"].includes(plan.get(child).kind)) && conditional.get(parent)?.has(child);
  };
  const paths = {};
  for (const branch of ["on","off"]) {
    const result = replayPath(replay[branch]);
    if (result.missing) return result.missing;
    paths[branch] = result.jobs;
  }
  const workload = new Set(offPlan.keys());
  for (const path of Object.values(paths)) for (const job of path) workload.add(job.target ?? job.id);
  for (const id of workload) {
    const present = branch => paths[branch].some(j=>(j.target ?? j.id)===id);
    for (const [parent,bonuses] of oldBonuses) {
      if (offPlan.get(id)?.kind==="bonus" && offPlan.get(id).parents.has(parent) && present("off")!==bonuses.has(id))
        return "off path disagrees with saved winner bonus targets for "+id;
    }
    if (present("on") && present("off")) continue;
    const decisionIds = branch => paths[branch].filter(j=>{
      const parent=j.target ?? j.id;
      if (!present(branch) && oldBonuses.has(parent) && offPlan.get(id)?.kind==="bonus" && offPlan.get(id).parents.has(parent)) {
        const eligible=branch==="on" ? winners.get(parent).required : [...oldBonuses.get(parent)];
        return Array.isArray(eligible) && !eligible.includes(id);
      }
      return canSchedule(branch,parent,id) && j.decision && Array.isArray(j.selected) &&
        Object.values(j.timings).some(t=>t.targets?.includes(id)) && j.selected.includes(id)===present(branch);
    }).map(j=>j.target ?? j.id);
    const onDecisions=decisionIds("on"), offDecisions=decisionIds("off");
    if (!onDecisions.some(parent=>offDecisions.includes(parent))) {
      return (present("on")?"off":"on")+" path missing scheduling decision for "+id;
    }
    if (!present("on") && report.targets.some(t=>t.target===id)) return "on path omits observed "+id;
  }
  for (const [target,node] of plan) if (!node.kind && !node.explicit) return "logical prerequisites for "+target;
  const observed=Map.groupBy([...executions.values()],s=>s.target_id);
  let onSegments;
  for (const [branch,jobs] of Object.entries(paths)) {
    const branchPlan=branch==="off"?offPlan:plan;
    const ancestors=new Map();
    const byId=new Map(jobs.map(job=>[job.id,job]));
    const physical=new Map(), segmentsByJob=new Map(), owners=new Map();
    for (const job of jobs) {
      const target=job.target ?? job.id;
      const parts=observed.get(target);
      const segment=executions.get(job.execution ?? job.id) ??
        (branch==="on" && job.execution==null && parts?.length===1 ? parts[0] : undefined);
      if (branch==="on" && !segment) return "on path has no matching observed execution for "+job.id;
      const key=segment ? executionId(segment) : job.execution ?? job.id;
      if (physical.has(key)) return branch+" path duplicates execution "+key;
      physical.set(key,job);
      segmentsByJob.set(job.id,segment);
      if (branch==="on" && Array.isArray(job.attempts)) for (const {id} of job.attempts) {
        owners.set(id,owners.has(id) && owners.get(id)!==job.id ? null : job.id);
      }
    }
    if (branch==="on") for (const key of executions.keys())
      if (!physical.has(key)) return "on path omits observed execution "+key;
    for (const job of jobs) {
      const target=job.target ?? job.id;
      const segment=segmentsByJob.get(job.id);
      if (segment && segment.target_id!==target) return branch+" path mismatched execution for "+job.id;
      if (!segment && jobs.some(other=>other!==job && (other.target ?? other.id)===target))
        return branch+" path missing recorded execution for "+job.id;
      const previous=segment?.resumed_from;
      const prior=previous && executions.get(executionId(previous));
      const priorJob=prior && physical.get(executionId(prior));
      if (previous && (prior?.status!=="incomplete" || prior.target_id!==target ||
          !priorJob || !job.dependencies?.includes(priorJob.id)))
        return branch+" path missing checkpoint handoff for "+job.id;
      const planned=branchPlan.get(target)?.parents ?? new Set();
      const parents=new Set(planned);
      const schedulesTarget=source=>canSchedule(branch,source.target ?? source.id,target) && source.decision &&
        Array.isArray(source.selected) && source.selected.includes(target);
      for (const source of jobs.filter(schedulesTarget)) parents.add(source.target ?? source.id);
      const reached=new Set();
      for (const parent of job.dependencies ?? []) {
        if (!ancestors.has(parent)) return branch+" path missing prerequisite job "+parent+" for "+job.id;
        const source=byId.get(parent);
        const parentTarget=source.target ?? source.id;
        if (parentTarget===target ? source!==priorJob : !planned.has(parentTarget) && !schedulesTarget(source))
          return branch+" path unsupported dependency "+parentTarget+" -> "+target;
        reached.add(parent);
        for (const ancestor of ancestors.get(parent)) reached.add(ancestor);
      }
      ancestors.set(job.id,reached);
      for (const parent of parents) {
        const required=jobs.filter(j=>(j.target ?? j.id)===parent);
        // A measured branch decision may have eliminated this prerequisite.
        if (!required.length && plan.has(parent) && !paths[branch==="on"?"off":"on"].some(j=>(j.target ?? j.id)===parent))
          return branch+" path missing prerequisite target "+parent;
        if ((!required.length && !plan.has(parent)) || required.some(j=>!reached.has(j.id)))
          return branch+" path missing dependency "+parent+" -> "+target;
      }
    }
    if (branch==="on") {
      onSegments=segmentsByJob;
      for (const job of jobs) {
        const missing=observedCallGap(segmentsByJob.get(job.id),job,owners);
        if (missing) return missing;
      }
    }
  }
  return observedTimingGap(report,paths.on,onSegments,intervals,ready,archivedRunner);
}

// Reconstruct a conservative policy-off path using only necessary work.
// Parallel builds may overlap completely. After the first policy decision we
// credit neither queue delay nor unchanged downstream duration without proof.
// A shorter lower-bound path can certify an upper limit, never a miss.
export function archivedReplay(report, jobs, ready) {
  const dispatch=Date.parse(report.dispatch_at);
  const replay={run:report.run_id,pin:report.pin,revision:report.revision,on:[],off:[],lower_bound:true,missing:[]};
  const segments=[...new Map(report.segments.map(s=>[[s.workflow_run,s.attempt,s.segment,s.target_id].join("/"),s])).values()];
  const first=Math.min(...segments.filter(s=>s.task?.kind==="build" || s.target_id?.endsWith("-build"))
    .map(s=>s.alternatives_evidence?.started_ms ?? NaN));
  if (!Number.isFinite(first) || !(dispatch<=first && first<=ready)) replay.missing.push("first policy decision time");
  if (!jobs.length) replay.missing.push("logical publish job intervals");
  let commonRunner=0;
  const jobEnds=new Map();
  for (const {target} of report.targets) {
    const parts=segments.filter(s=>s.target_id===target);
    if (!parts.length) replay.missing.push("segment journal for "+target);
    let required=0, prefixElapsed=0;
    for (const s of parts) {
      if (!hasJobInterval(jobs,s)) replay.missing.push("completed runner interval for "+target+" segment "+s.segment);
      const e=s.alternatives_evidence;
      if (s.task?.kind==="build" || target.endsWith("-build") || e?.version===2 && s.task?.kind==="audit") {
        if (!e?.complete || e.dependencies_changed!==false) {
          replay.missing.push(target+": "+(e?.missing || (e?.dependencies_changed?"old winner dependent timings":"completed old-policy replay")));
          continue;
        }
        // A miss inside this final pass proves the key was absent at its
        // start. Credit it only once even if the off branch reads it again.
        const sharedStart=Number.isFinite(e.cache_ready_by_ms) && s.segment_started_ms<=e.cache_ready_by_ms &&
          e.cache_ready_by_ms<first;
        if (sharedStart) {
          prefixElapsed=Math.max(0,(e.started_ms-first)/1000);
          commonRunner+=e.prefix_seconds ?? 0;
        }
        const cold=new Map(sharedStart ? e.on.filter(([, ,hit])=>!hit).map(([key,,,,origin])=>[key,origin]) : []);
        const credited=new Set();
        for (const [key,seconds,,execution] of e.off) {
          if (!execution || cold.get(key)!==execution || credited.has(key)) continue;

          if (!(Number.isFinite(seconds) && seconds>=0)) replay.missing.push("execution duration for "+key);
          else required+=seconds;
          credited.add(key);
        }
        if (parts.length>1) replay.missing.push("counterfactual continuation boundary for "+target);
      }
      if (s.segment_finished_ms<=first && !s.task?.kind?.startsWith("tank")) {
        commonRunner+=(s.targets ?? []).reduce((n,t)=>n+t.runner_seconds,0);
      }
    }
    replay.off.push({id:target,dependencies:[],wait:prefixElapsed,overhead:0,dps:true,attempts:[{id:target,seconds:required}]});
    for (const s of parts.toSorted((a,b)=>a.segment_started_ms-b.segment_started_ms)) {
      const execution=executionId(s);
      const id=parts.length===1?target:execution;
      jobEnds.set(id,(s.segment_finished_ms-dispatch)/1000);
      const attempts=journalAttempts(s);
      const calls=attempts.reduce((n,a)=>n+a.seconds,0);
      const wall=(s.segment_finished_ms-s.segment_started_ms)/1000;
      const dps=isDPSSegment(s), work=dps ? measuredRunner(s) : wall;
      replay.on.push({id,target,execution,
        dependencies:s.resumed_from?[executionId(s.resumed_from)]:[],wait:(s.segment_started_ms-dispatch)/1000,
        overhead:work-calls,elapsed_only_seconds:wall-work,dps,attempts});
    }
  }
  // The measured on-path waits are relative to dispatch. Convert them to
  // waits after prerequisites. The off-path lower bound credits no such wait.
  const plan=targetPlan(report);

  const ordered=[];
  const visited=new Set();
  while (ordered.length<plan.size) {
    const next=[...plan].find(([id,node])=>!visited.has(id) && [...node.parents].every(p=>visited.has(p)));
    if (!next) { replay.missing.push("unresolved prerequisite in logical target plan"); break; }
    ordered.push(next[0]);
    visited.add(next[0]);
  }
  for (const branch of ["on","off"]) {
    const byTarget=Map.groupBy(replay[branch],j=>j.target ?? j.id);
    for (const job of replay[branch]) {
      for (const parent of plan.get(job.target ?? job.id).parents)
        job.dependencies.push(...(byTarget.get(parent) ?? []).map(j=>j.id));
      if (branch==="on") job.wait-=Math.max(0,...job.dependencies.map(id=>jobEnds.get(id)));
    }
    if (ordered.length===plan.size) replay[branch]=ordered.flatMap(id=>byTarget.get(id) ?? []);
  }
  replay.common_runner=commonRunner;
  replay.common_elapsed=(first-dispatch)/1000;
  return replay;
}

export function alternativesBudget(report, publication, jobs, ready, replay) {
  const targets={}, missing=new Set();
  const segments=new Map(report.segments.map(s=>[executionId(s),s]));
  const logicalRuns=new Set([...segments.values()].map(s=>String(s.workflow_run)));
  const executions=new Set();
  for (const [attempt,segment] of segments) {
    if (segment.task?.kind!=="build" && !segment.target_id?.endsWith("-build") && !(segment.task?.kind==="audit" && segment.alternatives_evidence?.version===2)) continue;
    const id=segment.target_id;
    const target=targets[id] ??= {attempts:[],on_execution_seconds:0,measured_off_seconds:0,ordinary_kept_calls:0,policy_only_calls:0,shared_calls:0};
    const e=segment.alternatives_evidence;
    target.attempts.push({attempt,resumed_from:segment.resumed_from,started_ms:segment.segment_started_ms,finished_ms:segment.segment_finished_ms,
      cache_ready_by_ms:e?.cache_ready_by_ms,predecessor:e?.predecessor,complete:e?.complete,missing:e?.missing});
    if (!e?.complete) missing.add(id+": "+(e?.missing ?? "completed policy-off decision samples"));
    if (!e) continue;
    if (e.dependencies_changed) missing.add(id+": old winner dependent target requests and timings");
    target.on_execution_seconds+=e.on_seconds;
    const onKeys=new Set(e.on.map(([key])=>key)), offKeys=new Set(e.off.map(([key])=>key));
    target.shared_calls+=e.on.filter(([key,,hit])=>!hit && offKeys.has(key)).length;
    if (e.complete) target.policy_only_calls+=e.on.filter(([key,,hit])=>!hit && !offKeys.has(key)).length;
    target.ordinary_kept_calls+=[...offKeys].filter(key=>!onKeys.has(key)).length;
    for (const [key,seconds,created,execution] of e.off) {
      const origin=JSON.stringify([key,execution || created]);
      if (!logicalRuns.has(String(created)) || executions.has(origin)) continue;
      executions.add(origin);
      target.measured_off_seconds+=seconds;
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
  const compatible=replay && replay.run===report.run_id && replay.revision===report.revision &&
    replay.pin===report.pin && replay.on?.length && replay.off?.length;
  for (const reason of replay?.missing ?? []) missing.add(reason);
  const gap=compatible ? workloadGap(report,replay,jobs,ready,onRunner) : "matching logical replay paths";
  const verified=compatible && !gap && [...missing].every(id=>recovered.has(id));
  const verdict = verified && !replay.lower_bound ? replayBudget(replay.on,replay.off,report.previous_comparison_runner_seconds)
    : {runner:"inconclusive",elapsed:"inconclusive"};
  if (gap) missing.add(gap);
  if (verified && replay.lower_bound) {
    const on=pathTotals(replay.on), off=pathTotals(replay.off);
    if (on.missing || off.missing || on.elapsed>actual) missing.add(on.missing || off.missing || "publish-ready time precedes target completion");
    const runnerFloor=replay.common_runner+off.runner+(report.previous_comparison_runner_seconds ?? 0);
    const elapsedFloor=replay.common_elapsed+off.elapsed;
    if (!on.missing && !off.missing && runnerFloor>0 && Number.isFinite(onRunner) && onRunner>=runnerFloor) {
      verdict.policy_off_runner_lower_seconds=runnerFloor;
      verdict.additional_runner_upper_seconds=onRunner-runnerFloor;
      if (100*(onRunner-runnerFloor)<=3*runnerFloor) verdict.runner="pass";
    }
    if (!missing.size && actual>=elapsedFloor && Number.isFinite(elapsedFloor)) {
      verdict.additional_elapsed_upper_seconds=actual-elapsedFloor;
      if (replay.publish_ready && actual-elapsedFloor<=900) verdict.elapsed="pass";
    }
    if (!replay.publish_ready) missing.add("final publish-ready timestamp");
    if (verdict.runner==="inconclusive" || verdict.elapsed==="inconclusive")
      missing.add("tighter policy-off audit, queue or dependent execution bounds");
  }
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
      // Diagnostic prefix bound. A verdict also requires validated workload coverage.
    }
    // The final assembly job records the remaining interval. A pre-assembly
    // bound alone cannot certify the elapsed gate.
  }
  return {version:1,logical_run:report.run_id,revision:report.revision,pin:report.pin,
    previous_comparison_runner_seconds:report.previous_comparison_runner_seconds,
    predecessor:report.published_baseline,cache:{prior:report.prior_cache,relevance_filters:report.relevance_filters},
    settings:{as_of:report.as_of,specs:report.specs,mode:report.mode},calibration,
    targets,classes,bounds,...(replay?.lower_bound && {archived_replay:replay}),observed_dps_runner_seconds:onRunner,intervals,jobs,dispatch_at:report.dispatch_at,prerequisites_ready_ms:ready,dispatch_to_prerequisites_ready_seconds:actual,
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
// Tighten the archive's one-sided bounds only for a closed ordinary replay.
// Compare the ordered off requests to the ordinary on requests. Downstream
// inputs must agree and every credited miss must be exclusive to coverage.
export function singletonTimingBounds(report, jobs, ready, baseline) {
  const parts=report.segments;
  const plan=targetPlan(report);
  const total=baseline.observed_dps_runner_seconds;
  const shared=report.previous_comparison_runner_seconds ?? 0;
  if (!parts.length ||
      parts.length!==plan.size || new Set(parts.map(s=>s.target_id)).size!==parts.length ||
      parts.some(s=>!plan.has(s.target_id) || s.resumed_from || !s.task?.kind || s.status!=="complete")) return {};
  const filters=[];
  let floor=shared, actual=shared;
  for (const part of parts) {
    const evidence=part.singleton_ordinary;
    const work=measuredRunner(part);
    if (!evidence || typeof evidence.keys!=="string" ||
        !Number.isFinite(evidence.seconds) || evidence.seconds<0 || (Number.isFinite(work) && evidence.seconds>work)) return {};
    const filter=Buffer.from(evidence.keys,"base64");
    if (filter.length!==8192) return {};
    filters.push(filter);
    if (isDPSSegment(part)) {floor+=evidence.seconds;actual+=work;}
  }
  let added=0;
  const origins=new Set();
  for (const part of parts) {
    if (part.task?.kind!=="build") continue;
    const e=part.singleton_evidence, calls=part.singleton_calls ?? [];
    if (!e?.complete || e.dependencies_changed!==false || !e.downstream_unchanged ||
        !Array.isArray(e.off) || !Array.isArray(e.on)) return {};
    const candidateKeys=new Set();
    let exclusive=part.singleton_setup_seconds ?? 0;
    if (!Number.isFinite(exclusive) || exclusive<0) return {};
    for (const call of calls) {
      if (!/^[0-9a-f]{64}$/.test(call.key) || !call.execution || !Number.isFinite(call.seconds) || call.seconds<0) return {};
      const bit=parseInt(call.key.slice(0,4),16);
      if (filters.some(f=>f[bit>>3] & (1<<(bit&7)))) return {};
      candidateKeys.add(call.key);
      if (!e.on.some(([key,seconds,hit,,id])=>key===call.key && seconds===call.seconds && hit===call.hit && id===call.execution)) return {};
      if (call.hit || origins.has(call.execution)) continue;
      origins.add(call.execution);
      exclusive+=call.seconds;
    }
    const ordinary=e.on.filter(([key])=>!candidateKeys.has(key));
    if (ordinary.length!==e.off.length ||
        ordinary.some(([key,,,created,execution],i)=>key!==e.off[i][0] || created!==e.off[i][2] || !execution || execution!==e.off[i][3]) ||
        exclusive+part.singleton_ordinary.seconds>measuredRunner(part)+1e-6) return {};
    added+=exclusive;
  }
  const ceiling=total-added;
  const result=Number.isFinite(shared) && shared>=0 && sameSeconds(actual,total) && floor<=ceiling+1e-6 && ceiling>0 ? {policy_off_runner_upper_seconds:ceiling,policy_off_runner_lower_seconds:floor,
    additional_runner_lower_seconds:added,additional_runner_upper_seconds:Math.max(added,total-floor),
    runner:added*100>3*ceiling?"miss":floor>0 && (total-floor)*100<=3*floor?"pass":"inconclusive",
    runner_assumption:"Matched ordinary requests and downstream inputs retain their measured durations. All remaining overhead is credited to the off-path upper bound."} : {};

  // For a fully witnessed serial chain, an exclusive execution occupies the
  // critical path. Never subtract overlapping work or infer a serial chain
  // just from timestamps. Unobserved queue, handoff or tail time leaves this
  // lower bound unavailable; the archive may still prove an elapsed pass.
  const chain=parts.toSorted((a,b)=>a.segment_started_ms-b.segment_started_ms);
  const dispatch=Date.parse(report.dispatch_at);
  const lane=chain[0].runner;
  // The lane is occupied continuously by the dependency chain. Removing a
  // call releases that same capacity earlier for its successor. Other lanes
  // or an idle handoff could hide a release-time constraint.
  const chainJobs=chain.map(s=>jobs.find(j=>hasJobInterval([j],s)));
  if (chainJobs.some(j=>!j)) return result;
  const lastJob=chainJobs.at(-1);
  let end=Date.parse(lastJob.completed);
  const trailing=jobs.filter(j=>!chainJobs.includes(j) && !(Date.parse(j.completed)<=Date.parse(chainJobs[0].started) || Date.parse(j.started)>=ready))
    .toSorted((a,b)=>Date.parse(a.started)-Date.parse(b.started));
  // The workflow explicitly orders finish and publish after the final target.
  // Accept a witnessed, queue-free handoff on the same continuously available lane.
  if (trailing.length && trailing.map(j=>j.name).join("/")!=="finish/publish") return result;
  for(const job of trailing){
    if(job.runner!==lane || String(job.run)!==String(lastJob.run) || job.attempt!==lastJob.attempt ||
        Date.parse(job.started)!==end) return result;
    end=job.name==="publish" && !job.completed ? ready : Date.parse(job.completed);
    if(!Number.isFinite(end) || end<Date.parse(job.started)) return result;
  }
  if (!lane || chainJobs.some(j=>!j || j.runner!==lane) || new Set(chainJobs).size!==chain.length ||
      !Number.isFinite(dispatch) || dispatch>Date.parse(chainJobs[0].started) ||
      ready<chain.at(-1).segment_finished_ms || ready>end ||
      !chain.every((s,i)=>Number.isFinite(s.segment_started_ms) && s.segment_started_ms<=s.segment_finished_ms &&
        (!i || (Date.parse(chainJobs[i-1].completed)===Date.parse(chainJobs[i].started) &&
          plan.get(s.target_id).parents.has(chain[i-1].target_id))))) return result;
  const elapsed=(ready-dispatch)/1000;
  const necessary=chain.reduce((sum,s)=>sum+s.singleton_ordinary.seconds,0);
  if (!Number.isFinite(elapsed) || necessary+added>elapsed+1e-6) return result;
  return {...result,additional_elapsed_lower_seconds:added,additional_elapsed_upper_seconds:elapsed-necessary,
    elapsed:added>900?"miss":elapsed-necessary<=900?"pass":"inconclusive"};
}
