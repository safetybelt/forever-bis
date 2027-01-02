// Package rank ranks complete gear sets for a single scenario and profession pair.
package rank

import (
	"errors"
	"fmt"
	"math"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

type Metric = adapter.RankMetric

const (
	DPS = adapter.RankDPS
	TPS = adapter.RankTPS
	TMI = adapter.RankTMI
)

// ErrNoFeasibleCandidates indicates that no candidate passed the ranking constraints.
var ErrNoFeasibleCandidates = errors.New("no candidate passed the ranking constraints")

type Ranker interface {
	// Rank returns up to the configured number of finalists, best first.
	// Candidates must already be wearable with the ranker's player setup.
	Rank(candidates []*adapter.EquipmentSpec, metric Metric, constraints Constraints) ([]Result, error)
}

type Constraints struct {
	// ObserveRound sees the ordered active rows once, before measurement. The
	// rows are read-only and valid only during the call. The returned function
	// receives the completed count after each successful measurement.
	ObserveRound func(budget int32, active []Result) func(completed int)
	// Eligible checks hard requirements such as crit immunity before any sims.
	Eligible func(*adapter.EquipmentSpec) (bool, error)
	MinTPS   *float64
	MaxTMI   *float64
	// ScreenOnly keeps interval overlap eligible through the last ranking stage.
	// Its results require a separate final measurement against the hard bounds.
	ScreenOnly bool
}

type Result struct {
	Index        int // Index into the caller's candidate slice.
	Metrics      adapter.RankMetrics
	MetPrecision bool // The final objective's 95% error margin is within the configured percentage of its mean.
}

// MeetsPrecision tests the unrounded objective against its relative 95% target.
func MeetsPrecision(estimate adapter.Estimate, targetErrorPct float64) bool {
	return estimate.Error95 <= math.Abs(estimate.Mean)*(targetErrorPct/100)
}

// Bulk ranks unconstrained DPS using the simulator's bulk endpoint. Its results
// carry only DPS measurements.
type Bulk struct {
	ScenarioID string
	Settings   *adapter.Settings
	Config     config.Ranking
}

var _ Ranker = Bulk{}

func (r Bulk) Rank(candidates []*adapter.EquipmentSpec, metric Metric, constraints Constraints) ([]Result, error) {
	if metric != DPS || constraints.Eligible != nil || constraints.MinTPS != nil || constraints.MaxTMI != nil {
		return nil, fmt.Errorf("the upstream bulk ranker supports only unconstrained DPS")
	}
	if err := validate(r.ScenarioID, r.Settings, r.Config, candidates); err != nil || len(candidates) == 0 {
		return nil, err
	}
	rows, err := adapter.RankBulkDPS(r.ScenarioID, r.Settings, candidates, r.Config.Finalists, r.Config.TargetErrorPct)
	if err != nil {
		return nil, fmt.Errorf("rank %s: %w", r.ScenarioID, err)
	}
	results := make([]Result, 0, len(rows))
	for _, row := range rows {
		results = append(results, Result{
			Index: row.Index, Metrics: adapter.RankMetrics{DPS: row.DPS},
			MetPrecision: MeetsPrecision(row.DPS, r.Config.TargetErrorPct),
		})
	}
	return results, nil
}

func validate(scenario string, settings *adapter.Settings, cfg config.Ranking, candidates []*adapter.EquipmentSpec) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if scenario == "" || settings.GetPlayer() == nil || settings.GetEncounter() == nil {
		return fmt.Errorf("ranking requires a scenario ID, player and encounter")
	}
	for i, gear := range candidates {
		if gear == nil {
			return fmt.Errorf("candidate %d has no equipment", i)
		}
	}
	return nil
}

func (c Constraints) validate() error {
	for _, limit := range []*float64{c.MinTPS, c.MaxTMI} {
		if limit != nil && (math.IsNaN(*limit) || math.IsInf(*limit, 0)) {
			return fmt.Errorf("ranking constraints require finite limits")
		}
	}
	return nil
}
