# Local development

Use the Go toolchain specified in `go.mod`. The Node version in `.nvmrc` is for site development. The foundation checks run on Go alone. Run the make targets from a Git checkout in a POSIX shell or Git Bash on Windows.

- `make setup` prepares the pinned simulator, installs the project’s Go tools in the Go build cache, and configures the checkout to use the versioned pre-commit hook.
- `make check` verifies gofmt, runs go vet and golangci-lint, then runs every unit and adapter contract test with the embedded item database. CI invokes this target on every push. The hook runs the formatting, vet, and lint steps on the staged sources.

Upstream ships its protobuf schemas and omits generated Go bindings. Setup fetches the exact commit into a separate build directory, generates the bindings with pinned Go tools, and selects the resulting module with a local Go workspace. To update the simulator, change its pseudo-version and adjacent full commit in `go.mod`, match its Go toolchain, and run `make check`.

After `make setup`, set `GOWORK` to the absolute path to `.build/go.work` when running Go commands such as `go test` outside Make. From the repository root in a POSIX shell or Git Bash, run:

```sh
export GOWORK="$PWD/.build/go.work"
```

In PowerShell, run `$env:GOWORK = Join-Path $PWD '.build/go.work'`.

Run `go run -tags=with_db ./cmd/bis` from the repo root to validate the scenario catalog. Add `-output PATH` with a new run directory to export profile versions into `run.json` and upstream base provenance into `specs/<spec>/base.json`.

To search one DPS spec, run `go run -tags=with_db ./cmd/bis -dps mage -output .build/run -as-of 2026-12-07T00:00:00Z`. The search writes `specs/mage/dps.json` after comparing the configured builds and races. Before searching, the command reads the checkout's `results/` publication once and challenges each canonical build with its eligible published gear. Supply the same timestamp to reproduce the new-item flags. Each measurement includes the achieved DPS error and whether it met the configured precision target.

The DPS and threat estimates and average time out of mana come from the precision run. End-of-fight mana is the player's last recorded balance in one fight replayed at the scenario seed. The simulator's aggregate resource totals omit prepull changes to the player's maximum mana.

The DPS acceptance workflow compares each build with its matching upstream gear preset and checks its legal single-slot alternatives. Dispatch `dps-acceptance.yml` in `fast` mode for all DPS specs, or supply a spec ID. The `run:dps-acceptance` PR label also requests these checks. A single build can be exercised with the `spec` and `build` inputs. Run one spec locally with `go test -tags=with_db,nightly -count=1 -timeout=6h -run '^TestDPSAcceptance$/^mage$' ./search`.

Build winners release their bonus jobs independently. The screen leader also releases its race job. Each target saves the gear, suffixes, enchants and measurements needed by its dependents. Parallel workers restore the spec cache and serialize cache merges. The optional `minutes` input shortens the window for starting calls. Continuations retain the logical run ID and revision.

The `run-measurements` artifact holds per-target and per-stage cost in `run.json`. An all-spec fast run also writes `gaps.md` and `gaps.json` using the saved baseline at pin `9c28cd2`. Target artifacts contain the actual winning sets. To audit a completed fast run, select `exhaustive` and supply its final workflow run ID as `reference_run`. Both saved and exhaustive winners are measured at the same seed and precision. An exhaustive dispatch with only a spec and build runs that target through the long continuation workflow.

The scenario-level `rotation` supplies an APL when the resolved base has none. Hunter and Retribution Paladin use this fallback with the pinned upstream defaults. When the base already supplies an APL, `bis` reports that the fallback is unused. Set `builds[].rotation` to select an APL for a specific build.

The shared fight profile supplies tank healing, and the buff profile supplies consumables. `bis` reports any active `base.bridge.healingModel` or `base.bridge.consumables` values these profiles replace. Edit the corresponding profile to change what reaches the sim.

For VS Code, open the repository root and add this to your workspace settings so the Go extension and `gopls` use the generated workspace:

```json
{
  "go.toolsEnvVars": {
    "GOWORK": "${workspaceFolder}/.build/go.work"
  }
}
```
