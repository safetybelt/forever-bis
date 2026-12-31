package search

import (
	"os"
	"testing"

	pb "google.golang.org/protobuf/proto"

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
	// Each explicit variant and the gear carried by upstream build files must
	// use the matching preset even when the search starts on shared base gear.
	want := map[string]string{
		"dps_warrior/arms":                   "warrior/dps/gear_sets/bis_arms.gear.json",
		"dps_warrior/fury-two-handed":        "warrior/dps/gear_sets/bis_fury_2h.gear.json",
		"mage/fire":                          "mage/dps/gear_sets/preraidFire.gear.json",
		"mage/frost":                         "mage/dps/gear_sets/preraidFrost.gear.json",
		"feral_cat_druid/hybrid":             "druid/feralcat/gear_sets/phase_1.gear.siml",
		"hunter/marksman":                    "hunter/dps/gear_sets/prebis_turret.gear.siml",
		"warlock/destruction":                "warlock/dps/gear_sets/destro.gear.json",
		"retribution_paladin/unsealed-wrath": "paladin/retribution/gear_sets/p1_unsealed_wrath.gear.siml",
		"retribution_paladin/holy-shock":     "paladin/retribution/gear_sets/p1_holy_shock.gear.siml",
	}
	for _, s := range c.Scenarios {
		if s.Role != config.DPS {
			continue
		}
		t.Run(s.Spec, func(t *testing.T) {
			for _, b := range s.Builds {
				if path := want[s.Spec+"/"+b.ID]; path != "" {
					expected, _, err := up.Read("ui/specs/" + path)
					if err != nil || !pb.Equal(expected.GetPlayer().GetEquipment(), b.PresetGear) {
						t.Fatalf("%s: expected preset %s, %v", b.ID, path, err)
					}
				}
				measure := func() adapter.RankMetrics {
					m, err := adapter.SimulateLoadout(s.Spec+"/"+b.ID, b.Settings, b.PresetGear, adapter.RankDPS, 30, 0)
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
