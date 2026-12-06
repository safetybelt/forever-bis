# AGENTS.md

Instructions for any coding agent (Codex, Claude) working in this repo. Read this file, then `docs/spec.md` and `docs/decisions.md`, before changing anything.

## What this project is

forever-bis computes best-in-slot (BiS) gear lists and tier lists for WoW Forever DPS and tank specs, using [wowsims/forever](https://github.com/wowsims/forever) as a pinned Go dependency. It publishes static JSON and a static site at bis.safetybelt.dev.

## Sources of truth, in order

1. `docs/spec.md`: what we build. If code and spec disagree, the spec wins until a PR changes the spec.
2. `docs/decisions.md`: why things are the way they are. Do not reverse a recorded decision without a PR that adds a new entry superseding it.
3. The GitHub issue you are working on: scope and acceptance criteria for this task.

If these conflict, or the issue asks for something the spec doesn't cover, stop and say so in the PR description instead of guessing.

## How work flows

- One issue per task. Work on a branch named `<issue-number>-<short-slug>`, for example `1-foundation`.
- Open a PR whose description starts with `Closes #<issue>`, and fill in the PR template.
- Stay inside the issue's scope. Anything else you notice goes in the PR's "Follow-ups" section as a proposed issue, not into the diff.
- Never edit `docs/spec.md` or `docs/decisions.md` as a side effect. Spec changes are their own PR that updates both files.
- A PR is mergeable only when CI passes and every acceptance criterion in the issue is checked off.

## Code rules

- Go, using the version upstream's `go.mod` requires.
- Only the `adapter/` package imports `github.com/wowsims/forever`. A test enforces this. Never copy upstream code into this repo.
- Use upstream's public protobuf request and result types and top-level entry points only. No reaching into upstream internals.
- Every sim call sets a deterministic seed derived from the scenario id.
- Config lives in `config/`, never hard-coded. Defaults named in the spec (fight length, pruning K, TMI margin, drift threshold) must be config values.
- Keep packages aligned with the spec's repo layout: `adapter/`, `config/`, `pool/`, `prune/`, `rank/`, `search/`, `tierlist/`, `cmd/bis/`, `results/`, `site/`.

## Local checks (run before every commit)

- `make check` is the single command that lints, vets, formats-checks and tests everything (Go and site). It must pass on your machine before you commit or open a PR. Never push to find out whether code compiles or lints.
- CI runs exactly `make check` too, so a green local run means a green CI run. CI is a backstop, not the way to discover errors.
- The only prerequisites are Go (version from `go.mod`) and Node (version from `.nvmrc`, for the site). All other tools (golangci-lint, formatters, etc.) are pinned in the repo (Go `tool` directives in `go.mod`, `package.json` devDependencies) and run through `make`, so nobody installs them globally.
- `make setup` installs dependencies and a git pre-commit hook that runs the fast part of `make check`.
- If `make check` can't run in your environment, say so in the PR instead of skipping it.

## Testing rules

- Every PR adds or updates tests for what it changes. The spec's Testing section lists the required suites.
- Unit and adapter tests must run in CI on every push in under 10 minutes. Long sim-based checks (beat-the-preset, local optimum, golden scenarios) run in the nightly workflow.
- Never skip, disable or loosen a test to get green. If a test is wrong, say why in the PR.

## Before you finish

- Run `make check` and confirm it passes. Paste its final summary line in the PR.
- Re-read the issue's acceptance criteria and check each one off in the PR.
- Note in the PR which spec sections you implemented.
- List follow-ups and open questions in the PR instead of leaving TODOs in code without an issue number.
