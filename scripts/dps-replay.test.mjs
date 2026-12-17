import assert from "node:assert/strict";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { replaySpec } from "./dps-replay.mjs";

test("one-spec replay compares independently assembled trees and checks every warm target for misses", t => {
  const dir = mkdtempSync(join(tmpdir(),"bis-replay-"));
  t.after(()=>rmSync(dir,{recursive:true,force:true}));
  const scenario = {spec:"mage",fight_profile:"raid",builds:[{id:"fire"},{id:"frost"}]};
  const save = (path,value)=>writeFileSync(path,JSON.stringify(value));
  function replay(fault) {
    const root = join(dir,fault);
    const jobs = [];
    function bis(command,...args) {
      const arg = key=>args[args.indexOf(key)+1];
      if (command === "-target") {
        const task = JSON.parse(args[0]), work = arg("-dir"), output = join(work,"output");
        jobs.push(task.kind);
        assert.equal(arg("-as-of"),"frozen");
        if(task.kind==="fixed") assert.ok(existsSync(join(work,"input/mage-frost-race-9/snapshot.json")));
        if (task.input) assert.ok(existsSync(join(work,"input/snapshot.json")));
        mkdirSync(output,{recursive:true});
        const hit = !work.startsWith(join(root,"initial")) && fault !== "miss";
        save(join(work,"calls.jsonl"),{stage:"search",hit,iterations:hit?0:100});
        if (task.kind==="screen") save(join(output,"screen.json"),{leader:"fire",full:["fire"],local:["frost"]});
        if (task.kind==="build" || task.kind==="race") save(join(output,"snapshot.json"),{
          metrics:{dps:{Mean:task.local?101:100}},bonuses:task.local?["test"]:[],challenger_race:task.local?9:0});
      } else if (command === "-compose") {
        assert.ok(existsSync(join(arg("-targets"),"mage-screen/winner.json")));
        assert.ok(existsSync(join(arg("-targets"),"mage-frost-race-9/winner.json")));
      } else {
        assert.equal(command,"-assemble");
        const output = arg("-output");
        mkdirSync(output);
        const meta = JSON.parse(readFileSync(args[0]));
        save(join(output,"run.json"),meta);
        save(join(output,"dps.json"),fault==="changed" && meta.run_id==="warm-b" ? 102 : 101);
      }
    }
    replaySpec(root,scenario,"frozen","commit",bis);
    assert.deepEqual(jobs,Array(3).fill(["screen","build","build","bonus","race","fixed","fixed"]).flat());
  }
  replay("success");
  assert.throws(()=>replay("miss"),/Expected a measured cache replay for mage-screen/);
  assert.throws(()=>replay("changed"),/Replay changed: dps.json/);
});
