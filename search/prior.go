package search

import "github.com/safetybelt/forever-bis/adapter"

// The workflow resolves the exact canonical build at the frozen publication.
type priorInput struct {
	Run  string `json:"run"`
	Gear []Item `json:"gear"`
}

// PriorComparison records the build decision. The stage journal records persistent cache hits and elapsed work.
type PriorComparison struct {
	Run            string `json:"run,omitempty"`
	Skipped        string `json:"skipped,omitempty"`
	Compared       bool   `json:"compared"`
	MeasurementHit bool   `json:"measurement_hit"`
	Promoted       bool   `json:"promoted"`
}

func (e *engine) resolvePrior(input *priorInput) (*loadout, error) {
	if input == nil {
		return nil, nil
	}
	e.priorStats = &PriorComparison{Run: input.Run}
	if len(input.Gear) == 0 {
		e.priorStats.Skipped = "no published build"
		return nil, nil
	}
	gear, err := loadoutFromSet(Set{Gear: input.Gear})
	if err != nil {
		return nil, err
	}
	if reason := e.unavailable(gear); reason != "" {
		e.priorStats.Skipped = reason
		return nil, nil
	}
	return &gear, nil
}

func (e *engine) meetsPrior(m Metrics) bool {
	return e.prior == nil || !promotes(*e.prior, m)
}

func (e *engine) refinementStage(stage string) {
	if e.priorStats != nil && e.priorStats.Promoted {
		stage = "promoted prior " + stage
	}
	adapter.SimulationStage(stage)
}

// challengePrior runs after the beam and pinned preset have chosen a finalist.
func (e *engine) challengePrior(prior loadout, finalists []contender) ([]contender, error) {
	adapter.SimulationStage("prior comparison")
	_, e.priorStats.MeasurementHit = e.measured[prior]
	m, err := e.measure(prior)
	if err != nil {
		return nil, err
	}
	e.prior = &m.metrics
	e.priorStats.Compared = true
	if promotes(m.metrics, e.measured[finalists[0].gear].metrics) {
		e.priorStats.Promoted = true
		finalists = append([]contender{{prior, m.metrics.DPS.Mean}}, finalists...)
	}
	return finalists, nil
}
