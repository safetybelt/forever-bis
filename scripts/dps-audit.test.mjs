import assert from "node:assert/strict";
import test from "node:test";
import {execFileSync} from "node:child_process";
import {cpSync,mkdirSync,mkdtempSync,rmSync,writeFileSync} from "node:fs";
import {tmpdir} from "node:os";
import {join} from "node:path";
import {auditSummary,resultsPullRequest,targetChecks} from "./dps-publish.mjs";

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
  assert.deepEqual(auditSummary([{entries:[],weapon_replay:{differences:[],runner_seconds:4}}]).body.filter(Boolean),["Arms weapon replay agreed on every row (4.0 extra runner seconds)."]);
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

test("audit reads gear and replay history from the planned publish baseline",t=>{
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
      GITHUB_OUTPUT:join(dir,"outputs"),TASK:JSON.stringify({kind:"audit",spec:"dps_warrior"})
    }}));
    assert.equal(result.previous?.build,replayed===undefined?undefined:"published");
    assert.equal(result.args.includes("-replay-arms-weapons"),!replayed);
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
