package search

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

// priorInput identifies the exact canonical gear for a build at a frozen publication.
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

// Read the spec once, before any build search or output write. A screened
// build's own gear is eligible even if another build won the published spec.
func publicationPriors(dir string, s config.Scenario) (map[string]*priorInput, error) {
	if dir == "" || s.Policy == nil {
		return nil, nil
	}
	// Older publications can have different comparison and alternatives rows.
	// Decode only the canonical sets used for this challenge.
	type gearSet struct {
		Gear []Item `json:"gear"`
	}
	var published struct {
		Spec   string  `json:"spec"`
		Build  string  `json:"build"`
		Best   gearSet `json:"best"`
		Builds []struct {
			ID   string  `json:"id"`
			Best gearSet `json:"best"`
		} `json:"talent_comparison"`
	}
	err := readTarget(filepath.Join(dir, "specs", s.Spec), "dps.json", &published)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var run struct {
		ID string `json:"run_id"`
	}
	if err := readTarget(dir, "run.json", &run); err != nil {
		return nil, err
	}
	if run.ID == "" || published.Spec != s.Spec {
		return nil, fmt.Errorf("invalid published baseline for %s", s.Spec)
	}
	sets := map[string]gearSet{}
	for _, row := range published.Builds {
		sets[row.ID] = row.Best
	}
	sets[published.Build] = published.Best
	priors := make(map[string]*priorInput)
	for _, b := range s.Builds {
		set, ok := sets[b.ID]
		if !ok {
			continue
		}
		if len(set.Gear) == 0 {
			return nil, fmt.Errorf("missing published gear for %s/%s", s.Spec, b.ID)
		}
		priors[b.ID] = &priorInput{Run: run.ID, Gear: set.Gear}
	}
	return priors, nil
}
