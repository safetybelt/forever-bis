package rank

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

// SuccessiveHalving ranks candidates with single raid sims. Each early round
// keeps the better half and doubles the iteration budget. Surviving candidates
// run again at the final precision target, subject to the iteration cap.
type SuccessiveHalving struct {
	ScenarioID string
	Settings   *adapter.Settings
	Config     config.Ranking
}

var _ Ranker = SuccessiveHalving{}

func (r SuccessiveHalving) Rank(candidates []*adapter.EquipmentSpec, metric Metric, constraints Constraints) ([]Result, error) {
	return r.RankWith(candidates, metric, constraints, adapter.SimulateLoadout)
}

// RankWith runs the same ranking stages with the supplied loadout measurement.
func (r SuccessiveHalving) RankWith(candidates []*adapter.EquipmentSpec, metric Metric, constraints Constraints, simulate func(string, *adapter.Settings, *adapter.EquipmentSpec, adapter.RankMetric, int32, float64) (adapter.RankMetrics, error)) ([]Result, error) {
	if metric != DPS && metric != TPS && metric != TMI {
		return nil, fmt.Errorf("unsupported ranking metric %s", metric)
	}
	if err := constraints.validate(); err != nil {
		return nil, err
	}
	if err := validate(r.ScenarioID, r.Settings, r.Config, candidates); err != nil {
		return nil, err
	}
	results, err := halve(candidates, metric, constraints, r.Config, func(gear *adapter.EquipmentSpec, iterations int32, targetErrorPct float64) (adapter.RankMetrics, error) {
		return simulate(r.ScenarioID, r.Settings, gear, metric, iterations, targetErrorPct)
	})
	if err != nil {
		return nil, fmt.Errorf("rank %s: %w", r.ScenarioID, err)
	}
	return results, nil
}

type measure func(*adapter.EquipmentSpec, int32, float64) (adapter.RankMetrics, error)

func halve(candidates []*adapter.EquipmentSpec, metric Metric, constraints Constraints, cfg config.Ranking, simulate measure) ([]Result, error) {
	active := make([]Result, 0, len(candidates))
	for i, gear := range candidates {
		if constraints.Eligible != nil {
			ok, err := constraints.Eligible(gear)
			if err != nil {
				return nil, fmt.Errorf("candidate %d eligibility: %w", i, err)
			}
			if !ok {
				continue
			}
		}
		active = append(active, Result{Index: i})
	}
	finalists := int(cfg.Finalists)
	var reserves [][]Result
	for budget := int64(cfg.InitialIterations); len(active) > finalists && budget < int64(cfg.MaxIterations); budget *= 2 {
		var err error
		active, err = rankStage(active, candidates, metric, constraints, simulate, int32(budget), 0)
		if err != nil {
			return nil, err
		}
		keep := min(len(active), max(finalists, (len(active)+1)/2))
		if keep < len(active) && (constraints.MinTPS != nil || constraints.MaxTMI != nil) {
			reserves = append(reserves, active[keep:])
		}
		active = active[:keep:keep]
	}
	precision := cfg.TargetErrorPct
	if metric == TMI && cfg.TMITargetErrorPct > 0 {
		precision = cfg.TMITargetErrorPct
	}
	results, err := rankStage(active, candidates, metric, constraints, simulate, cfg.MaxIterations, precision)
	if err != nil {
		return nil, err
	}
	if len(results) >= finalists {
		return results[:finalists], nil
	}
	// Later rounds used larger budgets. Within each reserve, try the best
	// provisional scores first and measure only as many as we still need.
	for _, reserve := range slices.Backward(reserves) {
		for len(results) < finalists && len(reserve) > 0 {
			n := min(finalists-len(results), len(reserve))
			rows, err := rankStage(reserve[:n], candidates, metric, constraints, simulate, cfg.MaxIterations, precision)
			if err != nil {
				return nil, err
			}
			results = append(results, rows...)
			reserve = reserve[n:]
		}
	}
	if len(results) == 0 && (constraints.Eligible != nil || constraints.MinTPS != nil || constraints.MaxTMI != nil) {
		return nil, ErrNoFeasibleCandidates
	}
	sortResults(results, metric)
	return results, nil
}

func rankStage(active []Result, candidates []*adapter.EquipmentSpec, metric Metric, constraints Constraints, simulate measure, iterations int32, targetErrorPct float64) ([]Result, error) {
	final := targetErrorPct > 0
	kept := active[:0]
	if constraints.ObserveRound != nil {
		constraints.ObserveRound(iterations, 0, len(active))
	}
	for i, candidate := range active {
		metrics, err := simulate(candidates[candidate.Index], iterations, targetErrorPct)
		if err != nil {
			return nil, fmt.Errorf("candidate %d: %w", candidate.Index, err)
		}
		estimate := objective(metrics, metric)
		if estimate.Samples == 0 || constraints.MinTPS != nil && metrics.TPS.Samples == 0 || constraints.MaxTMI != nil && metrics.TMI.Samples == 0 {
			return nil, fmt.Errorf("candidate %d: missing metric for objective or constraints", candidate.Index)
		}
		if constraints.ObserveRound != nil {
			constraints.ObserveRound(iterations, i+1, len(active))
		}
		if constraints.passes(metrics, final) {
			kept = append(kept, Result{
				Index: candidate.Index, Metrics: metrics,
				MetPrecision: final && meetsPrecision(estimate, targetErrorPct),
			})
		}
	}
	sortResults(kept, metric)
	return kept, nil
}

func sortResults(results []Result, metric Metric) {
	slices.SortFunc(results, func(a, b Result) int {
		order := cmp.Compare(objective(a.Metrics, metric).Mean, objective(b.Metrics, metric).Mean)
		if order == 0 {
			return cmp.Compare(a.Index, b.Index)
		}
		if metric == TMI {
			return order
		}
		return -order
	})
}

func objective(metrics adapter.RankMetrics, metric Metric) adapter.Estimate {
	switch metric {
	case TMI:
		return metrics.TMI
	case TPS:
		return metrics.TPS
	default:
		return metrics.DPS
	}
}

func (c Constraints) passes(metrics adapter.RankMetrics, final bool) bool {
	tps, tmi := metrics.TPS.Mean, metrics.TMI.Mean
	// Keep early candidates whose confidence interval still reaches the bound.
	// A screening call also defers hard eligibility to its caller's final measurement.
	if !final || c.ScreenOnly {
		tps += metrics.TPS.Error95
		tmi -= metrics.TMI.Error95
	}
	return (c.MinTPS == nil || tps >= *c.MinTPS) && (c.MaxTMI == nil || tmi <= *c.MaxTMI)
}
