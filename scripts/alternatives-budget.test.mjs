import test from "node:test";
import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import {alternativesBudget,replayBudget} from "./alternatives-budget.mjs";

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
