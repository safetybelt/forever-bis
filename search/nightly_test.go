//go:build nightly

package search

import (
	"os"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
)

// Run individual specs with -run '^TestDPSAcceptance$/^mage$'.
func TestDPSAcceptance(t *testing.T) {
	upstream, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(os.DirFS("../config"), upstream)
	if err != nil {
		t.Fatal(err)
	}
	if task := os.Getenv("DPS_ACCEPTANCE_TASK"); task != "" {
		runAcceptanceTask(t, c, upstream, task, os.Getenv("DPS_ACCEPTANCE_DIR"))
		return
	}
	pools, err := pool.Build(c, upstream, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range c.Scenarios {
		if s.Role != config.DPS {
			continue
		}
		t.Run(s.Spec, func(t *testing.T) {
			r, err := DPS(s, pools[s.Spec], c.Pruning, c.Ranking)
			if err != nil {
				t.Fatal(err)
			}
			for i, b := range s.Builds {
				checkPreset(t, s, b, r.Builds[i].Best.Metrics, c.Ranking)
			}
			checkSwaps(t, r.BuildSearch)
			if r.OtherRace != nil {
				checkSwaps(t, *r.OtherRace)
			}
		})
	}
}

func checkPreset(t *testing.T, s config.Scenario, b config.TalentBuild, best Metrics, cfg config.Ranking) {
	t.Helper()
	preset, err := adapter.MeasureDPS(s.Spec+"/"+b.ID, b.Settings, b.PresetGear, cfg.MaxIterations, cfg.TargetErrorPct)
	if err != nil || preset.DPS.Samples == 0 {
		t.Fatalf("%s preset: %+v, %v", b.ID, preset.DPS, err)
	}
	change := difference(best, Metrics{DPS: preset.DPS, scenario: s.Spec + "/" + b.ID, iterations: preset.Iterations})
	t.Logf("%s/%s: %.3f DPS vs preset %.3f (%+.3f%% ±%.3f%%)", s.Spec, b.ID, best.DPS.Mean, preset.DPS.Mean, change.DPSPct, change.ErrorPct)
	if change.DPSPct < -change.ErrorPct {
		t.Errorf("%s loses to preset by %g%% ±%g%%", b.ID, -change.DPSPct, change.ErrorPct)
	}
}
