import { readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";

const [stage, directory, selectedSpec] = process.argv.slice(2);
const scenarios = readdirSync("config/scenarios").sort()
  .map(file => JSON.parse(readFileSync(join("config/scenarios", file), "utf8")))
  .filter(scenario => scenario.role === "dps" && (!selectedSpec || scenario.spec === selectedSpec));
if (!scenarios.length) throw new Error(`No DPS scenarios match ${selectedSpec}`);

function readSnapshot(name, spec, build) {
  const data = JSON.parse(readFileSync(join(directory, name, "snapshot.json"), "utf8"));
  if (data.spec !== spec || data.build !== build || !(data.metrics.dps.Mean > 0)) {
    throw new Error(`Invalid ${name} snapshot`);
  }
  return data;
}

const tasks = [];
for (const { spec, builds } of scenarios) {
  if (stage === "specs") {
    tasks.push({ spec, builds: builds.map(({ id: build }) => ({ kind: "build", spec, build, name: build })) });
    continue;
  }

  // Match DPS's strict comparison in catalog order, including exact ties.
  let winner;
  let checkpoint;
  for (const { id: build } of builds) {
    const name = `dps-build-${spec}-${build}`;
    const snapshot = readSnapshot(name, spec, build);
    if (!winner || snapshot.metrics.dps.Mean > winner.metrics.dps.Mean) {
      winner = snapshot;
      checkpoint = name;
    }
  }
  const { build } = winner;
  if (stage === "races") {
    if (winner.challenger_gear) {
      tasks.push({ kind: "race", spec, build, checkpoint, name: `${spec} / race re-search` });
    }
    continue;
  }
  if (stage !== "bonuses") throw new Error(`Unknown acceptance stage ${stage}`);
  const snapshots = [[checkpoint, winner, "default race"]];
  if (winner.challenger_gear) {
    const name = `dps-race-${spec}-${build}`;
    snapshots.push([name, readSnapshot(name, spec, build), "challenger race"]);
  }
  for (const [source, snapshot, race] of snapshots) {
    for (const bonus of snapshot.bonuses ?? []) {
      tasks.push({ kind: "bonus", spec, build, checkpoint: source, bonus, name: `${spec} / ${race} / ${bonus}` });
    }
  }
}
console.log(`tasks=${JSON.stringify(tasks)}`);
