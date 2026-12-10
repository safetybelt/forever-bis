import assert from "node:assert/strict";
import { mkdtempSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { continuation, trim } from "./dps-segment.mjs";

test("unfinished final segment dispatches; the continuation limit retains work for manual resume", () => {
  assert.equal(continuation(false, 0, 3), "dispatch");
  assert.equal(continuation(false, 2, 3), "dispatch");
  assert.equal(continuation(false, 3, 3), "issue");
  assert.equal(continuation(true, 3, 3), "complete");
});

test("trim expires unused runs then removes oldest use until under budget", t => {
  const dir = mkdtempSync(join(tmpdir(),"bis-cache-"));
  t.after(() => rmSync(dir,{recursive:true,force:true}));
  writeFileSync(join(dir,"runs.json"), JSON.stringify(["old","prior"]));
  for (const [id,bytes] of [["old",10],["prior",600000],["current",600000]]) {
    writeFileSync(join(dir,id+".sim"), JSON.stringify({LastUsed:id})+"\n"+"x".repeat(bytes));
  }
  trim(dir,"current",{keep_runs:2,max_mb_per_spec:1});
  assert.deepEqual(readdirSync(dir).sort(), ["current.sim","runs.json"]);
});
