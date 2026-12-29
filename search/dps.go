package search

import (
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/prune"
	pb "google.golang.org/protobuf/proto"
)

type buildRun struct {
	engine
	pruningWeights adapter.GearWeights
	pruning        []prune.Round
	best           loadout
	report         BuildSearch
	breaking       map[string]contender
	policyOff      *replayedBuild
}

type replayedBuild struct {
	BuildSearch
	BestPair *adapter.EquipmentSpec `json:"best_pair"`
}

type buildSearchMode int

const (
	fullGearSearch buildSearchMode = iota
	refreshGearSearch
	challengerGearSearch
)

func (e *engine) searchRound(start loadout, previous pool.Pool, round int, mode buildSearchMode, daggers *daggerPair) ([]contender, error) {
	if e.policy != nil && round > e.policy.Local.PruningRetries+1 {
		return []contender{{start, e.measured[start].metrics.DPS.Mean}}, nil
	}
	if e.policy != nil && (round == 1 && mode != fullGearSearch || round > 1 && round <= e.policy.Local.PruningRetries+1) {
		adapter.SimulationStage(fmt.Sprintf("local search round %d", round))
		return e.localSearch(start, addedCandidates(previous, e.selected), nil)
	}
	return e.search(start, daggers)
}

func (c *catalog) pruningStart(base *adapter.Settings) (*adapter.Settings, error) {
	player := base.Player
	start := fromProto(player.Equipment)
	seeded := c.seed(start, bonusLimit{})
	defaults := professions{player.Profession1, player.Profession2}
	pair, ok := c.professions(seeded, defaults)
	if !ok {
		return nil, fmt.Errorf("invalid profession requirements for seeded pruning gear")
	}
	if seeded == start && pair == defaults && len(player.Equipment.GetItems()) <= len(start) {
		return base, nil
	}
	return withGear(base, seeded, pair), nil
}

func searchBuild(s config.Scenario, b config.TalentBuild, race adapter.Race, full *catalog, pc config.Pruning, rc config.Ranking, sims buildSimulations, mode buildSearchMode) (*buildRun, error) {
	return searchBuildWithPrior(s, b, race, full, pc, rc, sims, mode, nil, race == s.DefaultRace && mode != challengerGearSearch)
}

func searchBuildWithPrior(s config.Scenario, b config.TalentBuild, race adapter.Race, full *catalog, pc config.Pruning, rc config.Ranking, sims buildSimulations, mode buildSearchMode, input *priorInput, capture bool) (*buildRun, error) {
	b.Settings = pb.CloneOf(b.Settings)
	b.Settings.Player.Race = race
	run := &buildRun{engine: engine{upstreamPin: s.FightProfileProvenance.UpstreamCommit, directory: s.UpstreamDirectory, selection: s.Alternatives, policy: s.Policy, id: s.Spec + "/" + b.ID, base: b.Settings, all: full, cfg: rc, sims: sims, measured: map[loadout]measurement{}}}
	run.finalPolicy = race == s.DefaultRace && mode != challengerGearSearch && (s.Policy != nil || s.OpeningPolicy != nil)
	if run.finalPolicy && capture && mode == fullGearSearch {
		run.profile = s.FightProfileVersion
		if err := run.startSingletons(); err != nil {
			return nil, err
		}
	}
	var ordinaryHistory map[string][]priorAlternative
	if input != nil {
		ordinaryHistory = input.Alternatives
		run.history = maps.Clone(input.Alternatives)
		findings := outstanding(input.Findings, b.ID, input.AuditRun)
		if len(findings) > 0 {
			if run.history == nil {
				run.history = map[string][]priorAlternative{}
			}
			run.auditRun = os.Getenv("LOGICAL")
			run.sampled = map[loadout]Metrics{}
			for _, f := range findings {
				run.history[f.Slot] = append(slices.Clone(run.history[f.Slot]), priorAlternative{Item: *f.Item, Partner: f.Partner, Origin: "finding"})
			}
		}
	}
	if s.Policy == nil {
		input = nil
	}
	if capture {
		run.weaponFinals = map[loadout]weaponFinal{}
	}
	prior, err := run.resolvePrior(input)
	if err != nil {
		return nil, err
	}
	run.openingPolicy = s.Policy
	if run.openingPolicy == nil {
		run.openingPolicy = s.OpeningPolicy
	}
	adapter.SimulationStage("pruning weights")
	daggers := full.mutilateDaggers(s.Spec, b)
	round := 0
	var finalists []contender
	startSettings, err := full.pruningStart(b.Settings)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", run.id, err)
	}
	pruningBuild := b
	pruningBuild.Settings = startSettings
	_, err = prune.RunWeighted(s, pruningBuild, full.Pool, pc, prune.DPS, func(current *adapter.Settings, p pool.Pool, w adapter.GearWeights) (*adapter.Settings, error) {
		round++
		adapter.SimulationStage(fmt.Sprintf("gear search round %d", round))
		previous := run.selected
		run.selected, run.weights = p, w
		start := fromProto(current.Player.Equipment)
		rows, err := run.searchRound(start, previous, round, mode, daggers)
		if err != nil {
			return nil, err
		}
		adapter.SimulationStage("pruning weights")
		finalists = rows
		g := rows[0].gear
		return withGear(run.base, g, run.measured[g].pair), nil
	}, prune.Screens{Weights: sims.weights, Rank: run.effectScreen, Record: func(r prune.Round, w adapter.GearWeights) {
		run.pruning = append(run.pruning, r)
		run.pruningWeights = w
	}})
	if err != nil {
		return nil, err
	}
	if preset, _, ok := full.eligiblePreset(b); s.Policy != nil && ok {
		m, err := run.measure(preset)
		if err != nil {
			return nil, err
		}
		if run.beats(preset, finalists[0].gear) {
			finalists = append([]contender{{preset, m.metrics.DPS.Mean}}, finalists...)
		}
	}
	if prior != nil {
		finalists, err = run.challengePrior(*prior, finalists)
		if err != nil {
			return nil, err
		}
	}
	if mode == challengerGearSearch {
		run.refineFinalists = &finalists
	}
	// Preserve the ordinary search state before the first final pass. The
	// replay owns its measurement and floor caches, including on a promotion.
	var off, singletonOff *engine
	journal := adapter.PolicyJournal()
	if run.finalPolicy && journal != nil {
		run.journal = journal
		saved := run.engine
		saved.journal = func(v any) { journal(map[string]any{"branch": "off", "decision": v}) }
		if mode == fullGearSearch && capture {
			snapshot := run.engine
			snapshot.singletons = nil
			snapshot.journal = nil
			snapshot.weaponFinals = nil
			snapshot.measured = maps.Clone(run.measured)
			snapshot.sampled = maps.Clone(run.sampled)
			snapshot.floors = maps.Clone(run.floors)
			singletonOff = &snapshot
		}
		saved.history = ordinaryHistory
		saved.sampled = nil
		saved.measured = maps.Clone(run.measured)
		saved.weaponFinals = nil
		if singletonOff != nil {
			saved.profile = s.FightProfileVersion
			saved.singletons = saved.newSingletons()
			for slot, scores := range run.singletons.screens {
				saved.singletons.screens[slot] = maps.Clone(scores)
			}
			saved.singletons.replay = true
			saved.weaponFinals = maps.Clone(run.weaponFinals)
		}
		saved.floors = maps.Clone(run.floors)
		off = &saved
		journal(map[string]any{"ordinary_candidates": snapshotBuild(s, run).Candidates, "weights": run.weights, "spec": s.Spec, "build": b.ID, "mode": mode, "start": finalists[0].gear.equipment(), "settings": run.base, "ranking": rc, "prior": input, "policy_version": 2, "selection": s.Alternatives, "search": s.Policy, "pin": run.upstreamPin})
	}

	g, swaps, err := run.refineBuildTarget(mode, finalists)
	run.refineFinalists = nil
	if err != nil {
		return nil, err
	}
	if !run.meetsPrior(run.measured[g].metrics) {
		return nil, fmt.Errorf("%s: final winner loses to eligible published prior", run.id)
	}
	run.best = g
	run.breaking = run.bestBreakingSwaps(g, swaps)
	run.report, err = run.engine.report(b.ID, g, finalists, swaps, race == s.DefaultRace)
	if err != nil {
		return nil, err
	}
	if run.singletons != nil {
		if err := run.recordSingletonCoverage(run.singletonWitnesses(g)); err != nil {
			return nil, err
		}
	}
	if singletonOff != nil {
		record := func(v any) { journal(map[string]any{"singleton_off": v}) }
		var old loadout
		var oldBonuses []string
		downstreamSame := false
		replayErr := adapter.ReplayCachedWithEvidence(record, func() error {
			var rows []swapResult
			var err error
			old, rows, err = singletonOff.refine(finalists)
			if err != nil {
				return err
			}
			baseline, err := singletonOff.report(b.ID, old, finalists, rows, true)
			oldBonuses = baseline.Best.Bonuses
			downstreamSame = old == g && singletonOff.bestPair == run.bestPair && maps.Equal(singletonOff.bestBreakingSwaps(old, rows), run.breaking) && reflect.DeepEqual(baseline, run.report)
			return err
		})
		outcome := map[string]any{"complete": replayErr == nil, "dependencies_changed": old != g, "downstream_unchanged": downstreamSame, "off_bonuses": oldBonuses, "off_winner": old.equipment(), "on_winner": g.equipment()}
		if replayErr != nil {
			outcome["missing"] = replayErr.Error()
		}
		record(outcome)
	}
	if off != nil {
		var old loadout
		replayErr := adapter.ReplayCached(func() error {
			var swaps []swapResult
			var replayErr error
			old, swaps, replayErr = off.refine(finalists)
			if replayErr != nil {
				return replayErr
			}
			ordinary, replayErr := off.report(b.ID, old, finalists, swaps, true)
			if replayErr == nil {
				run.policyOff = &replayedBuild{ordinary, off.bestPair.equipment()}
			}
			return replayErr
		})
		outcome := map[string]any{"on_winner": g.equipment(), "branch": "off", "complete": replayErr == nil}
		if replayErr != nil {
			outcome["missing"] = replayErr.Error()
		} else {
			outcome["off_winner"] = old.equipment()
			outcome["dependencies_changed"] = g != old
		}
		journal(outcome)
	}
	if capture {
		run.report.WeaponPartners = run.captureWeapons(g, run.upstreamPin, s.FightProfileVersion)
	}
	return run, err
}

func (e *engine) refineBuildTarget(mode buildSearchMode, finalists []contender) (loadout, []swapResult, error) {
	if mode == challengerGearSearch {
		winner, err := e.fastRefine(finalists[0].gear)
		return winner, nil, err
	}
	e.refinementStage("alternatives")
	return e.refine(finalists)
}

// RefreshDPS searches from a previous winner with fresh stat weights and every
// retained candidate as focus. The caller supplies the target and incumbent.
func RefreshDPS(s config.Scenario, b config.TalentBuild, race adapter.Race, incumbent *adapter.EquipmentSpec, full pool.Pool, pc config.Pruning, rc config.Ranking) (BuildSearch, error) {
	if s.Policy == nil || incumbent == nil || s.Role != config.DPS {
		return BuildSearch{}, fmt.Errorf("refresh requires a DPS target, fast search settings and an incumbent")
	}
	b.Settings = pb.CloneOf(b.Settings)
	b.Settings.Player.Equipment = incumbent
	all := indexPool(full)
	result, err := searchBuild(s, b, race, &all, pc, rc, liveSimulations{}, refreshGearSearch)
	if err != nil {
		return BuildSearch{}, err
	}
	if err := result.publishLongCooldown(); err != nil {
		return BuildSearch{}, err
	}
	return result.report, nil
}

// DPS runs all configured talent builds on the default race. Race comparisons
// share the winning items and talents, and the strongest significant challenger
// gets one additional full gear search.
func DPS(s config.Scenario, full pool.Pool, pc config.Pruning, rc config.Ranking) (*Result, error) {
	return DPSFromPublication(s, full, pc, rc, "")
}

// DPSFromPublication searches all builds using the canonical gear in the given
// results directory. An empty directory name selects a search without a prior.
func DPSFromPublication(s config.Scenario, full pool.Pool, pc config.Pruning, rc config.Ranking, publication string) (*Result, error) {
	return dps(s, full, pc, rc, liveSimulations{}, publication)
}

func dps(s config.Scenario, full pool.Pool, pc config.Pruning, rc config.Ranking, sims buildSimulations, publication string) (*Result, error) {
	if s.Role != config.DPS || len(s.Builds) == 0 || !slices.Contains(s.EligibleRaces, s.DefaultRace) {
		return nil, fmt.Errorf("%s: expected a DPS scenario with builds and an eligible default race", s.Spec)
	}
	if err := rc.Validate(); err != nil {
		return nil, err
	}
	priors, err := publicationPriors(publication, s)
	if err != nil {
		return nil, err
	}
	all := indexPool(full)
	result := &Result{PageNotes: append([]config.PageNote{}, s.PageNotes...), Spec: s.Spec}
	searches := make([]*buildRun, len(s.Builds))
	bestIndex := 0
	for i, b := range s.Builds {
		run, err := searchBuildWithPrior(s, b, s.DefaultRace, &all, pc, rc, sims, fullGearSearch, priors[b.ID], true)
		if err != nil {
			return nil, err
		}
		if err = run.publishLongCooldown(); err != nil {
			return nil, err
		}
		if err = run.withoutBonuses(&run.report, run.best); err != nil {
			return nil, err
		}
		searches[i] = run
		if run.report.Best.Metrics.DPS.Mean > searches[bestIndex].report.Best.Metrics.DPS.Mean {
			bestIndex = i
		}
	}
	winner, bestBuild := searches[bestIndex], s.Builds[bestIndex]
	races, bestRace, challenger, err := winner.compareRaces(s, pc)
	if err != nil {
		return nil, err
	}
	result.BuildSearch = winner.report
	for i, b := range s.Builds {
		result.addBuild(b, searches[i].report)
	}
	result.Races = races
	if bestRace != s.DefaultRace {
		another, err := rerunRace(s, bestBuild, bestRace, challenger, &all, pc, rc, sims)
		if err != nil {
			return nil, err
		}
		if err := another.withoutBonuses(&another.report, another.best); err != nil {
			return nil, err
		}
		result.OtherRace = another.report.challenger()
	}
	result.Fight = canonicalFight(s)
	if result.Fight != nil {
		for i := range s.Builds {
			if i == bestIndex {
				continue
			}
			run := searches[i]
			races, _, _, err := run.compareRaces(s, pc)
			if err != nil {
				return nil, err
			}
			for j := range races {
				change := difference(races[j].Gear.Metrics, result.Best.Metrics)
				races[j].ChangeFromBiS = &change
			}
			result.Builds[i].StatWeights = run.report.StatWeights
			result.Builds[i].BuildComparison = &BuildComparison{AlternativesPolicy: run.report.AlternativesPolicy, WeaponPartners: run.report.WeaponPartners, Alternatives: run.report.Alternatives, LongCooldownAlternatives: run.report.LongCooldownAlternatives, AlternativeSlots: run.report.AlternativeSlots, Restricted: run.report.Restricted, Ties: run.report.Ties, Races: races}
		}
		for _, duration := range s.FixedTierSeconds {
			tier, err := measureFixed(s, result, duration, &all, rc, sims.loadout)
			if err != nil {
				return nil, err
			}
			result.FixedTiers = append(result.FixedTiers, tier)
		}
	}
	return result, nil
}

func rerunRace(s config.Scenario, build config.TalentBuild, race adapter.Race, gear loadout, all *catalog, pc config.Pruning, rc config.Ranking, sims buildSimulations) (*buildRun, error) {
	build.Settings = pb.CloneOf(build.Settings)
	build.Settings.Player.Equipment = gear.equipment()
	return searchBuild(s, build, race, all, pc, rc, sims, challengerGearSearch)
}

func (winner *buildRun) raceSet(race adapter.Race, pc config.Pruning, role config.Role) (Set, loadout, error) {
	e := winner.engine
	e.base = pb.CloneOf(e.base)
	e.base.Player.Race = race
	if race != winner.base.Player.Race {
		e.measured = map[loadout]measurement{}
	}
	current := withGear(e.base, winner.best, winner.measured[winner.best].pair)
	w, err := prune.WeightsAt(e.id, current, pc.StatWeightIterations, e.all.Pool)
	if err != nil {
		return Set{}, loadout{}, err
	}
	if race == winner.base.Player.Race {
		winner.report.StatWeights = buildStatWeights(w, role)
	}
	e.weights = w.DPS
	row, err := e.optimize(winner.best, nil)
	if err != nil {
		return Set{}, loadout{}, err
	}
	set, err := e.set(row.gear)
	return set, row.gear, err
}

func (winner *buildRun) compareRaces(s config.Scenario, pc config.Pruning) ([]RaceResult, adapter.Race, loadout, error) {
	baseline, baselineGear, err := winner.raceSet(s.DefaultRace, pc, s.Role)
	if err != nil {
		return nil, 0, loadout{}, err
	}
	var races []RaceResult
	bestRace := s.DefaultRace
	var challenger loadout
	var highest float64
	for _, race := range s.EligibleRaces {
		set, gear := baseline, baselineGear
		if race != s.DefaultRace {
			set, gear, err = winner.raceSet(race, pc, s.Role)
			if err != nil {
				return nil, 0, loadout{}, err
			}
		}
		r := RaceResult{Race: race.String(), Gear: set, Change: difference(set.Metrics, baseline.Metrics)}
		r.Unavailable = winner.all.unavailableItems(s, race, gear)
		races = append(races, r)
		if r.ImprovesDPS(baseline.Metrics.DPS.Mean) && set.Metrics.DPS.Mean > highest {
			bestRace, highest = race, set.Metrics.DPS.Mean
			challenger = gear
		}
	}
	return races, bestRace, challenger, nil
}

func (c *catalog) unavailableItems(s config.Scenario, race adapter.Race, g loadout) []Item {
	var items []Item
	for i, p := range g {
		item := c.items[i][p.ItemKey]
		if item != nil && slices.Contains(item.FactionExcludedRaces(s), race) {
			items = append(items, c.entry(adapter.ItemSlot(i), p))
		}
	}
	return items
}

func (r *Result) addBuild(b config.TalentBuild, report BuildSearch) {
	if b.ID == r.Build {
		r.BuildDetails = b.BuildDetails
	}
	r.Builds = append(r.Builds, BuildResult{StatWeights: report.StatWeights, BuildDetails: b.BuildDetails, ID: b.ID, Name: b.Name, Purpose: b.Purpose, Best: report.Best, Screened: report.Screened, Without: report.Without, Change: difference(report.Best.Metrics, r.Best.Metrics)})
}
