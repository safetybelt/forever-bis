# forever-bis: BiS & Tier List Engine Spec

Last updated: 2026-12-19. This file is the source of truth for the project. Codex sessions and GitHub issues reference its sections by heading.

## Overview

We will build a standalone engine that publishes best-in-slot (BiS) gear lists and a tier list for every WoW Forever DPS and tank spec. It reuses the [wowsims/forever](https://github.com/wowsims/forever) simulator as a pinned Go dependency and regenerates results automatically when upstream or the game changes.

**Goals**

- True BiS from gear available today, for every DPS spec and every tank spec.
- For each slot, the best alternatives with their % loss versus BiS and their source (raid, dungeon, crafted, PvP, reputation, world drop): the top 5 overall, the top 3 from each source and the top 5 each faction can use, chosen from every candidate in the kept pool (see Pruning and Alternatives selection). When the BiS uses a two-hander, the best one-hand main hand and off hand pair is shown with its % loss, and the other way round.
- For tanks, two lists: max TPS above a survivability floor, and max survivability above a TPS floor.
- Several talent builds per spec, compared with their trade-offs (damage, threat, mana) shown, plus a comparison of every eligible race. A reader can view any build's BiS on any eligible race, not only the best build on the best race (see Spec page layout, item 15).
- A DPS tier list at three, five and seven minutes, with every build on its best race at that duration. Five minutes uses the canonical BiS results. Three and seven minutes compare fixed sets. The tank tier list uses threat BiS when tank results become available (see Tier list).
- Nightly regeneration that tracks upstream wowsims and new items without manual work, finishing overnight: a fast full search, and reuse of earlier work so a night with few changes costs few sims (see Search cost and Incremental runs and simulation cache).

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
    S[Scenarios<br/>builds, profiles] --> P[Item pool<br/>main database, phase, overrides] --> PR[Pruning<br/>stat weights, top K] --> SE[Search<br/>rank, then enchants]
    SE --> A[Alternatives<br/>slot swaps, talents, races] --> T[Tier list<br/>ties by error margin] --> J[JSON results<br/>versioned per run] --> W[Static site<br/>Vercel]
  end
  nightly <-->|all upstream calls| AD[Upstream adapter: wowsims/forever, pinned Go module<br/>item database · stat weights · raid sim · bulk ranker · enchant optimizer]
```

Each nightly job runs the pipeline for one spec. The tier list step waits for every spec, then the site is rebuilt from the JSON. Until nightly automation exists, the manual publish run (see Site, automation and hosting, Manual publish run) runs the same pipeline on demand and publishes through a results pull request.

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

- Spec, and the races that can play it. BiS is searched on the spec's default race (the one upstream presets use) and uses every item the class can equip, whatever faction or profession it needs; restricted items are flagged and the alternatives show the cost of going without them (see Restricted items). Every other eligible race is compared (see Race comparison).
- Race to faction mapping: a config table that maps every race to Alliance or Horde, used to show which races can use a faction-flagged item. Upstream records this mapping only in TypeScript (`raceToFaction` in `ui/sim/proto/utils.ts`), so the table cites that path and the pinned commit, like a bridge value. Config validation fails if an eligible race has no faction.
- Professions: the scenario's two professions, from its base (or `bridge` block). They are the starting professions for every sim; a searched set that needs other professions swaps them in (see Restricted items).
- Candidate talent builds: 2 to 4 per spec, each with a name, a one-line purpose (for example "max damage" or "mana-efficient") and optionally a `screen_group` override (see Talent build screening).
- Rotation: upstream's default APL for the spec unless a build needs its own.
- Fight profile reference (below).
- Raid buffs, debuffs and consumables profile reference (below).
- Role: `dps` or `tank`.
- Page notes (optional): short notes the spec page shows under its header, each with a reason, for limits of the sim that readers would otherwise take for a bug (for example Enhancement's dual wield note, see Weapons: two-handers and one-hand pairs).

**Fight profiles (shared, configurable)**

| Setting | Initial default | Notes |
| --- | --- | --- |
| DPS fight length | 300 s ± 15 s (`raid-v3`) | Canonical single-target DPS search and default tier view. The other tier views use 180 s and 420 s with the same ±15 s variation |
| Targets | 1 | Cleave profile can be added later as a second list |
| Execute range | Upstream default | |
| Tank boss damage | Upstream default tank encounter | Revised from logs per raid tier |
| Tank healing model | Upstream healing model defaults | Same healing for every tank, so tanks compare fairly. The only source of the healing model; it overrides any base value |

For 1.0 the new DPS profile applies to gear search (including screening and challenger searches), build and race comparisons, alternatives and every DPS BiS page. At five minutes each configured build retains the comparison against its own eligible pinned upstream gear preset, including promotion of a significantly better preset and the beat-the-preset check. The build's published winner reflects the canonical search and refinement. Tank profiles keep their existing settings and tank pages show “Coming soon” for 1.0. Archive the 180 s `raid-v2` definition in profile history before using `raid-v3`. Derive the two fixed-measurement encounters from the new profile by overriding only duration. The profile version and effective duration together identify a view.

Every published page prints the fight profile it was simmed with, and the profile's version id.

**Buffs and consumables profiles**

One standard raid profile (full raid buffs, standard consumables) is the default. World buffs are always excluded, because they don't function in raids on WoW Forever.

**Availability rules**

- An item is available if it is in upstream's main database and its phase there is at or below the configured current phase.
- An enchant is available if upstream's main database has an enchant record with its effect id and that record's phase is at or below the configured current phase. Enchants are identified by effect id, the id `ItemSpec.enchant` carries.
- The main database is `assets/database/db.bin` (`db.json` is the same data as JSON) in the pinned module. Upstream's generator writes everything else to `leftover_db.bin`: non-live enchants (`IsLive` false or on its enchant deny list) and items it doesn't offer for simming (below uncommon quality, artifact or heirloom quality, and uncommon items below item level 40, unless on its item allow list). Upstream's site loads only the main database, and loads leftovers only when imported gear holds an item id the main database lacks, so it never offers a leftover enchant and drops one on import. Upstream's `database.Load()` merges both files, so the adapter tells them apart itself (see Upstream sync and watch list, Rules). An item or enchant that is only in `leftover_db` is unavailable, whatever its phase.
- At the pin, `leftover_db` holds 20 enchant records (non-live, such as Warden's Signet head enchants, Arcane Amalgamation leg enchants and Sharpen Blade; 5 of their effect ids also have a main-database record and stay available through it) and 3,727 items (2,542 uncommon items below item level 40, 1,184 common items and 1 artifact). None of those items is in a published best set; the closest published leftover alternative is 0.39% behind its BiS (run 49049353616). Common-quality items with effects, such as Mithril Mechanical Dragonling and Goblin Jumper Cables XL, are leftovers too and stay out.
- A manual override file can force-include or force-exclude item ids, each with a reason and a date. A force-include can bring in a leftover item; upstream's site still opens a link with it, because it loads leftovers for gear it can't find. There is no enchant override: a leftover enchant never enters the pool.
- Items new to upstream's database (from its first-seen tracking) are highlighted for one week on the site.

## Item pool and pruning

The search only works if the candidate pool is small, but pruning must never drop an item that could be BiS. Pruning therefore uses stat weights for plain-stat items, wide per-group caps for weapons (stat weights don't see speed), and a sim screen for items with effects, which stat weights can't judge. It drops items that can't help the spec: a weapon far down its group, or an effect item that doesn't beat an empty slot.

**Pool construction (per spec)**

1. Start from upstream's main item database (shipped inside the Go module), without the leftover database (see Availability rules).
2. Keep items the class can equip, in slots the spec uses, that pass the availability rules. Faction and profession restrictions never remove an item: they become flags (see Restricted items).
3. Random suffixes: an item with `random_suffix_options` enters the pool once per suffix option, as its own candidate identified by item id and suffix id. It never enters without a suffix, because in game the item always has one and upstream sims a missing suffix as no suffix stats. A candidate's stats are what upstream computes for that item and suffix: the suffix's stat allocation scaled by the item's random property points and rounded, its flat pseudo-stats, and the reduced caster weapon damage when the suffix calls for it. The adapter gets these from upstream's `ComputeStats` entry point, or computes them from upstream's database fields and proves them equal to `ComputeStats` in an adapter contract test. Every suffix id an item lists must exist in upstream's suffix table, or pool construction fails loudly. Unique-equipped and unique-category rules apply per item id, whatever the suffix.
4. Attach source metadata from the database. Categories: raid (with boss), dungeon, crafted (with profession), PvP, reputation (with faction and standing), world drop, quest, vendor, and `unknown` for items upstream lists no source for. An item can have several sources.
   - Binding (BoP or BoE) for crafted items and PvP rank for PvP items are shown only when upstream's item database supplies them. At the pinned commit it supplies neither, so binding is recorded as `unknown` and PvP rank is left out. We take both from upstream only, never from a hand-kept list or another site (#50 watches for them).
5. Attach an `unsimulated_effect` flag from upstream's missing-effects list and its "manual implementation required" markers.
6. Apply unique-equipped and unique-category rules.
7. Attach restriction flags (see Restricted items).
8. Mark long-cooldown trinkets (see Long-cooldown trinkets). They leave the pool for the gear search here and are kept only for the trinket alternatives.

**Restricted items**

Some items can't be used by every player of a spec. BiS still includes them when they are best, because readers want true BiS, and the per-slot alternatives show how much worse the next best item is for a player who can't get one. Each item carries a `restrictions` list, empty for most items:

- `faction`: the item's `faction_restriction` is Alliance or Horde (233 items at the pin, 50 of them epic, such as the Arathi Basin sets).
- `faction_source`: the item has no faction restriction, but every listed source is locked to one faction (a quest, vendor or reputation source with a side; 1,254 items at the pin: 1,155 only from quests, 98 only from vendors and 1 from both). An item with any source that has no side, or with no listed source (`unknown`), doesn't get this flag. Once upstream supplies binding (#50), BoE items lose it, since they can cross factions through the neutral auction house.
- PvP rank gear: upstream gives no faction for most PvP rank gear (829 phase-1 items with a PvP source have no faction restriction and no sided source at the pin, including every "Premier" PvP item and Marshal's and Warlord's gear; Wowhead's Forever pages show them as "Side: None" too). They carry no faction restriction and no faction label until upstream supplies one (Jonathan, 2026-12-13; #50 watches for it). We don't infer a side from item or set names.
- `profession`: the item has `required_profession` (3 items at the pin, such as Robe of the Archmage), or it belongs to a set whose bonus upstream activates only for that profession (such as Bloodvine Garb). The flag carries the required skill rank only when upstream's item database supplies it. At the pinned commit it supplies the profession but not the rank, so `skill_rank` is left out. Like binding and PvP rank, we take the rank from upstream only, never from a hand-kept table or another site (#50 watches for it, and #60 fails the build when upstream adds a rank field we don't read).

Counts above are distinct item ids (an item with random suffixes counts once) in at least one spec's phase 1 pool at the pinned commit.

Professions in search: upstream applies a profession set bonus only when the player has the profession, and may gate other effects (such as Engineering explosives) on it. Each candidate set is therefore simmed with the professions it needs: the professions its `profession` items and active profession set bonuses require, then the scenario's professions in order to fill two. A set that needs more than two professions is invalid. Ranking requests hold one player setup, so candidate sets that need different professions are ranked in separate requests, one per profession pair. The BiS records the professions it was simmed with, and the site shows them when they differ from the scenario's.

**Long-cooldown trinkets**

A trinket with an on-use cooldown of 20 minutes or more can be used about once per raid hour or less, but the sim uses it on every pull, so it can look better than anything a player can wear every fight. Such a trinket is never part of a BiS set. It is still simulated and shown in the trinket alternatives, with a note when it would beat the BiS trinket, so readers see what they give up (Jonathan, 2026-12-19).

1. Detection: a candidate is a long-cooldown trinket when upstream's item type is trinket (`ItemTypeTrinket`) and the largest `onUse.cooldownMs` among its main-database `itemEffects` is at least `long_cooldown_trinkets.min_cooldown_seconds` (default 1,200, that is 20 minutes). Only the item's own cooldown counts; `categoryCooldownMs`, the cooldown it shares with other items, does not. The value comes from upstream's database only. Other slots are not affected: items such as Parachute Cloak or Mind Control Cap have long on-use cooldowns but earn their place by their stats. At pin 289d6dbc the rule matches 7 items: Six Demon Bag (7734), Gnomish Battle Chicken (10725) and Heart of the Scale (13164) at 30 minutes, Arcanite Dragonling (16022) at 60 minutes, and three transporters (260819, 260820, 260821) at 4 hours. The next-longest trinket cooldown is 15 minutes (7 items, such as Abyss Shard and Emblem of Slamming), and those stay ordinary candidates. An adapter test records the list at the pin, so a pin bump that changes it fails until the list is updated in that PR.
2. Never in a searched set: a long-cooldown trinket never enters the gear search pool. No BiS, tie, talent build BiS (screened builds included), race comparison set, challenger-race BiS, best set without a set bonus, local or refine search result, exhaustive-mode winner or warm start holds one. Pruning (stat weights, top K, the effect screen, coverage and forced keeps) never sees them, and they count toward no cap. If a scenario's starting gear (its base or a warm start) holds one, that trinket slot starts empty. A pinned upstream preset that holds one is not eligible for beat-the-preset or for the fixed-gear tier measurements (Fixed gear for the three- and seven-minute DPS rankings); no preset holds one at 289d6dbc. The tier list reads only these sets, so it ranks every build without long-cooldown trinkets.
3. Measured as alternatives: for each trinket slot of the winner, one bulk ranking at the alternatives screen precision covers every long-cooldown trinket swapped into the winner. Each one whose screened score is not clearly below the slot's no-value floor (Alternatives selection, step 5) is simmed once at high precision with the winner's seed. Exhaustive mode sims every one at high precision. A measured trinket that beats the floor by more than the error margin is published in the slot's `long_cooldown_alternatives` rows, in the same row shape as other alternatives, sorted by the objective metric.
4. Kept apart from selection: long-cooldown rows don't count toward `alternatives.top`, `alternatives.per_source` or the faction groups, are never a restricted BiS item's best-without row, never fold into the BiS item's `identical` list, and don't set the site's source filter bounds (Spec page layout, item 6). The identical-items rule applies among the long-cooldown rows of a slot. Refine's promotion check never promotes one.
5. Better than BiS: a long-cooldown row is "better than BiS" when its change from BiS is positive and the test that sets `tie_with_bis` does not call it a tie, and "tied with BiS" when that test calls it a tie. Either way the BiS is unchanged. Only single swaps are measured: two long-cooldown trinkets worn together are not. A trinket that is better than BiS in both slots is reported once, with its larger gain (the swap that replaces the weaker BiS trinket).
6. Cost: at most one extra bulk ranking per trinket slot and at most 7 high-precision sims per slot at the pin, fewer once the screen drops the ones clearly below the floor, per build target. The challenger-race BiS publishes no alternatives, so it adds none. `long_cooldown_trinkets.min_cooldown_seconds` is part of the search settings: changing it makes every target a full run.

**Pruning**

1. Compute stat weights for the scenario at its current best gear (DPS for DPS specs; TPS and TMI for tanks).
2. Score every candidate by stat weights. Keep the top K items with a positive score per slot (`pruning.items_per_slot`, 8; `pruning.items_per_ring_or_trinket_slot`, 16). Zero-score candidates with an effect go to the effect screen (step 5) instead. In the main hand, two-handers and one-handers are ranked separately, K each, because a two-hander's score covers both hands and the two can't be compared on one list. The suffix candidates of one item count as one item toward K, and a kept item keeps its top S suffix candidates by score (`pruning.suffixes_per_item`, 3), so one item's suffixes can't crowd other items out and a near-tie between suffixes (for example near a hit cap) survives to the sim. Every kept item, by this or any later step, keeps its top S suffix candidates.
3. Weapons: per weapon group, keep the top `pruning.weapons_per_group` (default 24) by score, with the weapon DPS term included. A weapon group is a hand slot and hand group (two-hand, one-hand or main-hand only, off-hand only) and upstream's weapon type, or its ranged weapon type in the ranged slot. Held off-hand items and shields are groups of the off-hand slot. Grouping by weapon type keeps weapon skill and weapon-type talents in play, and the wide cap covers speed, which stat weights don't see (the worst BiS or top-5 weapon in the 11 published DPS lists of run 49049353616 ranked 13th in its group).
4. Conditional effects: an item whose only effect beyond its stats is a mob type, creature family or area type tag (upstream `mob_types`, `creature_families`, `area_types`, with no item effect, proc rate or upstream effect) counts as having an effect only when the fight profile's encounter matches one of those tags (a target's mob type or creature family, or the encounter's area types). Otherwise it's scored on its stats like any plain item.
5. Effect screen: every candidate that steps 2 and 3 didn't keep and that has an effect (after step 4) or the `unsimulated_effect` flag is screened by simulation, and so is every set piece of a completable set that has no positive score. That is one ranking per slot on the objective metric, at `pruning.effect_screen_error_pct` (default 0.5%), over those candidates swapped one at a time into the gear the weights were measured at, plus that gear with the slot empty. Weapons follow Weapons: two-handers and one-hand pairs (Search): a two-hander replaces both hands, and a one-hander that would sit next to a two-hander or an empty hand goes in with its partner for the other hand, and its floor is the partner alone. Upstream equips a one-hand weapon into the first free hand, so when the main hand is empty a one-hand partner is simmed in the main hand. The floor is built and recorded that way, as upstream sims it. A candidate passes if it beats its floor by more than the combined 95% error of the two estimates (for TMI, by having lower TMI). A candidate whose estimate beats its floor, but not by that margin, is confirmed with a paired comparison. The candidate and its floor are simmed on the same seeds for `pruning.effect_confirm_iterations` (default 1,000). The candidate passes if its mean gain is larger than the paired 95% margin, which is the same test the alternatives' no-value floor uses. Effects that always apply, such as most librams, are worth less than the screen's precision but far more than the paired margin. For example, Libram of Law (Retribution BiS) is +0.36% over an empty slot, with a paired margin of ±0.002% at 1,000 iterations (PR #226). Proc effects pair loosely and can need more iterations than the confirm runs (Totem of the Maelstrom, Enhancement BiS: +2.59 ±4.32 DPS at 1,000 iterations, +4.64 ±2.39 at 3,400; kept by `force_keep` until #233). Tanks confirm the same way on their list's metric when upstream returns per-iteration values for it. Otherwise, the candidate and its floor are ranked again at the high-precision target. A passing candidate is kept if it ranks within the top `pruning.effect_items_per_slot` passing candidates of its slot (default 8; `pruning.effect_items_per_ring_or_trinket_slot`, 16, for rings and trinkets; per weapon group for weapons). Set relevance (step 6) and coverage (step 7) count every candidate that passes, whether or not it ranks within the cap. An unsimulated effect is judged on what upstream does simulate for the item. DPS specs use upstream's bulk ranker; tanks use our ranker with the list's metric.
6. Sets: set pieces whose set could be completed stay must-keep when any piece of the set has a positive score or passes the effect screen. A set with no such piece is dropped whole.
7. Coverage: keep, per slot, the best relevant candidate from each source category (`unknown` counts as a category), the best relevant candidate with no restrictions, and the best relevant candidate each faction can use, so the alternatives cover every source and every restricted BiS item has a measured next-best alternative. Relevant means a positive score, or a pass in the effect screen. A slot with no relevant candidate from a source gets no pick for it, and the page shows that source as having no option (the no-value floor would hide it anyway).
8. Forced keeps: `pruning.force_keep` lists item ids, per spec or for every spec (`"*"`), each with a reason. Listed items are kept whatever the rules above say. Use it when a filter is shown to drop an item that matters.
9. Re-run pruning once with weights computed at the new BiS. Steps 2 to 7, including the effect screen, run again at that gear. If the kept pool changes, run a local search (see Search cost) from the current winner with the newly kept candidates as focus candidates, instead of searching again. If the kept pool changes again, repeat once more. If it still changes, fall back to a second full gear search. Exhaustive mode always searches again, at most 2 rounds.
10. Exhaustive mode skips steps 3 to 7: it keeps every weapon, every item with an effect (mob, area and creature family tags included), the `unsimulated_effect` flag or a completable set, and the best candidate per source, with no restrictions and per faction whatever its score, as pruning did before these filters (2026-12-14). So the exhaustive gap check also measures what the filters cost.

Every run records, per target and slot, how many candidates each step kept and dropped, in `run.json` with the other measurements (Search cost, Measurement). The `pruning` keys above, including `force_keep`, are part of the search settings: changing them makes every target a full run. The state for incremental runs stores the effect screen's gear and floors, so a new candidate is screened against the same gear (Warm start, step 2).

**Enchants**

Each slot's candidate enchants come from upstream's enchant data, filtered to available ones (main database only, see Availability rules). An enchant's published name and `enchant_spell_id` come from its main-database record. Enchants enter the gear search as described in Search cost (Enchants in the gear search), and upstream's enchant optimizer then refines the enchants of the top sets (Search, step 3).

WoW Forever has no reforging, so no item carries a reforge. Upstream's optimizer keeps the name it had in the Cata-era sims (`ReforgeOptimize`, `sim/core/reforge_optimizer`), but at the pin it changes only enchants: `ItemSpec` has no reforge field, and its reserved fields are old gem fields. This spec calls it the enchant optimizer.

## Search

Search finds the best full set for each scenario and objective, then measures the best alternatives for every slot against it (see Alternatives selection). DPS uses upstream's bulk ranker directly. Tanks use our own ranker until upstream's ranker can rank on other metrics.

**Objectives**

| List | Maximize | Constraints |
| --- | --- | --- |
| DPS BiS | DPS | None |
| Tank: threat | TPS | Crit-immune (hard). TMI within X% of that tank's survivability-list set (X = 15, configurable) |
| Tank: survivability | Lower TMI | Crit-immune (hard). TPS high enough to hold aggro against the canonical DPS ranking's top row (the best build on its best race, see Tier list) (110% melee, 130% ranged rule) |
| Tank: DPS (optional) | DPS | Crit-immune |

Chance of death is reported beside TMI on every tank result. It is never the ranking metric.

**Pluggable ranking metric**

Our ranker is an interface: `Rank(candidates, metric, constraints)`. Implementation A calls upstream's bulk ranker (DPS only today). Implementation B is ours: staged successive halving over upstream's single-sim API, ranking on any metric with constraints. When upstream adds metric choice to its bulk ranker, we switch to it after a side-by-side run shows both pick the same sets.

**Pipeline per scenario**

A candidate is always an item id plus its suffix id (zero for items without suffixes): ranking requests, enchant optimizer requests, swaps and outputs all carry both, using upstream's `ItemSpec.random_suffix` field.

1. Build and prune the pool.
2. Rank combinations for the objective at low precision; narrow; re-rank survivors at high precision (target ±0.2% on the metric, ±0.25% for TMI, both configurable; see Search cost, Precision).
3. Run upstream's enchant optimizer on the top 5, with the scenario's stat weights for the objective metric (pruning step 1) as its pre-cap weights, and re-sim each optimized set at high precision with the same seed. The optimizer scores by stat weights and caps, not by simming, so each set keeps whichever of its searched or optimized enchants sims higher.
4. Pick the winner. Ties within the error margin are both shown, flagged as a tie.
5. Alternatives: for every slot, every kept candidate (each kept suffix of an item is its own candidate) is a possible alternative: swapped into the winner, with that slot's enchant re-optimized (the enchant optimizer with only that slot's enchant options). Weapon candidates are swapped in as Weapons: two-handers and one-hand pairs (below) says. Alternatives selection (below) screens them all and sims only the rows the site can show at high precision. Record % change on the objective metric and on the secondary metrics. For every BiS item with restrictions, the alternatives also name the best item without that restriction (for a `faction` or `faction_source` item, the best item the other faction can use) and its % loss.
6. Set bonuses: a swap that breaks a set records the bonus lost. For each set bonus active on the winner, also find "best set without this set bonus" with a local search (see Search cost) from the winner, constrained to fewer pieces than the bonus needs, so the cost of skipping the set is explicit. Exhaustive mode runs a full gear search instead.

**Weapons: two-handers and one-hand pairs**

A spec's weapon setup is a two-hander alone, or a one-hand main hand with an off hand: a held off-hand item, a shield, or a one-hand weapon for specs that can dual wield, or nothing. Which off hands a spec can use comes from upstream at the pin: the class's weapon types and `SPEC_CAN_DUAL_WIELD`. Every search, screen and alternatives row compares whole setups on the objective metric, so a one-hander is never judged alone against a two-hander, and a caster's staff competes with its best one-hander plus held off-hand.

1. Partner: when a one-hander is tried where the other hand is empty or would be cleared by a two-hander, it goes in with its partner for the other hand: that hand's highest-scoring kept candidate by stat weights (Pruning, step 2), with its best stat enchant. A main hand takes an off-hand partner and an off hand takes a main-hand partner.
2. Gear search: the main-hand step ranks, from each beam parent, every shortlisted two-hander and every shortlisted one-hand main hand with every shortlisted off hand (and with an empty off hand) in one ranking, so two-handers and pairs compete directly.
3. Local search and the local-optimum check: besides single-slot swaps, a set with a two-hander tries each shortlisted one-hand main hand with each shortlisted off hand as one move, and a set with a one-hand pair tries each shortlisted two-hander, which replaces both hands. A set whose off hand is empty tries each shortlisted off hand.
4. Best one-hand pair: when the winner wears a two-hander and the pool has one-hand main hands, one bulk ranking of every shortlisted one-hand main hand with every shortlisted off hand, swapped into the winner, picks the best pair. Its two hands' enchants are re-optimized (the enchant optimizer with only those two slots' options), and it's simmed at high precision with the winner's seed. If no shortlisted main hand and off hand make a legal pair (for example one unique-equipped weapon tops both shortlists), the best pair is the best legal pair measured in either hand's alternatives rows. Alternatives use it (Alternatives selection, step 1). A winner with a one-hand pair needs no extra set: two-hander rows replace both hands.
5. No dual wield: a spec that upstream doesn't let dual wield pairs one-handers only with shields and held off-hand items. At pin 9c28cd2 that includes Enhancement Shaman. Its scenario carries a page note (see Scenario contents) saying the comparison is two-handers against one-hander and shield, because wowsims doesn't sim dual wield for Enhancement at this version. An adapter test on the pinned upstream fails when the spec list in `SPEC_CAN_DUAL_WIELD` changes, so the pin bump that adds it also removes the note.

**Alternatives selection**

The site shows a few alternatives per slot, and its filters pick from every candidate, so the search finds each filter's best rows instead of simming every candidate at high precision. (The first publish run, [49049353616](https://github.com/safetybelt/forever-bis/actions/runs/49049353616), simmed and published all of them: 4,291 rows and 12 MB of JSON for DPS Warrior, most of them items no Warrior would wear.)

1. Weapon slots: the off-hand slot is selected and published whenever the pool has off-hand candidates, even when the winner wears a two-hander. When it does, a one-hand main hand candidate goes in with the best one-hand pair's off hand (Weapons: two-handers and one-hand pairs, step 4), and an off-hand candidate with that pair's main hand, each with its own slot's enchant re-optimized as in Search, step 5. Each such row carries `paired_with`, the other hand's item entry, and its change is the pair's change from BiS. When the winner wears a one-hand pair, a two-hander row replaces both hands and carries `replaces_off_hand: true`. The best one-hand pair's main hand and off hand are always published in their slots' rows, so the page shows the best pair with its % loss.
2. Groups: for each slot of the winner, the candidates fall into selection groups: all candidates; each source category present in the slot (an item with several sources is in each of its categories, `unknown` included); and each faction (the candidates that faction can use, that is, without a `faction` or `faction_source` restriction for the other faction). A paired row (step 1) counts for a faction group, or as a restricted BiS item's best-without row, only if both of its hands qualify. Group sizes are config: `alternatives.top` (default 5) for all candidates and for each faction, and `alternatives.per_source` (default 3) for each source category.
3. Screen: one bulk ranking per slot and group, over the group's candidates swapped into the winner with their enchant variants, asking for the group size plus `alternatives.screen_margin` (default 2) finalists. Finalists count distinct item and suffix candidates; each keeps its best screened enchant variant. If the group's last finalist's screened score is within the screen error of BiS, it may tie BiS, so the screen asks again for twice as many finalists, repeating until the last finalist is clearly below BiS or the group has no more candidates. That way step 6's "every row tied with BiS" holds for slots with many equal items (#134). Candidates with identical screened scores count as one finalist (they are likely identical for this spec, see Identical items below), so a slot with many identical items doesn't fill a group's finalists or keep extending the screen; every member of a counted finalist is measured. If upstream's bulk ranker doesn't give candidates with the same sim input identical scores, the screen instead counts record twins (step 4) as one finalist.
4. Measure: each finalist is simmed once at high precision with the winner's seed. A candidate that is a finalist in several groups is simmed once (the simulation cache serves the rest). Record twins, candidates of one slot whose upstream item records differ only in item id, name, sources and faction, and that have no item effect, set or `unsimulated_effect` flag, are simmed once with the same enchant and share the result.
5. No-value floor: for each slot, two high-precision sims, the winner with the slot empty and the winner with that slot's enchant removed, give the floor: the empty-slot value plus the enchant's value (winner minus no-enchant). That is what an item with no useful stats or effects for this spec, wearing the same enchant, would score. When the winner wears a two-hander, the off-hand slot's floor uses the best one-hand pair instead of the winner: the pair with the off hand empty, plus the pair's off-hand enchant value. A finalist that does not beat the floor by more than the error margin adds nothing for this spec and is not published. For TMI, beating the floor means lower TMI.
6. Publish: per slot, the union of each group's top rows by measured objective metric (up to the group size, after the floor rule), plus every row tied with BiS, each restricted BiS item's best-without row, the best one-hand pair's rows (step 1) and, when the winner wears a one-hand pair, the best measured two-hander's row, sorted by the objective metric. A group with fewer useful candidates than its size publishes fewer rows. Identical rows publish as one (see Identical items, below), and a group of identical rows counts as one row toward every group size. The slot also records how many kept pool candidates it had and its floor, as a % change from BiS.
7. Refine's promotion check (Search cost, Refine and alternatives) uses the measured finalists. The challenger-race BiS (Race comparison) publishes no alternatives rows; the site shows how its gear differs from the BiS.
8. Exhaustive mode sims every candidate at high precision and applies the same publish rule, so its alternatives have no screen misses.
9. Long-cooldown trinkets are measured and published apart from these groups, in each trinket slot's `long_cooldown_alternatives` (see Item pool and pruning, Long-cooldown trinkets).

**Weapon-partner reruns on winner-only DPS race challengers (Policy B)**

A winner-only DPS race challenger publishes its winning set and ties. When its incumbent wears a two-hander, the ordinary alternatives search can find a higher-mean one-hand pair on the first hand passes and rerun a hand with the newly selected partner. Apply Policy B once, immediately before the first such rerun would begin, using only measurements already available. If no rerun is due, finish normally. Other targets, one-hand incumbents and screen widths other than the validated one percentage point (`search.screen_error_pct = 1`) use the ordinary search.

1. Complete the legal opening-pair search, optimize both hand enchants and measure the opening pair at high precision (Weapons, step 4). Complete both initial hand passes over their full eligible pools, including the overall ranking, every source group, both factions and every applicable best-without restriction group. Resolve widening and each group's cutoff. Measure every advancing pair precisely, including the retained hand's enchant variants. Two-handed finalists still receive the ordinary promotion and tie checks.
2. Select the union of both initial passes' advancing loadouts with an occupied off hand, keeping each distinct weapon, suffix and enchant combination. For each pair, take its precise DPS samples `x` and the incumbent's precise DPS samples `y` from the same scenario and seed. Use their common prefix of `n = min(length(x), length(y)) ≥ 2` iterations. All sums below run over that prefix.

   ```text
   r = Σx / Σy
   d = 100(r − 1)
   h = 196 × sqrt[n/(n−1) × Σ(xᵢ − r yᵢ)²] / Σy
   U = max(d + h) over the selected pairs
   ```

   The paired change `d` is a percent of incumbent DPS, and `h` is its 95% half-width in percentage points. The ordinary production comparison promotes at `d > h` and counts a tie at `|d| ≤ h`.
3. Separately, use **whole-run mean DPS** for `I` (incumbent), `O` (precise optimized opening pair) and `M` (highest mean among the selected first-pass pairs). At the one-point screen width the buffer is `2 + 200(M − O)/I` percentage points. Use the signed gain as measured, without clamping or taking its absolute value.
4. **STOP** if and only if all prerequisites hold, every `h ≤ 1` percentage point and `U < −buffer`. Skip only the subsequent weapon-partner reruns. Carry the incumbent, measured finalists and already-discovered ties through the ordinary promotion and tie checks. **CONTINUE** uses the ordinary search whenever the STOP test fails. This includes equality at the negative buffer, an absent legal opening pair, incomplete coverage, an unresolved cutoff or widening, any missing required measurement, or insufficient paired evidence. An independent-error estimate cannot authorize STOP.

**Identical items**

Many items differ only in ways a spec doesn't use: PvP weapons of different weapon types with the same stats (7 identical main hands for DPS Warrior in run 49049353616), random-suffix greens with the same suffix, Alliance and Horde versions of one quest or reputation item, and armor-type variants that DPS doesn't care about. In that run, 107 of 178 DPS slot panels had identical rows in their top 5, 20 of them PvP. The sim decides what is identical, so a weapon type, racial or talent that matters keeps its own row (Rogue's PvP fist weapons are +0.012% over the identical swords and axes).

1. Two measured rows of one slot are identical when every published metric (objective and secondary: mean, error and sample count) is bit-identical, both were simmed on the winner's seed, they carry the same enchant, and, for paired rows, the same `paired_with` item. Tank lists apply the same rule, so armor variants that change TMI stay apart.
2. A group of identical rows publishes as one row, the representative. It carries `identical`: the other members' item entries. The representative is the member with no restrictions if there is one, then one with a non-PvP source, then the lowest item id and suffix id. The site may show another member as the name when its faction or source filter calls for it.
3. The group counts once toward each selection group (Alternatives selection, step 2) it belongs to: a source group if any member has that category, a faction group if any member that faction can use qualifies. A restricted BiS item's best-without row can be an identical member without the restriction, at 0.00%.
4. Rows identical to the BiS item fold into the BiS item's own `identical` list instead of being published as alternatives rows. The BiS item stays the search's pick.
5. Exhaustive mode groups the same way.

`alternatives.top`, `alternatives.per_source` and `alternatives.screen_margin` are part of the search settings: changing them makes every target a full run.

**Talent comparison**

Run the pipeline for each candidate build. Publish the best build's BiS as the spec's BiS. For every other build, show its BiS result as % behind on the objective, plus secondary metrics: mana left at fight end, time spent out of mana, TPS (DPS specs) or DPS (tanks).

Every build's own results are published too: its alternatives, restricted alternatives, slot counts and floors, ties, and race comparison, so the site can show each build on its own page (see Site, Spec page layout, item 15). Each build target already runs alternatives selection and the race comparison on its own winner, because a build can't know whether it wins until every build is done; publishing them adds no search target and no sim. A screened build's results come from its local search (Talent build screening, step 3) and are labeled "screened" wherever they appear.

**Race comparison**

For each talent build, every eligible race is simmed on that build's BiS, with enchants re-optimized for that race (racials can shift hit and expertise caps), on the build's seed. The winning build's comparison is the spec's race comparison; the other builds' comparisons are published on their talent comparison rows (see Outputs and data model). Gear is never searched again per build and race: a build's set on another race keeps its searched items and changes only enchants. Upstream doesn't enforce faction restrictions in the sim, so every race is simmed on the same set and the comparison measures racials alone. Each race also lists the BiS items its faction can't use (from the race to faction table), and the site links them to their alternatives. Each race shows its % difference on the objective metric, with the error margin. If another race beats the default on the winning build by more than the error margin, a local search (see Search cost) from the default race's BiS, with enchants re-optimized for that race, finds that race's own BiS, which is published alongside. Exhaustive mode runs a full gear search instead. This adds roughly one sim per race per build, plus at most one local search per spec. Other builds get no challenger-race search.

**Fixed gear for the three- and seven-minute DPS rankings**

After canonical winners and race comparisons are known, the compute pipeline measures the following two candidates for every configured DPS build (including screened builds) on every eligible race, once at 180 ± 15 seconds and once at 420 ± 15 seconds.

| Candidate | Items and enchants used on the measured race |
| --- | --- |
| Five-minute winner | On the searched race, use the build's final five-minute set. On another race, use that build's five-minute race comparison items and its enchants for that race. For the published build on the race with an existing challenger result, use `other_race_bis.best`, including its own items and enchants. |
| Pinned preset | Use the build's eligible upstream preset exactly as pinned, including its suffixes and enchants, on each eligible race. Take only equipment from the preset. Compare it even when it lost at five minutes. |

Use the existing search eligibility rules for the intact preset (a preset holding a long-cooldown trinket is ineligible, see Long-cooldown trinkets; availability at the pin and phase, legal slots and weapon combination, unique-equipped limits and feasible professions). Faction restrictions retain their existing flags. An absent or illegal preset leaves the race's eligible five-minute set as its sole candidate. Deduplicate identical effective setups after applying the race and required professions. Within one build and duration, hold talents, APL, buffs, debuffs, consumes and all other encounter settings fixed. Apply the usual race-specific player settings. Use the canonical final DPS precision target and iteration cap, with the same deterministic build seed for both sets and all races within a duration.

Choose the preset only when its DPS gain over the five-minute set exceeds the existing 95% comparison margin (paired on the shared seed prefix, with the existing independent-error fallback). Within or exactly on the margin, keep the five-minute set. For identical candidates, reuse the one measurement and retain the canonical set's provenance. Then choose the best race for this duration using Tier list, item 2. A fixed measurement runs the specified items and enchants as given. These two durations launch no gear or enchant optimization, alternatives, set-bonus or challenger-race searches.

**Determinism**

Every sim sets a fixed random seed derived from the scenario id, so a rerun with the same inputs gives identical numbers. The effective encounter duration and variation participate in the request identity for both the simulation cache and continuation checkpoints. Reuse requires the matching profile, full request, seed, precision settings and sim fingerprint. A cached 180-second answer cannot satisfy a 300- or 420-second request.

## Search cost

A nightly run must finish within `nightly.target_hours` (default 8) of wall time on GitHub's free runners, at about 20 jobs at once. Publishing every night comes before a perfect answer: the rules below accept small misses to save real time. Exhaustive mode (below) measures how big those misses are.

What the first full-pool run showed (#6, [run 48185821542](https://github.com/safetybelt/forever-bis/actions/runs/48185821542), upstream pin 9c28cd2): the search as it was before this section ran about 44 hours of wall time and did not finish. One build, Warlock Destruction, used more than 8 segments of 5.5 hours on its own, and its spec's race and set-bonus jobs waited behind it, so wall time was set by the longest chain of jobs, not by the total work. The rules below cut the work per target, and Scheduling keeps one slow build from holding up its spec's other targets.

**Local search**

One procedure serves pruning round 2, set-bonus targets, race targets and incremental nightly runs. Its inputs are a start set, the kept pool, the target's constraints, and a list of focus candidates (new candidates, or every kept candidate).

1. Challengers: for each focus candidate, the challengers listed in Incremental runs and simulation cache (Warm start, step 3): slot swap, weapon pairings, set-bonus combinations, uniqueness conflicts, profession pairs, and all new candidates together.
2. Rank the challengers and the start set with the bulk ranker and keep the top `local_search.seeds` (default 1).
3. Descent: for each kept challenger, bulk-rank every legal single-slot swap from the kept pool, plus the weapon moves in Search, Weapons: two-handers and one-hand pairs (its step 3), in one call, and apply the best swap that gains more than the error margin. Repeat until none does, at most `local_search.rounds` times (default 1).
4. Re-rank the results and the start set at high precision, then run the enchant optimizer on the top 5 as in Search, step 3.
5. The start set stays unless a result beats it by more than the error margin. Ties are shown as in Search, step 4.

For a set-bonus target, the start set is the winner with the bonus's lowest-scoring pieces (by stat weights) swapped for each slot's best non-set candidate, until the bonus is inactive. The focus candidates are every kept candidate, so another set the removal makes reachable is found.

**Enchants in the gear search**

1. Lossless dominance: an enchant is dropped from a slot's options when another available enchant for that slot gives at least as much of every stat and more of one, and neither has an effect beyond stats. Upstream's `HasEnchantEffect`, through the adapter, decides whether an enchant has an effect. Profession-locked enchants are compared only with enchants that need the same profession or none.
2. In the gear search, each item and suffix candidate enters with its best stat enchant by the objective's stat weights, plus each of the slot's top `search.effect_enchants_per_slot` effect enchants (default 3). Weapon and ranged slots take `search.weapon_effect_enchants_per_slot` (default 0) instead, so they enter with their best stat enchant only; the enchant check (step 4) still tries their proc enchants. Those are picked once per target by one bulk rank of every effect enchant for that slot as a single-slot swap on the start set.
3. Search, step 3 (enchant optimizer on the top 5) is unchanged.
4. Enchant check: on the final winner, bulk-rank every remaining enchant option for every slot as a single-slot swap. If any beats the winner by more than the error margin, apply it and run descent again.
5. Alternatives re-optimize the swapped slot's enchant as in Search, step 5.

**Refine and alternatives**

- While a winner is still being improved (Search, step 5, and the local-optimum check), swaps are screened with the bulk ranker in one call per round. Only the best swap, if it may beat the winner, is simmed at high precision.
- High-precision sims of the alternative rows run once, at the final winner, and only for the finalists and floor sims of Alternatives selection. Each row is cached, so a row whose set and settings didn't change is never simmed again.

**Talent build screening**

Screening shortens the search only for a build that has a clearly better variant on the same talent tree, such as Combat Sinister Strike next to Combat Venom. A stronger build on another tree never screens a build: Subtlety Rogue leading the spec doesn't screen Combat or Assassination.

1. Screen groups: a build's screen group is derived from its talents: the tree with the most points (from `talents`, see Each build carries). On a tie, the tree that comes first in upstream's talent tree order wins. No class or build has special rules, so a new build, from config or from upstream, is grouped with no code or config change, and grouping never fails a run. A build may set an optional `screen_group` in the scenario config to override the derived group (none does at the pin). Builds are compared only with builds in their own group, and a build alone in its group is never screened.
2. Screen: sim every candidate build on the same start set (the incumbent of the spec's best build, or the preset BiS when there is none) at high precision.
3. In each group, the best screened build and every build within `search.build_screen_pct` (default 3%) of it get the full gear search.
4. Every other build gets a local search from the winner of the best fully searched build in its group, with every kept candidate as focus. Its result is published like any build's, marked "screened" on the talent comparison, with `screened_from` naming the build whose winner it started from, and a note that its gear was found by a shorter search.
5. If a screened build's local search beats the best fully searched build in its group by more than the error margin, it gets the full gear search in the same run.
6. `run.json` records, per spec, each build's screen group, its screen result with error, and whether it got the full search or a local search (with `screened_from`), so the split can be checked against a run.

The derived groups at the pin (tank builds included, for #7); no build is a tie or uses an override. A build's group is part of its talent build, so a change to its talents or override changes the settings fingerprint of that spec's build targets.

| Spec | Builds (`screen_group`) |
| --- | --- |
| Balance Druid | Moonkin, Dreamstate (Balance) |
| Shadow Priest | Shadow, Mental Strength (Shadow) |
| DPS Warrior | Arms (Arms); Fury, Two-handed Fury (Fury) |
| Elemental Shaman | Elemental, Mana Tide (Elemental) |
| Enhancement Shaman | Enhancement, Ancestral Knowledge (Enhancement) |
| Feral Cat Druid | Cat, Hybrid (Feral Combat) |
| Hunter | Survival Weave (Survival); Marksmanship (Marksmanship); Beast Mastery (Beast Mastery) |
| Mage | Arcane (Arcane); Fire (Fire); Frost (Frost) |
| Retribution Paladin | Unsealed Wrath, Holy Shock (Retribution) |
| Rogue | Combat Sinister Strike, Combat Venom (Combat); Subtlety Death Mark (Subtlety); Assassination Mutilate (Assassination) |
| Warlock | Demonology Fire Brand, Demonology Shadow Brand (Demonology); Destruction (Destruction); Affliction Wrack (Affliction) |
| Feral Bear Druid | Bear, Hybrid (Feral Combat) |
| Protection Paladin | Shieldsworn, Toughness (Protection) |
| Protection Warrior | Balanced, Offensive (Protection) |

In run 50437318232's published results, 12 of the 29 DPS builds were screened. Six of them are alone in their group and now always get the full search: Marksmanship, Beast Mastery, Arcane, Frost, Destruction and Assassination Mutilate. Combat Venom finished 3.8% ahead of Combat Sinister Strike, so it is expected to lead the Combat group and get the full search too. Combat Sinister Strike, Two-handed Fury, Demonology Shadow Brand, Holy Shock and Feral Hybrid share a group with a build that finished ahead of them, so they are expected to stay screened. Each run's screen decides the split; the screen results of that run weren't published, so this is a prediction from final results.

**Weapon screen**

Pruning keeps at most `pruning.weapons_per_group` weapons per group (Pruning, step 3), and the gear search carries fewer. Each hand's kept weapons, with suffixes and enchants as above, are bulk-ranked once on the start set, with one ranking per hand group: two-handers replace both hands; one-hand main hands go in with the start set's off hand, or with their off-hand partner when the start set wears a two-hander or has no off hand; off hands go in with the start set's main hand when it is a one-hander, else with their main-hand partner (Weapons: two-handers and one-hand pairs, step 1). The top `search.weapons_per_hand` (default 12) distinct weapons per hand group (item and suffix; each keeps its best ranked variant) enter the gear search, so the main hand carries up to 12 two-handers and 12 one-handers. Every kept weapon with a set bonus, or one that passed the effect screen (Pruning, step 5), enters too. Every kept weapon is still a candidate for alternatives.

For the Assassination Rogue Mutilate build only, include the main-hand and off-hand daggers from that build's configured, pinned gear preset as one weapon pair. Apply this rule to each retained beam parent at the full search's weapon step and to the screened local search's starting gear before seed selection.

1. Form the ordinary candidates on the current gear. Match each preset dagger by item id and random suffix id in its intended hand, with all other slots and their enchants held fixed. If the exact pair is present, score it once through the ordinary path.
2. If the exact pair is absent, try both preset daggers together on that same gear, even if another legal dagger pair survived. Use the ordinary weapon enchant choices. If either dagger is unavailable under the availability rules or the resulting loadout has no legal variant, omit the pair and continue with the ordinary candidates.
3. Rank the legal pair alongside the ordinary candidates before choosing weapon finalists or local seeds. This adds at most one weapon pair outside the ordinary per-hand cap. A screened build earns promotion only when its measured local result beats the best fully searched result in its screen group by more than the existing error margin (Talent build screening, step 5).

**Scheduling**

Targets start as soon as their inputs exist, never after a whole spec's other work:

- A build's set-bonus targets start as soon as that build's winner exists, without waiting for the spec's other builds.
- Race comparison and challenger race targets start from the build that leads the talent build screen, as soon as that build's winner exists. The spec's winning build is the one with the best mean result. If that isn't the screen leader, race comparison and challenger race targets run again on the winning build's winner (one sim per race, plus at most one local search).
- A screened build's local search starts as soon as the fully searched builds in its screen group have winners, without waiting for other groups.
- Each of these targets is its own job, so a slow build delays only its own targets.

**Precision**

The high-precision target is ±0.2% on the objective metric (`ranking.target_error_pct`), except TMI, whose target is ±0.25% (`ranking.tmi_target_error_pct`). At the 40,000-iteration cap (`ranking.max_iterations`) TMI finals reach about ±0.20% to ±0.23% (#80), so ±0.25% is always reachable without raising the cap, and every TMI final meets its target. Results within the error margin are ties, as before.

**Search cost settings**

Besides the settings named above, these config values shape the fast search (all in the settings fingerprint):

- `search.weapon_beam_width` (default 1): how many of the gear search's top beam parents get the full weapon pairing step (Weapons: two-handers and one-hand pairs, step 2); the others keep their weapons.
- `search.screen_error_pct` (default 1%): precision of bulk screening calls (weapon screen, alternatives screens, refine screens).
- `local_search.pruning_retries` (default 2): how many times a changed kept pool is answered with a local search in Pruning, step 9, before the fallback to a full gear search.
- `resume.bulk_ms_per_iteration` (default 4): the cost estimate that sizes bulk calls into chunks that fit `resume.max_call_minutes` (#90 tracks calibrating it).

These defaults are the ones the fast full run (#87) was measured with: within about 1% of the old exhaustive baseline on 29 of 30 targets, with time as the binding limit. The exhaustive-mode run after the upstream pin bump re-checks them.

**Nightly budget**

Speed comes before a perfect answer: every night publishes. Before any sim, the planner estimates each target's time from the last run's measurements. If the night's estimate is over `nightly.target_hours`, it downgrades targets in this order until the estimate fits:

1. Full targets in classes whose sim code changed become local searches from the incumbent, with fresh stat weights and every kept candidate as focus ("refresh" mode).
2. Screened builds keep their last result for one more night, shown with its date.
3. Weekly full targets move to the next night.

Downgraded targets are recorded in `run.json` with the reason. They run at their original mode on the next night that has room, or at the latest on the weekly full run. A target downgraded 7 nights in a row opens a `type:automated` issue.

**Exhaustive mode**

Exhaustive mode is the search as it was before this section. Every pruning round searches again, every build and every set-bonus and race target runs a full gear search, every kept weapon and every enchant enters the gear search, pruning skips its relevance filters (Pruning, step 10), and the target is ±0.1% (TMI keeps ±0.25%, which the iteration cap can't take lower). It's an occasional check, not part of nightly runs. It runs only on the manual trigger, as a long continuation run, and is recommended once before launch and after changes to the search rules.

- Gap report: for each target, the fast winner and the exhaustive winner are both simmed again with the same code, seed and precision, and the gap is (fast − exhaustive) / exhaustive on the objective metric. Simming both sets the same way removes differences that come from precision settings or from code changes between the two runs.
- A gap worse than `exhaustive.alert_pct` (default 1%) opens a `type:automated` issue to tune the settings above. Smaller gaps are expected, and they're published on the methodology page.
- Retired baseline: the full-pool run from #6 (run 48185821542 at upstream pin 9c28cd2, GitHub release `baseline-pr83`) was the exhaustive reference for the targets it held until #138. Its winners wear items and enchants from upstream's leftover database, which availability no longer includes, so a gap against it measures that change, not the search (three runs of #136 each filed the same 25 gap issues). Runs no longer compare against it, and the release stays only as a record. Fast-vs-exhaustive gaps come only from an exhaustive-mode run with `reference_run` set to a completed fast run; that check doesn't block anything. It's recommended after the upstream pin bump and before launch.

**Measurement**

Every run records wall time, runner time, sims run, iterations and cache hits per target and per stage (gear search rounds, local searches, enchant check, alternatives, set-bonus and race targets) in `run.json`. A run over `nightly.target_hours` opens a `type:automated` issue with the slowest targets and stages.

## Outputs and data model

Each run writes versioned JSON files that the site renders as-is. The JSON is the product; the site is a viewer over it.

**Files per run**

| File | Contents |
| --- | --- |
| `run.json` | Run id, timestamp, upstream commit, our commit, fight and buff profile versions, current phase, status (`complete` or `incomplete`), wall time and runner time, every configured spec with the lists it published or `pending` (see Pending results), and per search target: mode, reason, base run, fingerprints, the measurements listed in Search cost (Measurement), and the weekly audit result |
| `specs/<spec>/<list>.json` | One per spec and list (dps, tank-threat, tank-survival): winning set, professions simmed, metrics with error, talent build (with its talents, rotation file and wowsims link), race, the alternatives chosen by Alternatives selection with each slot's candidate count and floor (with the best unrestricted alternative for each restricted item), talent comparison (each other build with its own results, see Each talent comparison row carries), race comparison |
| `tierlist.json` | DPS rankings by duration and the tank threat ranking. Each complete ranking has one row per configured build on its selected race (see Tier list for fields and gear provenance). Each ranking has a status, `complete` or `pending` (see Pending results) |
| `changes.json` | Differences from the previous published run, and why (upstream change, new item, config change, weekly full run). The first published run has no previous run: its `changes.json` says it is the first run and lists no changes |
| `warnings.json` | Items with unsimulated effects that appear in any result; spec known issues copied from upstream |
| `specs/<spec>/base.json` | The scenario base source (`siml`, `build` or `presets`), the upstream files it used, and for `presets` every bridge value with its citation |
| `state/<spec>/<target>.json` | Internal state for incremental runs (see Incremental runs and simulation cache, State); not read by the site. Written from Milestone 14 on |

Every output file has a JSON Schema checked into the repo, and every published file validates against it. Fields that a later milestone produces (fingerprints, mode, reason, base run and the weekly audit from Milestone 14) are optional in the schema until that milestone, which makes them required.

**Pending results**

The data model always holds every configured spec and both rankings, so later results need no schema or site change. A spec or list the run did not produce (tank specs until Milestone 7) is listed in `run.json` as `pending` and has no list file, and a ranking with no results yet (the tank ranking until Milestone 7) is present in `tierlist.json` with status `pending` and no entries. The site shows pending specs and rankings as "Coming soon".

**Each item entry carries**

- Item id, random suffix id and suffix name (for items with suffixes), display name (item name plus suffix name, for example "Runed Ring of the Tiger"), slot, ilvl, `quality` (upstream's item quality as a lower-case name: `poor`, `common`, `uncommon`, `rare`, `epic`, `legendary`, `artifact` or `heirloom`), `icon` (upstream's icon name for the item, for example `inv_sword_19`, from the main database's item record, else its `itemIcons` entry, else the leftover database; an empty string when upstream has none), enchant id and enchant name (from upstream's enchant data; id 0 and no name when the slot has no enchant). Results and `changes.json` identify an item by item id plus suffix id, and `changes.json` item entries carry the enchant name next to the enchant id, and `quality` and `icon`. Every item entry carries both, including `identical` members and `paired_with` entries.
- Source: category, and the raid and boss, dungeon, profession (with BoP or BoE when upstream supplies it), faction and standing, vendor, or PvP rank (when upstream supplies it).
- For alternatives: % change on the objective metric, with its error margin; secondary metric changes; set bonus lost, if any; for weapon rows, `paired_with` (the other hand's item entry, when the row is a one-hand pair measured against a two-hander BiS) or `replaces_off_hand: true` (a two-hander row against a one-hand pair BiS) (see Alternatives selection, step 1).
- `identical`: on alternatives rows and on the BiS item, the other items whose measured result is identical for this spec, each as an item entry (id, suffix, name, `weapon_type` or `armor_type`, sources, restrictions), sorted by item id; an empty list when there are none (see Search, Identical items).
- Flags: `unsimulated_effect`, `new_item`, `tie_with_bis`, `long_cooldown_seconds` (the item's own on-use cooldown in seconds, only on long-cooldown trinkets, see Long-cooldown trinkets), and `restrictions` (each with its kind, `faction`, `faction_source` or `profession`, and its faction or profession, plus the profession's skill rank when upstream supplies it).
- For comparison and links: `stats` (the item's own stats with its suffix and without its enchant, by upstream stat name, non-zero only), `armor_type`, or `weapon_type` and `hand_type`, where upstream has them, `weapon` (speed, minimum and maximum damage) for weapons, and `enchant_spell_id` (the upstream enchant's first `applySpellIds` entry, else its `spellId`; 0 with no enchant), which is the id Wowhead knows the enchant by.

**Each talent comparison row carries**

Besides the build entry fields (below), `best`, `change`, `screened`, `screened_from` (only on screened rows: the id of the build whose winner its local search started from, see Talent build screening, step 4) and `without_bonus`, every talent comparison row for a build other than the list's published build carries that build's own:

- `alternatives`, `alternative_slots` and `restricted_alternatives`, in the same shape as the list's top level, measured on that build's BiS on the searched race.
- `ties`, when the build's search found tied sets.
- `long_cooldown_alternatives`, in the same shape as the list's top level, measured on that build's BiS on the searched race.
- `race_comparison`: one entry per eligible race in the same shape as the list's top-level `race_comparison` (`race`, `set` with its `wowsims_link`, `change`, `unavailable_items`), where `change` is against this build's searched-race set, plus `change_from_bis`, the change against the list's BiS.

The published build's row leaves these out: they are the list's top-level fields. Results from before these fields existed still validate; the site then shows no build pages (see Spec page layout, item 15).

**Each build carries**

Every build entry (the published build and every talent comparison row):

- `talents`: the talent string, each tree's name and points, and each picked talent's tree, name, spell id, rank and maximum rank, from upstream's talent tree file for the class (`ui/sim/talents/trees/<class>.json`) at the pin.
- `rotation`: the upstream APL file the build simmed with (its own, or the base's), as a pinned path, and from #131 a readable priority list (see Site, Spec page layout).

Every published set (`best`, ties, `other_race_bis.best`, and each talent comparison `best`) carries `wowsims_link`: a link that opens upstream's sim with that exact setup, so a reader can see the talents and full rotation and sim it themselves. It is `https://wowsims.com/forever/<class>/<spec>/#<hash>`, where `<class>/<spec>` is the scenario's upstream `ui/specs/<class>/<spec>` directory and the hash is upstream's `IndividualSimSettings` proto (player gear with enchants and suffixes, race, professions, talents, APL, consumables and spec options; raid and party buffs; debuffs; the fight profile's encounter; tanks for tank lists), built with upstream's Go proto types from the request that produced the set's final sim, zlib-compressed and standard base64, which is the format upstream's site reads (`ui/sim/state/sim_links.ts`).

Each list file also carries `long_cooldown_alternatives`: per trinket slot, the published long-cooldown rows (see Long-cooldown trinkets), each an alternatives row whose item carries `long_cooldown_seconds`, plus `better_than_bis` or `tie_with_bis` where step 5 of that section says so; an empty list for a slot with none. Results from before this field existed still validate; the site then shows no long-cooldown rows or note. Each list file also carries `alternative_slots`: per slot, the number of kept pool candidates and the no-value floor as a % change from BiS (see Alternatives selection), with an off-hand entry whenever the pool has off-hand candidates, even when the BiS wears a two-hander. It also carries the scenario's `page_notes` (an empty list when there are none).

**Tier list**

Rank DPS builds independently at 180, 300 and 420 seconds. Read the 300-second ranking inputs directly from the canonical five-minute results. Read the other two from the fixed-gear measurements. The tank ranking uses TPS on the threat list. Each ranking records the error margin; the tier page explains it once above the lanes instead of printing it on every card (Visual design). A row is one talent build of one spec (every build in the spec's talent comparison, screened builds included) on its best race, so "Rogue is S tier" always names the build that earned it. Rows whose difference is inside the error margin share a tier. Tier boundaries are config, not hand-picked per run. A ranking whose specs are all pending has status `pending` (see Pending results).

1. Rows: for each spec with a published list (the DPS list for the DPS ranking, the threat list for the tank ranking), one row per entry in its `talent_comparison`. Two builds of one spec are separate rows; a spec with three builds has three rows.
2. Best race: the race whose result on that build beats the build's searched-race result by more than the error margin, highest mean first; when no race does, the searched race (the spec's default race). At three and seven minutes apply this rule to the selected set for each race, using that duration's searched-race winner as the baseline. A newly leading race uses its measured set. For canonical BiS, this is the rule that starts a challenger-race search, so on the published build the best race is `other_race_bis.race` when `other_race_bis` exists, and its value is `other_race_bis.best`. On every other build, the best race's value is its entry in that build's own `race_comparison` (see Each talent comparison row carries): the build's searched gear with enchants re-optimized for the race. Faction restrictions don't change the row, as for every BiS (see Restricted items); the linked page shows what that race's faction can't use.
3. Value: the row's objective metric (DPS, or TPS on the threat list) with its 95% error, from the best race's set. Ranks, tier boundaries and ties follow the existing rule over every row of the ranking together: rows are tied when their gap fits within the combined 95% error, a connected group of tied rows takes the competition rank and tier of its highest row, and a tier is placed by how far its first row is behind the ranking's top row. Every row of a ranking shares the fight and buff profiles, so rows are comparable across builds and specs.
4. Screened builds are ranked like any build and marked `screened`. The screened icon describes the build's shorter canonical search (Talent build screening, step 3). Its searched result can be slightly low. Keep that flag when a preset earns the row at another duration. They are never left out, because a reader asking "is Arms worse than Fury" needs the row.
5. Each entry carries `spec`, `build` (the build id), `build_name`, `race` (upstream's race name, for example `RaceUndead`), `searched_race`, `screened`, `published_build` (true for the build the spec's list publishes), `value`, `error_95`, `rank`, `tier` and `tie`. A spec and build pair appears once per ranking. Tier lists from before these fields existed still validate; the site then shows one card per spec, as before.
6. Version the result schema. Each DPS ranking identifies its profile version, duration and variation. For each row record the winning gear source (searched or pinned preset), mean DPS, 95% half-width and sample count. Retain the preset path and pin when it supplies the gear. Store or reference within the same archived run the exact winning setup and its `wowsims_link` built from the measured request (see Each build carries). The run records the simulator pin, profiles and deterministic seed inputs so the row can be reproduced. A reference to canonical gear resolves the specific build and race, including the challenger set where applicable.
7. Tier assembly and the static site only read recorded results. The five-minute view reuses the canonical metrics, errors and winning setups without another sim. Extra duration measurements do not feed the canonical drift gate or `changes.json`. For an older schema with a single ranking, resolve its actual duration from that run's recorded fight profile and profile history. Offer only recorded views and preserve the historical rows and links.

**History**

Every published run is kept under `runs/<run id>/`, so any past BiS list or tier list can be reproduced and diffed.

## Site, automation and hosting

Everything runs on free tiers: GitHub Actions computes, Vercel (Hobby) serves a static site at bis.safetybelt.dev from this public repo, and results are plain JSON shipped as static files. Nothing uses blob storage.

**Compute: GitHub Actions**

- The code repository is public, because standard GitHub-hosted runners are free in public repositories ([GitHub docs](https://docs.github.com/en/billing/concepts/product-billing/github-actions)).
- A nightly workflow fans out one job per spec using a build matrix, so specs run in parallel.
- Run order respects dependencies: DPS specs first, then the five-minute tier list's top DPS sets the tanks' TPS floor, then tank survivability lists, then tank threat lists.
- Each run plans its work per search target before any sim: skip, incremental or full (see Incremental runs and simulation cache). The matrix includes only specs with work, and the run does nothing beyond planning when every target is skipped.
- Long work resumes instead of restarting: no single upstream call is planned to take more than 30 minutes, every finished call is cached, and a run that runs out of job time hands over to a continuation run (see Resumable work).
- A manual "run now" trigger exists for config changes. It takes a mode (`auto`, `full` or `exhaustive`) and an optional list of specs. Before Milestone 14 it is the manual publish run below, which always runs the fast full search.

**Site: Vercel**

- A static site built from the JSON and deployed by Vercel's Git integration on every push to the main branch. Hobby allows 100 deploys a day and 100 MB per deploy; we deploy only the latest results, and full run history stays in the repo ([Vercel limits](https://vercel.com/docs/limits)). Hobby can't connect to repos owned by a GitHub organization, so the repo lives under a personal account. Hobby is non-commercial only; adding ads or donations-for-perks later would need Pro or another host.
- The Vercel project (`forever-bis`, root directory `site/`) and the bis.safetybelt.dev domain already exist. Vercel also builds a preview deployment for every pull request, which is how a results pull request is reviewed before it publishes.
- Pages: tier list (DPS rankings by duration and tank ranking, one card per talent build, see Visual design); one page per spec with BiS, per-slot alternatives, talent comparison, race comparison, and warnings, laid out as in Spec page layout (item names include their suffix; restricted items show a badge such as "Alliance only", "Horde quest" or "Requires Tailoring", with the skill rank added, as in "Requires Tailoring 300", only once upstream supplies it, next to the best alternative without that restriction and its % loss); one page per non-winning talent build with the same sections (see Spec page layout, item 15); for tank specs, a page per list (threat and survivability) in the same layout, showing TPS, TMI, chance of death and DPS, with the "Threat partly unverified" note (see Risks); a changes page; a methodology page listing fight profiles and assumptions, with an "Unsimulated effects" section (anchor `unsimulated-effects`) that explains the badge (Spec page layout, item 2), and a "Long-cooldown trinkets" section (anchor `long-cooldown-trinkets`) that explains why trinkets with an on-use cooldown of 20 minutes or more are never BiS, using the configured threshold, and lists the ones that appear in the run's results. `run.json` names the fight and buff profile versions a run used but not their contents, so the site build reads the profile details (duration, variation, targets, buffs) from `config/` and fails if a version there differs from the one in `run.json`; the page never describes a profile the run didn't use.
- Every page, including the tank pages, is built and tested from fixture JSON that validates against the output schemas, so it renders before real results of its kind exist. Pending specs and rankings (see Outputs and data model, Pending results) show "Coming soon" instead of results.
- Item source, on every BiS item and alternative: the category plus its detail. Raid and dungeon drops show the boss and the raid or dungeon; crafted items show the profession, and BoP or BoE only when upstream supplies it; quests show the quest name and side; vendors show the vendor's name and city or zone; reputation shows the faction and standing; world drops show the zone; PvP shows the rank only when upstream supplies it. `unknown` reads "Source unknown". The alternatives can be filtered by source category (see Spec page layout).
- Every page shows the upstream wowsims version it was simmed with and a visible link to wowsims, as their MIT license notice asks.
- During development the subdomain simply isn't shared. Launch means announcing it.

**Spec page layout**

Every spec list page (the DPS page, and each tank list page) follows this layout. The page is built from the list file alone; nothing on it needs a network call at view time, other than the site's own icon files (see Visual design). It is styled as Visual design says.

1. Header: spec name; winning build name, race and professions; the objective metric with its error; the fight profile name, linking to the methodology page; an "Open in wowsims" link (`wowsims_link` of the BiS); the Talents and Rotation buttons (item 16); and the list's `page_notes`, if any, as short text under the header. A faction switch (Any, Alliance, Horde; default Any; kept in the URL hash, for example `#faction=horde`) applies to the whole page.
2. Warnings: one line under the "Best in slot" heading, right above the gear table, about the gear the table shows, not about everything the search measured. It reads "Unsimulated effects · 2 items in this BiS", with " · 1 known issue" added when the spec has known issues (only the known issues when no shown item is flagged), and expands in place to list each flagged item with its slot and Wowhead link, then the spec's known issues, then one sentence on what the badge means, linking to the methodology page.
   - The items are the ones the gear table shows in the current view: the page's own BiS (on a build page, that build's BiS), the challenger race's gear while the race picker shows it (item 15), and the faction switch's replacement items (item 7), each item and suffix counted once. The count and the list follow the view as it changes.
   - The line is hidden when no shown item is flagged and the spec has no known issue.
   - Flagged items that appear only as alternatives are not listed. `warnings.json` still lists every flagged item in any result (Outputs and data model); the page just doesn't show the rest.
   - The "Unsimulated effect" badge, on gear rows, alternatives rows and identical members alike, links to the "Unsimulated effects" section of the methodology page (`/methodology/#unsimulated-effects`), which says that upstream doesn't simulate all of the item's effect, so the list may undervalue it, and that the next run picks up upstream's fixes.
3. Talents panel (opened as item 16 says): the build name, the points per tree (for example "17/34/0"), the picked talents grouped by tree with their ranks, each linking to its Wowhead spell, and the talent string to copy. Wowhead's talent calculator isn't linked, because its URLs don't take a talent string (checked 2026-12-13).
4. Rotation panel (opened as item 16 says): links to the rotation in wowsims (`wowsims_link`) and to the upstream APL file at the pin, and from #131 the priority list: prepull actions with their times, then the rotation's visible entries in order, each spell linking to Wowhead, conditions in small text.
5. Gear table: one row per slot with the slot, the item (Wowhead link, suffix in its name, badges for faction, profession, new item and unsimulated effect), its enchant (Wowhead link) and its source. Each slot row has a toggle, "Alternatives (n)", that opens a panel right under it:
   - No reference row: the gear row right above the panel is the reference, so the panel starts with the alternatives (#254).
   - Up to `alternatives.top` rows (5) from the published rows, best first. Each shows the item, its source, its change on the objective metric with the error (for example "−0.84% ± 0.21%"), the stat differences from the item the gear row shows in the current view (for example "+12 Strength · −1% Hit"; weapons also compare speed and damage), any set bonus lost, and a "Tied with BiS" badge where it applies. The item the gear row shows is the BiS item, its faction replacement (item 7) or the challenger race's item (item 15). The change on the objective metric is always the published change from the page's BiS, as measured. A row whose item, or one of whose identical members, is the item the gear row shows is left out of the panel, so a faction replacement is never listed twice.
   - Weapon rows: a row with `paired_with` reads as a pair, for example "Sword X + Tome Y", and links both items; a row with `replaces_off_hand` says "Two-hander, replaces off hand". When the BiS wears a two-hander, the off-hand slot still has a gear table row, showing "Two-hander equipped" with an "Alternatives (n)" toggle whose rows compare their stats with the two-hander in the main-hand row, so the best one-hand pair is one click away.
   - Identical items: a row or BiS item with a non-empty `identical` list shows a chip after its name, for example "+7 identical", that expands in place under the row. The expanded list starts with "Identical for this spec", then the weapon types or armor types the members span (for example "Axe, Fist Weapon, Mace, Sword"), then one line per member with its Wowhead link, type, source and restriction badges. The row counts once toward the 5 rows shown. The source filter shows a group if any member has the category and names a member that has it; the faction switch shows a group if any member is usable, names a usable member and hides the members it can't use. A restricted BiS item whose identical list has an item the faction can use is replaced by that item, marked "Identical", not with a % loss.
   - A footer: "Best of n candidates", from `alternative_slots`.
   - Long-cooldown trinkets (trinket slots only): after the regular rows and before the footer, a sub-heading "Long cooldown, can't be used every fight" and the slot's `long_cooldown_alternatives` rows, rendered like other rows with a "<cooldown> cooldown" badge ("30 min", "60 min", "4 h") that links to the methodology page's `#long-cooldown-trinkets` section, and "Better than BiS" or "Tied with BiS" where it applies. The faction switch and source filter apply to these rows, but they are not counted toward the 5 rows shown and never set a source bound. The toggle's count includes them.
   - Trinket note: when any long-cooldown row on the page is better than or tied with BiS, one muted line per such trinket sits right under the last trinket row (below its open panel, if any), for example "Arcanite Dragonling is technically 1.42% ± 0.21% better than Cleansed Vilebranch Icon, but its 60 min cooldown means it can't be used every fight, so it isn't listed as BiS." For a tie it reads "ties with" instead of "is technically … better than". The item links to Wowhead and the cooldown to `#long-cooldown-trinkets`. The line names the BiS item its swap replaced. A trinket the faction switch's faction can't use has no line. The line always shows searched-race measurements, so while the race picker shows another race it ends with "Measured on <searched race>".
   - "Expand all" and "Collapse all" controls sit above the table. A link to a slot (for example from race comparison's unavailable items) opens that slot's panel.
6. Source filter: a row of toggle chips above the gear table, one chip per source category that any BiS item or published row on the page has, in the fixed order Dungeon, Raid, Crafted, Quest, Vendor, Reputation, World drop, PvP, Unknown, each marked with its source tag color (Visual design), then two small text buttons, "All" and "None".
   - All chips start on, which means all sources. Clicking a chip turns it off or back on, so "everything but raid and PvP" is two clicks; "None" and then one chip shows a single category. The chips are buttons with `aria-pressed` in a group labelled "Sources", on one line on desktop and wrapping below 640 px.
   - The chips that are off are kept in the URL hash as `hide=<ids>` (category ids, comma-separated, in the fixed order, for example `#hide=raid,pvp`), combined with the other keys as `race=orc&faction=horde&hide=raid,pvp&slot=...`. All chips on writes no key; an unknown id is ignored. With every chip off, each panel says "Pick at least one source" instead of rows.
   - With some chips off, a row qualifies if any of its categories is on. For an identical group, any member's category counts, and the name shown is a member with a category that is on.
   - Each panel shows up to `alternatives.top` (5) qualifying rows from the published rows, best first, but only rows whose place is certain. Alternatives selection publishes each slot's top `alternatives.top` rows, each faction's top `alternatives.top` usable rows and each category's top `alternatives.per_source` rows, so a useful candidate it didn't publish ranks below the slot's 5th published row and below its category's 3rd published row, and, with a faction picked, below that faction's 5th usable published row. For each category that is on, its bound is the lowest of those rows that exist (a group with fewer published rows than its size published all its useful candidates, so it sets no bound). A qualifying row shows only if it is at least as good as the bound of every category that is on. With the faction switch on Any this always shows at least `alternatives.per_source` rows (3) when that many qualify, so one category alone shows at least what the single-category filter showed before; with a faction picked a panel can show fewer, as item 7 says.
   - A slot with no qualifying row says "No option from the selected sources in this slot". The BiS rows stay: the filter picks among the alternatives, and the gear table is not a BiS searched from those sources.
7. Faction switch: Alliance or Horde hides rows that faction can't use; a BiS item that faction can't use is replaced in its slot by its best-without item from the restricted alternatives, marked with its % loss, and its panel lists rows that faction can use. Combined with a source filter, a panel can show fewer than 3 rows; it never shows rows the faction can't use.
8. Ties: tied BiS sets stay behind a toggle, as now.
9. Talent comparison: one row per build with its name (linking to its build page, item 15) and purpose, a "Screened" note when it applies, the objective metric with error, its change from BiS, its points per tree, and its "Open in wowsims" link. Mana left and time out of mana appear only for specs whose BiS or any build has mana (non-zero `mana_left` or any non-zero mana change).
10. Race comparison: race, faction, objective metric with error, change from BiS, and the BiS items that race's faction can't use, each linking to its slot's alternatives. Each race row selects that race in the race picker (item 15).
11. Challenger-race BiS: no separate section and no second gear table. In Race comparison, the challenger race's row is marked "Best race" and expands to list only the slots whose item or enchant differs from the BiS (item, enchant, source, Wowhead links) and an "Open in wowsims" link for its full set. When no slot differs, the row reads "Same gear as BiS" and has nothing to expand. Its alternatives are not shown or published.
12. Metrics: a DPS page shows DPS only (no TPS anywhere on the page); TPS stays in the JSON. A tank page shows TPS, TMI, chance of death and DPS.
13. Numbers: DPS, TPS and TMI with one decimal; percentages with two decimals; errors as "± x". Item ids, suffix ids and enchant ids are not shown as text: they live in links and in the JSON.
14. Size: the largest spec page and the largest build page are each under 400 KB (400,000 bytes) of uncompressed HTML. Below 640 px wide, the gear table and panels stack into one column.
15. Build and race picker: two selects in the header, Build and Race.
   - Build lists every talent comparison build, best first, with "(screened)" after screened builds; it defaults to the page's build. The winning build is the spec page itself. Every other build has its own page, `/specs/<spec>/builds/<build id>/` (tank lists: `/specs/<spec>/<list>/builds/<build id>/`), built from its talent comparison row with every section of this layout. Choosing a build opens its page and keeps the hash.
   - A build page's header names the build, its change from the spec's BiS ("1.84% behind Fire"), and when screened a "Screened" badge with the note "Gear found by a shorter search from <build>'s gear", naming the build in the row's `screened_from`. Results from before `screened_from` existed name the spec's winning build, as before. Its talent comparison table is the spec's, with the current build's row highlighted; its race comparison is the build's own. A best race on a build page has no expansion: only the winning build gets a challenger-race search (item 11), so its row says "Gear searched on <searched race>".
   - Race lists every eligible race with its faction; it defaults to the searched race (the spec's default race). The choice is kept in the URL hash as `race=<race>` (lower-case, for example `#race=orc`), combined with the other hash keys as `race=orc&faction=horde&slot=...`; the searched race writes no key, and an unknown or ineligible race in the hash is ignored.
   - Choosing a race shows that race's entry from the page's race comparison: the header metric with its error, its change from the spec's BiS, and its "Open in wowsims" link; in the gear table, every slot whose enchant differs from the searched-race set shows the race's enchant, marked "Re-optimized for <race>". Items stay the same, because gear is searched only on the searched race. The faction switch is set to the race's faction and locked while a race is chosen ("Horde (Orc)"), so the faction rules of item 7 apply; choosing the searched race unlocks it and restores Any. Alternatives panels keep the rows measured on the searched race and say "Measured on <searched race>".
   - On the spec page, choosing the challenger race (item 11) shows its own BiS from `other_race_bis` in the gear table: slots whose item or enchant differs are marked "<race> BiS", and their panels say alternatives were measured for the <searched race> BiS instead of listing rows.
   - The picker data is embedded as per-race differences from the page's searched-race set (changed enchants, metrics, wowsims link, unavailable items) and adds at most 20 KB to any page. Without script, the page shows the searched race and the build select's options work as links.
16. Talents and Rotation panels: the Talents and Rotation buttons sit in the header's action row and open their panel as a full-width section directly under that row, inside the header band. Opening or closing a panel never moves, resizes or wraps anything in the action row or above it (the metric, "Open in wowsims", the buttons and the faction switch stay where they were); only what is below the header moves down.
   - One panel is open at a time: the other button switches panels, and the open panel's button or Escape closes it, returning focus to its button. Each button is a toggle with `aria-expanded` and `aria-controls`, shown pressed while its panel is open. Panel state is not kept in the URL hash.
   - The Talents panel lists the trees side by side, one column per tree, when the page is at least 900 px wide, and one under another below that, with the talent string and a "Copy" button at the bottom.
   - Without script, both panels render as collapsed disclosure sections under the action row that open in that same place, so the action row doesn't change either.
17. Links to other sites: every link to another host (Wowhead, wowsims, GitHub or any other) opens in a new tab with `noopener`, on every page: tier list, spec and build pages, changes and methodology.
   - The few links outside item rows (the "Open in wowsims" buttons, the upstream APL and GitHub links, the footer and prose) carry `target="_blank" rel="noopener"` in the markup.
   - The repeated item, enchant, spell and source links get the same two attributes from the page's script when they are followed: one listener on the document sets them on an off-site link at click time, which keyboard activation also fires. They are not in the markup because the largest build page holds about 1,800 Wowhead links (Beast Mastery Hunter in results PR #264), and the attributes would add about 56 KB to a page that is already about 352 KB of the 400 KB limit (item 14). Without script those links open in the same tab.
   - A click with a modifier key (Ctrl, Cmd, Shift) or the middle button keeps the browser's own behavior. Links to the site's own pages and in-page anchors open in the same tab. Every page loads the script that does this, the methodology page included.

**Visual design**

Every page uses one dark look, "Armory" (Jonathan, 2026-12-16; mockups in `docs/design/`, where the bars and sample text are illustrative), set by the site's own stylesheet. No CSS framework, web font or icon font is added; the site keeps system fonts.

- Colors: page ground `#0f1117`, row surface `#161a23`, borders `#232733`, text `#e7e7ec`, muted text `#9a9db0`, accent gold `#f2cf83` for toggles, focus rings and the brand. Every color used for text has at least 4.5:1 contrast on the surface it sits on; a game color that falls short is lightened just enough to pass, keeping its hue.
- Class colors: Blizzard's class colors (Druid `#ff7c0a`, Hunter `#aad372`, Mage `#3fc7eb`, Paladin `#f48cba`, Priest `#ffffff`, Rogue `#fff468`, Shaman `#0070dd`, Warlock `#8788ee`, Warrior `#c69b6d`), lightened for text where the contrast rule needs it (Shaman). Each spec's name, wherever it appears, is in its class color.
- Item quality colors: item names are in the in-game quality colors (poor `#9d9d9d`, common `#ffffff`, uncommon `#1eff00`, rare `#0070dd`, epic `#a335ee`, legendary `#ff8000`, artifact `#e6cc80`, heirloom `#00ccff`), lightened for text by the contrast rule (rare and epic). Enchant names are green, as in the game's tooltips; "No enchant" is muted.
- Links: item, enchant, source and spell links are colored, not underlined; they underline on hover and focus. Links inside prose (methodology, notes) stay underlined.
- Item icons: every item name has its icon before it, a square with a 2 px border in the item's quality color (36 px in the gear table, 28 px in alternatives panels and identical lists, 22 px on the changes page). An item whose `icon` is empty, or whose icon file the build couldn't get, shows the same square with a neutral placeholder glyph. Icons are decorative (`alt=""`); the name carries the meaning. An item entry without `quality` or `icon` (results published before these fields) renders in the common color with the placeholder, so the site builds from older results.
- Icon files: the site build collects the icon names of every item entry it renders, checks each against `^[a-z0-9_-]+$` (others count as missing), and serves each once as `/icons/<name>.jpg`, the 36 px JPEG from Wowhead's icon server (`https://wow.zamimg.com/images/wow/icons/medium/<name>.jpg`), the same server upstream's site falls back to. Downloads are cached in `site/node_modules/.cache/icons`, which Vercel's build cache restores between deploys, and a cached name is not fetched again; with no cache a build downloads every icon (about 800, roughly 1 MB, at the pin). A failed download never fails the build: the item gets the placeholder and the build log counts the misses. `make check` and the site tests never use the network; they build with icons from a fixture directory. Pages load no image or script from another host. The icons are Blizzard's game art, used as Wowhead and wowsims use them on a free fan site; the 2026-12-05 decision to check Blizzard's fan content policy before any monetization covers them too.
- Icon markup stays small so the size rule (Spec page layout, item 14) holds: an icon is one short element carrying the icon name (for example `<i class="ic q4" data-i="inv_sword_19"></i>`), and the page's script sets its image when its row is shown (the gear table at load, a panel's rows when it opens). Without the script, icons show as quality-colored placeholders and everything else works.
- Spec page header: a full-width band tinted with the class color, fading to the surface, with a 3 px bottom border in the class color. The spec name is a large heading in the class color; under it the build, race, professions and fight profile; then the objective metric large with its error small beside it; then the "Open in wowsims" button (filled with the class color, dark text), the Talents and Rotation buttons (outlined, filled with the accent gold's tint while their panel is open), and the faction switch as a three-part segmented control (still kept in the URL hash).
- Gear table: each slot is a rounded row card on the row surface: slot name (muted), icon, item name in its quality color with its badges, enchant under the name, then the source as a small colored tag per category (dungeon, raid, crafted, quest, vendor, reputation, world drop, PvP, unknown; one color each) followed by its detail, then the "Alternatives (n)" toggle at the right in the accent gold. An open slot's panel attaches under its card with the same border. Badges ("Unsimulated effect", restrictions, "New item", "+N identical") are small outlined pills; "Unsimulated effect" is amber.
- Alternatives panel rows: icon, name and source, then the change on the objective metric in bold (red for a loss, muted for "Tied with BiS") with its error small beside it and a thin bar under it whose length is the row's loss relative to the largest loss shown in that panel (no bar on tied rows), then the stat differences, with a lost set bonus in orange under them.
- On the tier page, default to five minutes for runs with the three DPS rankings. Label the control “3 min”, “5 min” and “7 min”. Keep the selection in the URL (for example `?duration=420`) so a shared or reloaded link opens that view. On the three- and seven-minute views, show an “Upstream preset” label on a card only when the pinned preset won the fixed-gear comparison on the row's selected race. Explain once above the selected ranking: “Each build compares its five-minute BiS gear with its eligible upstream preset at this fight length. Cards without the Upstream preset label use five-minute BiS gear.” Legacy pages open at their recorded duration.
- Tier list: each ranking is a stack of tier lanes, best tier first. Each tier is a row: a colored tier letter block (one color per tier position, from red-orange for the top tier through yellow to green and blue), followed by one card per build in rank order, with no per-spec grouping or header. A card shows its rank, a class-colored stripe, the spec name in its class color, then the build name only when the spec has more than one card in that ranking (for example "Rogue · Combat Venom", or just "Enhancement Shaman" for a spec with one build), with no race shown, a small screened icon on screened builds' cards, and the metric in muted text, without its error. The card shows no tie marker: tied builds already share a rank and tier, and `tie` stays in `tierlist.json`. The screened icon is a short inline element, not a text pill; it carries an accessible label and a title reading "Screened: gear found by a shorter search; may be slightly low", and when the ranking has a screened card the line above the lanes repeats the icon with that meaning, so it can be found without hovering. The whole card links to the build's page: the spec page `/specs/<spec>/` for the published build, else `/specs/<spec>/builds/<build id>/` (tank cards link to the threat list's pages, `/specs/<spec>/tank-threat/` and `/specs/<spec>/tank-threat/builds/<build id>/`), with `#race=<race>` added when the best race is not the searched race, using the race picker's key (Spec page layout, item 15), so the canonical BiS page opens on the race the build ranked. Its DPS header always reports the canonical fight for that run. Give each new DPS card a separate “Open in wowsims” link beside the build link, using the exact measured setup and encounter for the selected duration, including a winning preset. The card never names the race; the race stays in `tierlist.json` for the link and the page. Above the lanes, one line names the metric and explains ties and the error margin: "<METRIC>. Builds within each other's 95% error margin share a rank and tier." A second line reads "Each tier is a row of cards. Each card is a talent build on its best race; open a card to see the race." A tier with no card shows "No build in this tier". A tier list without the per-build fields (item 5 of Tier list) shows one card per spec as before. Pending rankings show "Coming soon" as now. The tier list page stays under the 400 KB page limit (Spec page layout, item 14).
- Source filter chips: small pills, each with a dot in its category's source tag color and the category name; an "on" chip has the row surface with the text color, an "off" chip is outlined with muted text. "All" and "None" are plain muted text buttons after the chips. Each chip is at least 44 px tall below 640 px wide, as for every control.
- Warnings line: muted text with the "Unsimulated effects" label in the badge's amber; its expanded list uses the same item rendering as the gear table, with 28 px icons.
- Numbers everywhere follow Spec page layout item 13, the tier list included (DPS, TPS and TMI with one decimal, errors as "± x" with one decimal), except that tier list cards show the metric without its error (see Tier list above).
- Other pages (changes, methodology) use the same header, colors, type, links and item rendering.
- Below 640 px wide: the header's buttons wrap, the gear row cards stack (icon and name, enchant, source, toggle), panel rows put the change beside the name and the stat differences under them, tier chips wrap, and every button, toggle and segmented control is at least 44 px tall.

**Links to Wowhead and wowsims**

Wowhead serves WoW Forever under its `forever` path (upstream's `WOWHEAD_EXPANSION_ENV` 16), and its item ids match upstream's, including Forever's own items (checked 2026-12-13 on 272105 Darkspear Pauldrons and 284716 Band of the Better Half).

- Items: `https://www.wowhead.com/forever/item=<id>`. Wowhead's page doesn't take our suffix id (a `rand` parameter is dropped), so a suffix item links to the base item and the link text keeps our suffix name.
- Enchants and talents: `https://www.wowhead.com/forever/spell=<id>`, using `enchant_spell_id` or the talent's spell id.
- Sources: `npc=`, `zone=`, `quest=` and `faction=` links from the ids in each source, when present.
- Every item gets a link. Wowhead fills in Forever item stats only as players discover them, so a page can show hidden stats, and an item Wowhead has never seen shows its not-found page. The build never calls Wowhead to check, and the page loads no Wowhead script. The only Wowhead requests are the site build's icon downloads (see Visual design).
- `wowsims_link` (see Outputs and data model, Each build carries) opens upstream's sim with the full setup. It is the full rotation view, and a reader who sims it there gets the published metric within its error.

**Manual publish run**

Results are published through a pull request, never by a direct push to the main branch. Until nightly automation (Milestone 10) exists, this is the only way results reach the site.

- A `workflow_dispatch` workflow runs the fast full search with `cmd/bis` for every configured spec that has a pipeline (DPS specs now; tank specs once Milestone 7 adds them), or for a listed subset. It reuses the segments, simulation cache and continuation runs of the DPS acceptance workflow (see Incremental runs and simulation cache, Resumable work), so a run that outlasts one workflow run continues instead of failing. It has no time budget of its own; `run.json` records its wall time and runner time.
- When every listed spec is done, it assembles the output tree with Milestone 8's command (latest results under `results/` plus `results/runs/<run id>/`), validates every file against the output schemas, runs the beat-the-preset and local-optimum checks on every winner, and opens a pull request with the results from a branch named for the run id. It never pushes to the main branch.
- Hold the next manual publish until #283 is implemented and the #277 roster is included. Use this planned overnight full publish as the first production measurement. In `run.json` and the results PR, report three runner-time totals in seconds, summed across segments: canonical five-minute search (including comparisons and alternatives), three-minute fixed measurements, and seven-minute fixed measurements. Retain wall time, total runner time and continuation count for #100. Resume unfinished fixed measurements with the same frozen inputs and reuse completed work. On the results PR preview verify 29 distinct DPS builds across 11 scenarios at each duration, then spot-check canonical page navigation and row-specific wowsims imports, including a preset winner if present. #277 stays open for its own roster and build-page verification.
- A subset run is allowed only at the same upstream pin and settings as the latest published run. Specs it doesn't run keep their latest published lists, and `run.json` names the run each spec's lists came from. Same settings means no change under `config/` between the latest published run's commit and the run's own commit, apart from the scenario files of the specs being run. Otherwise the workflow fails and asks for a full run, so a tier list never mixes pins or settings.
- An explicit spec list starts a new run; it never adopts another run's pending continuation (#94).
- Every target in a run sets new-item flags from the run's start time, and continuation runs keep that time, so a run's flags don't depend on when each target ran.
- A failed beat-the-preset or local-optimum check doesn't discard the run: the results pull request opens as a draft marked as failing, with the failures listed first. Only a run whose checks all pass opens a pull request ready for review.
- The pull request description lists every spec's winner and metric, the check results, wall and runner time, and the specs carried over from an earlier run. Jonathan reviews the results on the pull request's Vercel preview. Merging it publishes: Vercel deploys main. Until Milestone 10, that review is the drift gate.
- Re-running with the same inputs and the same cache gives byte-identical files, apart from the run id, timestamps and timing fields in `run.json`.

Milestone 10 runs the same workflow on a schedule and adds the pin bump, the drift gate and automatic publishing. The manual dispatch stays as the "run now" trigger.

**Publishing gate**

From Milestone 10 on, a run publishes automatically only if all tests pass and no result moved more than the drift threshold (see Testing). Otherwise the results go to a review branch and the run opens a GitHub issue summarizing what moved.

## Incremental runs and simulation cache

Most nights little changes. Each run therefore reuses earlier work in four layers (skip, warm start, cache, resumable work). It runs the full search whenever reused work could be wrong, plus once a week as a safety net.

**Terms**

- Search target: one search that produces a winning set. A spec's targets are each talent build's BiS on each of its lists (dps, tank-threat, tank-survival), each challenger race's BiS (Race comparison), and each "best set without this set bonus" (Search, step 6).
- Incumbent: a search target's winning set in the last published run.
- Fingerprint: a SHA-256 hash of everything that can change a result. A record hash covers the upstream database record as the adapter loads it, serialized deterministically.

| Fingerprint | What it hashes | Scope |
| --- | --- | --- |
| Engine | Every non-test Go file in `adapter/`, `config/` (code, not config data), `pool/`, `prune/`, `rank/`, `search/`, `tierlist/` and `cmd/bis/`; our `go.mod` and `go.sum`; the Go toolchain version | Whole run |
| Sim | At the pinned upstream module: every non-test `.go` and `.proto` file outside `ui/` and outside the `sim/<class>/` directories of other classes; upstream's `go.sum`; the item database's global tables (everything except item, enchant and random suffix records) | Per class |
| Settings | The scenario file, the talent build, the fight profile, the buffs and consumables profile, the ranking, pruning, search and local search config, the current phase, the overrides, and the seed | Per target |
| Pool | The sorted candidates (item id, suffix id) of the pruned pool, each with its record hash: the item record, the suffix record, the records of its candidate enchants, and its flags | Per target |
| Dependencies | Values the target reads from other specs: for tank lists, the TPS floor and the survivability set's TMI | Per tank target |

Reading upstream files by path to hash them follows the same rule as the scenario base: no upstream code is imported or copied. Which `sim/` directory belongs to which class is a config table. Config validation fails if a class has no directory. A `sim/` directory not in the table counts as shared, so a change there changes every class's sim fingerprint.

**Run modes**

Before any sim, the planner gives every search target one mode and a reason, and records both in `run.json`.

| Mode | When | What runs |
| --- | --- | --- |
| Skip | All five fingerprints equal the incumbent's | Nothing. The previous results are copied into the new run, marked with the run they came from |
| Incremental | The engine, sim and settings fingerprints are unchanged, and the pool or dependencies changed only in safe ways (below) | Warm start |
| Full | Anything else: the engine, sim or settings fingerprint changed; a candidate in the incumbent set was removed or its record changed; a tank floor loosened; there is no state, or the state is from an unfinished run; the canary failed; the target is due its weekly full run; a manual full run | The full search (Search, with Search cost). When an incumbent exists, pruning step 1 computes stat weights at the incumbent instead of the starting gear |
| Refresh | Set by the nightly budget only (Search cost) | Local search from the incumbent with fresh stat weights and every kept candidate as focus |
| Exhaustive | Manual only | Exhaustive mode (Search cost) |

Safe pool changes are added candidates, and removed or changed candidates that are not in the incumbent set (their alternative rows are dropped or re-simmed). A safe dependency change is a tank floor that got stricter (a higher TPS floor or a lower TMI limit) while the incumbent still meets it: the allowed sets can only shrink, so the incumbent is still best. If the incumbent fails the stricter floor, the target runs in full.

**Warm start (incremental mode)**

1. Canary: re-sim the incumbent at high precision with the target's seed. With the same fingerprints and seed, the metric must equal the stored value exactly. If it doesn't, the target runs in full and the run opens a `type:automated` issue naming the target and both values.
2. Prune the new pool with the stored pruning weights. The kept pool is the previous kept pool, minus removed candidates, plus new candidates that pruning keeps. With the same weights, earlier pruning decisions don't change, and the rules are applied again to the new candidates. New candidates that the effect screen covers are screened against the stored screen gear and floors. A changed fight profile encounter (mob type, creature family or area) changes the settings fingerprint, so the target runs in full.
3. Challengers, built from the incumbent for each new kept candidate N:
   1. Slot swap: N in its slot, in each position for rings and trinkets, with enchants as in Search cost (Enchants in the gear search).
   2. Weapons: a new two-hander replaces both hands. A new main hand is tried with the incumbent off hand and with each kept off hand; a new off hand with the incumbent main hand and each kept main hand. When the incumbent uses a two-hander, a new one-hander is tried with every kept item for the other hand. For dual wield, both hand assignments are tried when the item allows them.
   3. Set bonuses: if N belongs to a set, for every bonus threshold reachable with kept pieces, the best combinations that reach it with N included, ranked by stat-weight score, up to `local_search.set_combos` (default 8) per threshold, with the other slots from the incumbent. If N replaces a piece of a set bonus active on the incumbent, also the combinations that keep that bonus by moving it to other slots.
   4. Uniqueness: if N conflicts with an incumbent item (unique-equipped or unique category), the challenger replaces the conflicting item with each kept candidate for that slot.
   5. Professions: challengers that need another profession pair are ranked in that pair's request (see Restricted items).
   6. Several new candidates at once: one more challenger applies every new candidate's best single swap together, and the set combinations in step 3.3 may include other new pieces.
4. Run local search steps 2 to 5 (Search cost) on these challengers, with the incumbent as the start set.
5. If the winner changed, recompute stat weights at the new winner and prune again (Pruning, step 9). If the kept pool changes beyond the new candidates, run local search again with those changes as focus candidates, once. If the kept pool still changes, the target runs in full.
6. Alternatives, set-bonus targets, talent comparison and race comparison then run as in Search, with Search cost. With an unchanged winner, almost all of their sims are cache hits, so only rows for new or changed candidates cost sims.

Every result records its mode, and for skipped and incremental results, the run its base came from. The methodology page explains the modes.

**Simulator updates**

Every nightly run bumps to upstream's latest commit, runs our tests on it, reports the watch list, and adopts it (see Upstream sync and watch list). Classes whose sim fingerprint changed run in full; the rest use the planner as usual. `sim_updates: weekly` is available as a fallback if nightly full runs ever exceed `nightly.target_hours`. With it, a nightly run adopts a new pin only when it changes no class's sim fingerprint, and the weekly full run adopts the latest pin.

**Weekly full run and audit**

- Every target runs in full once a week on `full_run.weekday` (default Sunday, UTC), even if nothing changed.
- Audit: the weekly run compares each target's full winner with the incumbent it replaces. When the incumbent came from an incremental run and the full winner beats it by more than the error margin, the run opens one `type:automated` issue per target ("incremental search missed a better set") with both sets, both metrics and the slots that differ. The audit result is also recorded in `run.json`, so the miss rate is visible over time.

**Simulation cache**

- Every upstream call whose answer we use is cached: raid sims, bulk ranking calls and chunks, stat weights, enchant optimizer calls and compute stats.
- Cache key: SHA-256 of the call kind, the exact request as deterministically serialized protobuf (which holds the seed, iterations, precision, gear with item, suffix and enchant ids, and every setting), the class's sim fingerprint, and the record hashes of every item, suffix and enchant id in the request. The engine fingerprint is not part of the key, because the key already describes the exact request.
- Each entry stores the answer, a checksum, the run that created it and the run that last used it. An entry with a bad checksum, or one that doesn't decode, is deleted and recomputed with a warning, never trusted.
- Writes are atomic (write a temporary file, then rename).
- Storage is the GitHub Actions cache, one entry per spec and class sim fingerprint, with key `sims-v1-<spec>-<sim fingerprint>-<run id>-<attempt>-<segment>`, restored by the prefix `sims-v1-<spec>-<sim fingerprint>-`. Entries can't be changed once saved, so each save writes the spec's whole cache as one compressed archive, after every segment and also when a job fails or is cancelled. After a successful save, the job deletes older entries with the same prefix through the REST API (the workflow needs `actions: write`). GitHub gives each repository 10 GB of Actions cache by default, evicts entries unused for 7 days, and limits cache uploads to 200 a minute ([GitHub changelog, Nov 2025](https://github.blog/changelog/2025-11-20-github-actions-cache-size-can-now-exceed-10-gb-per-repository/), [Jan 2026](https://github.blog/changelog/2026-01-16-rate-limiting-for-actions-cache-entries/)).
- Size: each spec's cache stays under `cache.max_mb_per_spec` (default 400 MB, so 14 specs use at most 5.6 GB and an older fingerprint's entries fit beside them during a pin change). Before saving, entries not used in the last `cache.keep_runs` runs (default 14) are dropped, oldest use first, then more by oldest use until the spec is under budget.
- The cache is never committed to git.
- Runs on a pull request (the `run:dps-acceptance` label and its tank equivalent) restore the main branch's cache and save their own entries, which GitHub scopes to that branch.

**Resumable work**

- Bounded calls: no upstream call may be planned to take longer than `resume.max_call_minutes` (default 30). Before a bulk ranking call, the planner estimates its time from upstream's bulk cost (about 380 iterations per candidate, plus the finalists' high-precision iterations) times seconds per iteration. Seconds per iteration are measured for that target by a short timed sim, once per sim fingerprint, and cached. A call over the limit is split into chunks of candidates in a fixed order (sorted by item id, suffix id, enchant ids). Each chunk keeps its top M, where M is at least the number of finalists the unsplit call keeps, and then the union of chunk finalists is ranked in one call, split again if needed. This can't lose the true best set: a set in the overall top M is in its own chunk's top M. The fixed order means a rerun asks the same questions and hits the cache.
- Each finished call is written to the cache at once, so a timeout loses at most one call's work.
- Segments: a job stops starting new calls after `resume.segment_minutes` (default 320 of GitHub's 360), saves the cache, and hands over to the next segment in the same workflow run. A segment that finishes no call fails with a message naming the call and its estimate; with bounded calls this means a single sim exceeded the limit, which is a bug.
- Continuation runs: if a workflow run uses all its segments (`resume.segments_per_run`, default 8) with work left, it saves the cache, marks our run `incomplete` in `run.json`, publishes nothing, and starts a continuation run through `workflow_dispatch` with the same run id, pin and config. No job fails because it ran out of segments: work left after a workflow run's last segment always moves to a continuation run, and the fixed per-job segment chain of the #6 acceptance workflow goes away. After `resume.max_continuations` (default 3, or 10 in exhaustive mode) continuations, it opens a `type:automated` issue and stops, keeping the cache, so a manual rerun resumes where it stopped.
- Any later workflow run with the same fingerprints restores the cache and resumes, because work is keyed by request, not by run. This includes a manual rerun after a fix.
- Pin freeze: while a run is incomplete, later runs keep its pin and config so its cached work stays valid. Runs share the concurrency group `nightly` without cancelling, so a scheduled run that starts while a continuation is running waits, then continues the incomplete run instead of starting a new one.

**State**

Every published run commits `results/state/<spec>/<target>.json` per search target: the five fingerprints, the mode and its reason, the base run, the incumbent set with its metric and error, the stored pruning weights, the kept pool with record hashes, the finalists, the last full run id, and for tanks the floor values used. A run held by the drift gate puts its state on the review branch with its results, and the next run starts from the last published state. State files are internal: the site doesn't read them.

## Upstream sync and watch list

We depend on [wowsims/forever](https://github.com/wowsims/forever) as a pinned Go module and bump the pin nightly behind tests. Upstream ships roughly 2,500 to 3,400 commits a month (Sep to Nov 2026), so the code must touch as few upstream internals as possible.

**Rules**

- Import only upstream's public request and result types (protobuf messages) and top-level entry points: raid sim, stat weights, compute stats, bulk sim, enchant optimizer (upstream's `ReforgeOptimize`), item database loader. All upstream calls go through one adapter package in our repo.
- Availability needs the main database on its own, which `database.Load()` doesn't give (it merges `leftover_db.bin`, and the embedded bytes aren't exported). The adapter reads `assets/database/db.bin` and `assets/database/leftover_db.bin` from the pinned module's source and decodes them with upstream's `UIDatabase` proto type. This is upstream's published data, not code, and is never copied into our repo. The adapter fails loudly if either file is missing or can't be decoded, or if the two files together don't hold exactly the items and enchant records `database.Load()` returns.
- Never copy upstream code into our repo. If we need a change upstream, we propose it there.
- The nightly job bumps the pin to upstream's latest commit, runs our tests, and only then runs sims. Classes whose sim fingerprint changed run in full (see Simulator updates). It never bumps while an incomplete run holds the pin.
- If the bump breaks the build or tests, the run keeps the old pin, publishes nothing new, and opens a GitHub issue with the failure.

**Watch list**

Each run reports changes since the last pin in these upstream areas:

| Upstream area | Why it matters |
| --- | --- |
| `proto/api.proto`, `proto/common.proto` | Our adapter's contract |
| `sim/core/bulk` | Bulk ranker; watch for tank metric support (the TODO in `ranking.go`) |
| `sim/core/reforge_optimizer` | Enchant optimizer results; a reforge or gem field returning to `ItemSpec` needs a spec change |
| `assets/database` | New items, phase changes, first-seen dates; items and enchants moving between `db.bin` and `leftover_db.bin` (an enchant going live becomes available) |
| `tools/database/gen_db/main.go` (`simmableItemFilter`, `simmableEnchantFilter`), `assets/database/loader.go` | How upstream splits the main and leftover databases, which defines availability; a loader change may let us drop our own split |
| `ui/sim/constants/missing_effects_auto_gen.ts` | Items gaining or losing simulated effects |
| `ui/specs/*/*` presets, APLs, known issues | Default rotations and builds; spec caveats we surface |
| `ui/specs/*/*/defaults.siml`, `builds/`, `spec.ts`, `presets.ts` for specs on `build` or `presets` bases | A new `defaults.siml` switches the spec's base; a changed `spec.ts` or `presets.ts` may make bridge values stale |
| Tank class files (druid, warrior, paladin) | Threat values still awaiting in-game verification |
| `ui/sim/proto/utils.ts` (`raceToFaction`) | Source of our cited race to faction table |
| `sim/core/item_effects.go` (`HasEnchantEffect`) | Decides which enchants are stat-only for enchant dominance |

**Open upstream issues to track**

- [#964 Measured proc rates on Forever](https://github.com/wowsims/forever/issues/964): can reshuffle trinket and weapon rankings.
- [#58 Enchants the sim cannot model yet](https://github.com/wowsims/forever/issues/58).
- [#59 Stat weights for percent stats](https://github.com/wowsims/forever/issues/59): affects our pruning.
- [#36 Implement all known buffs and debuffs](https://github.com/wowsims/forever/issues/36).
- Per-spec tracking issues still open, including [#10 Protection Paladin](https://github.com/wowsims/forever/issues/10).

When upstream adds metric choice to its bulk ranker, a dedicated milestone switches tank ranking to it (see Milestones).

**Manual pin bump (Milestone 18)**

Until Milestone 10 bumps the pin nightly, the pin moves only through a pin bump pull request, and the next publish run after it is a full run of every configured spec, since a subset run can't change the pin. The first bump (#252) lands after #246 and before the first full publish run that carries every part of Milestone 16. That one run starts with no cached answers for every class whose sim fingerprint the new pin changes (every class, if `sim/core` changed), so it publishes current upstream data and is also #100's cold-cache measurement (Jonathan, 2026-12-16). Tanks are not required for 1.0, so the bump doesn't wait for #7. Counts this spec quotes "at the pin" were measured at 9c28cd2; the bump pull request lists their new values and a later spec PR refreshes them.

The bump pull request:

1. Moves `github.com/wowsims/forever` in `go.mod` to upstream's latest default-branch commit on the day the work starts, and names that commit and its date. It raises the Go version only if upstream's `go.mod` requires it.
2. Re-reads every config value that cites an upstream commit (scenario `bridge` blocks, `race_to_faction`, preset gear and APL paths, talent strings checked against upstream's talent trees) at the new pin. An unchanged value gets the new commit; a changed value is updated and listed in the pull request. A spec that gained `defaults.siml` moves to the `siml` base and drops its bridge block in the same pull request, instead of the issue a nightly run would open.
3. Fixes the adapter for any upstream API change. Upstream changes are absorbed in `adapter/` only; other packages change only where a test's expectation about the pin moved.
4. Updates the tests whose expectations are facts about the pin: item and enchant counts, the main and leftover database split, `SPEC_CAN_DUAL_WIELD`, presets, item sources and fixtures built from the real databases. The pull request lists every moved expectation with the upstream commit or file that moved it. A failure that can't be traced to an upstream change is treated as our bug: fixed in the pull request if it is small, otherwise reported there and filed. No test is skipped, loosened or deleted. If `SPEC_CAN_DUAL_WIELD` now lists Enhancement Shaman, its page note is removed in the same pull request.
5. Re-checks the watch list: a table in the pull request description lists, for each Watch list area, the files that changed between the two pins with a one-line summary, and for each open `type:upstream-watch` issue whether the new pin resolves it, changes it in part, or leaves it unchanged. The pull request proposes closures; it doesn't close watch issues.
6. Lists each DPS class's sim fingerprint at both pins. A class whose fingerprint didn't change reuses cached answers in the publish run, and #100 counts its targets as warm.
7. Adds the previous-BiS check to the publish run (see Testing and validation, Previous BiS).
8. Adds two dispatch inputs to the publish workflow, used only for measurement. `prior_cache: false` makes a logical run restore no cache that another logical run saved and save nothing to the shared cache; its own continuations still restore its own cache. `relevance_filters: false` runs fast mode with Pruning step 10 skipped; it is rejected together with `publish`.
9. Runs `make check` and targeted tests locally. It starts no full, acceptance or publish run from its branch: the publish run after the merge is the full run.

**The bump's publish run**

After the bump merges, one manual publish run on main runs every DPS spec with default inputs. Nothing else is dispatched until it finishes or opens its results pull request, because publish runs share the `nightly` concurrency group and a queued run would sit between its continuations. Its results pull request is reviewed before merging as follows.

- Checks: beat-the-preset, local optimum, previous BiS and the output schemas, as on every publish run. Only a failure of one of these, or a published item that the live import check can't load, holds the merge. An exact match with an earlier winner is never required.
- Winner changes: for every DPS spec, the review compares the winning build, race, metric and every BiS slot with two runs. #136's full fast DPS run, logical run [49516683886](https://github.com/safetybelt/forever-bis/actions/runs/49516683886) at pin 9c28cd2, has the same search rules apart from #142's relevance filters, so its differences come mostly from upstream. The run on the site, [49049353616](https://github.com/safetybelt/forever-bis/actions/runs/49049353616) from 2026-12-13, is what readers see today; its differences also include our own changes since (main-database availability #138, weapon setups #136, relevance filters #142). Each difference gets one of four labels in a comment on the results pull request:
  - Tie: the previous-BiS check puts the earlier set within the error margin of our winner. Slot changes inside a tie need no further reason.
  - Upstream: the changed slot's item, enchant, set or proc, or the class's talents, rotation, presets or sim code changed between the pins, or the item database changed (a new item, a phase, changed stats). The label cites the upstream commit or file.
  - Our change: only against the 2026-12-13 run, explained by #138, #136 or #142.
  - Unexplained: none of the above. This includes a winner that moved beyond the error margin in a class whose sim fingerprint didn't change, and a metric that moved more than the drift threshold (3%) with no upstream change in that class. Each gets a `type:bug` issue; it doesn't hold the merge unless one of the checks above failed.
- #100: the run records wall time and runner time in `run.json` as usual. The review adds to #100 the critical path (the longest chain of jobs, from the workflow's job timestamps), whether a continuation ran, and per-target prior-run hits, which are zero except for classes listed as warm in step 6. If wall time exceeds `nightly.target_hours`, #100 records which fix applies or accepts a continuation on the first night after a bump, as it asks.
- #227 item 5: the run's cold `pruning effect screen` stage time and target totals for DPS Warrior and Retribution Paladin are the filtered side. Once the run is finished, two runs with `relevance_filters: false` and `prior_cache: false`, one per spec, give the unfiltered side on the same pin and code, also cold. The comparison (stage times, target totals, kept-pool sizes) is posted on #227. These side runs don't hold the results pull request.
- Live import check: run on the results pull request before it merges (see Testing and validation).
- After the results merge, the relevance filter check's reference moves to this run: a small pull request regenerates `search/testdata/relevance-<run id>.json` from it and points the check there.

**Later bumps**

- #7 builds the tank pipeline on the pin #252 sets. If the pin and the DPS settings are unchanged, its tank publish run can be a subset run of the tank specs.
- No second manual bump is planned before Milestone 10. If WoW Forever releases new items or a phase before #7 publishes, another manual bump may come first. Any later bump, manual or nightly, follows the same pull request rules, and its publish run is a full run of every DPS and tank spec. It also re-checks the tank watch-list areas (tank class files, threat values, bulk ranker metric choice #21), runs the previous-BiS check on tank lists once tank lists are published (on each list's objective metric, with the list's floors), adds a tank set to the live import check, and records the combined DPS and tank wall time.

## Testing and validation

Tests prove two things: the code does what this spec says, and the published BiS really is best within the sim's error margin. Every test below is required before the first public launch.

**Policy B saved-answer regression.** Exercise the winner-only challenger search with deterministic saved answers for the ordinary search and for Policy B. Assert which partner passes run as well as the resulting winner and ties.

- **CONTINUE into a tie.** Give the incumbent two-hander 1,000 DPS and the optimized opening pair 960 DPS. Only a source group advances the main-hand enchant that raises the best first-pass pair to 967.5 DPS. Give this pair `d = −3.25%` and `h = 0.20` points, with every other upper endpoint lower. Assert `U = −3.05%` and a buffer of `3.50` points. Every initial pair loses, but Policy B must CONTINUE. Make the ensuing off-hand partner swap the only way to discover a 999-DPS pair with `d = −0.10%` and `h = 0.20` points. Both searches must retain the two-hander and that exact tie, checking the item, suffix and enchant on each hand. A winner-only assertion would miss the lost tie.
- **Decisive STOP.** Supply a case where ordinary search actually starts a partner rerun, all prerequisites hold and the upper endpoint clears the strict STOP boundary. Verify that Policy B skips the rerun and that the incumbent and all already-discovered ties, including a two-handed finalist tie, survive.
- **Boundary and missing evidence.** With the other prerequisites met, require CONTINUE at `U = −buffer`. Separately, remove required paired evidence and require CONTINUE even when an independent-error estimate would clear the boundary.

| Test | What it checks | Pass criterion |
| --- | --- | --- |
| Unit: long-cooldown trinkets | Fixture database with trinkets whose own on-use cooldown is 15 min, exactly 20 min, 30 min and 4 h, one with only a 30 min `categoryCooldownMs`, and a 60 min non-trinket; a synthetic scorer where a long-cooldown trinket is best in a trinket slot, a starting gear and a preset that hold one | Only the 20 min, 30 min and 4 h trinkets are flagged. No searched set of any kind (BiS, ties, build BiS, screened build, race comparison, challenger race, without-bonus, fixed-gear) holds one; the starting slot starts empty; the preset is ineligible. The trinket is measured and published in `long_cooldown_alternatives` with `better_than_bis`, counts toward no group or source bound, and the regular rows are the same as without it |
| Long-cooldown trinkets at the pin | The flagged list built from the real pinned databases | Equals the recorded list (at 289d6dbc: 7734, 10725, 13164, 16022, 260819, 260820, 260821); a change fails the test so the pin bump updates it |
| Site: long-cooldown trinkets | Fixture output with a long-cooldown trinket better than BiS in both trinket slots, one tied with BiS, one below BiS, a faction-restricted one, and results without `long_cooldown_alternatives` | Panels list the rows under the sub-heading with the cooldown badge, outside the 5 shown and the source bounds; one note line per better or tied trinket, naming the larger gain and the BiS item it replaced; the faction switch hides a line its faction can't use; the race picker adds "Measured on"; older results render with no rows or note; the methodology section has the anchor |
| Unit: pool rules | Class, slot, phase, main database only (a leftover item or enchant never enters; a force-included leftover item does), overrides, unique-equipped (per item id across suffixes), restriction flags (faction, faction-only sources, profession items and profession sets), one candidate per random suffix | Fixture items land in or out of the pool, with the right suffix candidates and restriction flags, exactly as expected; an unknown suffix id fails pool construction |
| Unit: alternatives selection | Selection on a synthetic scorer with planted rows, including enchant-only items and a category with fewer useful items than its size | Each group publishes its true top rows when they are separated by more than the screen error; no row at or under the floor is published; only finalists are simmed at high precision (counted sims) |
| Unit: identical items | Planted slots with identical rows across sources, factions and weapon types, rows identical to BiS, one member whose result differs by a tiny amount, and record twins | Identical rows publish once with `identical`, count once toward each group, and the next distinct items fill the panel; the differing member keeps its own row; BiS twins fold into the BiS item; record twins are simmed once and the shared result equals a real sim of the twin |
| Site: spec page | Every rule in Spec page layout and Links to Wowhead and wowsims, on fixture output, with a DOM test for the source filter and faction switch | Each rule holds; a DPS page has no TPS; the largest fixture page stays under the size limit; a challenger race with gear identical to the BiS renders no gear table and reads "Same gear as BiS"; a challenger race differing in two slots lists exactly those two |
| Unit: compose per-build results | Compose on fixture build target directories: a winning build, a fully searched other build, a screened build, races whose enchants re-optimize, and a build target missing one race | Every non-winning talent comparison row carries its own alternatives, slot counts, restricted alternatives, ties and race comparison, equal to its build target's output; the winning row carries none of them; `change_from_bis` is against the list's BiS; a missing race fails compose; compose runs no sim (counted sims) |
| Site: build and race picker | Fixture output with three builds (one screened), a challenger race on the winning build, and races with re-optimized enchants, plus the latest published results (which lack the per-build fields) | One page per non-winning build at its path, none for results without the fields; build select navigation keeps the hash; `race=` round-trips through the hash with `faction=` and `slot=`, and an unknown race is ignored; a chosen race updates the header metric, change and wowsims link, marks exactly the slots whose enchant differs, and locks the faction switch to its faction; the challenger race shows its own BiS slots; screened builds show the badge and note; without script the searched race renders; the largest spec page and build page stay under the size limit |
| Site: visual design | Fixture output with every quality, an item with an empty `icon`, an icon name that fails the name check, and a fixture icon directory; the palette's text colors | Every item name carries its quality class and every item its icon element or placeholder; the build fetches nothing in tests and a failed or invalid icon gives the placeholder, not a build failure; `/icons/` holds exactly the names the pages use; every text color passes 4.5:1 on its surface; tier lanes list rows in rank order with one-decimal numbers; the largest page, built from the latest published results and from fixtures, stays under the size limit |
| Site: page usability pass | Fixture output with flagged items both in the BiS and only in alternatives rows, a flagged item that only the challenger race wears, a faction replacement that is also a published row, known issues on one spec and none on another, and a slot whose published rows set source bounds (a category with more published rows than `alternatives.per_source` behind a better row from a hidden category); every page type | Every off-site link opens in a new tab with `noopener` (markup links carry the attributes, item links get them on click; modified clicks are untouched; own-site links and anchors keep the same tab), on every page type; the source chips follow item 6 (all on by default, two clicks hide two categories, `hide=` round-trips through the hash and ignores unknown ids, None shows "Pick at least one source", no row past a category's bound shows, a single category shows at least its top `alternatives.per_source` rows); opening either header panel leaves the action row's markup and order unchanged and puts the panel after it, one panel at a time, Escape closes and returns focus, without script the panels are disclosures in that place; the warnings line lists only flagged items the gear table shows, follows the race picker and faction switch, hides with nothing to say, and every badge links to the methodology section; no panel has a reference row, stat differences compare with the item the gear row shows, and the gear row's own item never repeats in its panel; the largest page stays under the size limit |
| wowsims link | Every `wowsims_link` in a fixture run, decoded | Decodes to the set's gear, talents, race, APL and encounter |
| Unit: pruning | Score top K (two-handers and one-handers ranked separately in the main hand), weapons per group, conditional effects against the fight profile, effect screen floor and cap with a fixture ranker (weapons paired with their partner), the paired confirm stage (an inconclusive candidate passes or fails on the paired comparison; a candidate at or below its floor is never confirmed), the main-hand floor as upstream equips it, set relevance, relevant-only coverage, `force_keep`, suffix candidates counting once toward K with the top S kept, exhaustive mode bypass | Fixture items land kept or dropped exactly as the rules say; a `force_keep` item is never dropped; exhaustive mode keeps everything the pre-filter rules kept |
| Unit: weapon pairing | On a synthetic scoring function with planted cases: a caster where a one-hander plus held off-hand beats the staff by a margin, one where the staff wins, a dual-wield melee spec where a one-hand pair beats the two-hander, and a spec without dual wield (one-handers pair only with shields and held off-hands) | Weapon screen, gear search and local search each find the planted best setup from a two-hander start set and from a one-hand start set; when a two-hander wins, the published off-hand rows exist, carry `paired_with`, and include the best one-hand pair with its % loss; when a pair wins, two-hander rows carry `replaces_off_hand` |
| Unit: Mutilate with no shortlisted dagger pair | Use a deterministic non-dagger start where either single preset dagger swap loses to the start, both together win, and the normal hand shortlist drops a required dagger so no dagger pair survives. | Both the full search and the screened local search score the preset pair on the current gear with every other slot fixed and select it as the winner. |
| Unit: Mutilate with a weaker shortlisted dagger pair | Give another legal dagger pair single-hand scores high enough to survive ordinary shortlisting. Verify that the ordinary candidates include the weaker pair and omit the stronger preset pair. | Both search paths still score and select the preset pair on merit. A rule that only tries it when no legal dagger pair survives fails this fixture. |
| Unit: Mutilate pair boundaries | Use small deterministic cases for both paths and count candidates at weapon ranking or local seed selection. | An already-generated preset pair enters the comparison once. An unavailable dagger or an illegal combination (such as a unique-equipped conflict) excludes the pair. A lower-scoring legal preset pair loses. On the screened path, a winning pair whose measured result clears the existing promotion margin triggers a full search. |
| Dual wield at the pin | Upstream's `SPEC_CAN_DUAL_WIELD` at the pin | Matches the list the adapter test records (Hunter, Rogue, DPS and Protection Warrior at 9c28cd2); a change fails the test, so the Enhancement page note is reviewed in the same pin bump |
| Unit: ranker | Successive halving with constraints | On a synthetic scoring function, finds the known optimum and respects constraints |
| Adapter contract | Our adapter against the pinned upstream | Round-trips a raid sim, stat weights, bulk sim and enchant optimizer request for one spec per class; random-suffix candidate stats equal upstream's `ComputeStats` |
| Availability at the pin | Every DPS and tank candidate pool and every slot's enchant options, built from the real pinned databases | No item id that is only in `leftover_db` (unless force-included) and no enchant effect id without a main-database record enters any pool or enchant list; the main and leftover databases together equal `database.Load()` |
| Live import check | The `wowsims_link` of the Warrior and Mage `best` sets of a publish run, opened on wowsims.com in a fresh browser profile (no cached database or saved settings), after a change to availability rules and after each pin bump, on the bump's results pull request before it merges | The site's gear export holds every published item, suffix and enchant id. The site's DPS, at the published iterations or more, is recorded with the site's upstream build; if it is outside the published DPS ± 2 × its error, the check names the build and opens an issue, since a site build ahead of the pin can differ for reasons outside our search. A published item, suffix or enchant missing from the import holds the results pull request |
| Beat the preset | Our BiS vs upstream's preset BiS gear set, where one exists | Ours sims at least as high, within the error margin. Lower = search bug |
| Previous BiS | In every publish run whose upstream pin differs from the latest published run's: each DPS spec's earlier BiS (the winning build's set, with that run's build and race) from the latest published run on main and from the relevance filter check's reference file, simmed at the new pin with the same seed rule and final precision as our winner | Ours sims at least as high, within the error margin; a failure fails the run's checks like beat-the-preset. A reference with an item or enchant that is no longer available, or with a build id no longer configured, is skipped and listed with the reason. The results pull request lists per spec our metric, each reference's metric at the new pin, and the slots that differ |
| Local optimum | Every single-slot swap of the winner, plus the weapon moves of Weapons: two-handers and one-hand pairs (step 3) | No swap or move beats it by more than the error margin |
| Determinism | Same inputs, two runs; inputs include the base state for incremental targets | Identical JSON output, whether a target ran in full, incrementally, or from the cache |
| Tank constraints | Tank list winners | Crit-immune; meets the TMI or TPS floor stated for its list |
| Drift gate | Each run vs the last published run | Any metric moving more than 3% (configurable) holds publishing for review |
| Output schema | Every output file against its JSON Schema, on fixture runs that are DPS-only (tank specs and ranking `pending`) and DPS plus tanks | Every file validates; pending specs and rankings are present with status `pending`; a first run's `changes.json` says it is the first run |
| Compute fixtures for DPS durations | Supply canonical results for a screened build whose preset loses at 300 s and wins beyond the margin at 420 s, plus a published build with race-specific enchants and a challenger set. Have another race take the lead at 180 s. | Assert the exact item, suffix and enchant inputs on each race, unchanged build settings, selected source, DPS, error and best race at each duration. The 300 s result equals the canonical row. Within or exactly at the set margin the five-minute gear wins, and within the race margin the searched race wins. |
| Counted calls and continuation | Instrument every sim and search entry point with fixture scores. Include distinct sets, an identical preset, a missing preset and an illegal preset. Interrupt and resume with completed measurements cached. | The 300 s view adds zero calls. At each other duration the only sim requests are final-precision fixed measurements of each distinct eligible build/race/setup. Identical or ineligible presets leave one measurement. Count zero search, enchant, alternatives, set-bonus and challenger invocations. Changing only duration misses the cache. Resuming matches uninterrupted rows and accounts for completed work once. Assembly and site rendering issue zero calls. |
| Duration ranking and site fixtures | Include a connected tie crossing a configured tier boundary, a seven-minute preset winner, and archived single-duration results with and without per-build fields. | Check competition ranks and tiers independently per duration. Opening the page selects five minutes, and sharing or reloading three or seven minutes restores its ranking. The canonical build link resolves on the selected race. Decode the row's wowsims link and compare items, suffixes, enchants, race, talents, APL, buffs, professions and encounter duration/variation with its winning request, including the seven-minute preset. The archive shows its recorded 180 s ranking and exposes only its available links. |
| Site: gear labels on fixed-duration rows | Render a seven-minute preset winner beside a five-minute BiS gear winner. The preset loses for the first build at three minutes. | At seven minutes, assert that the preset winner's row contains the exact label “Upstream preset”, the other row has no gear-source label, and the explanation appears once above the ranking. Switch to three minutes and assert that the same build loses its label and the explanation still appears once. The five-minute view has neither the preset label nor the fixed-gear explanation. |
| Unit: tier list | Tiers from fixture results with configured boundaries, and per-build rows from fixture list files: a spec with three builds (one screened), a published build with `other_race_bis`, a build whose best race beats its searched race by more than the margin, and one whose best race is only within the margin | Rows whose difference is inside the error margin share a tier, across builds and specs; every build is one row; the best race and value follow Tier list, item 2 (the within-margin build keeps its searched race; the published build uses `other_race_bis`); a spec and build pair appears once; building the tier list runs no sim (counted sims); a ranking with no results is `pending` |
| Site: tier list | Fixture tier list with per-build rows (a screened row, a best race other than the searched race, a tank ranking `pending`), and an archived tier list with one row per spec | One chip per row in rank order with spec, and build only for a spec with more than one row; no chip shows a race name; links go to the spec page for the published build and to `/builds/<build id>/` for the others, with `#race=` only when the best race differs from the searched race, and every link resolves to a built page; screened rows show the pill; the old tier list renders one chip per spec; the pending ranking shows "Coming soon"; the page stays under the size limit |
| Unit: scenario base | Fallback chain on fixture spec directories | Picks `siml`, then `build`, then `presets`; fails on a missing named file or an uncited bridge value; ignores the bridge once `defaults.siml` exists |
| Golden scenarios | 3 fixed scenarios (one caster, one melee, one tank) with frozen pins | Exact match to stored results; updated only on purpose |
| Unit: enchant dominance | Dominance on fixture enchants | Drops only enchants another enchant beats on every stat; never drops an effect enchant or compares across professions |
| Unit: local search | Local search on a synthetic scoring function with planted cases (a better set two swaps away that needs a set bonus, a weapon pairing, a knock-on cap swap, and a start set that is already best) | Finds the planted best set in every case and keeps an already-best start set |
| Relevance filter check (nightly workflow) | Real pools, every DPS spec, pruning with the relevance filters against the reference results: #136's full fast DPS run, logical run [49516683886](https://github.com/safetybelt/forever-bis/actions/runs/49516683886) at dec4d90 (the code merged as main 5d236b8), pin 9c28cd2. A pin bump replaces it with the bump's publish run | Pruning runs twice at the reference build's saved weights and gear: once with the filters and once with the pre-filter rules (exhaustive mode's pruning). The check fails if the pre-filter rules keep a reference BiS item and the filters drop it. If the pre-filter rules keep a top-5 row and the filters drop it, the row is listed with its replacement. The replacement is the best candidate from the filtered pool that isn't already among the surviving rows, measured as a paired swap into the reference BiS. Its gap is compared with the dropped row's gap within the error margin. Rows that the pre-filter rules also drop at those weights are counted and listed, but they don't fail the check: the check runs at the final weights only, and a real run can still find them in pruning round 1. Reference rows whose item is no longer in the pool are skipped and counted. Every DPS spec runs, whatever an earlier spec found. The full fast DPS run (M17) is the check that every BiS holds |
| Fast vs exhaustive | Fast full search vs exhaustive mode (an exhaustive-mode run with `reference_run`; the retired `baseline-pr83` is not used), every DPS and tank spec, once before launch and after search-rule changes. Both winners are simmed again with the same code, seed and precision | Each target's gap is recorded and published; a gap over `exhaustive.alert_pct` opens exactly one issue per target, and a later run with the same gap comments on that open issue instead of opening another |
| Unit: nightly budget | Planner downgrades on fixture estimates | Downgrades follow the stated order, stop once the estimate fits, and a target downgraded 7 nights in a row opens one issue |
| Unit: build screening | Screening on a synthetic scoring function with three screen groups: a group whose second build is more than the threshold behind its leader, a group whose only build is far behind the other group's leader, and a group of two builds within the threshold | Only the first group's second build is screened; the lone build and both builds of the third group get the full search; the screened build's local search starts from its own group's winner (`screened_from`), not the spec's best build; a screened build that beats its group's best full result by more than the error margin triggers its own full search; `run.json` records each build's group, screen result and mode |
| Unit: screen groups | Every scenario in `config/scenarios/`, plus synthetic builds: a new build added with only a talent string and no `screen_group`, a build whose two top trees tie, and a build with an override | Every configured build's derived group matches Talent build screening's table with no override set; the new build is grouped by its most-points tree and screened only against that group, with no config or code change; the tie goes to the earlier tree; the override wins; no case fails validation or the run |
| Unit: fingerprints | Fingerprints on fixture upstream trees, databases and configs | A change under another class's `sim/` directory leaves a class's sim fingerprint unchanged; a change under `sim/core` or an unknown `sim/` directory changes every class's; a changed item record changes only the pool fingerprints of targets with that item |
| Unit: run planner | Mode and reason for fixture states | Every row of the Run modes table, including a stricter tank floor the incumbent meets (incremental) and fails (full), and a removed incumbent item (full) |
| Unit: challengers | Challenger generation on fixture pools | A new set piece yields combinations reaching each reachable threshold; new weapons yield the pairings listed; unique conflicts and profession pairs are handled |
| Unit: warm start | Incremental vs full on a synthetic scoring function with planted new items (one that wins only through a set bonus, one through a weapon pairing, one through a knock-on cap swap, and one that doesn't win) | Incremental picks the same winner as full in every case and keeps the incumbent when nothing beats it beyond the margin |
| Unit: cache | Key stability, atomic writes, corrupt entries, size budget | Same request gives the same key across processes; a corrupt entry is recomputed; replaying a target from cache gives byte-identical JSON; the budget drops entries in the stated order |
| Unit: resumable work | Call splitting, segments, continuation | No planned call exceeds the limit; chunked ranking finds the same top M as unsplit ranking on a synthetic function; a run interrupted after any call resumes in a new process without repeating a finished call (counted sims); work left after the last segment moves to a continuation run instead of failing |
| Weekly audit | A seeded incremental winner worse than the full winner beyond the margin | The weekly run opens exactly one issue for that target, and none on a second run with the same state |
| Nightly time budget | A full run of every spec | Finishes within `nightly.target_hours` |

A check that compares our winner with a recorded or upstream set (Beat the preset, Previous BiS, Relevance filter check) skips a set that holds a long-cooldown trinket and records the skip and its reason, since our search may not wear one. The local optimum check never swaps one in.

**Spot checks before launch**

Compare our BiS for each spec against Mythicsims and community guides. Every disagreement gets a written explanation on the methodology page or a bug fix.

**Local-first checks**

`make check` runs every lint, format check, vet and unit/adapter test for Go and the site, and must pass locally before any commit. CI runs the same target, so CI only confirms what already passed locally. Prerequisites are only Go and Node at pinned versions; every other tool is pinned in the repo and invoked through `make`. `make setup` installs dependencies and a pre-commit hook running the fast checks.

**Test runtime**

Unit and adapter tests run on every push in under 10 minutes. Beat-the-preset, local-optimum and golden scenarios run nightly as part of the publishing gate. Nightly runs also check that a night with no changes plans every target as skip and runs no sims.

## Milestones

Seventeen milestones (1 to 10 and 12 to 18; 11 is a planned follow-up), each with a GitHub issue (16, 17 and 18 have several parts), each built to final spec. A milestone is done only when its acceptance criteria pass in CI.

Build order (Jonathan, 2026-12-11; 16 added 2026-12-13, 17 on 2026-12-14): 1 to 6, 12, 13, then 8, 9, 15, then 16, then 17, then 18 (the upstream pin bump #252, then one full publish run that is #100's cold-cache run; order changed by Jonathan, 2026-12-16), then 7, then 10, then 14. DPS results reach the site before tanks; tank results plug into the output, tier list and pages that 8, 9 and 16 already built. 16 runs in this order: #128 (alternatives selection), then #130 (output fields), then #127 (page layout), then #131 (rotation list), with the visual polish issue (#238) after #236 (identical items) and before the next full publish run, so that run carries `quality` and `icon`, and the build and race picker (#243) after #238 and before that run, so it publishes every build's results, then the per-build tier list (#246) after #243 and before that run, so it publishes one tier list row per build; that next full publish run is the bump's publish run, after 18's pull request; one manual publish run after #130 refreshes the published results for #127's preview. 17 runs after #138 (main-database availability): #136 (weapon setups) first, then #142 (relevance filters), one at a time, because both change pruning and the weapon search; #136's full run is the reference that #142 is checked against.

| # | Milestone | Depends on | Acceptance criteria |
| --- | --- | --- | --- |
| 1 | Repo, Go module, upstream adapter, CI | None | Adapter contract tests pass; pinned upstream commit recorded; CI runs on push |
| 2 | Scenario and profile config | 1 | Every DPS and tank spec has a scenario with 2 to 4 builds; config validates; profiles versioned |
| 3 | Item pool and availability | 1, 2 | Pool unit tests pass; source metadata and unsimulated-effect flags present on every item |
| 4 | Stat weights and pruning | 3 | Pruning unit tests pass; must-keep rules hold on every spec's real pool (superseded in part by 17's relevance filters) |
| 5 | Ranker (pluggable, constrained) | 1 | Ranker unit tests pass; upstream bulk ranker and our ranker agree on DPS for 3 specs |
| 6 | DPS pipeline: BiS, alternatives, sets, talents, races | 4, 5 | Beat-the-preset and local-optimum pass for every DPS spec; determinism test passes |
| 7 | Tank pipeline: threat and survivability lists | 8, 13, 15, 18 | Tank constraint tests pass; local optimum holds per list; tank half of fast vs exhaustive recorded; a manual publish run produces every tank list, the tier list's tank ranking is `complete`, and tank pages render real results; `run.json` records the combined DPS and tank wall time |
| 8 | Tier list and output JSON | 6, 13 | Every output file validates against its JSON Schema, including tank lists and the tank ranking from fixtures; the tank ranking is `pending` in a DPS-only run; tier ties follow the error margin rule; a first run's `changes.json` says so |
| 9 | Static site | 8 | Every page in Site, tank pages included, renders from fixture JSON; pending specs and rankings show "Coming soon"; item sources follow the display rules; item entries carry enchant names; methodology profile details match the run's profile versions; wowsims credit link present; deploys through the existing Vercel project |
| 10 | Nightly automation, drift gate, publishing | 7, 8, 9, 13, 15, 18 | Full nightly run completes on GitHub Actions; drift gate holds a seeded regression; issue opened on failure |
| 12 | Simulation cache, resumable work and measurement | 6 | A seeded run cancelled partway and resumed by a new workflow run repeats no finished call; a real full-pool Warlock Destruction job, cancelled after one segment and resumed by a new workflow run, repeats no finished call; no job fails for lack of segments; cache replay is byte-identical; per-stage measurements recorded |
| 13 | Fast full search | 12 | Local search, enchant handling, weapon screen, build screening, scheduling, warm-started pruning round 2, set-bonus and race targets, screened refine, ±0.2% (±0.25% TMI), nightly budget; a full fast DPS run, including Warlock Destruction and every race and set-bonus target, fits `nightly.target_hours` with beat-the-preset and local-optimum passing; gaps vs the saved baseline (since retired, see Exhaustive mode) recorded for every target it held. Merged with the time budget waived; the remaining speed work is #100, #103 and #104, required before 14 |
| 14 | Incremental nightly runs | 10, 13; #100, #103, #104 | A seeded night with no change skips every target with zero sims; a seeded new item runs only the affected targets incrementally; planner, warm start and audit tests pass; one weekly full run completes on GitHub Actions |
| 15 | Manual full run and publish | 8, 9, 13 | One dispatch on GitHub Actions runs every DPS spec and opens a results pull request with the full output tree; every file validates against 8's schemas; the preview deployment renders it; a rerun with the same inputs and cache gives byte-identical files (apart from run id, timestamps and timing); an explicit spec list never adopts a pending continuation |
| 16 | Spec page redesign (#127; parts #128, #130, #131, #236, #238, #243, #246, #274) | 8, 9, 13, 15 | Alternatives selection publishes each group's top rows with no no-value rows and sims only finalists at high precision; list files carry talents, rotation file, wowsims links and item stats; the spec page follows Spec page layout with Wowhead links, the largest page under 400 KB, and no TPS on DPS pages; the rotation priority list renders for every build; pages follow Visual design, with item icons and quality colors; every build has its own page with its alternatives and race comparison; off-site links open in new tabs, the source filter takes several categories at once, the Talents and Rotation panels don't reflow the header, warnings list only the shown BiS, and panels have no reference row; and the race picker shows any build on any eligible race, with no new sims; the tier list has one row per talent build on its best race, linking to that build's page |
| 17 | Weapon setups and pool relevance (#136, then #142) | 13, 16; #138 | #136: two-handers and one-hand pairs are compared in every screen and search, off-hand rows are published under a two-hander BiS with the best pair's % loss, Enhancement's dual wield note shows, and a full fast DPS run records every winner. #142: the relevance filters cut the kept pool, the relevance filter check passes with no dropped BiS item, and a full fast DPS run at the same pin keeps every BiS within the error margin of #136's run, with kept-pool sizes and stage times compared |
| 18 | Upstream pin bump (#252) and its publish run (#100) | 15, 16 | The bump pull request pins upstream's latest commit, re-reads every cited config value, lists every moved test expectation with its upstream cause, re-checks the watch list, lists sim fingerprint changes, and adds the previous-BiS check and the measurement inputs, with `make check` passing. Its publish run on an empty cache passes beat-the-preset, local optimum, previous BiS and the live import check; every winner change against runs 49516683886 and 49049353616 is labeled; #100's measurements and #227 item 5's comparison are recorded |

13 merged before #7 started, so #7 builds on 13's search and owns the tank half of fast vs exhaustive.

Pin: the `wowsims/forever` pin stays at 9c28cd2 until 18's bump pull request (#252) merges, after #246 and before the first full publish run with every part of 16. That publish run re-runs every DPS spec on an empty cache and is the measurement #100 asks for. 7 builds on the new pin. See Upstream sync and watch list, Manual pin bump, for the pull request, the publish run's review and later bumps.

**Planned follow-up milestone**

11 (issue #11): Switch tank ranking to upstream's bulk ranker once it supports metric choice. Done when a side-by-side run picks the same tank sets.

## Open items

Each open item has a recommendation; the spec assumes the recommendation until decided otherwise. Decision issues are labeled `type:decision`.

| Item | Recommendation |
| --- | --- |
| Future fight profile review (#12) | Compare the five-minute 1.0 DPS profile against raid logs when available. A later change gets a new profile version |
| Survivability floor X | 15% TMI margin; tune after seeing first tank results |
| Cleave or multi-target lists | Out of scope for launch; the fight profile format already supports it |
| Consumables tiers | One standard profile at launch |
| Monetization | Launch free. Revisit after launch: donations first, supporter perks later. Before any paid feature, check Blizzard's fan content policy and move off Vercel Hobby (non-commercial) |

## Risks

| Risk | Impact | Mitigation |
| --- | --- | --- |
| Items with unsimulated effects | Some endgame items (Scarab Brooch, Kezan's Unstoppable Taint, Vanquished Tentacle of C'Thun, Jagged Obsidian Shield) are undervalued | Kept and flagged whenever upstream's simulation gives them any value for the spec. One that doesn't beat an empty slot is dropped, because its flag couldn't be shown anyway: the no-value floor hides it. `pruning.force_keep` can bring one back. The nightly run picks up upstream fixes |
| Relevance filters drop an item that matters | A real BiS or top alternative never reaches the sim | Wide caps (24 weapons per group, about 2× the worst rank seen); the effect screen sims each effect item; filters rerun at the round-2 winner; the relevance filter check against the last unfiltered run; exhaustive mode skips the filters and its gap check opens an issue over 1%; `pruning.force_keep` |
| Two-hander vs one-hand pair misjudged | A staff or two-hander wins only because pairs weren't compared, or the other way round | Every screen and search compares whole weapon setups with a partner for the empty hand; local-optimum check includes the weapon moves; off-hand alternatives are published under a two-hander BiS |
| Unverified tank threat values | About 74 upstream TODOs await in-game checks, many on threat | "Threat partly unverified" note on tank pages until they close |
| Rotation quality | Tier list partly measures APL quality, not only class strength | Show upstream known issues per spec; spot checks against logs |
| Missing upstream defaults | 8 of 14 specs have no `defaults.siml`, so their bridge values can drift from upstream's UI defaults | Fallback chain with cited bridge values; watch list flags changes to the cited files; automatic switch once `defaults.siml` lands |
| Upstream churn | A pin bump breaks our build | Single adapter package; keep old pin on failure; issue opened automatically |
| Compute time | A full run misses the overnight budget, or a job exceeds GitHub's 6-hour limit | Fast full search; per-stage measurement and an issue on overruns; bounded calls, segments and continuation runs; simulation cache; incremental nightly runs; `sim_updates: weekly` as a fallback |
| Fast search misses a better set | A published BiS is slightly worse than the true BiS | Accepted for nightly speed (Jonathan, 2026-12-09); exhaustive mode measures the gap and opens an issue over 1%; enchant check and local-optimum test on every winner; gaps shown on the methodology page |
| Alternatives screen misses a row | A filter shows a near-equal 4th-best row instead of the 3rd | Screen margin of 2 extra finalists per group, all measured at high precision; exhaustive mode measures every candidate |
| Warm start misses a better set | A published BiS is wrong until the next weekly full run | Full run on any engine, sim or settings change; weekly full run with an audit that opens an issue on every miss |
| Tank floor circularity | Tank floors depend on DPS and on each other | Fixed run order: DPS, tier list, tank survivability, tank threat |
