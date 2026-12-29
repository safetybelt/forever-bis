const {execFileSync} = require("node:child_process");
const {resolve} = require("node:path");
const {pathToFileURL} = require("node:url");

async function main() {
  const {run} = await import(pathToFileURL(resolve("scripts/dps-target.mjs")).href);
  run(undefined, checkpoint => {
    execFileSync("npm", ["ci", "--ignore-scripts", "--no-audit", "--no-fund"], {cwd:__dirname, stdio:"inherit"});
    const client = resolve(__dirname, "receipts.mjs");
    execFileSync(process.execPath, [client, "restore", checkpoint], {stdio:"inherit"});
    process.env.SINGLETON_RECEIPTS = client;
    process.env.SINGLETON_RECEIPT_NODE = process.execPath;
  });
}

main().catch(error => { console.error(error); process.exitCode=1; });
