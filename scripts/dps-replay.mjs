import { execFileSync } from "node:child_process";
import { copyFileSync, cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { compareResults } from "./compare-results.mjs";
import { measurements } from "./dps-publish.mjs";
import { durationTimes,journalMeasurements } from "./dps-segment.mjs";
import { taskID } from "./dps-target.mjs";

const json = path => JSON.parse(readFileSync(path));
const save = (path, value) => writeFileSync(path, JSON.stringify(value));

// Run the real target, composition and assembly commands in fresh output
// directories. Only simulation answers are shared between the three passes.
export function replaySpec(root, scenario, timestamp, commit, bis) {
  const profile=json("config/fight_profiles.json")[scenario.fight_profile];
  function pass(name, warm) {
    const dir = join(root,name);
    const targets = join(dir,"targets");
    mkdirSync(targets,{recursive:true});
    const measured = {};
    const started = Date.now();
    function run(task) {
      const id = taskID(task);
      const work = join(dir,"jobs",id);
      if (task.kind==="fixed") cpSync(targets,join(work,"input"),{recursive:true});
      if (task.input) {
        mkdirSync(join(work,"input"),{recursive:true});
        copyFileSync(join(targets,task.input,"snapshot.json"),join(work,"input","snapshot.json"));
      }
      bis("-target",JSON.stringify({...task,build:task.build ?? scenario.builds[0].id}),"-dir",work,"-as-of",timestamp);
      if (existsSync(join(work,"incomplete"))) throw Error("Incomplete replay target "+id);
      Object.assign(measured,measurements(journalMeasurements(join(work,"calls.jsonl"),id)));
      if (!measured[id] || (warm && measured[id].sims_run !== 0)) throw Error("Expected a measured cache replay for "+id);
      const output = join(targets,id);
      renameSync(join(work,"output"),output);
      save(join(output,"winner.json"),{id,kind:task.kind});
      return output;
    }
    const spec = scenario.spec;
    const screen = json(join(run({spec,kind:"screen"}),"screen.json"));
    function search(task) {
      const snap = json(join(run(task),"snapshot.json"));
      for (const bonus of snap.bonuses ?? []) run({spec,kind:"bonus",build:task.build,input:taskID(task),bonus});
      return {task,snap};
    }
    const best = rows => rows.reduce((a,b) => b.snap.metrics.dps.Mean > a.snap.metrics.dps.Mean ? b : a);
    const builds = screen.full.map(build=>search({spec,build,kind:"build"}));
    const input = taskID(best(builds).task);
    for (const build of screen.local ?? []) builds.push(search({spec,build,kind:"build",local:true,input}));
    for (const {task,snap} of new Set([builds.find(b=>b.task.build === screen.leader),best(builds)])) {
      if (snap.challenger_race) search({spec,kind:"race",build:task.build,input:taskID(task),referenceRace:snap.challenger_race});
    }
    for (const duration of profile.fixed_tier_seconds) run({spec,kind:"fixed",duration});
    const lists = join(dir,"lists"), metadata = join(dir,"metadata.json"), results = join(dir,"results");
    bis("-compose",spec,"-targets",targets,"-output",lists);
    save(metadata,{run_id:name,timestamp,commit,status:"complete",wall_seconds:(Date.now()-started)/1000,
      duration_runner_seconds:durationTimes(Object.entries(measured).map(([target,row])=>({target,...row})),profile),
      runner_seconds:Object.values(measured).reduce((n,row)=>n+row.runner_seconds,0),targets:measured});
    bis("-assemble",metadata,"-output",results,lists);
    return results;
  }
  const initial = pass("initial",false), first = pass("warm-a",true), second = pass("warm-b",true);
  for (const [before,after,options] of [[initial,first,{differentCache:true}],[first,second,{}]]) {
    const differences = compareResults(before,after,options);
    if (differences.length) throw Error("Replay changed: "+differences.join(", "));
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const root = mkdtempSync(resolve(".build/replay-"));
  const bis = (...args)=>execFileSync(resolve(".build/bis"),args,{stdio:"inherit",
    env:{...process.env,SIM_CACHE:resolve(".build/simulations")}});
  replaySpec(root,json("config/scenarios/dps_priest.json"),new Date().toISOString(),process.env.GITHUB_SHA,bis);
}
