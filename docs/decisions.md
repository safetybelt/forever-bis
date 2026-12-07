# Decision log

Every project decision, newest first, with the reason. To reverse one, open a PR that adds a new entry marked "Supersedes <date> <title>" and updates `docs/spec.md` to match. Never delete entries.

| Date | Decision | Why |
| --- | --- | --- |
| 2026-12-07 | Item binding (BoP/BoE) and PvP rank are shown only when upstream's item database supplies them; until then binding is `unknown` and PvP rank is omitted. Source categories add `vendor` and `unknown`. | Upstream's shipped database has neither field at the pin (its DBC reader parses binding but doesn't export it). Both are display-only and don't change pools, pruning or ranking, so blocking M3 on them, or keeping a hand-made list that goes stale, costs more than it gives. 27% of available items have no upstream source, so `unknown` must be a category. |
| 2026-12-06 | The tank healing model comes only from the fight profile; it is not a `presets` bridge value, and bridge blocks hold only settings our profiles and talent builds don't supply. | The fight profile always replaced the bridged healing model, so requiring it made `bis` warn on every tank run with no way to fix it (issue #39). One source per setting keeps tanks on the same healing and keeps warnings meaningful |
| 2026-12-06 | Scenario base uses a fallback chain: upstream `defaults.siml`, else an upstream build file, else upstream preset gear and APL files plus cited bridge values in our config; the source is recorded in output and switches to `defaults.siml` automatically when it appears. | At pinned upstream 9c28cd2 only 6 of 14 specs have `defaults.siml` (Feral Bear, Feral Cat, Mage, Rogue, Enhancement, Warlock, DPS Warrior and Protection Warrior lack it); waiting on upstream would block issue #2 indefinitely |
| 2026-12-06 | All lint and test checks run locally via one `make check` before commit; CI runs the same target as a backstop; tools pinned in the repo, only Go and Node required | Avoid pushing just to find out if code is valid, which caused repeated back-and-forth on a past project |
| 2026-12-06 | Project state lives in the repo (`docs/spec.md`, this log, `AGENTS.md`, GitHub issues). One short agent session per issue; a separate reviewer checks each PR against the spec | Long sessions lose history and cause duplicated or contradictory work |
| 2026-12-06 | Spec canonical copy is `docs/spec.md` in this repo | Codex and reviewers need to read it; the original draft doc was private |
| 2026-12-06 | Track work in GitHub Issues and Projects in this repo | Free, simple, integrates with Codex and with the nightly run's automated issues |
| 2026-12-05 | Repo `safetybelt/forever-bis` (public, personal account); site at bis.safetybelt.dev | Public repos get free GitHub Actions; Vercel Hobby can't use org-owned repos |
| 2026-12-05 | Host the site on Vercel Hobby, static JSON shipped in each deploy, no blob storage | Existing Vercel setup and domain; static files don't touch blob quotas |
| 2026-12-05 | Compute on GitHub Actions, one matrix job per spec, nightly | Free in public repos; parallel per spec |
| 2026-12-05 | Launch free; consider donations or perks later | Niche audience; Vercel Hobby is non-commercial; Blizzard fan content policy must be checked first |
| 2026-12-05 | World buffs excluded from every list | They don't function in raids on WoW Forever |
| 2026-12-05 | Include race comparison per spec | Requested; cheap (one sim per race per spec plus at most one extra search) |
| 2026-12-05 | Compare 2 to 4 talent builds per spec; publish the best and show the others' trade-offs (damage, threat, mana) | A slightly weaker build can be much more mana-efficient; readers should see that |
| 2026-12-05 | Tier list ranks specs at currently available BiS only | Single clear ranking; no phase speculation |
| 2026-12-05 | Fight length and tank boss/healing profile are config with placeholder defaults, revised from raid logs | Raid data doesn't exist yet |
| 2026-12-05 | Only currently available gear; no future phases | WoW Forever releases phases unpredictably |
| 2026-12-05 | Healers out of scope | Upstream healer specs incomplete; healing output depends on raid damage we can't standardize |
| 2026-12-05 | Tank survivability ranks on TMI, with chance of death shown beside it; crit immunity is a hard floor | TMI separates gear well regardless of healing tuning; chance of death is the readable gut check |
| 2026-12-05 | Two tank lists: max TPS with survivability floor (TMI within 15% of the survivability set), and max survivability with TPS floor (out-threat the top DPS spec at BiS, 110% melee / 130% ranged) | Max TPS alone picks glass-cannon gear; floors tie to real aggro rules |
| 2026-12-05 | Tank ranking metric is pluggable; switch to upstream's bulk ranker when it supports TPS/TMI | Upstream's bulk ranker only ranks DPS today (TODO in `sim/core/bulk/ranking.go`) |
| 2026-12-05 | DPS output shows true BiS plus every alternative per slot with % loss and source | Players need to see e.g. "crafted BoP is BiS, raid option is 0.3% worse" |
| 2026-12-05 | Items with unsimulated effects are never pruned and always flagged | About 460 upstream items have unmodeled effects, some endgame |
| 2026-12-05 | No MVP: spec everything first, build each milestone to final spec | MVPs led to cut corners and heavy rework |
| 2026-12-05 | Separate Go project importing wowsims as a pinned module; never fork | Upstream ships about 2,500 to 3,400 commits a month; a fork would drown in merges |
