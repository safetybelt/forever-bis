package rank

import (
	"fmt"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"google.golang.org/protobuf/encoding/protojson"
	pb "google.golang.org/protobuf/proto"
)

func TestBulkAndSuccessiveHalvingAgreeOnDPSWinner(t *testing.T) {
	for _, tc := range []struct {
		spec, class, race string
		spell, distance   int
		slot              adapter.ItemSlot
		weapons           []*adapter.ItemSpec
	}{
		{"mage", "Mage", "Gnome", 10181, 20, adapter.MainHand, []*adapter.ItemSpec{
			{Id: 10828, RandomSuffix: 13021}, {Id: 10828, RandomSuffix: 13104}, {Id: 12791},
		}},
		{"rogue", "Rogue", "Human", 11294, 0, adapter.MainHand, []*adapter.ItemSpec{
			{Id: 10828, RandomSuffix: 13104}, {Id: 2140, RandomSuffix: 12718}, {Id: 12791},
		}},
		{"hunter", "Hunter", "Orc", 14287, 20, adapter.Ranged, []*adapter.ItemSpec{
			{Id: 2824}, {Id: 12651}, {Id: 3021},
		}},
	} {
		t.Run(tc.spec, func(t *testing.T) {
			settings := new(adapter.Settings)
			fixture := fmt.Sprintf(`{"player":{"class":"Class%s","race":"Race%s","distanceFromTarget":%d,
				"%s":{"options":{"classOptions":{}}},
				"rotation":{"type":"TypeAPL","priorityList":[{"action":{"castSpell":{"spellId":{"spellId":%d}}}}]}},
				"encounter":{"duration":20,"targets":[{"level":63}]}}`, tc.class, tc.race, tc.distance, tc.spec, tc.spell)
			if err := protojson.Unmarshal([]byte(fixture), settings); err != nil {
				t.Fatal(err)
			}
			var gear []*adapter.EquipmentSpec
			for _, weapon := range tc.weapons {
				items := make([]*adapter.ItemSpec, adapter.Ranged+1)
				for i := range items {
					items[i] = &adapter.ItemSpec{}
				}
				items[tc.slot] = weapon
				gear = append(gear, &adapter.EquipmentSpec{Items: items})
			}
			settings.Player.Equipment = gear[0]
			original := pb.CloneOf(settings)
			cfg := config.Ranking{InitialIterations: 100, MaxIterations: 2000, TargetErrorPct: 1, Finalists: 1}
			var winners []int
			for _, ranker := range []Ranker{Bulk{tc.spec, settings, cfg}, SuccessiveHalving{tc.spec, settings, cfg}} {
				rows, err := ranker.Rank(gear, DPS, Constraints{})
				if err != nil || len(rows) != 1 || rows[0].Metrics.DPS.Mean <= 0 || rows[0].Metrics.DPS.Samples <= cfg.InitialIterations {
					t.Fatalf("%T results = %v, %v", ranker, rows, err)
				}
				winners = append(winners, rows[0].Index)
			}
			if winners[0] != winners[1] {
				t.Fatalf("bulk picked candidate %d, successive halving picked %d", winners[0], winners[1])
			}
			if tc.spec == "mage" && winners[0] != 1 {
				t.Fatalf("both rankers picked candidate %d, want Dire Nail of the Sorcerer", winners[0])
			}
			if !pb.Equal(settings, original) {
				t.Fatal("ranking changed the scenario settings")
			}
		})
	}
}

func TestBulkRejectsUnsupportedObjectives(t *testing.T) {
	bulk := Bulk{}
	for _, metric := range []Metric{TPS, TMI} {
		if _, err := bulk.Rank(nil, metric, Constraints{}); err == nil {
			t.Fatalf("bulk accepted the %s objective", metric)
		}
	}
	if _, err := bulk.Rank(nil, DPS, Constraints{Eligible: func(*adapter.EquipmentSpec) (bool, error) { return true, nil }}); err == nil {
		t.Fatal("bulk accepted a constrained objective")
	}
}
