package search

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/prune"
	"github.com/safetybelt/forever-bis/rank"
	pb "google.golang.org/protobuf/proto"
)

func (s tankSearch) estimate(set Set) adapter.Estimate {
	return s.score(set.Metrics.TPS, *set.Metrics.TMI)
}

func (s tankSearch) change(set, base Set) Change {
	a, b := s.estimate(set), s.estimate(base)
	c := difference(set.Metrics, base.Metrics)
	c.Tie = tankEstimatesTied(a, b)
	c.ErrorPct = 0
	if b.Mean != 0 {
		c.ErrorPct = 100 * math.Hypot(a.Error95, b.Error95) / math.Abs(b.Mean)
	}
	c.TMIPct = percentChange(set.Metrics.TMI.Mean, base.Metrics.TMI.Mean)
	zero := 0.
	if c.TPSPct == nil {
		c.TPSPct = &zero
	}
	if c.TMIPct == nil {
		c.TMIPct = &zero
	}
	delta := *set.Metrics.ChanceOfDeath - *base.Metrics.ChanceOfDeath
	c.DeathChanceDelta = &delta
	return c
}

func bindEvidence(set *Set) {
	c := *set.Constraints
	c.SetupSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(set.WowsimsLink)))
	set.Constraints = &c
}

// CompareTankRaces completes the canonical list after all build winners are known.
func CompareTankRaces(cfg *config.Catalog, s config.Scenario, full pool.Pool, r *Result) error {
	all := indexPool(full)
	return compareTankRaces(cfg, s, &all, r, liveSimulations{}, prune.WeightsAt)
}

type raceWeights func(string, *adapter.Settings, int32, pool.Pool) (adapter.MetricWeights, error)

func compareTankRaces(cfg *config.Catalog, s config.Scenario, all *catalog, r *Result, sims buildSimulations, weights raceWeights) error {
	for i, b := range s.Builds {
		parent := &r.Builds[i]
		published := b.ID == r.Build
		target := tankSearch{tankOps: sims.tankOps(), evidence: *r.Best.Constraints}
		var challenger *engine
		var start loadout
		fixed, err := loadoutFromSet(parent.Best)
		if err != nil {
			return err
		}
		if !all.legal(fixed, bonusLimit{}) {
			return fmt.Errorf("%s/%s: invalid fixed gear", s.Spec, b.ID)
		}
		measure := func(race adapter.Race, searched *Set) (*engine, Set, loadout, error) {
			e := engine{
				id: s.Spec + "/" + b.ID, base: pb.CloneOf(b.Settings), directory: s.UpstreamDirectory,
				all: all, cfg: cfg.Ranking, policy: s.Policy, tank: &target, sims: sims,
				measured: map[loadout]measurement{},
			}
			e.base.Player.Race = race
			pair, ok := e.pair(fixed)
			if !ok {
				return nil, Set{}, loadout{}, fmt.Errorf("invalid fixed gear")
			}
			w, err := weights(e.id, withGear(e.base, fixed, pair), cfg.Pruning.StatWeightIterations, e.all.Pool)
			if err != nil {
				return nil, Set{}, loadout{}, err
			}
			if race == s.DefaultRace {
				parent.StatWeights = buildStatWeights(w, s.Role)
			}
			set, g, err := e.fixedTankRace(fixed, searched, w)
			return &e, set, g, err
		}
		_, baseline, baseGear, err := measure(s.DefaultRace, &parent.Best)
		if err != nil {
			return fmt.Errorf("%s/%s/%s: %w", s.Spec, b.ID, s.DefaultRace, err)
		}
		// Rank challengers against the published setup, just as the tier and badge do.
		base := target.estimate(r.Best)
		highest := base.Mean
		for _, race := range s.EligibleRaces {
			var e *engine
			set, equipped := baseline, baseGear
			if race != s.DefaultRace {
				e, set, equipped, err = measure(race, nil)
				if err != nil {
					return fmt.Errorf("%s/%s/%s: %w", s.Spec, b.ID, race, err)
				}
			}
			score := target.estimate(set)
			if published && race != s.DefaultRace && score.Mean > highest && !tankEstimatesTied(score, base) {
				challenger, start, highest = e, equipped, score.Mean
			}
			bindEvidence(&set)
			changeFromBiS := target.change(set, r.Best)
			row := RaceResult{Race: race.String(), Gear: set}
			row.Unavailable = all.unavailableItems(s, race, equipped)
			if published {
				row.Change = changeFromBiS
				r.Races = append(r.Races, row)
			} else {
				row.Change = target.change(set, baseline)
				row.ChangeFromBiS = &changeFromBiS
				parent.Races = append(parent.Races, row)
			}
		}
		if challenger != nil {
			report, err := challenger.tankChallenger(s, b, start, cfg.Pruning, sims)
			if errors.Is(err, rank.ErrNoFeasibleCandidates) {
				continue
			}
			if err != nil {
				return err
			}
			bindEvidence(&report.Best)
			r.OtherRace = report.challenger()
		}
	}
	return nil
}

// Keep the parent items in every slot. Compare the existing enchants with the
// optimizer's proposal using measurements on this race and its final professions.
func (e *engine) fixedTankRace(fixed loadout, searched *Set, w adapter.MetricWeights) (Set, loadout, error) {
	e.weights = w.TPS
	if e.tank.metric() == rank.TMI {
		e.weights = w.TMI.Negated()
	}
	gear, err := e.tank.refine(e, fixed, nil)
	if err != nil {
		return Set{}, loadout{}, err
	}
	for slot, p := range gear {
		if p.ItemKey != fixed[slot].ItemKey {
			return Set{}, loadout{}, fmt.Errorf("race enchant optimizer changed slot %d", slot)
		}
	}
	var best Set
	var chosen loadout
	for _, g := range slices.Compact([]loadout{fixed, gear}) {
		if searched != nil && g == fixed {
			best, chosen = *searched, fixed
			continue
		}
		finalPair, ok := e.pair(g)
		if !ok {
			return Set{}, loadout{}, fmt.Errorf("invalid race enchant profession requirements")
		}
		m, c, err := e.tank.observe(e, g, finalPair, true)
		if err != nil {
			return Set{}, loadout{}, err
		}
		_, bonuses, err := adapter.GearDetails(withGear(e.base, g, finalPair))
		if err != nil {
			return Set{}, loadout{}, err
		}
		e.measured[g] = measurement{metrics: m, pair: finalPair, sets: bonuses}
		candidate, err := e.set(g)
		if err != nil {
			return Set{}, loadout{}, err
		}
		candidate.Constraints = &c
		if chosen == (loadout{}) || preferTankSet(*e.tank, candidate, best) {
			best, chosen = candidate, g
		}
	}
	return best, chosen, nil
}

func preferTankSet(s tankSearch, a, b Set) bool {
	qualifies := func(c *TankConstraints) bool { return c.CritImmune && c.TPSShortfall == nil && c.TMIExcess == nil }
	if qualifies(a.Constraints) != qualifies(b.Constraints) {
		return qualifies(a.Constraints)
	}
	return s.estimate(a).Mean > s.estimate(b).Mean
}

func (e *engine) tankChallenger(s config.Scenario, b config.TalentBuild, start loadout, pc config.Pruning, sims buildSimulations) (BuildSearch, error) {
	pair, _ := e.pair(start)
	b.Settings = withGear(e.base, start, pair)
	metric := prune.TPS
	if e.tank.metric() == rank.TMI {
		metric = prune.TMI
	}
	var report BuildSearch
	_, err := prune.RunWeighted(s, b, e.all.Pool, pc, metric, func(current *adapter.Settings, p pool.Pool, w adapter.GearWeights) (*adapter.Settings, error) {
		e.selected, e.weights = p, w
		if metric == prune.TMI {
			e.weights = w.Negated()
		}
		g := fromProto(current.Player.Equipment)
		var rows []contender
		var err error
		if e.policy == nil {
			rows, err = e.searchBeam(g, nil)
		} else {
			rows, err = e.localTankSeeds(g, p)
		}
		if err != nil {
			return nil, err
		}
		rows = append(rows, contender{gear: g})
		report, g, err = e.tank.finish(e, b.ID, rows, challengerGearSearch)
		if err != nil {
			return nil, err
		}
		return withGear(e.base, g, e.measured[g].pair), nil
	}, prune.Screens{Weights: sims.weights, Rank: e.effectScreen})
	return report, err
}

func (e *engine) localTankSeeds(start loadout, p pool.Pool) ([]contender, error) {
	if err := e.prepareScreens(start); err != nil {
		return nil, err
	}
	seeds, err := e.rankWith(e.moves(start, p, true), int32(e.policy.Local.Seeds))
	if err != nil {
		return nil, err
	}
	// Preserve provisional seeds for final enchant optimization. Descend from
	// qualifying seeds only, so every promotion compares two measured setups.
	ends := slices.Clone(seeds)
	for _, seed := range seeds {
		g := seed.gear
		ok, err := e.tank.measureFinal(e, g)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		for range e.policy.Local.Rounds {
			next, err := e.descend(g)
			if err != nil {
				return nil, err
			}
			if next == g {
				break
			}
			g = next
		}
		ends = append(ends, contender{gear: g})
	}
	return ends, nil
}
