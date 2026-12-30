const {execFileSync} = require("node:child_process");
const {resolve, join} = require("node:path");
const {mkdtempSync, readFileSync, rmSync} = require("node:fs");
const {tmpdir} = require("node:os");
const {pathToFileURL} = require("node:url");

async function main() {
  const {run} = await import(pathToFileURL(resolve("scripts/dps-target.mjs")).href);
  if (JSON.parse(process.env.TASK).kind === "audit" && process.env.PUBLISH === "true") {
    process.env.PRECISION_RECEIPTS = resolve(__dirname, "receipts.mjs");
  }
  run(undefined, checkpoint => {
    execFileSync("npm", ["ci", "--ignore-scripts", "--no-audit", "--no-fund"], {cwd:__dirname, stdio:"inherit"});
    const client = resolve(__dirname, "receipts.mjs");
    const tmp = mkdtempSync(join(tmpdir(), "singleton-writer-"));
    try {
      const file = join(tmp, "writer.json");
      execFileSync(process.execPath, [client, "restore", checkpoint, file], {stdio:"inherit"});
      const writer = JSON.parse(readFileSync(file, "utf8"));
      process.env.SINGLETON_ALLOWANCE = writer.allowance;
      process.env.SINGLETON_WRITER = JSON.stringify(writer);
      process.env.SINGLETON_WRITER_ID = String(writer.id ?? "");
    } finally { rmSync(tmp, {recursive:true, force:true}); }
    process.env.SINGLETON_RECEIPTS = client;
    process.env.SINGLETON_RECEIPT_NODE = process.execPath;
    return () => execFileSync(process.execPath,[client,"close",checkpoint],{stdio:"inherit"});
  });
}

main().catch(error => { console.error(error); process.exitCode=1; });
