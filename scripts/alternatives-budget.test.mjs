import test from "node:test";
import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import {publishBudget,resultsPullRequest,singletonBudget} from "./dps-publish.mjs";
import weaponSelector from "../site/weapon-selection.cjs";
import {taskID} from "./dps-target.mjs";
import {alternativesBudget,archivedReplay,replayBudget} from "./alternatives-budget.mjs";

function publicationFixture() {
  const build="hunter-build", audit="hunter-audit";
  const evidence={cache_ready_by_ms:500,started_ms:1000,on_seconds:10,complete:true,dependencies_changed:false,
    on:[["shared",10,false,"42","execution-1"]],off:[["shared",10,"42","execution-1"]]};
  const segments=[build,audit].map((target_id,i)=>({target_id,workflow_run:"42",segment:1,attempt:1,
    runner:"runner-"+i,segment_started_ms:i*12000,segment_finished_ms:(i+1)*12000,
    task:{kind:i?"audit":"build"},targets:[{target:target_id,runner_seconds:i?1:10}],
    ...(!i && {alternatives_evidence:evidence})}));
  const report={segments,run_id:"42",revision:"rev",pin:"pin",dispatch_at:new Date(0).toISOString(),
    targets:segments.flatMap(s=>s.targets),duration_runner_seconds:{300:11}};
  const jobs=segments.map(s=>({run:s.workflow_run,attempt:s.attempt,runner:s.runner,
    started:new Date(s.segment_started_ms).toISOString(),completed:new Date(s.segment_finished_ms).toISOString()}));
  return {report,jobs,ready:25000,publication:{run_id:"41",upstream_commit:"pin"}};
}

// Archive the measured execution window and active DPS work for each segment.
function recordTimings(report,jobs,rows) {
  const totals=new Map();
  rows.forEach(([start,end,runner],i)=>{
    const s=report.segments[i];
    s.segment_started_ms=start*1000;
    s.segment_finished_ms=end*1000;
    s.targets=[{target:s.target_id,runner_seconds:runner}];
    totals.set(s.target_id,(totals.get(s.target_id) ?? 0)+runner);
    jobs[i]={...jobs[i],run:s.workflow_run,runner:s.runner,attempt:s.attempt,
      started:new Date(start*1000).toISOString(),completed:new Date(end*1000).toISOString()};
  });
  report.targets=[...totals].map(([target,runner_seconds])=>({target,runner_seconds}));
  report.duration_runner_seconds={300:rows.reduce((n,row)=>n+row[2],0)};
}

test("a pin-change replay reconciles previous-BiS time outside target segments",()=>{
  const {report,jobs,publication}=publicationFixture();
  recordTimings(report,jobs,[[0,40,40],[40,100,60]]);
  report.previous_comparison_runner_seconds=30;
  report.duration_runner_seconds={300:130};
  const ready=130000;
  const on=archivedReplay(report,jobs,ready).on;
  const replay={run:report.run_id,revision:report.revision,pin:report.pin,on,off:structuredClone(on)};
  const evaluate=()=>alternativesBudget(report,publication,jobs,ready,replay);
  const complete=evaluate();
  assert.equal(complete.observed_dps_runner_seconds,130);
  assert.equal(complete.previous_comparison_runner_seconds,30);
  assert.equal(complete.policy_off_runner_seconds,130);
  assert.equal(complete.additional_runner_seconds,0);
  assert.equal(complete.additional_elapsed_seconds,0);
  assert.equal(complete.runner,"pass");
  assert.equal(complete.elapsed,"pass");
  // The comparison cannot compensate for a target's missing runner work.
  replay.on[1].overhead-=30;
  replay.on[1].elapsed_only_seconds+=30;
  assert.match(evaluate().missing.join(" "),/archived runner seconds.*hunter-audit/);
  replay.on[1]=structuredClone(replay.off[1]);
  report.duration_runner_seconds={300:100};
  assert.match(evaluate().missing.join(" "),/archived logical DPS runner seconds/);
  report.previous_comparison_runner_seconds=-30;
  assert.match(evaluate().missing.join(" "),/invalid archived previous-BiS runner seconds/);
});

test("shared previous-BiS work counts toward the supplementary replay's 3% denominator",()=>{
  const {report,jobs,publication}=publicationFixture();
  recordTimings(report,jobs,[[0,40,40],[40,103.2,63.2]]);
  report.previous_comparison_runner_seconds=30;
  report.duration_runner_seconds={300:133.2};
  const ready=133200;
  const replay=archivedReplay(report,jobs,ready);
  delete replay.lower_bound;
  replay.off=structuredClone(replay.on);
  replay.off[1].overhead=60;
  const result=alternativesBudget(report,publication,jobs,ready,replay);
  assert.equal(result.policy_off_runner_seconds,130);
  assert.ok(Math.abs(result.additional_runner_seconds-3.2)<1e-9);
  assert.equal(result.runner,"pass");
});

test("scheduled publish credits shared previous-BiS work in the policy-off runner floor",()=>{
  const {report,jobs,publication}=publicationFixture();
  recordTimings(report,jobs,[[0,101,100],[101,104.2,3.2]]);
  const evidence=report.segments[0].alternatives_evidence;
  evidence.on_seconds=evidence.on[0][1]=evidence.off[0][1]=100;
  report.previous_comparison_runner_seconds=30;
  report.duration_runner_seconds={300:133.2};
  report.job_intervals=jobs;
  report.wall_seconds=134.2;
  const budget=publishBudget(report,publication,undefined,()=>135000);
  assert.equal(budget.observed_dps_runner_seconds,133.2);
  assert.equal(budget.policy_off_runner_lower_seconds,130);
  assert.ok(Math.abs(budget.additional_runner_upper_seconds-3.2)<1e-9);
  assert.equal(budget.runner,"pass");
});

test("a supplementary audit must reconcile with its observed execution and the DPS runner total",()=>{
  const {report,jobs,publication}=publicationFixture();
  const [build,audit]=report.segments;
  build.segment_finished_ms=audit.segment_started_ms=20000;
  audit.segment_finished_ms=1030000;
  build.targets[0].runner_seconds=20;
  audit.targets[0].runner_seconds=1010;
  report.duration_runner_seconds={300:1030};
  jobs[0].completed=jobs[1].started=new Date(20000).toISOString();
  jobs[1].completed=new Date(1030000).toISOString();
  const replay=archivedReplay(report,jobs,1030000);
  delete replay.lower_bound;
  replay.on[1].dps=true;
  replay.off=structuredClone(replay.on);
  replay.off[1].overhead=20;
  const evaluate=()=>alternativesBudget(report,publication,jobs,1030000,replay);
  const full=evaluate();
  assert.equal(full.additional_runner_seconds,990);
  assert.equal(full.additional_elapsed_seconds,990);
  assert.equal(full.runner,"miss");
  assert.equal(full.elapsed,"miss");
  replay.on[1].overhead=20;
  const shortened=evaluate();
  assert.equal(shortened.runner,"inconclusive");
  assert.equal(shortened.elapsed,"inconclusive");
  assert.match(shortened.missing.join(" "),/hunter-audit/);
  // Preserve the wall interval while undercounting active runner work.
  replay.on[1].elapsed_only_seconds=990;
  assert.match(evaluate().missing.join(" "),/archived runner seconds.*hunter-audit/);
  replay.on[1].elapsed_only_seconds=0;
  replay.on[1].overhead=1010;
  replay.on[1].wait=5;
  assert.match(evaluate().missing.join(" "),/segment interval.*hunter-audit/);
  replay.on[1].wait=0;
  report.duration_runner_seconds={300:1040};
  assert.match(evaluate().missing.join(" "),/archived logical DPS runner seconds/);
});

test("a submitted segment must account for each journaled call at its observed duration",()=>{
  const {report,jobs,publication}=publicationFixture();
  const segment=report.segments[0], target=segment.target_id;
  report.segments=[segment];
  report.targets=segment.targets=[{target,runner_seconds:1010}];
  report.duration_runner_seconds={300:1010};
  segment.segment_finished_ms=1010000;
  jobs[0].completed=new Date(segment.segment_finished_ms).toISOString();
  const evidence=segment.alternatives_evidence;
  Object.assign(evidence,{on_seconds:1010,on:[["shared",20,false,"42","shared-1"],
    ["added",990,false,"42","added-1"]],off:[["shared",20,"42","shared-1"]]});
  const shared={id:"shared-1",seconds:20}, added={id:"added-1",seconds:990};
  const job={id:target,execution:"42/1/1/"+target,dependencies:[],dps:true,wait:0,overhead:0};
  const replay={run:report.run_id,pin:report.pin,revision:report.revision,
    on:[{...job,attempts:[shared,added]}],off:[{...job,attempts:[shared]}]};
  const evaluate=()=>alternativesBudget(report,publication,jobs,1013000,replay);
  const complete=evaluate();
  assert.equal(complete.additional_elapsed_seconds,990);
  assert.equal(complete.additional_runner_seconds,990);
  assert.equal(complete.elapsed,"miss");
  assert.equal(complete.runner,"miss");
  replay.on[0].attempts.pop();
  assert.equal(replayBudget(replay.on,replay.off).additional_elapsed_seconds,0);
  const omitted=evaluate();
  assert.equal(omitted.elapsed,"inconclusive");
  assert.equal(omitted.runner,"inconclusive");
  assert.match(omitted.missing.join(" "),/added-1/);
  replay.on[0].attempts.push({...added,seconds:0});
  assert.equal(evaluate().elapsed,"inconclusive");
  replay.on[0].attempts[1]=added;
  replay.on[0].dps=false;
  assert.equal(evaluate().runner,"inconclusive");
  replay.on[0].dps=true;
  replay.on[0].decision={reference:"winner",screen:{members:[],scores:{},depth:1},samples:{}};
  replay.on[0].timings={winner:{attempts:[shared]}};
  assert.equal(evaluate().elapsed,"inconclusive");
});

test("repeated cache lookups cannot stand in for a timed execution of the same request",()=>{
  const {report,jobs,publication,ready}=publicationFixture();
  const build=report.segments[0];
  build.alternatives_evidence.on.push(["shared",0.2,true,"42","execution-1"],["shared",0.3,true,"42","execution-1"]);
  recordTimings(report,jobs,[[0,12,11],[12,24,1]]);
  const replay=archivedReplay(report,jobs,ready);
  delete replay.lower_bound;
  const attempts=replay.on[0].attempts;
  assert.deepEqual(attempts.map(a=>a.id),["execution-1","42/1/1/hunter-build/on/1","42/1/1/hunter-build/on/2"]);
  const evaluate=()=>alternativesBudget(report,publication,jobs,ready,replay);
  assert.notEqual(evaluate().elapsed,"inconclusive");
  replay.on[1].attempts.push({...attempts[0]});
  assert.match(evaluate().missing.join(" "),/misattributes.*execution-1/);
  replay.on[1].attempts=[];
  attempts.pop();
  assert.match(evaluate().missing.join(" "),/omits observed call.*on\/2/);
});

test("each replay path must account for the build and its audit",()=>{
  const {report,jobs,publication,ready}=publicationFixture();
  const replay=archivedReplay(report,jobs,ready);
  replay.on.pop();
  replay.off.shift();
  const out=alternativesBudget(report,publication,jobs,ready,replay);
  assert.equal(out.runner,"inconclusive");
  assert.equal(out.elapsed,"inconclusive");
  assert.match(out.missing.join(" "),/off path missing scheduling decision for hunter-build/);
});

test("a branch-specific bonus requires its recorded parent and measured scheduling decision",()=>{
  const {report,jobs,publication,ready}=publicationFixture();
  const child="hunter-build-without-bonus";
  report.segments[1].target_id=child;
  report.segments[1].task={kind:"bonus",input:"hunter-build"};
  report.segments[0].winner={required:[child]};
  recordTimings(report,jobs,[[0,12,10],[12,24,1]]);
  const replay=archivedReplay(report,jobs,ready);
  delete replay.lower_bound;
  replay.off.pop();
  for (const branch of ["on","off"]) {
    const parent=replay[branch][0];
    parent.dps=true;
    parent.decision={reference:"old",screen:{members:["new"],scores:{new:10},depth:1},
      samples:{new:{mean:10,delta:branch==="on"?2:0,margin:1}}};
    parent.timings={old:{targets:[]},new:{targets:[child]}};
  }
  assert.equal(alternativesBudget(report,publication,jobs,ready,replay).elapsed,"pass");
  delete replay.off[0].decision.samples.new;
  assert.match(alternativesBudget(report,publication,jobs,ready,replay).missing.join(" "),/deciding sample block new/);
});

test("policy-off winner alone schedules its saved set-bonus target",()=>{
  const {report,jobs,publication}=publicationFixture(), ready=110000;
  const build="hunter-build", child=taskID({kind:"bonus",input:build,bonus:"Old set"});
  report.segments[0].winner={id:build,spec:"hunter",required:[],policy_off_bonus_targets:[child]};
  report.segments[0].alternatives_evidence.dependencies_changed=true;
  recordTimings(report,jobs,[[0,100,100],[100,110,10]]);
  const job=(id,dependencies,seconds)=>({id,dependencies,attempts:[],overhead:seconds,wait:0,dps:true});
  const on=[job(build,[],90),job("hunter-audit",[build],10)];
  on[0].attempts=[{id:"execution-1",seconds:10}];
  const off=[...structuredClone(on),job(child,[build],25)];
  off[0].decision={reference:"base",screen:{members:["old"],scores:{old:2},depth:1},
    samples:{old:{mean:2,delta:2,margin:1}}};
  off[0].timings={old:{targets:[child]}};
  const replay={run:report.run_id,revision:report.revision,pin:report.pin,on,off,
    recovered_blocks:[build+": old winner dependent target requests and timings"]};
  const evaluate=()=>alternativesBudget(report,publication,jobs,ready,replay);
  assert.equal(evaluate().policy_off_runner_seconds,135);
  assert.equal(evaluate().additional_elapsed_seconds,-15);
  assert.equal(evaluate().runner,"pass");
  assert.equal(evaluate().elapsed,"pass");
  delete off[2].attempts;
  assert.equal(evaluate().elapsed,"inconclusive");
  off[2].attempts=[];
  off[2].dependencies=[];
  assert.match(evaluate().missing.join(" "),/missing dependency/);
  off[2].dependencies=[build];
  off.pop();
  assert.match(evaluate().missing.join(" "),/disagrees with saved winner bonus targets/);
  off.push(job(child,[build],25));
  report.segments[0].winner.policy_off_bonus_targets=[];
  assert.equal(evaluate().elapsed,"inconclusive");
});

test("omitting the completed policy-on audit continuation cannot erase a 990-second miss",()=>{
  const {report,jobs,publication}=publicationFixture(), ready=1025000;
  const audit=report.segments[1];
  audit.status="incomplete";
  const parent={workflow_run:"42",attempt:1,segment:1,target_id:audit.target_id};
  report.segments.push({...audit,workflow_run:"43",segment:2,status:"complete",resumed_from:parent,
    segment_started_ms:24000,segment_finished_ms:1024000});
  jobs.push({...jobs[1],run:"43",started:new Date(24000).toISOString(),completed:new Date(1024000).toISOString()});
  recordTimings(report,jobs,[[0,10,10],[10,20,10],[20,1020,1000]]);
  const automatic=archivedReplay(report,jobs,1025000);
  assert.deepEqual(automatic.on.filter(j=>j.target===audit.target_id).map(j=>j.execution),
    ["42/1/1/hunter-audit","43/1/2/hunter-audit"]);
  const build={id:"hunter-build",dependencies:[],wait:0,dps:true,overhead:0,attempts:[{id:"execution-1",seconds:10}]};
  const first={id:"first",target:audit.target_id,execution:"42/1/1/hunter-audit",dependencies:[build.id],
    wait:0,dps:true,overhead:10,attempts:[]};
  const last={...first,id:"final",execution:"43/1/2/hunter-audit",overhead:1000,dependencies:[build.id,"first"]};
  const replay={run:report.run_id,revision:report.revision,pin:report.pin,on:[build,first,last],
    off:[build,{...first,overhead:20}]};
  const evaluate=()=>alternativesBudget(report,publication,jobs,ready,replay);
  assert.equal(evaluate().additional_elapsed_seconds,990);
  assert.equal(evaluate().elapsed,"miss");
  replay.on.pop();
  assert.equal(replayBudget(replay.on,replay.off).additional_elapsed_seconds,-10);
  const omitted=evaluate();
  assert.equal(omitted.elapsed,"inconclusive");
  assert.equal(omitted.runner,"inconclusive");
  assert.ok(omitted.missing.includes("on path omits observed execution "+last.execution));
  delete first.execution;
  assert.equal(evaluate().elapsed,"inconclusive");
});

test("assembly reconstructs a publish-ready elapsed bound and identifies absent runner intervals",()=>{
  const {report,jobs,publication,ready}=publicationFixture();
  const evaluate=intervals=>{
    const replay=archivedReplay(report,intervals,ready);
    replay.publish_ready=true;
    return alternativesBudget(report,publication,intervals,ready,replay);
  };
  const complete=evaluate(jobs);
  assert.equal(complete.elapsed,"pass");
  assert.equal(complete.additional_elapsed_upper_seconds,14);
  const sparse=evaluate(jobs.slice(1));
  assert.equal(sparse.elapsed,"inconclusive");
  assert.match(sparse.missing.join(" "),/completed runner interval for hunter-build/);
});

test("missing build-to-audit edges conceal a 950-second critical path increase",()=>{
  const {report,jobs,publication}=publicationFixture(), ready=1900000;
  recordTimings(report,jobs,[[0,950,950],[950,1900,950]]);
  const replay=archivedReplay(report,jobs,ready);
  delete replay.lower_bound;
  for (const branch of ["on","off"]) for (const job of replay[branch]) {
    job.wait=0;
    job.dps=true;
    job.overhead=job.id==="hunter-build"?940:branch==="on"?950:0;
    job.attempts=job.id==="hunter-build"?[{id:"execution-1",seconds:10}]:[];
    job.dependencies=[];
  }
  const evaluate=()=>alternativesBudget(report,publication,jobs,ready,replay);
  assert.equal(replayBudget(replay.on,replay.off).additional_elapsed_seconds,0);
  assert.match(evaluate().missing.join(" "),/on path missing dependency hunter-build -> hunter-audit/);
  replay.on[1].dependencies=["hunter-build"];
  assert.match(evaluate().missing.join(" "),/off path missing dependency hunter-build -> hunter-audit/);
  replay.off[1].dependencies=["hunter-build"];
  assert.equal(evaluate().additional_elapsed_seconds,950);
  assert.equal(evaluate().elapsed,"miss");
});

test("an unsupported dependency between parallel builds cannot inflate the policy-off baseline",()=>{
  const {report,jobs,publication}=publicationFixture(), ready=2000000;
  const first="hunter-build", second="hunter-second-build";
  report.targets[1]={target:second};
  report.segments[1]={...structuredClone(report.segments[0]),target_id:second};
  report.segments[1].alternatives_evidence.on[0][4]="execution-2";
  report.segments[1].alternatives_evidence.off[0][3]="execution-2";
  recordTimings(report,jobs,[[0,2000,2000],[0,1000,1000]]);
  const replay={run:report.run_id,revision:report.revision,pin:report.pin};
  for (const branch of ["on","off"]) {
    replay[branch]=[first,second].map(target=>({target,id:target+"-job",dependencies:[],wait:0,dps:true,
      overhead:branch==="on" && target===first ? 1990 : 990,
      attempts:[{id:target===first?"execution-1":"execution-2",seconds:10}]}));
  }
  const evaluate=()=>alternativesBudget(report,publication,jobs,ready,replay);
  assert.equal(evaluate().additional_elapsed_seconds,1000);
  assert.equal(evaluate().elapsed,"miss");
  for (const branch of ["off","on"]) {
    const [parent,child]=replay[branch];
    child.dependencies=[parent.id];
    if (branch==="off") assert.equal(replayBudget(replay.on,replay.off).additional_elapsed_seconds,0);
    parent.selected=[second];
    const invalid=evaluate();
    assert.equal(invalid.elapsed,"inconclusive");
    assert.ok(invalid.missing.includes(branch+" path unsupported dependency "+first+" -> "+second));
    delete parent.selected;
    child.dependencies=[];
  }
  const [parent,child]=replay.off;
  child.dependencies=[parent.id];
  parent.decision={reference:"old",screen:{members:["new"],scores:{new:10},depth:1},
    samples:{new:{mean:10,delta:0,margin:1}}};
  parent.timings={old:{targets:[]},new:{targets:[second]}};
  assert.equal(evaluate().elapsed,"inconclusive");
  parent.decision.samples.new.delta=2;
  assert.equal(replayBudget(replay.on,replay.off).additional_elapsed_seconds,0);
  const promoted=evaluate();
  assert.equal(promoted.elapsed,"inconclusive");
  assert.ok(promoted.missing.includes("off path unsupported dependency "+first+" -> "+second));
  replay.off.pop();
  assert.match(evaluate().missing.join(" "),/missing scheduling decision/);
});

test("two sequential executions require the exact archived checkpoint handoff",()=>{
  const {report,jobs,publication,ready}=publicationFixture();
  const target="hunter-one-build";
  const producer={workflow_run:"42",attempt:1,segment:1,target_id:target};
  const resumed={...structuredClone(report.segments[0]),...producer,workflow_run:"43",segment:2,resumed_from:producer};
  resumed.alternatives_evidence.on=[["other",10,false,"43","execution-2"]];
  resumed.alternatives_evidence.off=[["other",10,"43","execution-2"]];
  report.segments=[{...report.segments[0],...producer,status:"incomplete"},resumed];
  recordTimings(report,jobs,[[0,10,10],[10,20,10]]);
  const path=()=>[
    {id:"first",execution:"42/1/1/"+target,target,dependencies:[],wait:0,dps:true,overhead:0,attempts:[{id:"execution-1",seconds:10}]},
    {id:"resume",execution:"43/1/2/"+target,target,dependencies:["first"],wait:0,dps:true,overhead:0,attempts:[{id:"execution-2",seconds:10}]}
  ];
  const replay={run:report.run_id,pin:report.pin,revision:report.revision,on:path(),off:path()};
  const result=()=>alternativesBudget(report,publication,jobs,ready,replay);
  assert.equal(result().policy_off_runner_seconds,20);
  assert.equal(result().additional_elapsed_seconds,0);
  assert.equal(result().elapsed,"pass");
  assert.equal(result().runner,"pass");
  replay.off[1].dependencies=[];
  assert.match(result().missing.join(" "),/off path missing checkpoint handoff/);
  replay.off[1].dependencies=["first"];
  resumed.resumed_from={...producer,attempt:2};
  assert.equal(result().elapsed,"inconclusive");
  delete resumed.resumed_from;
  assert.match(result().missing.join(" "),/unsupported dependency/);
});

test("a parallel segment starting before divergence cannot credit a later cache restore",()=>{
  const {report,jobs,publication}=publicationFixture();
  const other=structuredClone(report.segments[0]);
  other.target_id="hunter-second-build";
  other.alternatives_evidence.started_ms=2000;
  other.alternatives_evidence.on_seconds=950;
  other.alternatives_evidence.on=[["other",950,false,"42","execution-2"]];
  other.alternatives_evidence.off=[["other",950,"42","execution-2"]];
  report.duration_runner_seconds={300:961};
  other.segment_finished_ms=960000;
  other.runner="runner-2";
  report.segments.push(other);
  report.targets.push({target:other.target_id});
  report.segments[1].segment_started_ms=960000;
  report.segments[1].segment_finished_ms=961000;
  jobs[1].completed=new Date(961000).toISOString();
  jobs.push({...jobs[0],runner:other.runner,completed:new Date(960000).toISOString()});
  recordTimings(report,jobs,[[0,12,10],[960,961,1],[0,960,950]]);
  const evaluate=()=>publishBudget({...report,job_intervals:jobs,wall_seconds:961},publication,null,()=>962000);
  assert.equal(evaluate().elapsed,"pass");
  assert.equal(evaluate().runner,"pass");
  for (const restored of [1500,undefined]) {
    other.alternatives_evidence.cache_ready_by_ms=restored;
    const verdict=evaluate();
    assert.equal(verdict.elapsed,"inconclusive");
    assert.equal(verdict.additional_elapsed_upper_seconds,951);
    assert.equal(verdict.runner,"inconclusive");
  }
});

test("the frozen publish-ready record supplies the evidence link, bound, and PR verdict on retry",()=>{
  const {report,jobs,publication,ready}=publicationFixture();
  Object.assign(report,{job_intervals:jobs,wall_seconds:24});
  const saved=JSON.parse(JSON.stringify(publishBudget(report,publication,null,()=>ready)));
  assert.equal(saved.publish_ready_ms,25000);
  assert.equal(saved.prerequisites_ready_ms,24000);
  assert.equal(saved.additional_elapsed_upper_seconds,14);
  assert.equal(saved.elapsed,"pass");
  assert.ok(!saved.missing.includes("final publish-ready timestamp"));
  assert.deepEqual(JSON.parse(JSON.stringify(publishBudget(report,publication,saved,()=>999999))),saved);
  const pr=resultsPullRequest({run_id:"42",specs:{},wall_seconds:24,runner_seconds:11},
    {...report,alternatives_budget:saved},{},[],[],{},"owner/repo");
  assert.ok(pr.body.includes("Attributable publish elapsed (15 min limit): pass."));
  assert.ok(pr.body.includes("alternatives-budget.json"));
});

test("continuations share one cached execution while an actual retry incurs its own cost",()=>{
  const {report,jobs,publication,ready}=publicationFixture();
  const build=report.segments[0];
  report.segments.push({...build,segment:2});
  const evaluate=()=>alternativesBudget(report,publication,jobs,ready).targets["hunter-build"].measured_off_seconds;
  assert.equal(evaluate(),10);
  report.segments.push({...build,attempt:2,alternatives_evidence:{...build.alternatives_evidence,
    off:[["shared",8,"42","execution-2"]]}});
  assert.equal(evaluate(),18);
});

test("mixed-batch promotion changes dependent work and preserves independent overlap",()=>{
  const {on,off}=JSON.parse(readFileSync(new URL("../search/testdata/alternatives-budget.json",import.meta.url)));
  // The same attempt observed twice through a continuation counts once.
  on[0].attempts.push({...on[0].attempts[0]});
  assert.deepEqual(replayBudget(on,off),{runner:"miss",elapsed:"pass",additional_runner_seconds:23,
    policy_off_runner_seconds:316,additional_elapsed_seconds:9});
  const uncertain=structuredClone(on);
  uncertain[1].timings.added.attempts[0].seconds=[51,70];
  assert.equal(replayBudget(uncertain,off).runner,"inconclusive");
  const sparse=structuredClone(off);
  delete sparse[1].decision.samples.ordinary;
  assert.match(replayBudget(on,sparse).missing,/deciding sample block ordinary/);
  delete off[1].timings.winner;
  const result=replayBudget(on,off);
  assert.equal(result.runner,"inconclusive");
  assert.equal(result.elapsed,"inconclusive");
  assert.match(result.missing,/dependent timing/);
});

test("an ordinary publish with a missing old block records the target and keeps rollout pending",()=>{
  const segment={workflow_run:"42",attempt:1,segment:1,target_id:"warlock-demo-build",
    alternatives_evidence:{started_ms:1000,on_seconds:13,complete:false,missing:"missing policy-off bulk sample block abc",
      on:[["shared",10,false,"42"],["mixed",3,false,"42"]],off:[["shared",10,"42"]]}};
  const report={run_id:"42",dispatch_at:new Date(0).toISOString(),revision:"rev",pin:"pin",segments:[segment,segment],
    targets:[{target:"warlock-demo-build"}],duration_runner_seconds:{300:100}};
  const out=alternativesBudget(report,{run_id:"41",upstream_commit:"old"},[],2000);
  assert.equal(out.runner,"inconclusive");
  assert.equal(out.elapsed,"inconclusive");
  assert.equal(out.classes.warlock.measured_on_execution_seconds,13);
  assert.equal(out.targets["warlock-demo-build"].shared_calls,1);
  assert.ok(out.missing.some(m=>m.includes("block abc")));
});

test("singleton evidence accounts shared executions and scores each nightly budget independently",()=>{
  const {report,jobs,publication}=publicationFixture();
  recordTimings(report,jobs,[[0,101,100],[101,104.2,3.2]]);
  report.previous_comparison_runner_seconds=30;
  report.duration_runner_seconds={300:133.2};
  report.job_intervals=jobs;
  const segment=report.segments[0];
  const e=segment.singleton_evidence=structuredClone(segment.alternatives_evidence);
  e.on_seconds=e.on[0][1]=e.off[0][1]=100;
  segment.singleton_coverage={reservations:{Alliance:{request:"pair"}},selections:{
    Alliance:{before:"neither",after:"measured pair",change:"first complete setup"},
    Horde:{before:"two-hander only",after:"measured pair",change:"additional weapon style",reused_request:"pair"},
    unavailable:{before:"neither",after:"neither",reason:"empty hand shortlist"}}};
  const call={execution:"block",request:"pair",iterations:50,seconds:1};
  segment.singleton_calls=[call,{...call,hit:true,iterations:0}];
  const budget=singletonBudget(report,publication,1500000);
  assert.equal(budget.runner,"pass");
  assert.equal(budget.elapsed,"inconclusive");
  const build=budget.builds[segment.target_id];
  assert.deepEqual([build.gaps_before,build.gaps_after,build.first_setups,build.additional_styles,
    build.reservations,build.reused_selections,build.cache_hits,build.executions,build.iterations],[3,1,1,1,1,1,1,1,50]);
  e.complete=false;
  e.missing="missing exact decision sample";
  const unknown=singletonBudget(report,publication,1500000);
  assert.equal(unknown.runner,"inconclusive");
  assert.ok(unknown.missing.some(reason=>reason.includes(e.missing)));
});

test("Dungeon and Dungeon + Crafted select the shared Fury request for either faction",()=>{
  const fixture=JSON.parse(readFileSync(new URL("../search/testdata/singleton-51906698361.json",import.meta.url)))["dps_warrior-fury-build"];
  const hands=[["main_hand",11684],["off_hand",10847]].map(([hand,id])=>fixture.rows.find(r=>r[hand].id===id)[hand]);
  const [mh,oh]=hands.map(h=>h.id+"/"+h.suffix);
  const record={mh,oh,combination:mh+"+"+oh,rank:0,preference:0,proof:"fixture",routes:hands.map(h=>h.sources.map(s=>({
    category:s.category,sides:["Alliance","Horde"].filter(side=>!s.side || side===s.side)})))};
  for (const side of ["Alliance","Horde"]) for (const sources of [["dungeon"],["dungeon","crafted"]]) {
    const result=weaponSelector.selectWeaponSetups([record],side,s=>sources.includes(s),5,"all",{});
    assert.equal(result.qualifying,1);
    assert.equal(result.groups[0].rep.record.combination,"11684/0+10847/0");
  }
});

test("publication evaluates witnessed singleton runner and serial elapsed bounds independently",()=>{
  for(const [seconds,runner,elapsed] of [[1200,"miss","miss"],[20,"miss","pass"],[2,"pass","pass"]]){
    const {report,jobs,publication}=publicationFixture();
    recordTimings(report,jobs,[[0,100+seconds,100+seconds],[100+seconds,200+seconds,100]]);
    for(let i=0;i<jobs.length;i++) jobs[i].runner=report.segments[i].runner="same-lane";
    report.wall_seconds=200+seconds;
    report.job_intervals=jobs;
    const [build,audit]=report.segments,key="abcd".repeat(16),shared="1234".repeat(16);
    const ordinary=Buffer.alloc(8192);
    ordinary[0x1234>>3]|=1<<(0x1234&7);
    for(const part of [build,audit]){
      part.status="complete";
      part.task.spec="hunter";
      part.singleton_ordinary={seconds:100,keys:ordinary.toString("base64")};
    }
    build.singleton_evidence={...build.alternatives_evidence,downstream_unchanged:true,on_seconds:100+seconds,
      on:[[shared,100,false,"42","normal"],[key,seconds,false,"42","new"]],off:[[shared,100,"42","normal"]]};
    build.singleton_calls=[{request:"pair",execution:"new",key,seconds,iterations:19,hit:false}];
    const read=()=>publishBudget(report,publication,undefined,()=>report.wall_seconds*1000).singleton;
    assert.deepEqual([read().runner,read().elapsed],[runner,elapsed]);
    assert.equal(read().additional_elapsed_lower_seconds,seconds);
    const totals=report.duration_runner_seconds;
    delete report.duration_runner_seconds;
    assert.equal(read().runner,"inconclusive");
    assert.equal(read().elapsed,elapsed);
    report.duration_runner_seconds=totals;
    report.job_intervals=[];
    assert.equal(read().runner,runner);
    if(seconds===1200)assert.equal(read().elapsed,"inconclusive");
  }
});
