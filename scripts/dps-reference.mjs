import { execFileSync } from "node:child_process";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

export function referenceTargets(report, gaps, pin, spec) {
  if (report.status !== "complete" || report.mode !== "fast" || report.pin !== pin ||
      gaps.pin !== pin || gaps.revision !== report.revision) {
    throw Error("The audit requires a complete fast run at the same upstream pin");
  }
  const targets = gaps.results.filter(target => !spec || target.spec === spec);
  if (!targets.length) throw Error("No matching fast targets");
  return targets.map(target => {
    if (!/^[a-z0-9_-]+$/.test(target.id)) throw Error("Invalid reference target ID");
    const segment = report.segments.findLast(row => row.target_id === target.id && row.winner);
    if (!segment) throw Error("No completed fast artifact for " + target.id);
    return {...target, run: segment.workflow_run, artifact: "winner-" + report.run_id + "-" + target.id};
  });
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const dir = resolve(".build/comparison");
  mkdirSync(dir, {recursive: true});
  const run = process.env.REFERENCE_RUN;
  if (!/^\d+$/.test(run)) throw Error("Expected a numeric fast run ID");
  execFileSync("gh", ["run", "download", run, "--name", "run-measurements", "--dir", dir], {stdio: "inherit"});
  const report = JSON.parse(readFileSync(join(dir, "run.json")));
  const gaps = JSON.parse(readFileSync(join(dir, "gaps.json")));
  const pin = readFileSync("go.mod", "utf8").match(/github\.com\/wowsims\/forever .*?\/\/ (\w+)/)[1];
  const targets = referenceTargets(report, gaps, pin, process.env.SPEC);
  writeFileSync(join(dir, "audit.json"), JSON.stringify({run, targets, policy: gaps.policy}));
}
