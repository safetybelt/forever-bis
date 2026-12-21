package search

import (
	"cmp"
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

type survivalOps struct {
	immune  func(*adapter.Settings) (bool, error)
	measure func(string, *adapter.Settings, *adapter.EquipmentSpec, adapter.RankMetric, int32, float64) (adapter.RankMetrics, error)
	refine  func(*engine, loadout, []adapter.ItemSlot) (loadout, error)
}

func (liveSimulations) survivalOps() survivalOps {
	return survivalOps{adapter.RaidBossCritImmune, adapter.SimulateLoadout, (*engine).optimizedGear}
}

type survivalSearch struct {
	survivalOps
	floor ThreatFloor
}

// A partial beam can start below a floor that a later slot will satisfy.
// Retain provisional rows only behind all feasible rows during expansion.
func (s survivalSearch) screen(e *engine, groups map[professions][]loadout, order []professions, cfg config.Ranking) ([]contender, error) {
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
			if qualifying {
				constraints.MinTPS = &s.floor.TPSMin
				constraints.Eligible = func(g *adapter.EquipmentSpec) (bool, error) { return s.immune(withGear(e.base, fromProto(g), pair)) }
			}
			r := rank.SuccessiveHalving{ScenarioID: e.id, Settings: withGear(e.base, candidates[0], pair), Config: cfg}
			r.Config.Finalists = width
			rows, err := r.RankWith(gear, rank.TMI, constraints, s.measure)
			if errors.Is(err, rank.ErrNoFeasibleCandidates) {
				continue
			}
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				out = append(out, contender{candidates[row.Index], -row.Metrics.TMI.Mean})
			}
		}
		slices.SortStableFunc(out, func(a, b contender) int { return cmp.Compare(b.score, a.score) })
		return out[:min(len(out), int(width))], nil
	}
	eligible, err := rankGroups(true, cfg.Finalists)
	if err != nil || len(eligible) == int(cfg.Finalists) {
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

func survivalTarget(c *config.Catalog, s config.Scenario, b config.TalentBuild, task Target, dir string, all *catalog, sims buildSimulations) error {
	floor := task.SurvivalFloor
	if floor == nil || !(floor.TPSMin >= 0) || math.IsInf(floor.TPSMin, 0) {
		return fmt.Errorf("%s/%s: missing or invalid survivability TPS floor", s.Spec, b.ID)
	}
	if _, err := floor.TPSRule.Divisor(); err != nil {
		return err
	}
	b.Settings = pb.CloneOf(b.Settings)
	b.Settings.Player.Race = s.DefaultRace
	search := survivalSearch{sims.survivalOps(), *floor}
	e := engine{id: s.Spec + "/" + b.ID, base: b.Settings, all: all, directory: s.UpstreamDirectory, cfg: c.Ranking, sims: sims, survival: &search, measured: map[loadout]measurement{}}
	start, err := all.pruningStart(b.Settings)
	if err != nil {
		return err
	}
	b.Settings = start
	var result BuildSearch
	_, err = prune.RunWeighted(s, b, all.Pool, c.Pruning, prune.TMI, func(current *adapter.Settings, p pool.Pool, w adapter.GearWeights) (*adapter.Settings, error) {
		e.selected, e.weights = p, w.Negated()
		seed := fromProto(current.Player.Equipment)
		beam, err := e.searchBeam(seed, nil)
		if err != nil {
			return nil, err
		}
		beam = append(beam, contender{gear: seed})
		var best loadout
		result, best, err = search.finish(&e, b.ID, beam)
		if err != nil {
			return nil, err
		}
		return withGear(e.base, best, e.measured[best].pair), nil
	}, prune.Screens{Weights: sims.weights, Rank: e.effectScreen})
	if err != nil {
		return fmt.Errorf("%s %s: %w", TankSurvivalTarget, e.id, err)
	}
	return saveTarget(dir, "result.json", SurvivalBuildResult{BuildSearch: result, Simulator: task.simulator})
}

// measureFinal resolves professions and checks the exact setup that will be exported.
func (s survivalSearch) measureFinal(e *engine, g loadout) (bool, error) {
	pair, ok := e.pair(g)
	if !ok || !e.all.legal(g, e.limit) || g == (loadout{}) {
		return false, nil
	}
	settings := withGear(e.base, g, pair)
	immune, err := s.immune(settings)
	if err != nil {
		return false, err
	}
	if !immune {
		return false, nil
	}
	m, err := s.measure(e.id, settings, settings.Player.Equipment, rank.TMI, e.cfg.MaxIterations, e.cfg.TMITargetErrorPct)
	if err != nil {
		return false, err
	}
	if m.TPS.Samples <= 0 || m.TMI.Samples <= 0 {
		return false, fmt.Errorf("%s: missing finalist TPS or TMI", e.id)
	}
	if !(m.TPS.Mean >= s.floor.TPSMin) {
		return false, nil
	}
	metrics := Metrics{DPS: m.DPS, TPS: m.TPS, TMI: &m.TMI, ChanceOfDeath: &m.ChanceOfDeath, SecondsOOM: m.SecondsOOM, MetPrecision: m.TMI.Error95 <= math.Abs(m.TMI.Mean)*e.cfg.TMITargetErrorPct/100}
	e.measured[g] = measurement{metrics: metrics, pair: pair}
	return true, nil
}

func (s survivalSearch) finish(e *engine, build string, beam []contender) (BuildSearch, loadout, error) {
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
				finalists = append(finalists, contender{g, e.measured[g].metrics.TMI.Mean})
			}
		}
	}
	if len(finalists) == 0 {
		return BuildSearch{}, loadout{}, rank.ErrNoFeasibleCandidates
	}
	slices.SortStableFunc(finalists, func(a, b contender) int { return cmp.Compare(a.score, b.score) })
	winner := finalists[0].gear
	result := BuildSearch{Build: build, Race: e.base.Player.Race.String()}
	for i, row := range finalists {
		m := e.measured[row.gear]
		if i > 0 && row.score-finalists[0].score > math.Hypot(m.metrics.TMI.Error95, e.measured[winner].metrics.TMI.Error95) {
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
		set.Constraints = &TankConstraints{CritImmune: true, TPSMin: &s.floor.TPSMin, TPSRule: string(s.floor.TPSRule)}
		if i == 0 {
			result.Best = set
		} else {
			set.Constraints.SetupSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(set.WowsimsLink)))
			result.Ties = append(result.Ties, set)
		}
	}
	return result, winner, nil
}
