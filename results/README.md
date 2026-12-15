# Assembling a published run

Use the same pinned Go workspace and `with_db` build tag as `cmd/bis -dps`.

```sh
GOWORK="$PWD/.build/go.work" go run -tags=with_db ./cmd/bis \
  -assemble run-metadata.json -output results \
  -previous results/runs/previous-run-id \
  artifacts/mage artifacts/rogue
```

Pass at least one input directory. Each directory must contain a list file directly or under `specs/<spec>/`. An empty assembly fails before writing any output. A file's `spec` must match its directory when using the nested layout. The assembler uses its config and pinned upstream checkout to generate the base provenance and read upstream known issues.

Omit `-previous` for a first run. For later runs, pass the previous complete run's published directory or its `runs/<run id>/` snapshot. Either form imports the full archive into a fresh output directory. The selected run supplies the baseline for `changes.json`. To continue an incomplete run, reuse its run ID and supply the full set of results available so far. This replaces its snapshot and the latest tree. Once the run is complete, its snapshot is immutable.

Provide a stable `run-metadata.json` for each run. `commit` is the full repository commit. The assembler reads `upstream_commit` from the pinned checkout and checks any caller-supplied value against it.

```json
{
  "run_id": "run-123",
  "timestamp": "2026-12-12T20:00:00Z",
  "commit": "0123456789abcdef0123456789abcdef01234567",
  "status": "complete",
  "wall_seconds": 600,
  "runner_seconds": 1000,
  "targets": {
    "mage/fire/build": {
      "wall_seconds": 600,
      "runner_seconds": 600,
      "sims_run": 2,
      "iterations": 40000,
      "cache_hits": 4,
      "stages": {
        "alternatives": {
          "wall_seconds": 600,
          "runner_seconds": 600,
          "sims_run": 2,
          "iterations": 40000,
          "cache_hits": 4
        }
      }
    }
  }
}
```

When supplying results from an earlier run, `source_runs` maps each carried spec to its source run ID. `change_reason` can supply a known cause such as `weekly_full_run` or `config_change`. The assembler otherwise uses upstream commit, phase, and profile version changes when it can identify a cause.

The assembler validates the generated files against the schemas in `schemas/` before writing. It writes the latest files and a byte-identical copy under `runs/<run id>/`. Configured lists without result files are `pending`. Tier boundaries in `config/tierlist.json` measure percentage behind each ranking's leader. Specs tied within the combined 95% error margin share a rank and the tier of the highest score in their tie group.

Both tank lists record `best.constraints.crit_immune` as `true`. The threat list records `tmi_max` and `tmi_margin_pct`, the ceiling and its percentage margin above the survivability set's TMI. The survival list records `tps_min` and `tps_rule`, the floor derived from the top DPS spec and the aggro rule used (`melee_110` or `ranged_130`). DPS lists omit `constraints`. The tank fixtures use example thresholds until #7 supplies them.

## Manual DPS publish

Dispatch the **DPS run** workflow with `publish` enabled. Leave `specs` empty for all DPS specs, or supply comma-separated scenario IDs to refresh a subset at the published pin and settings. The logical run's start time controls new-item flags across continuations. Set `as_of` to its RFC3339 value to reproduce those flags on another dispatch.

Finished targets carry their dependencies, quality checks and simulation outputs. To compose downloaded winner artifacts locally, unpack each under its target ID and run `cmd/bis -compose <spec> -targets <directory> -output <list directory>` with the frozen workspace. The publish workflow assembles these lists on the current main checkout and opens a results PR. Failed quality checks appear first in a draft PR. Review the Vercel preview before merging.

Compare two published trees with `node scripts/compare-results.mjs <first> <second>`. The comparison includes list bytes, cache and simulation counts, and history. It normalizes the current archive directory name, run identity, timestamp and timing values.

If a publish job fails, open the failed workflow run and choose **Re-run failed jobs**. This retries the failed jobs within the same logical run and reuses completed work. If the results branch or its pull request already exists, the publish step checks the branch contents and reuses the open PR. A CI dispatch warning appears in the job summary. To retry that check, dispatch **CI** on the results branch.

If the failed run cannot be recovered, dispatch **DPS run** again with `publish` enabled and the original spec selection. Leave `logical` and `previous` empty to start a new logical run. Use the same revision and `as_of` to reproduce the inputs. Matching simulation cache entries can be reused. Dispatch subsets from main. After a schema change, leave `specs` empty to regenerate every DPS list.

The nightly **DPS cache replay** workflow assembles DPS Priest once and then twice more using the warmed simulation cache. Each warm pass must finish without running a new simulation. The two warm results trees must match under the comparison above. The initial pass can also differ in simulation counts, iterations and cache hits in its run manifests.
