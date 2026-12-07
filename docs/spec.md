# forever-bis: BiS & Tier List Engine Spec

Last updated: 2026-12-07. This file is the source of truth for the project. Codex sessions and GitHub issues reference its sections by heading.

## Overview

We will build a standalone engine that publishes best-in-slot (BiS) gear lists and a tier list for every WoW Forever DPS and tank spec. It reuses the [wowsims/forever](https://github.com/wowsims/forever) simulator as a pinned Go dependency and regenerates results automatically when upstream or the game changes.

**Goals**

- True BiS from gear available today, for every DPS spec and every tank spec.
- For each slot, every viable alternative with its % loss versus BiS and its source (raid, dungeon, crafted, PvP, reputation, world drop).
- For tanks, two lists: max TPS above a survivability floor, and max survivability above a TPS floor.
- Several talent builds per spec, compared with their trade-offs (damage, threat, mana) shown, plus a comparison of every eligible race.
- A tier list of all DPS specs and tank specs at their current BiS.
- Nightly regeneration that tracks upstream wowsims and new items without manual work.

**Non-goals**

- Healers. Upstream healer specs are still tracked as incomplete, and healing output depends on raid damage we can't standardize.
- Future or unreleased phases. WoW Forever releases phases unpredictably, so only items available now count.
- Per-player sims (Raidbots-style). Upstream's own Bulk tab already covers that.
- A fork of wowsims. We consume it as a library and never patch it locally.
- World buffs. They don't function in raids on WoW Forever, so no list includes them.

**How this spec is used**

This spec is the source of truth for Codex sessions. Each milestone in the Milestones section has a GitHub issue that quotes the relevant sections and lists its acceptance criteria. No milestone ships as a throwaway version: each is built to this spec in full.

## Architecture

The engine is a separate Go project that imports `github.com/wowsims/forever` as a pinned module. Upstream is never forked or patched, and only one adapter package calls it.

```mermaid
flowchart LR
  subgraph nightly["Nightly GitHub Actions run, one job per spec"]
    S[Scenarios<br/>builds, profiles] --> P[Item pool<br/>phase + overrides] --> PR[Pruning<br/>stat weights, top K] --> SE[Search<br/>rank, then reforge]
    SE --> A[Alternatives<br/>slot swaps, talents, races] --> T[Tier list<br/>ties by error margin] --> J[JSON results<br/>versioned per run] --> W[Static site<br/>Vercel]
  end
  nightly <-->|all upstream calls| AD[Upstream adapter: wowsims/forever, pinned Go module<br/>item database · stat weights · raid sim · bulk ranker · reforge optimizer]
```

Each nightly job runs the pipeline for one spec. The tier list step waits for every spec, then the site is rebuilt from the JSON.

**Repo layout**

- `adapter/`: the only package that imports upstream.
- `config/`: scenarios, fight profiles, buff profiles, item overrides.
- `pool/`, `prune/`, `rank/`, `search/`, `tierlist/`: pipeline stages.
- `cmd/bis/`: the CLI the nightly workflow runs.
- `results/`: published JSON, with `runs/` history.
- `site/`: the static site.
- `.github/workflows/`: CI and nightly runs.

## Scenarios and configuration

Every published result comes from a scenario: one spec, one talent build, one rotation, one fight profile. Scenarios are config files checked into our repo, layered over an upstream base for the spec, so upstream fixes to defaults flow through automatically.

**Scenario base (fallback chain)**

Upstream is moving each spec's defaults into a single `ui/specs/<class>/<spec>/defaults.siml`, but at our pinned commit (and upstream's default branch on 2026-12-06) only 6 of our 14 specs have one. Each scenario's base therefore comes from the first source in this chain that exists at the pinned commit:

1. `siml`: the spec's `defaults.siml`.
2. `build`: an upstream build file under `ui/specs/<class>/<spec>/builds/` (`*.build.json` or `*.siml`) that holds a complete player setup. The scenario names which file.
3. `presets`: upstream's preset gear file (`gear_sets/`) and APL file (`apls/`), named by path, plus a `bridge` block in our scenario file for the settings upstream keeps only in TypeScript (`spec.ts`, `presets.ts`): race, professions, spec options, talents, other settings such as distance, reaction time and channel clip delay, and for tanks the tank assignment. The tank healing model is not a bridge value: the fight profile always supplies it (see Fight profiles).

Rules for the chain:

- Every upstream file is read from the pinned module by path. Config validation fails loudly if a named file is missing at the pin.
- Every value in a `bridge` block cites where it was copied from: upstream path and commit. Bridge values are config, not upstream code, so they don't break the never-copy-upstream-code rule.
- Specs whose upstream UI default is a simple (non-APL) rotation use the APL file the scenario names, so every spec runs an APL.
- The chain is evaluated on every run. When a spec gains `defaults.siml`, it moves to `siml` automatically, its `bridge` block is ignored, and the run opens a GitHub issue to delete the now-unused bridge values and review the change.
- Our own profiles (fight, buffs and consumables) and talent builds always layer on top of the base, whichever source it came from.
- A `bridge` block holds only settings that our profiles and talent builds don't supply. A bridge value that a profile overrides never reaches the sim, so it is not required, and `bis` warns when one is present so it can be deleted.
- Every result records its base source (`siml`, `build` or `presets`) and the upstream files it used, and the site shows a note on specs not built on `defaults.siml`.

**Scenario contents**

- Spec, and the races that can play it, grouped by faction. Every class has eligible races on both factions, and some items can only be equipped or obtained by one faction (see Pool construction), so each faction gets its own BiS. Each faction's BiS is searched on that faction's default race: the upstream base race for its own faction, and for the other faction a race our scenario config names. Every other eligible race is compared within its faction (see Race comparison).
- Race to faction mapping: a config table that maps every race to Alliance or Horde. Upstream records this mapping only in TypeScript (`raceToFaction` in `ui/sim/proto/utils.ts`), so the table cites that path and the pinned commit, like a bridge value. Config validation fails if an eligible race has no faction, or if a faction with eligible races has no default race.
- Professions: the scenario's two professions, from its base (or `bridge` block). They decide which profession-restricted items BiS can use (see Pool construction).
- Candidate talent builds: 2 to 4 per spec, each with a name and a one-line purpose (for example "max damage" or "mana-efficient").
- Rotation: upstream's default APL for the spec unless a build needs its own.
- Fight profile reference (below).
- Raid buffs, debuffs and consumables profile reference (below).
- Role: `dps` or `tank`.

**Fight profiles (shared, configurable)**

| Setting | Initial default | Notes |
| --- | --- | --- |
| Fight length | 180 s ± 15 s (placeholder) | Revised from logs once raid releases |
| Targets | 1 | Cleave profile can be added later as a second list |
| Execute range | Upstream default | |
| Tank boss damage | Upstream default tank encounter | Revised from logs per raid tier |
| Tank healing model | Upstream healing model defaults | Same healing for every tank, so tanks compare fairly. The only source of the healing model; it overrides any base value |

Every published page prints the fight profile it was simmed with, and the profile's version id.

**Buffs and consumables profiles**

One standard raid profile (full raid buffs, standard consumables) is the default. World buffs are always excluded, because they don't function in raids on WoW Forever.

**Availability rules**

- An item is available if its phase in upstream's item database is at or below the configured current phase.
- A manual override file can force-include or force-exclude item ids, each with a reason and a date.
- Items new to upstream's database (from its first-seen tracking) are highlighted for one week on the site.

## Item pool and pruning

The search only works if the candidate pool is small, but pruning must never drop an item that could be BiS. Pruning therefore uses stat weights for plain-stat items and keeps every item stat weights can't judge.

**Pool construction (per spec and faction)**

Each spec gets one pool per faction that has eligible races for it.

1. Start from upstream's item database (shipped inside the Go module).
2. Keep items the class can equip, in slots the spec uses, that pass the availability rules and the faction and profession rules below.
   - Faction: drop items whose `faction_restriction` is the other faction (232 available items at the pin, 50 of them epic). Also drop items whose every listed source is locked to the other faction (a quest, vendor or reputation source whose side is the other faction; 468 available items at the pin, mostly quest rewards). An item with any source that has no side, or with no listed source (`unknown`), stays in both factions' pools. Until upstream supplies binding (#50), a side-locked BoE item that could cross factions through the neutral auction house is still dropped; once binding is available, other-faction BoE items stay in the pool.
   - Profession: items with `required_profession` stay in the pool with a `requires_profession` flag holding the profession and skill rank. Only items whose profession is one of the scenario's two professions can be part of a searched set. The others are measured in the alternatives step only (see Search), so readers see what a profession item would be worth.
3. Random suffixes: an item with `random_suffix_options` enters the pool once per suffix option, as its own candidate identified by item id and suffix id. It never enters without a suffix, because in game the item always has one and upstream sims a missing suffix as no suffix stats. A candidate's stats are what upstream computes for that item and suffix: the suffix's stat allocation scaled by the item's random property points and rounded, its flat pseudo-stats, and the reduced caster weapon damage when the suffix calls for it. The adapter gets these from upstream's `ComputeStats` entry point, or computes them from upstream's database fields and proves them equal to `ComputeStats` in an adapter contract test. Every suffix id an item lists must exist in upstream's suffix table, or pool construction fails loudly. Unique-equipped and unique-category rules apply per item id, whatever the suffix.
4. Attach source metadata from the database. Categories: raid (with boss), dungeon, crafted (with profession), PvP, reputation (with faction and standing), world drop, quest, vendor, and `unknown` for items upstream lists no source for. An item can have several sources.
   - Binding (BoP or BoE) for crafted items and PvP rank for PvP items are shown only when upstream's item database supplies them. At the pinned commit it supplies neither, so binding is recorded as `unknown` and PvP rank is left out. We take both from upstream only, never from a hand-kept list or another site (#50 watches for them).
5. Attach an `unsimulated_effect` flag from upstream's missing-effects list and its "manual implementation required" markers.
6. Apply unique-equipped and unique-category rules.

**Pruning**

1. Compute stat weights for the scenario at its current best gear (DPS for DPS specs; TPS and TMI for tanks).
2. Score every candidate by stat weights. Keep the top K items per slot (K = 8 to start, configurable; 16 for rings and trinkets). The suffix candidates of one item count as one item toward K, and a kept item keeps its top S suffix candidates by score (S = 3, configurable), so one item's suffixes can't crowd other items out and a near-tie between suffixes (for example near a hit cap) survives to the sim.
3. Always keep, regardless of score: items with procs or on-use effects, set pieces whose set could be completed, weapons (speed matters), and every item with the `unsimulated_effect` flag. A must-keep item with suffixes keeps its top S suffix candidates.
4. Always keep the best candidate from each source category per slot, so the alternatives list covers every source. `unknown` counts as a category here.
5. Items flagged `requires_profession` whose profession the scenario lacks skip pruning: they never enter search and are always kept for the alternatives step.
6. Re-run pruning once with weights computed at the new BiS. If the pool changes, search again (at most 2 rounds).

**Enchants**

Each slot's candidate enchants come from upstream's enchant data, filtered to available ones. The search treats enchants as part of each candidate.

## Search

Search finds the best full set for each scenario and objective, then measures every alternative against it. DPS uses upstream's bulk ranker directly. Tanks use our own ranker until upstream's ranker can rank on other metrics.

**Objectives**

| List | Maximize | Constraints |
| --- | --- | --- |
| DPS BiS | DPS | None |
| Tank: threat | TPS | Crit-immune (hard). TMI within X% of that tank's survivability-list set (X = 15, configurable) |
| Tank: survivability | Lower TMI | Crit-immune (hard). TPS high enough to hold aggro against the tier list's top DPS spec at BiS (110% melee, 130% ranged rule) |
| Tank: DPS (optional) | DPS | Crit-immune |

Chance of death is reported beside TMI on every tank result. It is never the ranking metric.

**Pluggable ranking metric**

Our ranker is an interface: `Rank(candidates, metric, constraints)`. Implementation A calls upstream's bulk ranker (DPS only today). Implementation B is ours: staged successive halving over upstream's single-sim API, ranking on any metric with constraints. When upstream adds metric choice to its bulk ranker, we switch to it after a side-by-side run shows both pick the same sets.

**Pipeline per scenario**

The pipeline runs once per scenario and faction, on that faction's pool and default race. A candidate is always an item id plus its suffix id (zero for items without suffixes): ranking requests, reforge requests, swaps and outputs all carry both, using upstream's `ItemSpec.random_suffix` field.

1. Build and prune the pool.
2. Rank combinations for the objective at low precision; narrow; re-rank survivors at high precision (target ±0.1% on the metric).
3. Run upstream's reforge optimizer on the top 5 and re-sim them.
4. Pick the winner. Ties within the error margin are both shown, flagged as a tie.
5. Alternatives: for every slot and every pool candidate (each kept suffix of an item is its own alternative), swap it into the winner, re-optimize enchant and reforge for that slot, and sim at high precision. Record % change on the objective metric and on the secondary metrics. Profession items the scenario can't use are swapped in the same way and flagged `requires_profession`; they never become BiS.
6. Set bonuses: a swap that breaks a set records the bonus lost. For each set, also sim "best set without this set bonus" so the cost of skipping the set is explicit.

**Talent comparison**

Run the pipeline for each candidate build, per faction. Publish the best build's BiS as that faction's BiS. For every other build, show its BiS result as % behind on the objective, plus secondary metrics: mana left at fight end, time spent out of mana, TPS (DPS specs) or DPS (tanks).

**Race comparison**

For each spec and faction, every eligible race of that faction is simmed on that faction's BiS from the winning talent build, with reforges re-optimized for that race (racials can shift hit and expertise caps). Races never borrow the other faction's set, because it may hold items they can't equip or obtain. Each race shows its % difference on the objective metric, with the error margin. If another race beats its faction's default by more than the error margin, the full search is rerun for that race and its own BiS is published alongside. This adds roughly one sim per race per spec, plus at most one extra full search per faction.

**Determinism**

Every sim sets a fixed random seed derived from the scenario id and faction, so a rerun with the same inputs gives identical numbers.

## Outputs and data model

Each run writes versioned JSON files that the site renders as-is. The JSON is the product; the site is a viewer over it.

**Files per run**

| File | Contents |
| --- | --- |
| `run.json` | Run id, timestamp, upstream commit, our commit, fight and buff profile versions, current phase |
| `specs/<spec>/<faction>/<list>.json` | One per spec, faction (`alliance`, `horde`) and list (dps, tank-threat, tank-survival): winning set, metrics with error, talent build, race, alternatives, talent comparison, race comparison within the faction |
| `tierlist.json` | Every DPS spec and every tank spec at BiS: metric, error margin, rank, ties |
| `changes.json` | Differences from the previous published run, and why (upstream change, new item, config change) |
| `warnings.json` | Items with unsimulated effects that appear in any result; spec known issues copied from upstream |
| `specs/<spec>/base.json` | The scenario base source (`siml`, `build` or `presets`), the upstream files it used, and for `presets` every bridge value with its citation |

**Each item entry carries**

- Item id, random suffix id and suffix name (for items with suffixes), display name (item name plus suffix name, for example "Runed Ring of the Tiger"), slot, ilvl, enchant, reforge. Results and `changes.json` identify an item by item id plus suffix id.
- Source: category, and the raid and boss, dungeon, profession (with BoP or BoE when upstream supplies it), faction and standing, vendor, or PvP rank (when upstream supplies it).
- For alternatives: % change on the objective metric, with its error margin; secondary metric changes; set bonus lost, if any.
- Flags: `unsimulated_effect`, `new_item`, `tie_with_bis`, and `requires_profession` (with profession and skill rank) on profession-restricted items.

**Tier list**

One ranking of DPS specs by DPS at BiS, and one of tank specs by TPS on the threat list, each showing the error margin. A spec ranks on its better faction's BiS, and the tier list shows both factions' values and which is better. Specs whose difference is inside the error margin share a tier. Tier boundaries are config, not hand-picked per run.

**History**

Every published run is kept under `runs/<run id>/`, so any past BiS list or tier list can be reproduced and diffed.

## Site, automation and hosting

Everything runs on free tiers: GitHub Actions computes, Vercel (Hobby) serves a static site at bis.safetybelt.dev from this public repo, and results are plain JSON shipped as static files. Nothing uses blob storage.

**Compute: GitHub Actions**

- The code repository is public, because standard GitHub-hosted runners are free in public repositories ([GitHub docs](https://docs.github.com/en/billing/concepts/product-billing/github-actions)).
- A nightly workflow fans out one job per spec and faction using a build matrix, so they run in parallel.
- Run order respects dependencies: DPS specs first, then the tier list's top DPS sets the tanks' TPS floor, then tank survivability lists, then tank threat lists.
- A run is skipped when nothing relevant changed (same upstream commit, same item database, same config).
- A manual "run now" trigger exists for config changes.

**Site: Vercel**

- A static site built from the JSON and deployed by Vercel's Git integration on every push to the main branch. Hobby allows 100 deploys a day and 100 MB per deploy; we deploy only the latest results, and full run history stays in the repo ([Vercel limits](https://vercel.com/docs/limits)). Hobby can't connect to repos owned by a GitHub organization, so the repo lives under a personal account. Hobby is non-commercial only; adding ads or donations-for-perks later would need Pro or another host.
- Pages: tier list; one page per spec with BiS, per-slot alternatives table, talent comparison, race comparison, and warnings, with an Alliance/Horde toggle that opens on the faction of upstream's default race (item names include their suffix, and profession items show "Requires <profession> <rank>"); a changes page; a methodology page listing fight profiles and assumptions.
- Every page shows the upstream wowsims version it was simmed with and a visible link to wowsims, as their MIT license notice asks.
- During development the subdomain simply isn't shared. Launch means announcing it.

**Publishing gate**

A run publishes automatically only if all tests pass and no result moved more than the drift threshold (see Testing). Otherwise the results go to a review branch and the run opens a GitHub issue summarizing what moved.

## Upstream sync and watch list

We depend on [wowsims/forever](https://github.com/wowsims/forever) as a pinned Go module and bump the pin nightly behind tests. Upstream ships roughly 2,500 to 3,400 commits a month (Sep to Nov 2026), so the code must touch as few upstream internals as possible.

**Rules**

- Import only upstream's public request and result types (protobuf messages) and top-level entry points: raid sim, stat weights, compute stats, bulk sim, reforge optimizer, item database loader. All upstream calls go through one adapter package in our repo.
- Never copy upstream code into our repo. If we need a change upstream, we propose it there.
- The nightly job bumps the pin to upstream's latest commit, runs our tests, and only then runs sims.
- If the bump breaks the build or tests, the run keeps the old pin, publishes nothing new, and opens a GitHub issue with the failure.

**Watch list**

Each run reports changes since the last pin in these upstream areas:

| Upstream area | Why it matters |
| --- | --- |
| `proto/api.proto`, `proto/common.proto` | Our adapter's contract |
| `sim/core/bulk` | Bulk ranker; watch for tank metric support (the TODO in `ranking.go`) |
| `sim/core/reforge_optimizer` | Reforge results |
| `assets/database` | New items, phase changes, first-seen dates |
| `ui/sim/constants/missing_effects_auto_gen.ts` | Items gaining or losing simulated effects |
| `ui/specs/*/*` presets, APLs, known issues | Default rotations and builds; spec caveats we surface |
| `ui/specs/*/*/defaults.siml`, `builds/`, `spec.ts`, `presets.ts` for specs on `build` or `presets` bases | A new `defaults.siml` switches the spec's base; a changed `spec.ts` or `presets.ts` may make bridge values stale |
| Tank class files (druid, warrior, paladin) | Threat values still awaiting in-game verification |
| `ui/sim/proto/utils.ts` (`raceToFaction`) | Source of our cited race to faction table |

**Open upstream issues to track**

- [#964 Measured proc rates on Forever](https://github.com/wowsims/forever/issues/964): can reshuffle trinket and weapon rankings.
- [#58 Enchants the sim cannot model yet](https://github.com/wowsims/forever/issues/58).
- [#59 Stat weights for percent stats](https://github.com/wowsims/forever/issues/59): affects our pruning.
- [#36 Implement all known buffs and debuffs](https://github.com/wowsims/forever/issues/36).
- Per-spec tracking issues still open, including [#10 Protection Paladin](https://github.com/wowsims/forever/issues/10).

When upstream adds metric choice to its bulk ranker, a dedicated milestone switches tank ranking to it (see Milestones).

## Testing and validation

Tests prove two things: the code does what this spec says, and the published BiS really is best within the sim's error margin. Every test below is required before the first public launch.

| Test | What it checks | Pass criterion |
| --- | --- | --- |
| Unit: pool rules | Class, slot, phase, overrides, unique-equipped (per item id across suffixes), faction restriction, other-faction-only sources, profession flag, one candidate per random suffix | Fixture items land in or out of each faction's pool, with the right suffix candidates and flags, exactly as expected; an unknown suffix id fails pool construction |
| Unit: pruning | Must-keep rules (procs, sets, weapons, unsimulated effects, best per source, unusable profession items), suffix candidates counting once toward K with the top S kept | No must-keep item is ever pruned, on fixture pools |
| Unit: ranker | Successive halving with constraints | On a synthetic scoring function, finds the known optimum and respects constraints |
| Adapter contract | Our adapter against the pinned upstream | Round-trips a raid sim, stat weights, bulk sim and reforge request for one spec per class; random-suffix candidate stats equal upstream's `ComputeStats` |
| Beat the preset | Our BiS vs upstream's preset BiS gear set, where one exists | Ours sims at least as high, within the error margin. Lower = search bug |
| Local optimum | Every single-slot swap of the winner | No swap beats it by more than the error margin |
| Determinism | Same inputs, two runs | Identical JSON output |
| Tank constraints | Tank list winners | Crit-immune; meets the TMI or TPS floor stated for its list |
| Drift gate | Each run vs the last published run | Any metric moving more than 3% (configurable) holds publishing for review |
| Unit: scenario base | Fallback chain on fixture spec directories | Picks `siml`, then `build`, then `presets`; fails on a missing named file or an uncited bridge value; ignores the bridge once `defaults.siml` exists |
| Golden scenarios | 3 fixed scenarios (one caster, one melee, one tank) with frozen pins | Exact match to stored results; updated only on purpose |

**Spot checks before launch**

Compare our BiS for each spec against Mythicsims and community guides. Every disagreement gets a written explanation on the methodology page or a bug fix.

**Local-first checks**

`make check` runs every lint, format check, vet and unit/adapter test for Go and the site, and must pass locally before any commit. CI runs the same target, so CI only confirms what already passed locally. Prerequisites are only Go and Node at pinned versions; every other tool is pinned in the repo and invoked through `make`. `make setup` installs dependencies and a pre-commit hook running the fast checks.

**Test runtime**

Unit and adapter tests run on every push in under 10 minutes. Beat-the-preset, local-optimum and golden scenarios run nightly as part of the publishing gate.

## Milestones

Ten milestones, each one Codex prompt and one GitHub issue (#1 to #10), built in order and each to final spec. A milestone is done only when its acceptance criteria pass in CI.

| # | Milestone | Depends on | Acceptance criteria |
| --- | --- | --- | --- |
| 1 | Repo, Go module, upstream adapter, CI | None | Adapter contract tests pass; pinned upstream commit recorded; CI runs on push |
| 2 | Scenario and profile config | 1 | Every DPS and tank spec has a scenario with 2 to 4 builds; config validates; profiles versioned |
| 3 | Item pool and availability | 1, 2 | Pool unit tests pass; source metadata and unsimulated-effect flags present on every item |
| 4 | Stat weights and pruning | 3 | Pruning unit tests pass; must-keep rules hold on every spec's real pool |
| 5 | Ranker (pluggable, constrained) | 1 | Ranker unit tests pass; upstream bulk ranker and our ranker agree on DPS for 3 specs |
| 6 | DPS pipeline: BiS, alternatives, sets, talents, races | 4, 5 | Beat-the-preset and local-optimum pass for every DPS spec; determinism test passes |
| 7 | Tank pipeline: threat and survivability lists | 6 | Tank constraint tests pass; local optimum holds per list |
| 8 | Tier list and output JSON | 6, 7 | JSON matches the data model; tier ties follow the error margin rule |
| 9 | Static site | 8 | Every page in Site renders from fixture JSON; wowsims credit link present |
| 10 | Nightly automation, drift gate, publishing | 8, 9 | Full nightly run completes on GitHub Actions; drift gate holds a seeded regression; issue opened on failure |

**Planned follow-up milestone**

11 (issue #11): Switch tank ranking to upstream's bulk ranker once it supports metric choice. Done when a side-by-side run picks the same tank sets.

## Open items

Each open item has a recommendation; the spec assumes the recommendation until decided otherwise. Decision issues are labeled `type:decision`.

| Item | Recommendation |
| --- | --- |
| Fight length default | 180 s is a placeholder; replace with a median from logs once the raid is out |
| Survivability floor X | 15% TMI margin; tune after seeing first tank results |
| Cleave or multi-target lists | Out of scope for launch; the fight profile format already supports it |
| Consumables tiers | One standard profile at launch |
| Monetization | Launch free. Revisit after launch: donations first, supporter perks later. Before any paid feature, check Blizzard's fan content policy and move off Vercel Hobby (non-commercial) |

## Risks

| Risk | Impact | Mitigation |
| --- | --- | --- |
| Items with unsimulated effects | Some endgame items (Scarab Brooch, Kezan's Unstoppable Taint, Vanquished Tentacle of C'Thun, Jagged Obsidian Shield) are undervalued | Never pruned; always flagged on the site; nightly run picks up upstream fixes |
| Unverified tank threat values | About 74 upstream TODOs await in-game checks, many on threat | "Threat partly unverified" note on tank pages until they close |
| Rotation quality | Tier list partly measures APL quality, not only class strength | Show upstream known issues per spec; spot checks against logs |
| Missing upstream defaults | 8 of 14 specs have no `defaults.siml`, so their bridge values can drift from upstream's UI defaults | Fallback chain with cited bridge values; watch list flags changes to the cited files; automatic switch once `defaults.siml` lands |
| Upstream churn | A pin bump breaks our build | Single adapter package; keep old pin on failure; issue opened automatically |
| Compute time | A spec exceeds GitHub's 6-hour job limit; per-faction BiS doubles the work | One matrix job per spec and faction; tune pruning K, S and precision; split talent builds into separate jobs |
| Tank floor circularity | Tank floors depend on DPS and on each other | Fixed run order: DPS, tier list, tank survivability, tank threat |
