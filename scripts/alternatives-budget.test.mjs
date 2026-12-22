import test from "node:test";
import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import {alternativesBudget,archivedReplay,replayBudget} from "./alternatives-budget.mjs";

function publicationFixture() {
  const build="hunter-build", audit="hunter-audit";
  const evidence={started_ms:1000,on_seconds:10,complete:true,dependencies_changed:false,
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

test("a branch-specific audit requires the same parent's measured scheduling decision on both paths",()=>{
  const {report,jobs,publication,ready}=publicationFixture();
  const replay=archivedReplay(report,jobs,ready);
  delete replay.lower_bound;
  replay.off.pop();
  for (const branch of ["on","off"]) {
    const parent=replay[branch][0];
    parent.dps=true;
    parent.decision={reference:"old",screen:{members:["new"],scores:{new:10},depth:1},
      samples:{new:{mean:10,delta:branch==="on"?2:0,margin:1}}};
    parent.timings={old:{targets:[]},new:{targets:["hunter-audit"]}};
  }
  assert.equal(alternativesBudget(report,publication,jobs,ready,replay).elapsed,"pass");
  delete replay.off[0].decision.samples.new;
  assert.match(alternativesBudget(report,publication,jobs,ready,replay).missing.join(" "),/deciding sample block new/);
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
