//go:build nightly

package rank

import (
	"os"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

func TestTankPresetTMIPrecision(t *testing.T) {
	upstream, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := config.Load(os.DirFS("../config"), upstream)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range catalog.Scenarios {
		if s.Role != config.Tank {
			continue
		}
		t.Run(s.Spec, func(t *testing.T) {
			b := s.Builds[0]
			r := SuccessiveHalving{ScenarioID: s.Spec + "/" + b.ID, Settings: b.Settings, Config: catalog.Ranking}
			rows, err := r.Rank([]*adapter.EquipmentSpec{b.PresetGear}, TMI, Constraints{})
			if err != nil || len(rows) != 1 || !rows[0].MetPrecision {
				t.Fatalf("TMI final: %v, %v", rows, err)
			}
			m := rows[0].Metrics.TMI
			t.Logf("TMI 95%% margin %.4f%% in %d iterations", 100*m.Error95/m.Mean, m.Samples)
		})
	}
}
