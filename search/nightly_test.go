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
				preset, err := adapter.SimulateLoadout(s.Spec+"/"+b.ID, b.Settings, b.Settings.Player.Equipment, adapter.RankDPS, c.Ranking.MaxIterations, c.Ranking.TargetErrorPct)
				if err != nil || preset.DPS.Samples == 0 {
					t.Fatalf("%s preset: %+v, %v", b.ID, preset, err)
				}
				change := difference(r.Builds[i].Best.Metrics, Metrics{DPS: preset.DPS})
				if change.DPSPct < -change.ErrorPct {
					t.Errorf("%s loses to preset by %g%% ±%g%%", b.ID, -change.DPSPct, change.ErrorPct)
				}
			}
			checkSwaps(t, r.BuildSearch)
			if r.OtherRace != nil {
				checkSwaps(t, *r.OtherRace)
			}
		})
	}
}
