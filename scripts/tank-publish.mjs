import { createHash } from "node:crypto";
import { execFileSync } from "node:child_process";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";

export const handoffDir = join(".build","acceptance","dependency");
export const scenarios = () => readdirSync("config/scenarios").sort().map(file =>
  JSON.parse(readFileSync(join("config/scenarios",file))));

const phases = ["dps","tank-survival","tank-survival-races","tank-threat","tank-threat-races"];

export function stagePlan(context, catalog = scenarios()) {
  const phase = context.phase ?? "dps";
  if (context.pin && context.dependency && context.pin!==context.dependency.pin) throw Error("Incompatible simulator pin for "+phase);
  const selected = catalog.filter(s=>context.specs.includes(s.spec));
  const active = selected.filter(s=>(phase==="dps") === (s.role==="dps") &&
    (!context.pending || context.pending.includes(s.spec)));
  if (phase==="dps") return {dps:active.map(s=>s.spec), tasks:[]};
  if (!phases.includes(phase) || !context.pin || !context.published_baseline || !context.dependency?.digest) {
    throw Error("Missing frozen dependency for "+phase);
  }
  if (phase.endsWith("-races")) return {dps:[], tasks:active.map(s=>({spec:s.spec,kind:phase,dependency:context.dependency}))};
  return {dps:[], tasks:active.flatMap(s=>s.builds.map(b=>({spec:s.spec,build:b.id,kind:phase,dependency:context.dependency})))};
}

// Include relative names and bytes so the completion marker binds to the
// original leader, lists and ceiling, even after an artifact is re-uploaded.
export function dependencyDigest(dir) {
  const hash = createHash("sha256");
  function visit(path) {
    for (const entry of readdirSync(join(dir,path),{withFileTypes:true}).sort((a,b)=>a.name.localeCompare(b.name))) {
      const name = path ? path+"/"+entry.name : entry.name;
      if (entry.isDirectory()) visit(name);
      else hash.update(JSON.stringify([name,createHash("sha256").update(readFileSync(join(dir,name))).digest("hex")]));
    }
  }
  visit("");
  return hash.digest("hex");
}

export function restoreDependency(ref, context, dir=handoffDir, github=(...args)=>execFileSync("gh",args,{stdio:"inherit"})) {
  if (!ref || ref.logical !== context.logical || ref.revision !== context.revision || ref.phase !== context.phase ||
      ref.pin !== context.pin || ref.baseline !== context.published_baseline || ref.as_of !== context.as_of) {
    throw Error("Incompatible frozen dependency for "+context.phase);
  }
  github("run","download",ref.run,"--name",ref.name,"--dir",dir);
  if (dependencyDigest(dir)!==ref.digest) throw Error("Changed dependency "+ref.name+" for "+context.phase);
}

export function nextTankPhase(report,catalog) {
  if (!report.publish || report.status!=="complete") return;
  const tanks = (catalog ?? scenarios()).filter(s=>s.role==="tank" && report.specs.includes(s.spec)).map(s=>s.spec);
  const index=phases.indexOf(report.phase ?? "dps");
  if (index<0) throw Error("Unknown completed publish phase "+report.phase);
  const next=phases[index+1];
  if (tanks.length && next) return {phase:next,pending:tanks};
}
