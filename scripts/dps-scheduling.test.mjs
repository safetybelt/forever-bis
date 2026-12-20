import test from "node:test";
import assert from "node:assert/strict";
import {buildTasks} from "./dps-target.mjs";
test("build scheduling releases each full build longest first, leaving unmeasured builds last",()=>{
  const scenario={spec:"mage",builds:["new","short","long","new2"].map(id=>({id}))};
  const targets={"mage-short-build":{runner_seconds:1},"mage-long-build":{runner_seconds:20}};
  assert.deepEqual(buildTasks(scenario,targets),["long","short","new","new2"].map(build=>({kind:"build",spec:"mage",build})));
});
