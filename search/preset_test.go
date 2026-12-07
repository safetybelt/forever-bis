package search

import (
	"os"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

// Exercise secondary metrics with the actual rotations, resources and pet
// setups for every DPS spec. The nightly suite searches their full item pools.
func TestPresetMeasurementsRepeat(t *testing.T) {
	up, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(os.DirFS("../config"), up)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range c.Scenarios {
		if s.Role != config.DPS {
			continue
		}
		t.Run(s.Spec, func(t *testing.T) {
			for _, b := range s.Builds {
				measure := func() adapter.RankMetrics {
					m, err := adapter.SimulateLoadout(s.Spec+"/"+b.ID, b.Settings, b.Settings.Player.Equipment, adapter.RankDPS, 30, 0)
					if err != nil || m.DPS.Mean <= 0 {
						t.Fatalf("%s preset DPS: %+v, %v", b.ID, m.DPS, err)
					}
					return m
				}
				mana, _, err := adapter.GearDetails(b.Settings)
				if err != nil {
					t.Fatal(err)
				}
				a, bis := measure(), measure()
				if a != bis {
					t.Errorf("%s same-seed measurements differ: %+v vs %+v", b.ID, a, bis)
				}
				end, err := adapter.EndMana(s.Spec+"/"+b.ID, b.Settings, mana)
				if err != nil || end < 0 {
					t.Errorf("%s mana at fight end: %g, %v", b.ID, end, err)
				}
			}
		})
	}
}
