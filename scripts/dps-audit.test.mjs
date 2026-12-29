import assert from "node:assert/strict";
import test from "node:test";
import {execFileSync} from "node:child_process";
import {copyFileSync,cpSync,existsSync,mkdirSync,mkdtempSync,readdirSync,readFileSync,rmSync,writeFileSync} from "node:fs";
import {tmpdir} from "node:os";
import {join} from "node:path";
import {fileURLToPath} from "node:url";
import {carriedAudits,findingCounts,auditSummary,resultsPullRequest,saveAudits,targetChecks} from "./dps-publish.mjs";
import {taskID} from "./dps-target.mjs";

test("audit misses lead the draft results PR and replay differences include both weapon rows",()=>{
  const row={item:{id:1,enchant:2},paired_with:{id:3,enchant:4},change:{dps_pct:1,tie_with_bis:false}};
  const audit={spec:"warrior",entries:[{build:"arms",slot:"main",miss:true,left_pool:true,item:row.item}],weapon_replay:{runner_seconds:8,differences:[
    {slot:"main",group:"all",rank:1,old:row,promotion:true},{slot:"off",group:"faction/Horde",rank:1,new:row}]}};
  const pr=resultsPullRequest({run_id:"1",specs:{},wall_seconds:1,runner_seconds:1},{segments:[]},{},[],[],{},"owner/repo",{},[audit]);
  assert.equal(pr.draft,true);
  assert.match(pr.body,/^## Search audit misses/);
  assert.match(pr.body,/left_pool/);
  assert.match(pr.body,/Beats new BiS.*1\/0\/2 \+ 3\/0\/4/);
  assert.match(pr.body,/off \/ faction\/Horde/);
  const clean=resultsPullRequest({run_id:"1",specs:{}},{segments:[]},{},[],[],{},"owner/repo",{},
    [{entries:[],weapon_replay:{differences:[],runner_seconds:4}}]);
  assert.match(clean.body,/Arms weapon replay agreed on every row \(4.0 extra runner seconds\)\./);
  assert.equal(clean.draft,false);
});

test("the complete results description puts build misses first and links the saved audit and replay",t=>{
  const run_id="50626419220";
  const run={run_id,specs:{},wall_seconds:10,runner_seconds:20};
  const report={run_id,segments:[],workflow_run:"50698713944",continuation:2};
  const entries=Array.from({length:428},(_,id)=>({
    build:"arms",slot:"ItemSlotMainHand",item:{id,enchant:42},miss:true,left_pool:true,
    original:{dps:{Mean:1016.4837194931303}},optimized:{dps:{Mean:1016.4837194931303}}
  }));
  const differences=Array.from({length:61},(_,i)=>({
    rank:i+1,slot:"main",group:"all",promotion:false,
    old:{item:{id:100+i,enchant:42},change:{dps_pct:-2}},
    new:{item:{id:200+i,enchant:42},change:{dps_pct:-1}}
  }));
  const audits=[
    {spec:"dps_warrior",entries:[...entries,{build:"fury-two-handed",slot:"BiS",miss:true}],
      weapon_replay:{differences,runner_seconds:12}},
    {spec:"mage",entries:[{build:"fire",slot:"BiS",miss:false},{build:"frost",slot:"BiS",miss:true}]}
  ];
  const generate=checks=>resultsPullRequest(run,report,{},[],checks,{},"owner/repo",{},audits);
  const pr=generate([]);
  assert.equal(pr.draft,true);
  assert.ok(pr.body.length<=65_536);
  assert.match(pr.body,/^## Search audit misses \(430\).*2 BiS misses and 428 alternative-row misses.*fury-two-handed \/ BiS.*frost \/ BiS.*ItemSlotMainHand/s);
  assert.match(pr.body,/Showing 5 of 428 alternative-row misses/);
  assert.match(pr.body,/61 row differences, 0 promotions/);
  const directory=mkdtempSync(join(tmpdir(),"publish-audit-"));
  t.after(()=>rmSync(directory,{recursive:true,force:true}));
  const runURL=`https://github.com/owner/repo/blob/results/${run_id}/results/runs/${run_id}`;
  const replayLink=`[Arms weapon replay](${runURL}/arms-weapon-replay.json)`;
  const replayPath=join(directory,"arms-weapon-replay.json");
  const noReplay=[audits[1]];
  saveAudits(directory,noReplay);
  assert.equal(existsSync(replayPath),false);
  assert.doesNotMatch(auditSummary(noReplay,runURL).body.join("\n"),/Arms weapon replay/);

  saveAudits(directory,audits);
  assert.ok(pr.body.includes(`[Full search audit](${runURL}/audit.json)`));
  assert.ok(pr.body.includes(replayLink));
  const savedAudits=JSON.parse(readFileSync(join(directory,"audit.json")));
  assert.deepEqual(savedAudits,audits);
  const historical=auditSummary(savedAudits,runURL).body.join("\n");
  assert.match(historical,/61 row differences, 0 promotions above new BiS/);
  assert.ok(historical.includes(replayLink));
  assert.deepEqual(JSON.parse(readFileSync(replayPath)),audits[0].weapon_replay);

  // Independently grow a non-audit section past GitHub's complete-body limit.
  const overflow=generate([{name:"preset",id:"mage",skipped:"x".repeat(65_536),passed:true}]);
  assert.ok(overflow.body.length<=65_536);
  assert.ok(overflow.fullBody.length>65_536);
  assert.ok(overflow.body.endsWith(`/results/runs/${run_id}/publish-summary.md)`));
  assert.ok(overflow.body.includes(replayLink));
  assert.match(overflow.fullBody,/Workflow run 50698713944/);
});

test("assembly accepts a challenger whose only check is a skipped preset", t=>{
  const dir=mkdtempSync(join(tmpdir(),"race-checks-"));
  t.after(()=>rmSync(dir,{recursive:true,force:true}));
  const id="mage-frost-race-9";
  writeFileSync(join(dir,"checks.json"),JSON.stringify([{name:"beat the preset",subject:"frost",numbers:null,passed:true,skipped:"missing preset gear"}]));
  const checks=targetChecks(dir,id);
  const pr=resultsPullRequest({run_id:"1",specs:{},wall_seconds:1,runner_seconds:1},{segments:[]},{},[],checks,{},"owner/repo",{});
  assert.match(pr.body,/mage-frost-race-9.*beat the preset skipped: missing preset gear/);
  assert.equal(pr.draft,false);
});

test("a publish schedules the recurring audit, requires its completion and runs it without a replay",t=>{
  const workflow=readFileSync(".github/workflows/dps-fast-spec.yml","utf8").replaceAll("\r\n","\n");
  const auditJob=workflow.split("  search-audit:\n")[1].split(/\n  [\w-]+:/)[0];
  assert.match(auditJob,/fromJSON\(inputs.context\).publish && needs.winner.outputs.ready == 'true'/);
  const taskFormat=auditJob.match(/task: .*format\('([^']+)', inputs.spec\)/)[1];
  const task=JSON.parse(taskFormat.replace("{0}","dps_warrior").replace("{{","{").replace("}}","}"));
  const finished=workflow.split("  finished:\n")[1];
  assert.match(finished,/needs: \[[^\]]*search-audit/);
  assert.ok(finished.includes("(!fromJSON(inputs.context).publish || needs.search-audit.outputs.done == 'true')"));
  const dir=mkdtempSync(join(tmpdir(),"audit-baseline-"));
  t.after(()=>rmSync(dir,{recursive:true,force:true}));
  const put=(name,data)=>{
    const path=join(dir,name);
    mkdirSync(join(path,".."),{recursive:true});
    writeFileSync(path,JSON.stringify(data));
  };
  put("config/scenarios/dps_warrior.json",{builds:[{id:"arms"}]});
  cpSync("config/settings.json",join(dir,"config/settings.json"));
  put("results/specs/dps_warrior/dps.json",{build:"stale"});
  const root=join(dir,".build/acceptance");
  for (const path of ["winners","reports/output","state"]) mkdirSync(join(root,path),{recursive:true});
  const target=new URL("./dps-target.mjs",import.meta.url).href;
  const fixture='import {run} from '+JSON.stringify(target)+'; import {existsSync,readFileSync} from "node:fs"; run((_,args)=>{const path=".build/acceptance/reports/input/previous.json"; console.log(JSON.stringify({args,previous:existsSync(path)?JSON.parse(readFileSync(path)):null}));return {status:0}})';
  for (const replayed of [undefined,true,false]) {
    if (replayed !== undefined) {
      put(".build/main/results/specs/dps_warrior/dps.json",{build:"published"});
      for (const [base,hasReplay] of [["results",!replayed],[".build/main/results",replayed]]) {
        put(base+"/runs/123/audit.json",[{weapon_replay:hasReplay?{}:null}]);
      }
    }
    rmSync(join(root,"reports/output/done"),{force:true});
    const result=JSON.parse(execFileSync(process.execPath,["--input-type=module","-e",fixture],{cwd:dir,env:{
      ...process.env, PUBLISH:"true", MINUTES:"15", SEGMENT_STARTED_MS:String(Date.now()),
      GITHUB_OUTPUT:join(dir,"outputs"),TASK:JSON.stringify(task)
    }}));
    assert.equal(result.previous?.build,replayed===undefined?undefined:"published");
    assert.equal(result.args[0],"-target");
    assert.deepEqual(JSON.parse(result.args[1]),{kind:"audit",spec:"dps_warrior",build:"arms"});
    assert.equal(result.args.includes("-replay-arms-weapons"),false);
  }
});

test("a spec with no matching historical builds contributes zero misses to the results PR",()=>{
  for (const entries of [[],null]) {
    const audits=[{spec:"mage",entries}];
    assert.equal(auditSummary(audits).misses,0);
    const pr=resultsPullRequest({run_id:"1",specs:{},wall_seconds:1,runner_seconds:1},{segments:[]},{},[],[],{},"owner/repo",{},audits);
    assert.equal(pr.draft,false);
  }
});

test("scheduled spec-only checkout materializes the sidecar for the spec's frozen source run",async t=>{
  const {buildPrior}=await import("./dps-segment.mjs");
  const dir=mkdtempSync(join(tmpdir(),"frozen-publication-"));
  t.after(()=>rmSync(dir,{recursive:true,force:true}));
  const git=(...args)=>execFileSync("git",args,{cwd:dir});
  git("init","--quiet");
  for (const [path,data] of [
    ["run.json",{run_id:"new",source_runs:{mage:"old"}}],
    ["specs/mage/dps.json",{spec:"mage",build:"frost",best:{gear:[{id:1}]}}],
    ["runs/old/provisional-options.json",{"mage/frost":{head:[{item:{id:250599,enchant:2543}}]}}],
    ["runs/new/provisional-options.json",{}]
  ]) {
    const file=join(dir,"results",path);
    mkdirSync(join(file,".."),{recursive:true});
    writeFileSync(file,JSON.stringify(data));
  }
  git("add","results");
  git("-c","user.name=Fixture","-c","user.email=fixture@example.org","-c","core.hooksPath=NUL","commit","--quiet","-m","frozen");
  git("sparse-checkout","set","--cone","results/specs/mage");
  assert.equal(existsSync(join(dir,"results/runs/old/provisional-options.json")),false);
  const prior=buildPrior({spec:"mage",build:"frost"},join(dir,"results"));
  assert.equal(prior.alternatives.head[0].item.id,250599);
  assert.equal(prior.run,"old");
  assert.equal(existsSync(join(dir,"results/runs/new/provisional-options.json")),false);
});

test("completed build manifest derives policy-off children from its saved winner",t=>{
  const dir=mkdtempSync(join(tmpdir(),"off-bonus-"));
  t.after(()=>rmSync(dir,{recursive:true,force:true}));
  for (const sub of ["config",".build/acceptance/saved",".build/acceptance/reports/output"])
    mkdirSync(join(dir,sub),{recursive:true});
  cpSync("config/settings.json",join(dir,"config/settings.json"));
  const output=join(dir,".build/acceptance/reports/output");
  writeFileSync(join(output,"done"),"done");
  writeFileSync(join(output,"snapshot.json"),JSON.stringify({bonuses:[]}));
  const task={spec:"hunter",build:"one",kind:"build"};
  const collect=()=>{
    execFileSync(process.execPath,[fileURLToPath(new URL("./dps-target.mjs",import.meta.url)),"collect"],{cwd:dir,
      env:{...process.env,TASK:JSON.stringify(task),CHILD_TARGETS:"[]",GITHUB_OUTPUT:join(dir,"outputs")}});
    return JSON.parse(readFileSync(join(output,"winner.json")));
  };
  assert.equal(collect().policy_off_bonus_targets,undefined);
  const result=join(output,"policy-off.json");
  writeFileSync(result,JSON.stringify({build:"one",best:{set_bonuses:["Old set","Old set"]},
    ties:[{set_bonuses:["Tied set"]}]}));
  const manifest=collect();
  assert.deepEqual(manifest.required,[]);
  assert.deepEqual(manifest.policy_off_bonus_targets,[taskID({kind:"bonus",input:taskID(task),bonus:"Old set"})]);
  writeFileSync(result,JSON.stringify({build:"one",best:{set_bonuses:null}}));
  assert.deepEqual(collect().policy_off_bonus_targets,[]);
});

test("a continuation restores tank answers and lineage from packed and legacy checkpoints",t=>{
  const dir=mkdtempSync(join(tmpdir(),"checkpoint-lineage-"));
  t.after(()=>rmSync(dir,{recursive:true,force:true}));
  for (const sub of ["config",".build/simulations",".build/acceptance/saved",".build/acceptance/reports"])
    mkdirSync(join(dir,sub),{recursive:true});
  for (const file of ["config/settings.json","go.mod"]) cpSync(file,join(dir,file));
  const reports=join(dir,".build/acceptance/reports"), saved=join(dir,".build/acceptance/saved");
  writeFileSync(join(reports,"incomplete"),"boundary");
  writeFileSync(join(reports,"calls.jsonl"),JSON.stringify({stage:"search",key:"answer",hit:false}));
  writeFileSync(join(dir,".build/simulations/answer.sim"),"cached");
  const env={...process.env,PUBLISH:"true",LOGICAL:"42",GITHUB_RUN_ID:"42",GITHUB_RUN_ATTEMPT:"2",SEGMENT:"7",
    TASK:JSON.stringify({spec:"protection_warrior",build:"offensive",kind:"tank-survival",dependency:"dps-42"}),TARGET_ID:"protection_warrior-offensive-tank-survival",
    GITHUB_REF_NAME:"main",GITHUB_REPOSITORY_ID:"1",GITHUB_OUTPUT:join(dir,"outputs"),GITHUB_STEP_SUMMARY:join(dir,"summary")};
  const module=new URL("./dps-target.mjs",import.meta.url);
  const invoke=(...args)=>execFileSync(process.execPath,args,{cwd:dir,env});
  invoke(fileURLToPath(module),"collect");
  const marker=JSON.parse(readFileSync(join(saved,"checkpoint-producer.json")));
  assert.equal(marker.attempt,2);
  assert.equal(marker.target_id,env.TARGET_ID);
  assert.equal(marker.workflow_run,"42");
  env.GITHUB_RUN_ID="44";
  env.SEGMENT="8";
  const fixture=`
    import {restore} from ${JSON.stringify(module.href)};
    import {cpSync,readdirSync} from "node:fs";
    import {join} from "node:path";
    import assert from "node:assert/strict";
    restore((cmd,...args)=>{
      if(cmd==="run"){
        assert.equal(args[1],"42");
        assert.equal(args[3],process.env.CHECKPOINT_NAME);
        cpSync(join(process.env.DURABLE,args[1],args[3]),args.at(-1),{recursive:true});
        return;
      }
      if(!args.includes("--slurp")) return JSON.stringify({event:"workflow_dispatch",path:".github/workflows/dps-acceptance.yml"});
      const name=args.find(x=>x.startsWith("name=")).slice(5);
      const artifacts=readdirSync(process.env.DURABLE)
        .filter(run=>readdirSync(join(process.env.DURABLE,run)).includes(name))
        .map(run=>({id:Number(run),workflow_run:{id:run,head_branch:"main",head_repository_id:1}}));
      return JSON.stringify([{artifacts}]);
    });
  `;
  env.CHECKPOINT_NAME=marker.checkpoint;
  const cache=join(dir,".build/simulations"), acceptance=join(dir,".build/acceptance");
  const workflow=readFileSync(new URL("../.github/workflows/dps-target.yml",import.meta.url),"utf8").replaceAll("\r\n","\n");
  function workflowStep(name,cwd) {
    const step=workflow.split(/^      - /m).find(text=>text.includes("name: "+name+"\n"));
    const script=step.split("        run: |\n")[1].match(/^(?:          [^\n]*\n)+/)[0];
    execFileSync("sh",["-ec",script.replace(/^          /gm,"")],{cwd});
  }
  workflowStep("Pack checkpoint answers",acceptance);
  const upload=join(acceptance,"upload");
  assert.deepEqual(readdirSync(upload).sort(),["checkpoint-producer.json","checkpoint.tar.gz"]);
  for (const format of ["packed","legacy","legacy-without-marker"]) {
    env.DURABLE=join(dir,format);
    const previous=join(env.DURABLE,"42",marker.checkpoint);
    mkdirSync(previous,{recursive:true});
    if (format==="packed") cpSync(upload,previous,{recursive:true});
    else {
      cpSync(saved,previous,{recursive:true});
      if (format==="legacy-without-marker") rmSync(join(previous,"checkpoint-producer.json"));
    }
    // The next run fails before its upload finalizes; discovery lists only
    // durable artifacts, as it did after the six failed production uploads.
    const next=join(env.DURABLE,"43");
    mkdirSync(next);
    assert.throws(()=>copyFileSync(join(next,"missing-upload"),join(next,marker.checkpoint)),{code:"ENOENT"});
    rmSync(cache,{recursive:true,force:true});
    invoke("--input-type=module","-e",fixture);
    workflowStep("Unpack checkpoint answers",cache);
    assert.equal(existsSync(join(cache,"checkpoint-producer.json")),false);
    assert.equal(readFileSync(join(cache,"answer.sim"),"utf8"),"cached");
    assert.equal(existsSync(join(cache,"checkpoint.tar.gz")),false);
    invoke(fileURLToPath(module),"measure");
    assert.deepEqual(JSON.parse(readFileSync(join(reports,"run.json"))).resumed_from,format==="legacy-without-marker" ? undefined : marker);
  }
});

test("resuming a build reuses only the same frozen run and exact per-build gear", t=>{
  const dir=mkdtempSync(join(tmpdir(),"prior-build-"));
  t.after(()=>rmSync(dir,{recursive:true,force:true}));
  function put(path,value) {
    mkdirSync(join(dir,path,".."),{recursive:true});
    writeFileSync(join(dir,path),JSON.stringify(value));
  }
  const results=".build/main/results/";
  const list=results+"specs/mage/dps.json";
  const task={kind:"build",spec:"mage",build:"frost"};
  put("config/scenarios/mage.json",{builds:[{id:"fire"},{id:"frost"}]});
  cpSync("config/settings.json",join(dir,"config/settings.json"));
  mkdirSync(join(dir,".build/acceptance/state"),{recursive:true});
  const target=new URL("./dps-target.mjs",import.meta.url).href;
  const fixture=`
    import {run} from ${JSON.stringify(target)};
    import {mkdirSync,readFileSync,writeFileSync} from "node:fs";
    let input="reused";
    run(()=>{
      const base=".build/acceptance/reports";
      input=JSON.parse(readFileSync(base+"/input/prior.json"));
      mkdirSync(base+"/output",{recursive:true});
      writeFileSync(base+"/output/snapshot.json","{}");
      return {status:0};
    });
    console.log(JSON.stringify(input));
  `;
  function resume() {
    return JSON.parse(execFileSync(process.execPath,["--input-type=module","-e",fixture],{cwd:dir,env:{
      ...process.env,PUBLISH:"true",MINUTES:"15",SEGMENT_STARTED_MS:String(Date.now()),PUBLISHED_BASELINE:"frozen",
      GITHUB_OUTPUT:join(dir,"outputs"),TASK:JSON.stringify(task)
    }}));
  }
  const gear=[{id:7,slot:"ItemSlotShoulder",random_suffix_id:3,enchant:0}];
  const published={spec:"mage",build:"fire",best:{gear:[{id:99}]},talent_comparison:[{id:"frost",screened:true,best:{gear}}]};
  assert.deepEqual(resume(),{run:null,gear:null});
  put(results+"run.json",{run_id:"1"});
  put(list,published);
  assert.deepEqual(resume(),{run:"1",gear});
  assert.equal(resume(),"reused");
  put(results+"runs/1/provisional-options.json",{"mage/frost":{"ItemSlotHead":[{item:{id:250599,enchant:2543}}]}});
  const carried=resume();
  assert.deepEqual(carried.alternatives.ItemSlotHead,[{item:{id:250599,random_suffix_id:0,enchant:2543},origin:"provisional"}]);
  assert.equal(resume(),"reused");
  rmSync(join(dir,results+"runs/1/provisional-options.json"));
  assert.deepEqual(resume(),{run:"1",gear});
  gear[0].enchant=4;
  put(list,published);
  assert.deepEqual(resume(),{run:"1",gear});
  put(results+"run.json",{run_id:"2"});
  assert.deepEqual(resume(),{run:"2",gear});
  put(list,{...published,talent_comparison:[]});
  assert.deepEqual(resume(),{run:"2",gear:null});
  put(list,{...published,build:"frost",best:{gear},talent_comparison:[]});
  assert.deepEqual(resume(),{run:"2",gear});
});

test("the frozen rollout audit supplies all 14 pairs even without ordinary or provisional rows",async t=>{
  const {buildPrior}=await import("./dps-segment.mjs");
  const dir=mkdtempSync(join(tmpdir(),"legacy-findings-"));
  t.after(()=>rmSync(dir,{recursive:true,force:true}));
  const run="51906698361";
  const archive=join(dir,"runs",run);
  mkdirSync(archive,{recursive:true});
  writeFileSync(join(dir,"run.json"),JSON.stringify({run_id:run}));
  cpSync("search/testdata/findings-51906698361.json",join(archive,"audit.json"));
  for (const [spec,build,count] of [["dps_warrior","fury",11],["hunter","beast-mastery",3]]) {
    const prior=buildPrior({spec,build},dir);
    assert.equal(prior.findings.length,count);
    assert.equal(prior.gear,null);
    assert.equal(prior.audit_run,run);
    const entries=JSON.parse(readFileSync(join(archive,"audit.json"))).find(r=>r.spec===spec).entries;
    for (const [i,f] of prior.findings.entries()) {
      assert.equal(f.item.id,entries[i].item.id);
      assert.equal(f.partner.id,entries[i].partner.id);
      assert.deepEqual(Object.keys(f.groups),Object.keys(entries[i].intersection_cutoffs));
    }
    const key=prior.audit_digest;
    writeFileSync(join(archive,"audit.json"),readFileSync(join(archive,"audit.json"),"utf8")+" ");
    assert.notEqual(buildPrior({spec,build},dir).audit_digest,key);
  }
});

test("the rollout budget records build dispositions and the audit's executed work",()=>{
  const row={build:"fury",slot:"ItemSlotMainHand",item:{id:272452},origins:["51906698361"],admitted:true,shared_sample:true};
  const reports=[{spec:"dps_warrior",entries:[row,{...row,item:{id:1728},admitted:false,shared_sample:false,unresolved:true}]}];
  assert.deepEqual(findingCounts(reports,[{target_stage:"dps_warrior-audit / outstanding findings dps_warrior/fury",runner_seconds:2,sims_run:1}]),
    {"dps_warrior/fury":{admitted:1,shared:1,resolved:1,outstanding:1,audit_executions:1,audit_runner_seconds:2}});
});

test("subset publication keeps evidenced weapon groups settled across another intake",async t=>{
  const {buildPrior}=await import("./dps-segment.mjs");
  const dir=mkdtempSync(join(tmpdir(),"subset-weapon-"));
  t.after(()=>rmSync(dir,{recursive:true,force:true}));
  const previous={run_id:"previous"};
  const subset={run_id:"subset",upstream_commit:"pin",specs:{hunter:{role:"dps"}},source_runs:{hunter:"previous"}};
  const row={build:"beast-mastery",slot:"ItemSlotOffHand",item:{id:276786},partner:{id:276786},unresolved:true,
    intersection_cutoffs:{"intersection/vendor/Horde":{}},groups:{
      "intersection/vendor/Horde":{status:"resolved",comparator:"cutoff"},
      "all":{status:"represented",comparator:"published_pairing"},
      "faction/Alliance":{status:"inapplicable",reason:"faction restriction"},
      "faction/Horde":{status:"outstanding",reason:"missing samples",origins:["held"]}}};
  for (const run of [previous,subset]) mkdirSync(join(dir,"runs",run.run_id),{recursive:true});
  saveAudits(join(dir,"runs",previous.run_id),[{spec:"hunter",entries:[row]}]);
  const carried=carriedAudits(dir,previous,subset.source_runs,subset);
  assert.deepEqual(carried[0].entries[0].groups,{"faction/Horde":row.groups["faction/Horde"]});
  saveAudits(join(dir,"runs",subset.run_id),carried);
  writeFileSync(join(dir,"run.json"),JSON.stringify(subset));
  const [prior]=buildPrior({spec:"hunter",build:"beast-mastery"},dir).findings;
  assert.deepEqual(prior.groups,{"faction/Horde":{status:"outstanding"}});
});
