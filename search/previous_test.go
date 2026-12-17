package search

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
)

func TestPreviousBiS(t *testing.T) {
	item := &pool.Item{Gear: &adapter.GearItem{Id: 123}}
	engine := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{0: {item}}}, nil)
	s := config.Scenario{Spec: "dps_warrior", Builds: []config.TalentBuild{{ID: "arms", Settings: engine.base}}}
	ours := loadout{}
	winner := Metrics{DPS: adapter.Estimate{Mean: 100, Error95: 1, Samples: 100}}
	for _, tc := range []struct {
		name, build string
		id, enchant int32
		reference   float64
		skip        string
		pass        bool
	}{
		{"stronger", "arms", 123, 0, 103, "", false}, {"within margin", "arms", 123, 0, 100.5, "", true},
		{"missing item", "arms", 42, 0, 0, "unavailable item 42", false}, {"missing enchant", "arms", 123, 99, 0, "unavailable enchant 99", false}, {"unknown build", "gone", 123, 0, 0, "unknown build gone", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := targetSnapshot{Build: tc.build, Race: engine.base.Player.Race, Gear: &adapter.EquipmentSpec{Items: []*adapter.ItemSpec{{Id: tc.id, Enchant: tc.enchant}}}}
			sim := &alternativeSim{weaponRanking: weaponRanking{score: func(loadout) float64 { return tc.reference }}}
			row, err := comparePrevious(s, engine.all, ours, winner, ref, config.Ranking{}, sim)
			if err != nil || len(row.Slots) != 1 || row.Slots[0] != adapter.ItemSlot(0).String() {
				t.Fatalf("comparison %+v, %v", row, err)
			}
			if tc.skip != "" {
				if row.Check != nil || !strings.Contains(row.Skipped, tc.skip) || len(sim.measured) != 0 {
					t.Fatalf("unexpected skip: %+v", row)
				}
			} else if row.Skipped != "" || row.Check == nil || row.Check.Passed != tc.pass || row.Check.Numbers["reference_dps"] != tc.reference {
				t.Fatalf("unexpected check: %+v", row.Check)
			}
		})
	}
	t.Run("unchanged pin", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "run.json"), []byte(`{"upstream_commit":"same"}`), 0644); err != nil {
			t.Fatal(err)
		}
		rows, err := PreviousBiS(nil, adapter.Presets{Commit: "same"}, s, nil, dir, "missing")
		if err != nil || len(rows) != 0 {
			t.Fatalf("rows %v, error %v", rows, err)
		}
	})
}
