import test from "node:test";
import assert from "node:assert/strict";
import {execFileSync} from "node:child_process";
import {cpSync,mkdtempSync,readFileSync,rmSync} from "node:fs";
import {tmpdir} from "node:os";
import {join,resolve} from "node:path";
import {buildTasks} from "./dps-target.mjs";
test("build scheduling releases each full build longest first, leaving unmeasured builds last",()=>{
  const scenario={spec:"mage",builds:["new","short","long","new2"].map(id=>({id}))};
  const targets={"mage-short-build":{runner_seconds:1},"mage-long-build":{runner_seconds:20}};
  assert.deepEqual(buildTasks(scenario,targets),["long","short","new","new2"].map(build=>({kind:"build",spec:"mage",build})));
});

test("a first publish schedules all builds without a previous run",t=>{
  const dir=mkdtempSync(join(tmpdir(),"first-publish-"));
  t.after(()=>rmSync(dir,{recursive:true,force:true}));
  cpSync("config",join(dir,"config"),{recursive:true});
  const output=join(dir,"outputs");
  execFileSync(process.execPath,[resolve("scripts/dps-target.mjs"),"plan"],{cwd:dir,env:{...process.env,PUBLISH:"true",SPEC:"mage",GITHUB_OUTPUT:output}});
  const scheduled=JSON.parse(readFileSync(output,"utf8").trim().slice("full=".length));
  const {builds}=JSON.parse(readFileSync("config/scenarios/mage.json"));
  assert.deepEqual(scheduled,builds.map(({id})=>({kind:"build",spec:"mage",build:id})));
});
