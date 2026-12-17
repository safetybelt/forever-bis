import { readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";
import { pathToFileURL } from "node:url";

// Keep the original bytes around each scalar. Re-serializing parsed JSON
// would also hide whitespace, numeric formatting and property order changes.
function normalizeManifest(data, differentCache) {
  const text = data.toString("utf8");
  JSON.parse(text);
  const scalar = /"(?:\\.|[^"\\])*"|[-\d.eE+]+|[{}[\]:,]|true|false|null/g;
  let durationTotals = false;
  let depth = 0, key, afterColon = false;
  return Buffer.from(text.replace(scalar, token => {
    if (token === "{" || token === "[") {
      if (depth===1 && key==='"duration_runner_seconds"') durationTotals=true;
      depth++;
    }
    else if (token === "}" || token === "]") { depth--; if (depth===1) durationTotals=false; }
    else if (token === ":") { afterColon = true; return token; }
    else if (afterColon) {
      afterColon = false;
      if (depth === 1 && (key === '"run_id"' || key === '"timestamp"')) return '""';
      if ((durationTotals || key === '"wall_seconds"' || key === '"runner_seconds"') && /^-?\d/.test(token)) return "0";
      if (differentCache && ['"sims_run"','"iterations"','"cache_hits"'].includes(key) && /^-?\d/.test(token)) return "0";
    }
    afterColon = false;
    key = token;
    return token;
  }));
}

function tree(root, differentCache) {
  const id = JSON.parse(readFileSync(join(root,"run.json"))).run_id;
  const files = new Map();
  function visit(dir, prefix) {
    for (const entry of readdirSync(dir,{withFileTypes:true})) {
      const path = join(dir,entry.name);
      const name = prefix+entry.name;
      if (entry.isDirectory()) {
        visit(path, name === "runs/"+id ? "runs/<current>/" : name+"/");
      } else {
        const data = readFileSync(path);
        files.set(name, name==="run.json" || name==="runs/<current>/run.json" ? normalizeManifest(data,differentCache) : data);
      }
    }
  }
  visit(root,"");
  return files;
}

export function compareResults(left,right,{differentCache = false} = {}) {
  const a = tree(left,differentCache), b = tree(right,differentCache);
  return [...new Set([...a.keys(),...b.keys()])].sort().filter(key=>!a.has(key) || !b.has(key) || !a.get(key).equals(b.get(key)));
}

if (process.argv[1] && import.meta.url===pathToFileURL(process.argv[1]).href) {
  const differences = compareResults(...process.argv.slice(2));
  if (differences.length) {
    console.error("Files differ:\n"+differences.join("\n"));
    process.exitCode=1;
  } else console.log("Identical results after excluding run identity, timestamp and measured times.");
}
