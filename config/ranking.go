package config

import (
	"fmt"
	"math"
)

// Ranking controls the successive halving budgets and the final precision target.
// The upstream bulk ranker uses Finalists and TargetErrorPct with its own budgets.
type Ranking struct {
	InitialIterations int32   `json:"initial_iterations"`
	MaxIterations     int32   `json:"max_iterations"`
	TargetErrorPct    float64 `json:"target_error_pct"`
	TMITargetErrorPct float64 `json:"tmi_target_error_pct"`
	Finalists         int32   `json:"finalists"`
}

func (r Ranking) Validate() error {
	if r.InitialIterations < 2 || r.MaxIterations <= r.InitialIterations {
		return fmt.Errorf("ranking requires at least two initial iterations and a larger maximum")
	}
	if r.TMITargetErrorPct < 0 || math.IsNaN(r.TMITargetErrorPct) || math.IsInf(r.TMITargetErrorPct, 0) {
		return fmt.Errorf("invalid TMI precision target")
	}
	if !(r.TargetErrorPct > 0) || math.IsInf(r.TargetErrorPct, 0) || r.Finalists <= 0 {
		return fmt.Errorf("ranking requires a finite positive precision target and finalist count")
	}
	return nil
}
