import { createHash } from "node:crypto";
import { execFileSync, spawnSync } from "node:child_process";
import { appendFileSync, closeSync, copyFileSync, existsSync, mkdirSync, openSync, readFileSync, readSync, readdirSync, rmSync, statSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

const settings = JSON.parse(readFileSync("config/settings.json"));
const env = process.env;
const root = resolve(".build/acceptance");
const state = join(root, "state");
const reports = join(root, "reports");
const journal = join(reports, "calls.jsonl");
const cache = resolve(".build/simulations");
const json = path => JSON.parse(readFileSync(path, "utf8"));
const save = (path, value) => writeFileSync(path, JSON.stringify(value, null, 2) + "\n");
const output = (key, value) => appendFileSync(env.GITHUB_OUTPUT, key + "=" + value + "\n");
const gh = (...args) => execFileSync("gh", args, { encoding: "utf8" }).trim();
const plan = (stage, spec) => JSON.parse(execFileSync("node", ["scripts/dps-acceptance-matrix.mjs", stage, state, spec], { encoding: "utf8" }).trim().slice("tasks=".length));

export function continuation(complete, used, limit) {
  if (complete) return "complete";
  return used < limit ? "dispatch" : "issue";
}

export function trim(directory, run, limits) {
  const historyPath = join(directory, "runs.json");
  const history = existsSync(historyPath) ? json(historyPath) : [];
  const recent = [...history.filter(id => id !== run), run].slice(-limits.keep_runs);
  save(historyPath, recent);
  let bytes = statSync(historyPath).size;
  const entries = [];
  for (const file of readdirSync(directory)) {
    const path = join(directory, file);
    if (file.startsWith(".call-")) { rmSync(path); continue; }
    if (!file.endsWith(".sim")) continue;
    const fd = openSync(path, "r");
    const buffer = Buffer.alloc(1024);
    let end;
    try {
      const size = readSync(fd, buffer);
      end = buffer.subarray(0, size).indexOf(10);
    } finally { closeSync(fd); }
    let used;
    try {
      if (end < 0) throw Error("missing header");
      used = JSON.parse(buffer.toString("utf8", 0, end)).LastUsed;
    } catch (err) { console.warn("Invalid cache entry", file, err.message); }
    const age = recent.indexOf(used);
    const size = statSync(path).size;
    entries.push({ path, age, size });
    bytes += size;
  }
  entries.sort((a,b) => a.age - b.age || a.path.localeCompare(b.path));
  for (const entry of entries) {
    if (entry.age >= 0 && bytes <= limits.max_mb_per_spec * 1024 * 1024) break;
    rmSync(entry.path);
    bytes -= entry.size;
  }
}

function setup() {
  const segments = settings.resume.segments_per_run;
  output("segments", JSON.stringify(Array.from({ length: segments }, (_, i) => i + 1)));
  const specs = plan("specs", env.SPEC || "").map(s => s.spec);
  if (env.BUILD && (!env.SPEC || !plan("specs", env.SPEC)[0].builds.some(b => b.build === env.BUILD))) throw Error("Unknown build");
  const minutes = Number(env.MINUTES || settings.resume.segment_minutes);
  if (!Number.isInteger(minutes) || minutes < 1 || minutes > settings.resume.segment_minutes) throw Error("Invalid segment duration");
  output("specs", JSON.stringify(specs));
}

function restoreState() {
  mkdirSync(state, { recursive: true });
  const name = "state-" + env.SPEC;
  // Segment matrix jobs for a spec are serialized. Each snapshot is cumulative.
  for (const id of [env.GITHUB_RUN_ID, env.PREVIOUS].filter(Boolean)) {
    if (!/^\d+$/.test(id)) throw Error("Invalid previous workflow run");
    const page = JSON.parse(gh("api", "--method", "GET", "repos/{owner}/{repo}/actions/runs/" + id + "/artifacts", "-f", "name=" + name));
    if (!page.artifacts.some(a => !a.expired)) continue;
    gh("run", "download", id, "--name", name, "--dir", state);
    const meta = json(join(state, "context.json"));
    if (meta.revision !== env.REVISION || meta.logical !== env.LOGICAL || meta.build !== env.BUILD) throw Error("Checkpoint belongs to a different run, revision or target");
    break;
  }
  save(join(state, "context.json"), { revision: env.REVISION, logical: env.LOGICAL, build: env.BUILD });
  output("done", String(existsSync(join(state, "complete"))));
}

function simulate() {
  mkdirSync(reports, { recursive: true });
  mkdirSync(cache, { recursive: true });
  const minutes = Number(env.MINUTES || settings.resume.segment_minutes);
  const deadline = new Date(Date.now() + 60000 * minutes).toISOString();
  const builds = plan("specs", env.SPEC)[0].builds.filter(b => !env.BUILD || env.BUILD === b.build);
  for (const stage of ["builds", ...(env.BUILD ? [] : ["races", "bonuses"])]) {
    const tasks = stage === "builds" ? builds : plan(stage, env.SPEC);
    for (const task of tasks) {
      const id = createHash("sha256").update(JSON.stringify(task)).digest("hex");
      const marker = join(state, id + ".done");
      if (existsSync(marker)) continue;
      if (task.checkpoint) {
        mkdirSync(join(reports, "input"), { recursive: true });
        copyFileSync(join(state, task.checkpoint, "snapshot.json"), join(reports, "input/snapshot.json"));
      }
      const proc = spawnSync(resolve(".build/acceptance.test"), ["-test.v", "-test.timeout=0", "-test.run=^TestDPSAcceptance$"], {
        cwd: "search", stdio: "inherit", env: { ...env, DPS_ACCEPTANCE_TASK: JSON.stringify(task), DPS_ACCEPTANCE_DIR: reports, SIM_CACHE: cache, SEGMENT_DEADLINE: deadline }
      });
      if (proc.error || proc.status !== 0) throw proc.error || Error("Acceptance failed for " + task.name);
      if (existsSync(join(reports, "incomplete"))) {
        const events = readFileSync(journal, "utf8").trim().split("\n").map(JSON.parse);
        if (!events.some(e => e.hit === false)) throw Error("No completed call: " + readFileSync(join(reports, "incomplete"), "utf8"));
        return;
      }
      if (task.kind !== "bonus") {
        const snapshot = join(state, ["dps",task.kind,task.spec,task.build].join("-"));
        mkdirSync(snapshot, { recursive: true });
        copyFileSync(join(reports, "output/snapshot.json"), join(snapshot, "snapshot.json"));
      }
      writeFileSync(marker, "");
    }
  }
  writeFileSync(join(state, "complete"), "");
}

// Sum serial work at either the target or the stage level. Pipeline target
// labels include the source snapshot for default- and challenger-race bonuses.
function totals(rows, field) {
  const groups = new Map();
  for (const row of rows) {
    const label = row[field];
    const total = groups.get(label) || { [field]: label };
    for (const [name, value] of Object.entries(row)) {
      if (typeof value === "number") total[name] = (total[name] || 0) + value;
    }
    groups.set(label, total);
  }
  return [...groups.values()].sort((a,b) => b.runner_seconds - a.runner_seconds);
}

function measure() {
  mkdirSync(reports, { recursive: true });
  const stages = new Map();
  let active, started;
  if (existsSync(journal)) {
    for (const line of readFileSync(journal, "utf8").trim().split("\n").filter(Boolean)) {
      const e = JSON.parse(line);
      const target = [e.target.Spec,e.target.Build,e.target.Kind,e.target.Bonus,e.target.Checkpoint].filter(Boolean).join(" / ");
      const id = target + " / " + e.stage;
      if (e.at && active) active.wall_seconds += (e.at - started) / 1000;
      if (!e.stage) { active = undefined; continue; }
      if (!stages.has(id)) stages.set(id, { target, target_stage: id, wall_seconds: 0, runner_seconds: 0, sims_run: 0, iterations: 0, cache_hits: 0, prior_run_hits: 0 });
      const row = stages.get(id);
      if (e.at) { active = row; started = e.at; continue; }
      if (e.hit) { row.cache_hits++; if (e.created_run !== env.GITHUB_RUN_ID) row.prior_run_hits++; }
      else { row.sims_run++; row.iterations += e.iterations; }
    }
    if (active) active.wall_seconds += Math.max(0, Date.now()-started)/1000;
  }
  // One target occupies this runner at a time.
  for (const row of stages.values()) row.runner_seconds = row.wall_seconds;
  const status = env.JOB_STATUS === "success" ? (existsSync(join(state,"complete")) ? "complete" : "incomplete") : env.JOB_STATUS;
  const report = { run_id: env.LOGICAL, workflow_run: env.GITHUB_RUN_ID, revision: env.REVISION, pin: readFileSync("go.mod","utf8").match(/github\.com\/wowsims\/forever .*?\/\/ (\w+)/)[1], spec: env.SPEC, segment: Number(env.SEGMENT), status, targets: totals(stages.values(), "target"), stages: [...stages.values()] };
  save(join(reports, "run.json"), report);
  const history = join(state,"measurements");
  mkdirSync(history, {recursive:true});
  save(join(history,[env.GITHUB_RUN_ID,env.GITHUB_RUN_ATTEMPT,env.SEGMENT].join("-")+".json"),report);
  const lines = ["### " + env.SPEC + " segment " + env.SEGMENT + " (" + status + ")",
    "| Target and stage | Wall s | Runner s | Sims run | Iterations | Cache hits | Prior-run hits |", "|---|---:|---:|---:|---:|---:|---:|"];
  for (const r of [...report.targets,...report.stages]) lines.push("| "+[r.target_stage || r.target,r.wall_seconds.toFixed(2),r.runner_seconds.toFixed(2),r.sims_run,r.iterations,r.cache_hits,r.prior_run_hits].join(" | ")+" |");
  console.log(lines.join("\n"));
  appendFileSync(env.GITHUB_STEP_SUMMARY, lines.join("\n")+"\n");
}

function cleanRemote() {
  const endpoint = "repos/{owner}/{repo}/actions/caches";
  const pages = JSON.parse(gh("api","--paginate","--slurp","--method","GET",endpoint,"-f","ref="+env.GITHUB_REF,"-f","key="+env.PREFIX,"-f","per_page=100"));
  const entries = pages.flatMap(page => page.actions_caches).filter(c => c.ref === env.GITHUB_REF && c.key.startsWith(env.PREFIX));
  const saved = entries.find(c => c.key === env.KEY);
  if (!saved) throw Error("Cache service did not confirm save of " + env.KEY);
  for (const entry of entries.filter(c => c.id < saved.id)) gh("api","--method","DELETE",endpoint+"/"+entry.id);
}

function finish() {
  const specs = plan("specs", env.SPEC || "");
  const pending = specs.filter(s => !existsSync(join(root,"states","state-"+s.spec,"complete"))).map(s=>s.spec);
  const used = Number(env.CONTINUATION || 0);
  const action = continuation(!pending.length,used,settings.resume.max_continuations);
  const segments = specs.flatMap(({spec}) => {
    const history = join(root,"states","state-"+spec,"measurements");
    return readdirSync(history).sort().map(file => json(join(history,file)));
  });
  const original = JSON.parse(gh("api","repos/{owner}/{repo}/actions/runs/"+env.LOGICAL));
  const wall = (Date.now()-Date.parse(original.created_at))/1000;
  const rows = segments.flatMap(segment => segment.stages);
  const targets = totals(rows, "target");
  const slowest = totals(rows, "target_stage");
  save(join(root,"run.json"), {
    run_id: env.LOGICAL, revision: env.REVISION, pin: segments[0]?.pin,
    status: pending.length ? "incomplete" : "complete",
    wall_seconds: wall, runner_seconds: targets.reduce((sum,r) => sum+r.runner_seconds,0),
    targets, stages: slowest, segments
  });
  if (wall > settings.nightly.target_hours*3600) {
    const title = "DPS acceptance "+env.LOGICAL+" exceeded "+settings.nightly.target_hours+" hours";
    const existing = JSON.parse(gh("issue","list","--state","all","--search",title+" in:title","--json","title"));
    if (!existing.some(i=>i.title===title)) gh("issue","create","--label","type:automated","--title",title,"--body",[...targets.slice(0,5),...slowest.slice(0,5)].map(r=>(r.target_stage || r.target)+" — "+r.runner_seconds.toFixed(1)+" runner seconds").join("\n"));
  }
  if (action === "complete") return;
  if (action === "issue") {
    gh("issue","create","--label","type:automated","--title","DPS acceptance "+env.LOGICAL+" needs more segments","--body","Incomplete targets for "+env.REVISION+": "+pending.join(", ")+". The simulation caches are available to a manual run.");
    return;
  }
  gh("workflow","run","dps-acceptance.yml","--ref",env.DISPATCH_REF,"-f","spec="+(env.SPEC||""),"-f","build="+(env.BUILD||""),"-f","minutes="+(env.MINUTES||""),"-f","revision="+env.REVISION,"-f","logical="+env.LOGICAL,"-f","previous="+env.GITHUB_RUN_ID,"-f","continuation="+(used+1));
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const commands = { setup, restoreState, simulate, measure, trim: () => trim(cache,env.GITHUB_RUN_ID,settings.cache), cleanRemote, finish };
  commands[process.argv[2]]();
}
