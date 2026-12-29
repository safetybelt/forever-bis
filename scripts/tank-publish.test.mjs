import { execFileSync } from "node:child_process";
import assert from "node:assert/strict";
import { cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import { dependencyDigest, nextTankPhase, restoreDependency, scenarios, stagePlan } from "./tank-publish.mjs";
import { completionIdentity, taskID } from "./dps-target.mjs";
import { verifyTankAudit } from "./dps-publish.mjs";

const catalog=scenarios();
const specs=catalog.map(s=>s.spec);
const dps=catalog.filter(s=>s.role==="dps").map(s=>s.spec);
const tanks=catalog.filter(s=>s.role==="tank");
const write=(path,data)=>{
  mkdirSync(dirname(path),{recursive:true});
  writeFileSync(path,JSON.stringify(data));
};
const read=path=>JSON.parse(readFileSync(path));

test("DPS-only completes with tanks pending; tank-only starts from the carried ranking",()=>{
  const report={publish:true,specs:dps,status:"complete"};
  assert.deepEqual(stagePlan(report),{dps,tasks:[]});
  assert.equal(nextTankPhase(report),undefined);
  const subset={...report,specs:[tanks[0].spec]};
  assert.deepEqual(stagePlan(subset),{dps:[],tasks:[]});
  assert.deepEqual(nextTankPhase(subset),{phase:"tank-survival",pending:subset.specs});
});

for (const changedPin of [false,true]) test("all-spec continuation and publish retry "+(changedPin?"with a pin change and review findings":"with clean results"),async t=>{
  const cwd=process.cwd(), env={...process.env};
  const dir=mkdtempSync(join(tmpdir(),"tank-handoff-"));
  t.after(()=>{
    process.chdir(cwd);
    for (const k of Object.keys(process.env)) if (!(k in env)) delete process.env[k];
    Object.assign(process.env,env);
    rmSync(dir,{recursive:true,force:true});
  });
  for (const file of ["config","go.mod"]) cpSync(file,join(dir,file),{recursive:true});
  process.chdir(dir);
  const {finish,dispatch,resumeContext}=await import("./dps-segment.mjs?fixture"+changedPin);
  const {advance,assemble,openResultsPR}=await import("./dps-publish.mjs?fixture"+changedPin);
  const root=".build/acceptance";
  const path=join(root,"run.json");
  Object.assign(process.env,{GITHUB_OUTPUT:join(dir,"output"),GITHUB_STEP_SUMMARY:join(dir,"summary"),GITHUB_RUN_ATTEMPT:"1",DISPATCH_REF:"fixture"});
  let run=100,context={publish:true,logical:"100",revision:"frozen",parallel:true,continuation:0,specs,as_of:"2026-12-21T00:00:00Z",published_baseline:"original-main"};
  let searches=0, now=Date.now();
  t.mock.method(Date,"now",()=>now);
  const comparisonSeconds=changedPin?0.75*dps.length:0;
  const expectedDurations={180:2*dps.length+comparisonSeconds,300:0,420:0};
  const compared=[];
  const nonleader=dps.find(spec=>spec!==read(join(cwd,"site/fixtures/dps-only/tierlist.json")).dps.entries[0].spec);
  function oldBaseline() {
    if (changedPin) write(".build/main/results/run.json",{...read(join(cwd,"site/fixtures/dps-only/run.json")),upstream_commit:"old-pin"});
  }
  context.compare_previous=changedPin;
  oldBaseline();
  const reports=new Map(), artifacts=new Map(), dispatches=[], compositions=[];
  // The Go composers have simulator-backed deterministic fixtures. Substitute their
  // saved list outputs here to exercise the publisher's real arguments and file tree.
  const fixture=join(cwd,"site/fixtures/with-tanks");
  function bis(command,value,...args) {
    const option=key=>args[args.indexOf(key)+1];
    const out=option("-output");
    if (command==="-compose") {
      const type=args.includes("-survival-run")?"tank-threat":args.includes("-dps-run")?"tank-survival":"dps";
      const path=join("specs",value,type+".json");
      now+=250; // Ordinary composition is outside the historical comparison timer.
      if (args.includes("-previous")) {
        now+=750;
        compared.push(value);
        write(join(out,"specs",value,"previous.json"),{runner_seconds:0.75,comparisons:[
          {source:"historical fixture",slots:[],winner:100,check:{name:"previous BiS",subject:"historical fixture",passed:true,numbers:{reference_dps:95}}},
          {source:"second fixture",slots:[],winner:100,skipped:"unavailable item"}
        ]});
      }
      if (type==="tank-threat") assert.ok(existsSync(join(option("-survival-run"),"specs",value,"tank-threat-input.json")));
      if (type==="tank-survival") {
        assert.ok(read(join(option("-dps-run"),"tierlist.json")).dps.entries.length);
        write(join(out,"specs",value,"tank-threat-input.json"),{spec:value,tmi_max:123});
      }
      if (type!=="dps") assert.equal(option("-as-of"),context.as_of);
      mkdirSync(dirname(join(out,path)),{recursive:true});
      const list=read(join(fixture,path));
      if (type==="dps") {
        const profile=read("config/fight_profiles.json").raid;
        list.fight={profile_version:profile.version,duration_seconds:profile.duration_seconds,variation_seconds:profile.variation_seconds};
      }
      write(join(out,path),list);
      compositions.push(type);
    } else if (command==="-assemble") {
      const metadata=read(value);
      const staged=args.at(-1);
      mkdirSync(out,{recursive:true});
      cpSync(join(staged,"specs"),join(out,"specs"),{recursive:true});
      const source=tanks.some(s=>existsSync(join(staged,"specs",s.spec,"tank-threat.json"))) ? fixture : join(cwd,"site/fixtures/dps-only");
      cpSync(join(source,"tierlist.json"),join(out,"tierlist.json"));
      write(join(out,"run.json"),{...read(join(source,"run.json")),...metadata});
      mkdirSync(join(out,"runs",metadata.run_id),{recursive:true});
    } else {
      assert.equal(command,"-tank-survival-floor");
      assert.ok(read(join(value,"tierlist.json")).dps.entries.length);
    }
  }
  const github=(...args)=>{
    if (args[0]==="api" && args.includes("--paginate")) return "[]";
    if (args[0]==="api") return JSON.stringify({created_at:context.as_of});
    if (args[0]==="workflow") {dispatches.push(args);return;}
    assert.equal(args[1],"download");
    const dest=args.at(-1);
    if (args[4]==="run-measurements") write(join(dest,"run.json"),reports.get(args[2]));
    else if (args[4].startsWith("winner-")) {
      mkdirSync(dest,{recursive:true});
      if (args[4].endsWith("-races")) cpSync(artifacts.get(args[4]),dest,{recursive:true});
      else if (args[4].endsWith("-audit")) {
        const spec=args[4].slice("winner-100-".length,-"-audit".length);
        const entries=changedPin && spec===nonleader ? [{build:"canonical",slot:"head",item:{id:7},miss:true}] : [];
        write(join(dest,"audit.json"),{spec,entries});
      }
      else {
        write(join(dest,"result.json"),{id:args[4]});
        const failedTank=changedPin && args[4].endsWith("-tank-survival");
        const checks=[{name:"local optimum",subject:"head",passed:!failedTank,numbers:{gain:failedTank?2:0}}];
        if (changedPin && args[4].endsWith("-build")) checks.push({name:"beat the preset",subject:"canonical",passed:false,numbers:{gain:-2}});
        write(join(dest,"checks.json"),checks);
        writeFileSync(join(dest,"done"),args[4]);
      }
    } else cpSync(artifacts.get(args[4]),dest,{recursive:true});
  };
  function measure(task,status="complete",restored=false) {
    const id=taskID(task),spec=task.spec;
    const folder=join(root,"measurements","measurements-"+id+"-1-"+run);
    const stages=restored?[]:[{target:id,target_stage:id+" / search",runner_seconds:1,wall_seconds:1,sims_run:1,iterations:1,cache_hits:0}];
    searches+=stages.length;
    write(join(folder,"run.json"),{spec,target_id:id,workflow_run:String(run),segment:run,status,stages,
      ...(task.kind==="build" && {singleton_coverage:{reservations:{dungeon:{request:"fixture",status:"dispatch_unknown"}},
        selections:{dungeon:{before:"neither",after:"neither",reason:"dispatch outcome unknown"}}}})});
    if (status==="complete") write(join(folder,"winner.json"),{id,...task,completion:"winner-100-"+id});
    if (task.kind==="build") write(join(root,"measurements","finished-"+spec,"complete"),true);
  }
  function finishRun() {
    Object.assign(process.env,{GITHUB_RUN_ID:String(run),RUN_CONTEXT:JSON.stringify(context)});
    finish(github);
    return read(path);
  }
  function resume() {
    const report=read(path);
    reports.set(String(run),report);
    process.env.NEXT="dispatch";
    dispatch(github);
    assert.ok(dispatches.at(-1).includes("previous="+run));
    context=resumeContext({...context,previous:String(run)},report,context.revision);
    rmSync(join(root,"measurements"),{recursive:true,force:true});
    run++;
  }
  function handoff(next) {
    const stageDir=join(root,"handoff");
    rmSync(stageDir,{recursive:true,force:true});
    rmSync(".build/acceptance/dependency",{recursive:true,force:true});
    advance(dir=>assemble(dir,bis,github));
    const ref=read(path).dependency;
    assert.equal(ref.phase,next);
    const dest=join(dir,ref.name);
    cpSync(stageDir,dest,{recursive:true});
    artifacts.set(ref.name,dest);
    resume();
    const local=join(dir,"restore-"+run);
    restoreDependency(context.dependency,context,local,github);
    assert.equal(dependencyDigest(local),ref.digest);
    return ref;
  }
  function raceStage(phase,interrupt) {
    handoff(phase);
    const tasks=stagePlan(context).tasks;
    const stalled=tasks.at(-1);
    function execute(task,stop=false) {
      rmSync(reportsDir,{recursive:true,force:true});
      mkdirSync(reportsDir,{recursive:true});
      Object.assign(process.env,{TASK:JSON.stringify(task),RUN_CONTEXT:JSON.stringify(context)});
      runTarget((binary,args,options)=>{
        assert.ok(options.env.SIM_CACHE && options.env.SEGMENT_DEADLINE);
        assert.equal(args[0],"-compose");
        if (stop) {
          writeFileSync(join(reportsDir,"calls.jsonl"),JSON.stringify({hit:false,key:"cached-call"}));
          writeFileSync(join(reportsDir,"incomplete"),"segment boundary");
        } else bis(...args);
        return {status:0};
      });
      measure(task,stop?"incomplete":"complete");
      if (!stop) {
        const name="winner-100-"+taskID(task);
        const dest=join(dir,name);
        cpSync(join(reportsDir,"output"),dest,{recursive:true});
        artifacts.set(name,dest);
        const row=join(root,"measurements","measurements-"+taskID(task)+"-1-"+run,"winner.json");
        write(row,{...read(row),completion:readFileSync(join(dest,"done"),"utf8")});
      }
    }
    rmSync(".build/acceptance/dependency",{recursive:true,force:true});
    restoreDependency(context.dependency,context,undefined,github);
    for (const task of tasks) execute(task,interrupt && task===stalled);
    if (interrupt) {
      assert.equal(finishRun().status,"incomplete");
      resume();
      assert.deepEqual(stagePlan(context).tasks,[stalled]);
      execute(stalled);
    }
    assert.equal(finishRun().status,"complete");
  }
  for (const spec of stagePlan(context).dps) {
    measure({spec,build:"canonical",kind:"build"});
    measure({spec,kind:"audit"});
  }
  assert.equal(finishRun().status,"complete");
  const ready=read(path);
  context.specs=dps;
  finishRun();
  assert.equal(readFileSync(process.env.GITHUB_OUTPUT,"utf8").match(/prepare=(true|false)/g).at(-1),"prepare="+changedPin);
  context.specs=specs;
  if (changedPin) {
    advance(dir=>assemble(dir,bis,github));
    assert.deepEqual(compared,dps);
    assert.equal(read(path).status,"complete");
    assert.equal(read(path).handoff_seconds,dps.length);
  }
  // Give the actual assembler a closed serial trace ending at its frozen clock.
  const serial=read(path);
  if (!changedPin) {
    const parts=serial.segments.toSorted((a,b)=>Number(b.winner.kind==="build")-Number(a.winner.kind==="build"));
    const elapsed=1200+parts.length*100;
    let ms=now-elapsed*1000;
    serial.dispatch_at=new Date(ms).toISOString();
    serial.wall_seconds=elapsed;
    serial.job_intervals=[];
    serial.duration_runner_seconds={180:elapsed};
    for (const [i,s] of parts.entries()) {
      const extra=i===0?1200:0, seconds=100+extra, normal="1234".repeat(16), key="abcd".repeat(16);
      const target=serial.targets.find(row=>row.target===s.target_id);
      target.runner_seconds=seconds;
      target.dependencies=i?[parts[i-1].target_id]:[];
      Object.assign(s,{runner:"fixture-lane",attempt:1,task:s.winner,segment_started_ms:ms,
        segment_finished_ms:ms+seconds*1000,targets:[target]});
      const ordinary=Buffer.alloc(8192);
      ordinary[0x1234>>3]|=1<<(0x1234&7);
      s.singleton_ordinary={seconds:100,keys:ordinary.toString("base64")};
      if (s.task.kind==="build") {
        const origin="shared-"+i;
        s.singleton_evidence={started_ms:ms+1,complete:true,dependencies_changed:false,downstream_unchanged:true,
          on_seconds:seconds,on:[[normal,100,false,"100",origin]],off:[[normal,100,"100",origin]]};
        if(extra){
          s.singleton_evidence.on.push([key,extra,false,"100","direct"]);
          s.singleton_calls=[{request:"pair",key,seconds:extra,execution:"direct",iterations:2,hit:false}];
        }
      }
      serial.job_intervals.push({run:s.workflow_run,attempt:1,runner:s.runner,started:new Date(ms).toISOString(),
        completed:new Date(s.segment_finished_ms).toISOString()});
      ms=s.segment_finished_ms;
    }
    serial.job_intervals.push({name:"finish",run:parts.at(-1).workflow_run,attempt:1,runner:"fixture-lane",
      started:new Date(ms).toISOString(),completed:new Date(ms+1).toISOString()},
      {name:"publish",run:parts.at(-1).workflow_run,attempt:1,runner:"fixture-lane",started:new Date(ms+1).toISOString()});
    write(path,serial);
  }
  assemble(undefined,bis,github);
  if (!changedPin) {
    const verdict=read(join(".build/main/results/runs",serial.run_id,"alternatives-budget.json")).singleton;
    assert.deepEqual([verdict.runner,verdict.elapsed,verdict.additional_elapsed_lower_seconds],["miss","miss",1200]);
  }
  const dpsOnly=read(".build/main/results/run.json");
  assert.deepEqual(dpsOnly.duration_runner_seconds,serial.duration_runner_seconds);
  for (const tank of tanks) assert.equal(dpsOnly.specs[tank.spec].status,"pending");
  assert.equal(read(".build/main/results/tierlist.json").tank.status,"pending");
  assert.deepEqual(compared,changedPin?dps:[]);
  compared.length=0;
  rmSync(".build/main",{recursive:true});
  oldBaseline();
  rmSync(join(root,"pull-request.json"));
  write(path,ready);
  advance(()=>{throw Error("missing canonical leader");});
  assert.match(read(path).failed[0],/tank-survival.*missing canonical leader/);
  dispatch(github);
  assert.equal(dispatches.length,0);
  write(path,ready);
  const floor=handoff("tank-survival");
  assert.deepEqual(compared,changedPin?dps:[]);
  const survival=stagePlan(context).tasks;
  assert.equal(survival.length,tanks.reduce((n,s)=>n+s.builds.length,0));
  const {run:runTarget}=await import("./dps-target.mjs?fixture"+changedPin);
  const target=survival[0];
  const reportsDir=join(root,"reports");
  mkdirSync(join(root,"state"),{recursive:true});
  Object.assign(process.env,{TASK:JSON.stringify(target),PUBLISHED_BASELINE:context.published_baseline,
    PUBLISH:"true",AS_OF:context.as_of,SEGMENT_STARTED_MS:String(Date.now())});
  let calls=0;
  function simulate(binary,args) {
    assert.ok(binary.endsWith("bis"));
    const job=JSON.parse(args[1]);
    assert.equal(job.DPSRun,join(".build","acceptance","dependency"));
    assert.deepEqual(job.dependency,floor);
    assert.equal(args.at(-1),context.as_of);
    write(join(reportsDir,"output","result.json"),{build:job.build});
    calls++;
    return {status:0};
  }
  runTarget(simulate);
  runTarget(simulate);
  assert.equal(calls,1);
  writeFileSync(join(reportsDir,"output","done"),"stale dependency");
  runTarget(simulate);
  assert.equal(calls,2);
  for (const task of survival) {assert.deepEqual(task.dependency,floor);measure(task);}
  assert.equal(finishRun().status,"complete");
  raceStage("tank-survival-races",true);
  const ceiling=handoff("tank-threat");
  const threat=stagePlan(context).tasks;
  for (const [i,task] of threat.entries()) measure(task,i===0?"incomplete":"complete");
  assert.equal(finishRun().status,"incomplete");
  resume();
  assert.deepEqual(context.dependency,ceiling);
  for (const change of [{pin:"different"},{published_baseline:""},{dependency:null}]) {
    assert.throws(()=>stagePlan({...context,...change}));
  }
  for (const task of stagePlan(context).tasks) {
    const original=threat.find(t=>taskID(t)===taskID(task));
    assert.equal(completionIdentity(task,context.published_baseline,null),completionIdentity(original,"original-main",null));
    measure(task,"complete",taskID(task)!==taskID(threat[0]));
  }
  assert.equal(finishRun().status,"complete");
  raceStage("tank-threat-races",true);
  const report=read(path);
  assert.equal(report.status,"complete");
  assert.equal(nextTankPhase(report),undefined);
  assert.equal(report.runner_seconds,searches+report.handoff_seconds);
  assert.equal(report.previous_comparison_runner_seconds,comparisonSeconds);
  assert.deepEqual(report.duration_runner_seconds,expectedDurations);
  assert.equal(report.continuation,7);
  assert.equal(dispatches.length,7);
  rmSync(".build/acceptance/dependency",{recursive:true,force:true});
  assert.ok(!existsSync(join(root,"pull-request.json")));
  const main=join(dir,".build/main"), remote=join(dir,"remote.git");
  const git=(...args)=>execFileSync("git",["-C",main,...args],{encoding:"utf8",stdio:"pipe"}).trim();
  mkdirSync(main,{recursive:true});
  execFileSync("git",["init","--bare",remote],{stdio:"pipe"});
  git("init","-b","main");
  git("config","user.email","fixture@example.com");
  git("config","user.name","Fixture");
  git("config","core.hooksPath",join(dir,"no-hooks"));
  git("add",".");
  git("commit","--allow-empty","-m","baseline");
  const base=git("rev-parse","HEAD");
  git("remote","add","origin",remote);
  let pushes=0,opens=0;
  if (changedPin) {
    const incomplete={...report.previous_comparisons};
    delete incomplete[nonleader];
    write(path,{...report,previous_comparisons:incomplete});
    assert.throws(()=>assemble(undefined,bis,github),/Missing or invalid previous-BiS comparisons/);
    assert.deepEqual(compared,dps);
    write(path,report);
  }
  function publish() {
    git("switch","--detach",base);
    assemble(undefined,bis,github);
    openResultsPR(read(join(root,"pull-request.json")),(cmd,...args)=>{
      if (cmd==="push") pushes++;
      return git(cmd,...args);
    },cmd=>{
      if (cmd==="pr") return "[]";
      if (cmd==="api" && ++opens===1) throw Error("PR creation failed");
      return "fixture";
    },()=>{},"fixture");
  }
  assert.throws(publish,/PR creation failed/);
  publish();
  const budget=read(join(main,"results","runs",report.run_id,"alternatives-budget.json"));
  assert.ok(Number.isFinite(budget.publish_ready_ms));
  const singleton=budget.singleton;
  assert.equal(singleton.runner,"inconclusive");
  assert.equal(singleton.elapsed,"inconclusive");
  assert.ok(Object.values(singleton.builds).some(b=>b.reservations===1 && b.unconfirmed_dispatches===1 && !b.executions));
  assert.ok(read(join(root,"pull-request.json")).body.includes("Attributable publish elapsed (15 min limit): "+budget.elapsed+"."));
  assert.equal(pushes,1);
  assert.equal(opens,2);
  const body=read(join(root,"pull-request.json")).body;
  assert.deepEqual(read(join(main,"results/run.json")).duration_runner_seconds,expectedDurations);
  assert.ok(body.includes(`| 3 min canonical search | ${expectedDurations[180].toFixed(2)} |`));
  assert.match(body,/\| protection_warrior .* TPS \|/);
  assert.match(body,/\| mage .* DPS \|/);
  assert.equal(compositions.filter(c=>c==="tank-survival").length,tanks.length);
  assert.equal(compositions.filter(c=>c==="tank-threat").length,tanks.length);
  assert.equal(read(join(root,"pull-request.json")).draft,changedPin);
  assert.deepEqual(compared,changedPin?dps:[]);
  if (changedPin) {
    const archive=join(main,"results","runs",report.run_id);
    assert.equal(read(join(archive,"audit.json")).find(a=>a.spec===nonleader).entries[0].miss,true);
    const failedChecks=readFileSync(join(archive,"failed-checks.md"),"utf8");
    assert.match(failedChecks,/beat the preset/);
    assert.match(failedChecks,/tank-survival .*local optimum/);
    assert.match(body,/historical fixture.*95\.00/);
    assert.match(body,/second fixture.*unavailable item/);
    assert.match(body,/Search audit misses/);
  }
  for (const {spec} of tanks) for (const kind of ["tank-survival","tank-threat"]) {
    const path=join("specs",spec,kind+".json");
    assert.deepEqual(read(join(".build/main/results",path)),read(join(fixture,path)));
  }
  rmSync(join(root,"pull-request.json"));
  // Failed prerequisite and audit never produce a publishable report or dispatch.
  write(join(artifacts.get(ceiling.name),"frozen.json"),{changed:true});
  assert.throws(()=>restoreDependency(ceiling,{...context,phase:"tank-threat"},join(dir,"changed"),github),/Changed dependency/);
  assert.throws(()=>restoreDependency(ceiling,{...context,published_baseline:"new-main"},join(dir,"new-main"),github),/Incompatible/);
  assert.throws(()=>restoreDependency(floor,context,join(dir,"wrong"),github),/Incompatible/);
  assert.throws(()=>verifyTankAudit(taskID(threat[0]),[]),/Missing local optimum/);
  rmSync(join(root,"measurements"),{recursive:true});
  for (const task of stagePlan(context).tasks) measure(task,"failure");
  const failed=finishRun();
  assert.equal(failed.status,"failure");
  assert.deepEqual(failed.failed,context.pending);
  assert.equal(nextTankPhase(failed),undefined);
  dispatch(github);
  assert.equal(dispatches.length,7);
  assert.ok(!existsSync(join(root,"pull-request.json")));
});
