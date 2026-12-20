import assert from "node:assert/strict";
import test from "node:test";
import {mkdtempSync,rmSync,writeFileSync} from "node:fs";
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
