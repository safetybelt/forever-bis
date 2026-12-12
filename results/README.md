# Assembling a published run

Use the same pinned Go workspace and `with_db` build tag as `cmd/bis -dps`.

```sh
GOWORK="$PWD/.build/go.work" go run -tags=with_db ./cmd/bis \
  -assemble run-metadata.json -output results \
  -previous results/runs/previous-run-id \
  artifacts/mage artifacts/rogue
```

Each positional directory may contain list files directly or under `specs/<spec>/`. A file's `spec` must match its directory when using the nested layout. The assembler uses its config and pinned upstream checkout to generate the base provenance and read upstream known issues. Omit `-previous` for a first run. For later runs, pass the previous published directory or its immutable `runs/<run id>/` snapshot. A fresh output directory inherits the history available in the previous directory. An existing output directory keeps its history.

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
