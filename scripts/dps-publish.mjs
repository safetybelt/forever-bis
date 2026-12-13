import { execFileSync } from "node:child_process";
import { existsSync, readFileSync, readdirSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { dispatchArtifactRuns, verifyTargetCoverage } from "./dps-segment.mjs";

const root = resolve(".build/acceptance");
const main = resolve(".build/main");
const output = join(main, "results");
const json = path => JSON.parse(readFileSync(path, "utf8"));
const gh = (...args) => execFileSync("gh", args, {encoding:"utf8"}).trim();
const git = (...args) => execFileSync("git", ["-C", main, ...args], {encoding:"utf8"}).trim();
const save = (path, data) => writeFileSync(path, JSON.stringify(data,null,2)+"\n");

export function publishedInputs(specs, available, published, pin, configChanges) {
  const carried = available.filter(spec => !specs.includes(spec));
  if (!carried.length) return {};
  const allowed = new Set(specs.map(spec => `config/scenarios/${spec}.json`));
  if (!published || published.status !== "complete" || published.upstream_commit !== pin ||
      configChanges.some(path => !allowed.has(path)) ||
      carried.some(spec => published.specs[spec]?.lists.dps !== "complete")) {
    throw Error("Published results have incompatible settings, upstream pin or missing lists. Dispatch a full run.");
  }
  return Object.fromEntries(carried.map(spec => [spec,published.source_runs?.[spec] ?? published.run_id]));
}

function baseline(context) {
  const available = readdirSync("config/scenarios").map(file => json(join("config/scenarios",file)))
    .filter(s => s.role==="dps").map(s => s.spec);
  const published = existsSync(join(output,"run.json")) ? json(join(output,"run.json")) : null;
  const pin = readFileSync("go.mod","utf8").match(/github\.com\/wowsims\/forever .*?\/\/ (\w+)/)[1];
  let changes = [];
  if (published && available.some(id=>!context.specs.includes(id))) {
    try {
      changes = git("diff","--name-only","--no-renames",published.commit,context.revision,"--","config/").split("\n").filter(Boolean);
    } catch (err) { throw Error("Cannot compare the published settings. Dispatch a full run.",{cause:err}); }
  }
  return {published, sourceRuns:publishedInputs(context.specs,available,published,pin,changes)};
}

function measurements(report) {
  const work = row => Object.fromEntries(["wall_seconds","runner_seconds","sims_run","iterations","cache_hits"].map(key=>{
    if (!Number.isFinite(row[key])) throw Error("Missing "+key+" for "+(row.target_stage ?? row.target));
    return [key,row[key]];
  }));
  const targets = Object.fromEntries(report.targets.map(row=>[row.target,{...work(row),stages:{}}]));
  for (const row of report.stages) {
    const split = row.target_stage.indexOf(" / ");
    const id = row.target_stage.slice(0,split);
    if (split<0 || !targets[id]) throw Error("Unknown stage "+row.target_stage);
    targets[id].stages[row.target_stage.slice(split+3)] = work(row);
  }
  return targets;
}

function winners(report) {
  const records = new Map();
  for (const s of report.segments) if (s.winner) records.set(s.winner.id,s.winner);
  verifyTargetCoverage(records);
  const directory = join(root,"targets");
  const checks = [];
  for (const [id,row] of records) {
    const name = "winner-"+report.run_id+"-"+id;
    const run = dispatchArtifactRuns(name,gh).next().value;
    if (!run) throw Error("Missing artifact "+name);
    const path = join(directory,id);
    gh("run","download",run,"--name",name,"--dir",path);
    if (!report.targets.some(r=>r.target===id)) throw Error("Missing measurements for "+id);
    if (["build","race"].includes(row.kind)) {
      const rows = json(join(path,"checks.json"));
      if (!rows.length || rows.some(c=>typeof c.passed!=="boolean" || !c.numbers)) throw Error("Missing checks for "+id);
      for (const c of rows) checks.push({...c,id});
    }
  }
  return {directory,checks};
}

function assemble() {
  const report = json(join(root,"run.json"));
  if (!report.publish || report.status!=="complete") throw Error("Publish requires a completed logical run");
  const {published,sourceRuns} = baseline(report);
  const {directory,checks} = winners(report);
  const composed = join(root,"lists");
  const bis = (...args) => execFileSync(resolve(".build/bis"),args,{stdio:"inherit"});
  for (const spec of report.specs) bis("-compose",spec,"-targets",directory,"-output",composed);
  const metadata = join(root,"metadata.json");
  save(metadata,{run_id:report.run_id,timestamp:report.as_of,commit:report.revision,upstream_commit:report.pin,
    status:report.status,wall_seconds:report.wall_seconds,runner_seconds:report.runner_seconds,
    targets:measurements(report),source_runs:sourceRuns});
  bis("-assemble",metadata,"-output",output,...(published?["-previous",output]:[]),composed,
    ...Object.keys(sourceRuns).map(spec=>join(output,"specs",spec)));
  const run = json(join(output,"run.json"));
  const tiers = json(join(output,"tierlist.json")).dps.entries;
  const failed = checks.filter(c=>!c.passed);
  const body = [];
  if (failed.length) body.push("## Failed checks","",...failed.map(c=>`- ${c.id} · ${c.name} · ${c.subject} · ${JSON.stringify(c.numbers)}`),"");
  body.push("Run "+run.run_id+" at "+run.timestamp,"","Upstream pin `"+run.upstream_commit+"`. Frozen revision `"+run.commit+"`.","",
    "| Spec | Build | Race | DPS ± error | Tier | Rank | Source |","|---|---|---|---:|---|---:|---|");
  for (const [spec,s] of Object.entries(run.specs)) {
    if (s.status==="pending") { body.push(`| ${spec} | Coming soon | | | | | Pending |`); continue; }
    const list = json(join(output,"specs",spec,"dps.json"));
    const tier = tiers.find(r=>r.spec===spec);
    body.push("| "+[spec,list.build,list.race,tier.value.toFixed(2)+" ± "+tier.error_95.toFixed(2),tier.tier,tier.rank,sourceRuns[spec]?"Carried from "+sourceRuns[spec]:"Fresh"].join(" | ")+" |");
  }
  body.push("","## Checks","");
  for (const name of new Set(checks.map(c=>c.name))) {
    const rows = checks.filter(c=>c.name===name);
    body.push(`- ${name} passed ${rows.filter(c=>c.passed).length} of ${rows.length} comparisons.`);
  }
  body.push("",`Wall hours ${(run.wall_seconds/3600).toFixed(2)} · Runner hours ${(run.runner_seconds/3600).toFixed(2)} · Continuations ${report.continuation}`,"");
  const runs = new Set([report.run_id,...report.segments.map(s=>s.workflow_run),report.workflow_run]);
  for (const id of runs) body.push(`[Workflow run ${id}](https://github.com/${process.env.GITHUB_REPOSITORY}/actions/runs/${id})`);
  body.push("","Merging publishes to bis.safetybelt.dev through Vercel.");
  save(join(root,"pull-request.json"),{title:(failed.length?"[checks failed] ":"")+"DPS results for run "+run.run_id,
    head:"results/"+run.run_id,base:"main",draft:failed.length>0,body:body.join("\n")});
}

if (process.argv[1] && import.meta.url===pathToFileURL(process.argv[1]).href) {
  if (process.argv[2]==="plan") baseline(JSON.parse(process.env.RUN_CONTEXT));
  else if (process.argv[2]==="assemble") assemble();
  else throw Error("Expected plan or assemble");
}
