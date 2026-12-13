import assert from "node:assert/strict";
import { cpSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { compareResults } from "./compare-results.mjs";
import { publishedInputs } from "./dps-publish.mjs";
import { resumeContext, selectReport } from "./dps-segment.mjs";

test("an explicit spec selection starts fresh while a matching handoff is pending", () => {
  const request={logical:"new",publish:true,specs:["mage"],explicitSpecs:true};
  const report={run_id:"old",workflow_run:"100",specs:["mage"],publish:true,pending:["mage"],as_of:"2026-12-13T00:00:00Z",continuation:0};
  assert.equal(resumeContext(request,report),request);
  const continuation={...request,previous:"100",logical:"old",as_of:report.as_of};
  assert.equal(resumeContext(continuation,report).as_of,report.as_of);
  for (const mismatch of [{publish:false},{specs:["hunter"]},{as_of:"2026-12-14T00:00:00Z"}]) {
    assert.throws(()=>resumeContext({...continuation,...mismatch},report),/differs/);
  }
  const acceptance={spec:"mage",logical:"new"};
  assert.equal(resumeContext(acceptance,{...report,spec:"mage",publish:false}),acceptance);
});

const fullRequest = { logical: "A", previous: "200", publish: true, specs: ["hunter", "mage"], as_of: "" };
const fullHandoff = {
  run_id: "A", workflow_run: "200", publish: true, specs: ["hunter", "mage"], pending: ["hunter"],
  as_of: "2026-12-13T00:00:00Z", continuation: 1
};
const subsetReport = {
  run_id: "B", workflow_run: "201", publish: true, specs: ["mage"], explicitSpecs: true, pending: [],
  as_of: "2026-12-13T01:00:00Z", continuation: 0
};

test("a full publish continuation resumes its handoff after an interleaved subset publish", () => {
  const report = selectReport(fullRequest, [subsetReport, fullHandoff]);
  const context = resumeContext(fullRequest, report);
  assert.deepEqual(context.pending, ["hunter"]);
  assert.equal(context.publish, true);
  assert.deepEqual(context.specs, ["hunter", "mage"]);
  assert.equal(context.as_of, fullHandoff.as_of);
});

test("a newer handoff for the same logical run supersedes the continuation before selection validation", () => {
  const newer = { ...fullHandoff, workflow_run: "1000", continuation: 2 };
  const report = selectReport(fullRequest, [subsetReport, newer, fullHandoff]);
  assert.equal(report.workflow_run, "1000");
  assert.deepEqual(resumeContext(fullRequest, report).pending, []);
  assert.deepEqual(resumeContext({ ...fullRequest, specs: ["mage"] }, report).pending, []);
});

test("an older handoff for the same logical run cannot supersede the requested handoff", () => {
  const older = { ...fullHandoff, workflow_run: "99", continuation: 0 };
  assert.throws(() => resumeContext(fullRequest, selectReport(fullRequest, [older])), /Missing continuation handoff 200/);
});

test("a continuation with only other logical runs fails with a missing handoff", () => {
  assert.throws(() => selectReport(fullRequest, [subsetReport]), /Missing continuation handoff 200/);
});

test("subset runs require the published settings and retain original list provenance",()=>{
  const published=JSON.parse(readFileSync("site/fixtures/with-tanks/run.json"));
  published.source_runs={hunter:"original-hunter"};
  const specs=["mage"], available=["hunter","mage","warlock"];
  const check=(changes,pin=published.upstream_commit)=>publishedInputs(specs,available,published,pin,changes);
  assert.deepEqual(check(["config/scenarios/mage.json"]),{hunter:"original-hunter",warlock:published.run_id});
  for(const path of ["config/scenarios/hunter.json","config/settings.json","config/fight_profiles.json"])
    assert.throws(()=>check([path]),/full run/);
  assert.throws(()=>check([],"other pin"),/full run/);
  assert.throws(()=>publishedInputs(specs,available,null,"pin",[]),/full run/);
  assert.deepEqual(publishedInputs(available,available,null,"pin",[]),{});
});

test("comparison excludes only current run identity and timing, and checks the archive",t=>{
  const root=mkdtempSync(join(tmpdir(),"compare-bis-"));
  t.after(()=>rmSync(root,{recursive:true,force:true}));
  const [a,b]=["100","200"].map(id=>{
    const dir=join(root,id);
    const manifest={run_id:id,timestamp:id,targets:{mage:{wall_seconds:Number(id),runner_seconds:Number(id),cache_hits:4}}};
    const archive=join(dir,"runs",id);
    mkdirSync(archive,{recursive:true});
    for(const path of [dir,archive]) {
      writeFileSync(join(path,"run.json"),JSON.stringify(manifest));
      writeFileSync(join(path,"dps.json"),'{"dps":20}\n');
    }
    return dir;
  });
  assert.deepEqual(compareResults(a,b),[]);
  const file=join(b,"run.json"), original=readFileSync(file,"utf8");
  writeFileSync(file,original.replace('"cache_hits":4','"cache_hits":5'));
  assert.deepEqual(compareResults(a,b),["run.json"]);
  writeFileSync(file,original+" ");
  assert.deepEqual(compareResults(a,b),["run.json"]);
  writeFileSync(file,original);
  writeFileSync(join(b,"runs","200","dps.json"),'{"dps":21}\n');
  assert.deepEqual(compareResults(a,b),["runs/<current>/dps.json"]);
  cpSync(join(a,"runs","100","dps.json"),join(b,"runs","200","dps.json"));
  rmSync(join(b,"dps.json"));
  assert.deepEqual(compareResults(a,b),["dps.json"]);
});
