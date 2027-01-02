package search

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"iter"
	"math"
	"slices"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/prune"
	"github.com/safetybelt/forever-bis/rank"
	pb "google.golang.org/protobuf/proto"
)

type tankOps struct {
	cachedFinal         func(string, *adapter.Settings, int32, float64) (adapter.RankMetrics, bool, bool)
	reuseSurvivalRounds bool
	immune              func(*adapter.Settings) (bool, error)
	measure             func(string, *adapter.Settings, *adapter.EquipmentSpec, adapter.RankMetric, int32, float64) (adapter.RankMetrics, error)
	refine              func(*engine, loadout, []adapter.ItemSlot) (loadout, error)
}

func (liveSimulations) tankOps() tankOps {
	return tankOps{cachedFinal: adapter.CachedSurvivalFinal, immune: adapter.RaidBossCritImmune, measure: adapter.SimulateLoadout, refine: (*engine).optimizedGear, reuseSurvivalRounds: true}
}

type tankSearch struct {
	tankOps
	evidence TankConstraints
}

// score returns a larger mean for a better loadout on either objective.
func (s tankSearch) score(tps, tmi adapter.Estimate) adapter.Estimate {
	if s.evidence.TMIMax != nil {
		return tps
	}
	tmi.Mean = -tmi.Mean
	return tmi
}

func (s tankSearch) metric() rank.Metric {
	if s.evidence.TMIMax != nil {
		return rank.TPS
	}
	return rank.TMI
}

// A partial beam can start below a floor that a later slot will satisfy.
// Retain provisional rows only behind all feasible rows during expansion.
func (s tankSearch) screen(e *engine, groups map[professions][]loadout, order []professions, cfg config.Ranking) ([]contender, error) {
	retained := map[loadout]bool{}
	rankGroups := func(qualifying bool, width int32) ([]contender, error) {
		var out []contender
		for _, pair := range order {
			var candidates []loadout
			var gear []*adapter.EquipmentSpec
			for _, g := range groups[pair] {
				if !retained[g] {
					candidates = append(candidates, g)
					gear = append(gear, g.equipment())
				}
			}
			if len(candidates) == 0 {
				continue
			}
			constraints := rank.Constraints{}
			if e.progress != nil {
				e.progress.group(candidates, pair, qualifying)
				constraints.ObserveRound = func(budget int32, active []rank.Result) func(int) {
					return e.progress.round(budget, len(active), func(yield func(loadout) bool) {
						for _, row := range active {
							if !yield(candidates[row.Index]) {
								return
							}
						}
					})
				}
			}
			if qualifying {
				constraints.ScreenOnly = e.refineFinalists != nil
				constraints.MinTPS, constraints.MaxTMI = s.evidence.TPSMin, s.evidence.TMIMax
				constraints.Eligible = func(g *adapter.EquipmentSpec) (bool, error) { return s.immune(withGear(e.base, fromProto(g), pair)) }
			}
			r := rank.SuccessiveHalving{ScenarioID: e.id, Settings: withGear(e.base, candidates[0], pair), Config: cfg}
			r.Config.Finalists = width
			simulate := s.measure
			if qualifying && e.weaponFinals != nil {
				// RankWith calls simulate only after this exact gear passed Eligible.
				// Save only ordinary final-precision requests; a provisional interval
				// crossing the floor is insufficient even in a screen-only ranking.
				simulate = func(id string, settings *adapter.Settings, equipment *adapter.EquipmentSpec, metric adapter.RankMetric, iterations int32, precision float64) (adapter.RankMetrics, error) {
					m, err := s.measure(id, settings, equipment, metric, iterations, precision)
					if err == nil && iterations == e.cfg.MaxIterations && precision > 0 && precision == s.finalPrecision(e.cfg) {
						g := fromProto(equipment)
						evidence := s.evidence
						final := weaponFinal{constraints: &evidence, measurement: measurement{pair: pair, metrics: s.metrics(m, precision)}}
						if g[adapter.MainHand].ID != 0 && s.weaponEligible(final) {
							e.weaponFinals[g] = final
						}
					}
					return m, err
				}
			}
			if s.reuseSurvivalRounds && s.metric() == rank.TMI {
				ordinary := simulate
				rounds := adapter.SurvivalRounds{Initial: cfg.InitialIterations}
				simulate = func(id string, settings *adapter.Settings, equipment *adapter.EquipmentSpec, metric adapter.RankMetric, iterations int32, precision float64) (adapter.RankMetrics, error) {
					if precision == 0 {
						return rounds.Measure(id, settings, equipment, iterations)
					}
					return ordinary(id, settings, equipment, metric, iterations, precision)
				}
			}
			rows, err := r.RankWith(gear, s.metric(), constraints, simulate)
			if errors.Is(err, rank.ErrNoFeasibleCandidates) {
				continue
			}
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				out = append(out, contender{candidates[row.Index], s.score(row.Metrics.TPS, row.Metrics.TMI).Mean})
			}
		}
		slices.SortStableFunc(out, func(a, b contender) int { return cmp.Compare(b.score, a.score) })
		return out[:min(len(out), int(width))], nil
	}
	eligible, err := rankGroups(true, cfg.Finalists)
	// Refinement ranks only candidates that could qualify at final precision.
	// Gear expansion can also keep provisional candidates for a later upgrade.
	if err != nil || e.refineFinalists != nil || len(eligible) == int(cfg.Finalists) {
		return eligible, err
	}
	for _, row := range eligible {
		retained[row.gear] = true
	}
	provisional, err := rankGroups(false, cfg.Finalists-int32(len(eligible)))
	if err != nil {
		return nil, err
	}
	return append(eligible, provisional...), nil
}

func tankTarget(c *config.Catalog, s config.Scenario, b config.TalentBuild, task Target, dir string, all *catalog, sims buildSimulations) error {
	b.Settings = pb.CloneOf(b.Settings)
	b.Settings.Player.Race = s.DefaultRace
	search := tankSearch{tankOps: sims.tankOps(), evidence: TankConstraints{CritImmune: true}}
	metric := prune.TMI
	if task.Kind == TankThreatTarget {
		ceiling, err := task.loadThreatCeiling(s, b.Settings.Player.Race.String())
		if err != nil {
			return err
		}
		search.evidence.TMIMax, search.evidence.TMIMarginPct = &ceiling.TMIMax, &ceiling.TMIMarginPct
		metric = prune.TPS
	} else {
		floor := task.SurvivalFloor
		if floor == nil || !nonnegative(floor.TPSMin) {
			return fmt.Errorf("%s/%s: missing or invalid survivability TPS floor", s.Spec, b.ID)
		}
		if _, err := floor.TPSRule.Divisor(); err != nil {
			return err
		}
		search.evidence.TPSMin, search.evidence.TPSRule = &floor.TPSMin, string(floor.TPSRule)
	}
	e := engine{progress: task.progress, id: s.Spec + "/" + b.ID, base: b.Settings, all: all, directory: s.UpstreamDirectory, cfg: c.Ranking, sims: sims, tank: &search, measured: map[loadout]measurement{}}
	if task.Kind == TankThreatTarget {
		e.policy = s.Policy
	}
	if !task.disableWeaponCapture {
		e.weaponFinals = map[loadout]weaponFinal{}
	}
	start, err := all.pruningStart(b.Settings)
	if err != nil {
		return err
	}
	b.Settings = start
	var result BuildSearch
	var best loadout
	_, err = prune.RunWeighted(s, b, all.Pool, c.Pruning, metric, func(current *adapter.Settings, p pool.Pool, w adapter.GearWeights) (*adapter.Settings, error) {
		e.selected, e.weights = p, w
		if metric == prune.TMI {
			e.weights = w.Negated()
		}
		seed := fromProto(current.Player.Equipment)
		beam, err := e.searchBeam(seed, nil)
		if err != nil {
			return nil, err
		}
		if e.progress != nil {
			e.progress.phase("refining_finalists", 1)
		}
		beam = append(beam, contender{gear: seed})
		result, best, err = search.finish(&e, b.ID, beam, fullGearSearch)
		if err != nil {
			return nil, err
		}
		return withGear(e.base, best, e.measured[best].pair), nil
	}, prune.Screens{Weights: sims.weights, Rank: e.effectScreen})
	if err != nil {
		return fmt.Errorf("%s %s: %w", task.Kind, e.id, err)
	}
	check, err := search.auditLocalWinner(&e, best)
	if err != nil {
		return fmt.Errorf("%s %s local optimum: %w", task.Kind, e.id, err)
	}
	if !task.disableWeaponCapture {
		result.WeaponPartners = e.captureWeapons(best, task.simulator.UpstreamCommit, s.FightProfileVersion)
	}
	if err := saveTarget(dir, "checks.json", []Check{check}); err != nil {
		return err
	}
	return saveTarget(dir, "result.json", TankBuildResult{BuildSearch: result, Simulator: task.simulator})
}

// Audit the final pruning round with the objective and hard constraints used
// for this list. Include the coupled one-hand moves from a two-hand winner.
func (s tankSearch) auditLocalWinner(e *engine, winner loadout) (Check, error) {
	restore := adapter.StageScope("tank local optimum")
	defer restore()
	// Keep the incumbent partner for single-slot moves. confirmThreatDescent
	// adds the shortlisted one-hand pairs when the incumbent is a two-hander.
	audit := *e
	var confirmed []contender
	audit.refineFinalists = &confirmed
	choices := []loadout{winner}
	for i := range winner {
		slot := adapter.ItemSlot(i)
		for _, item := range e.selected.BySlot[slot] {
			if slot == adapter.MainHand && winner[adapter.OffHand].ID != 0 && adapter.IsTwoHanded(item.Gear) &&
				e.hands != nil && !slices.Contains(e.hands[slot], item) {
				continue // Replacing both hands is a coupled move.
			}
			choices = append(choices, e.swaps(winner, slot, item)...)
		}
	}
	swap, err := audit.confirmThreatDescent(winner, choices)
	if err != nil {
		return Check{}, err
	}
	check := Check{Name: "local optimum", Subject: e.id, Passed: swap == winner,
		Numbers: map[string]float64{"confirmed_swaps": float64(len(confirmed))}}
	if !check.Passed {
		base, challenger := e.measured[winner].metrics, e.measured[swap].metrics
		a, b := s.score(base.TPS, *base.TMI), s.score(challenger.TPS, *challenger.TMI)
		check.Numbers["gain"] = b.Mean - a.Mean
		check.Numbers["margin"] = math.Hypot(a.Error95, b.Error95)
	}
	return check, nil
}

// measureFinal resolves professions and checks the exact setup that will be exported.
func (s tankSearch) measureFinal(e *engine, g loadout) (bool, error) {
	pair, ok := e.pair(g)
	if !ok || !e.all.legal(g, e.limit) || g == (loadout{}) {
		return false, nil
	}
	metrics, evidence, err := s.observe(e, g, pair, false)
	if err != nil || !evidence.CritImmune || evidence.TPSShortfall != nil || evidence.TMIExcess != nil {
		return false, err
	}
	e.measured[g] = measurement{metrics: metrics, pair: pair}
	if e.weaponFinals != nil && g[adapter.MainHand].ID != 0 {
		e.weaponFinals[g] = weaponFinal{measurement: e.measured[g], constraints: &evidence}
	}
	return true, nil
}

// observe keeps the measurement even when the race misses a hard constraint.
func (s tankSearch) observe(e *engine, g loadout, pair professions, keepFailure bool) (Metrics, TankConstraints, error) {
	settings := withGear(e.base, g, pair)
	c := s.evidence
	immune, err := s.immune(settings)
	if err != nil {
		return Metrics{}, c, err
	}
	c.CritImmune = immune
	if !immune && !keepFailure {
		return Metrics{}, c, nil
	}
	precision := s.finalPrecision(e.cfg)
	m, err := s.measure(e.id, settings, settings.Player.Equipment, s.metric(), e.cfg.MaxIterations, precision)
	if err != nil {
		return Metrics{}, c, err
	}
	if m.TPS.Samples <= 0 || m.TMI.Samples <= 0 || !nonnegative(m.TPS.Mean) || !nonnegative(m.TMI.Mean) {
		return Metrics{}, c, fmt.Errorf("%s: missing finalist TPS or TMI", e.id)
	}
	if c.TPSMin != nil && m.TPS.Mean < *c.TPSMin {
		miss := *c.TPSMin - m.TPS.Mean
		c.TPSShortfall = &miss
	}
	if c.TMIMax != nil && m.TMI.Mean > *c.TMIMax {
		miss := m.TMI.Mean - *c.TMIMax
		c.TMIExcess = &miss
	}
	return s.metrics(m, precision), c, nil
}
func (s tankSearch) finalPrecision(cfg config.Ranking) float64 {
	if s.metric() == rank.TMI {
		return cfg.TMITargetErrorPct
	}
	return cfg.TargetErrorPct
}
func (s tankSearch) metrics(m adapter.RankMetrics, precision float64) Metrics {
	objective := s.score(m.TPS, m.TMI)
	return Metrics{DPS: m.DPS, TPS: m.TPS, TMI: &m.TMI, ChanceOfDeath: &m.ChanceOfDeath, SecondsOOM: m.SecondsOOM, MetPrecision: objective.Error95 <= math.Abs(objective.Mean)*precision/100}
}

func (s tankSearch) confirmSwap(e *engine, start, best loadout) (loadout, error) {
	eligible, err := s.measureFinal(e, best)
	if err != nil || !eligible {
		return start, err
	}
	a, b := e.measured[start].metrics, e.measured[best].metrics
	incumbent, challenger := s.score(a.TPS, *a.TMI), s.score(b.TPS, *b.TMI)
	if e.refineFinalists != nil {
		*e.refineFinalists = append(*e.refineFinalists, contender{best, challenger.Mean})
	}
	if challenger.Mean-incumbent.Mean > math.Hypot(challenger.Error95, incumbent.Error95) {
		return best, nil
	}
	return start, nil
}

// Start with the screen leader. If final measurement rejects it, widen the
// shortlist among the untried swaps, including coupled one-hand replacements.
func (e *engine) confirmThreatDescent(start loadout, choices []loadout) (loadout, error) {
	moves := []iter.Seq[loadout]{slices.Values(choices)}
	if e.twoHand(start) {
		moves = append(moves, e.oneHandPairs(start))
	}
	rejected := map[loadout]bool{}
	for width := int32(1); ; width = min(width*2, weaponPairBatchLimit/2) {
		rows, err := e.rankSwapBatches(width, rejected, moves...)
		if err != nil {
			return start, err
		}
		for _, row := range rows {
			if row.gear == start {
				return start, nil
			}
			next, err := e.confirmSwap(start, row.gear)
			if err != nil || next != start {
				return next, err
			}
			rejected[row.gear] = true
		}
		if len(rows) < int(width) {
			return start, nil
		}
	}
}

// Canonical targets revisit gear after a promoted enchant. A challenger must
// also check swaps from its first eligible final setup: enchant optimization
// may have rescued a seed that could not enter local descent.
func (e *engine) refineTankWinner(start loadout, mode buildSearchMode) (loadout, error) {
	rounds := 1
	if e.policy != nil {
		rounds = e.policy.Local.Rounds
	}
	for {
		enchanted, err := e.checkWinnerEnchants(start)
		if err != nil || (enchanted == start && mode != challengerGearSearch) {
			return start, err
		}
		current := enchanted
		for range rounds {
			next, err := e.descend(current)
			if err != nil {
				return current, err
			}
			if next == current {
				break
			}
			current = next
		}
		if current == start {
			return current, nil
		}
		start = current
	}
}

func (s tankSearch) finish(e *engine, build string, beam []contender, mode buildSearchMode) (BuildSearch, loadout, error) {
	var finalists []contender
	seen := map[loadout]bool{}
	for _, row := range beam {
		if row.gear == (loadout{}) || seen[row.gear] {
			continue
		}
		refined, err := s.refine(e, row.gear, nil)
		if err != nil {
			return BuildSearch{}, loadout{}, err
		}
		for _, g := range []loadout{row.gear, refined} {
			if seen[g] {
				continue
			}
			seen[g] = true
			eligible, err := s.measureFinal(e, g)
			if err != nil {
				return BuildSearch{}, loadout{}, err
			}
			if eligible {
				m := e.measured[g].metrics
				finalists = append(finalists, contender{g, s.score(m.TPS, *m.TMI).Mean})
			}
		}
	}
	if len(finalists) == 0 {
		return BuildSearch{}, loadout{}, rank.ErrNoFeasibleCandidates
	}
	slices.SortStableFunc(finalists, func(a, b contender) int { return cmp.Compare(b.score, a.score) })
	winner := finalists[0].gear
	if e.policy != nil || mode == challengerGearSearch {
		refiner := *e
		refiner.refineFinalists = &finalists
		refined, err := refiner.refineTankWinner(winner, mode)
		if err != nil {
			return BuildSearch{}, loadout{}, err
		}
		winner = refined
		slices.SortStableFunc(finalists, func(a, b contender) int { return cmp.Compare(b.score, a.score) })
	}
	if e.progress != nil {
		e.progress.winner(time.Now())
		e.progress = nil
	}
	bestMetrics := e.measured[winner].metrics
	best := s.score(bestMetrics.TPS, *bestMetrics.TMI)
	result := BuildSearch{Build: build, Race: e.base.Player.Race.String()}
	clear(seen)
	for _, row := range finalists {
		if seen[row.gear] {
			continue
		}
		seen[row.gear] = true
		m := e.measured[row.gear]
		if !tankEstimatesTied(best, s.score(m.metrics.TPS, *m.metrics.TMI)) {
			continue
		}
		_, sets, err := adapter.GearDetails(withGear(e.base, row.gear, m.pair))
		if err != nil {
			return BuildSearch{}, loadout{}, err
		}
		m.sets = sets
		e.measured[row.gear] = m
		set, err := e.set(row.gear)
		if err != nil {
			return BuildSearch{}, loadout{}, err
		}
		evidence := s.evidence
		set.Constraints = &evidence
		if row.gear == winner {
			result.Best = set
		} else {
			set.Constraints.SetupSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(set.WowsimsLink)))
			result.Ties = append(result.Ties, set)
		}
	}
	return result, winner, nil
}
