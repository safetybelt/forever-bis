package adapter

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/wowsims/forever/sim/core"
	"github.com/wowsims/forever/sim/core/proto"
	"google.golang.org/protobuf/testing/protocmp"
)

func TestSuffixedItemStatsContract(t *testing.T) {
	const (
		runedRing         = 862
		atalaiBreastplate = 10784
		darkIronRing      = 11945
		direNail          = 10828
		ofStrength        = 13021
		ofEluding         = 12739
		ofTheSorcerer     = 13104
	)
	db := LoadItemDatabase()
	for _, tc := range []struct {
		name             string
		itemID, suffixID int32
		slot             proto.ItemSlot
	}{
		{"Runed Ring of Magic", runedRing, 13053, proto.ItemSlot_ItemSlotFinger1},
		{"Runed Ring of Healing", runedRing, 13054, proto.ItemSlot_ItemSlotFinger1},
		{"Atal'ai Breastplate of Strength", atalaiBreastplate, ofStrength, proto.ItemSlot_ItemSlotChest},
		{"Dark Iron Ring of Eluding", darkIronRing, ofEluding, proto.ItemSlot_ItemSlotFinger1},
		{"Dire Nail of the Sorcerer", direNail, ofTheSorcerer, proto.ItemSlot_ItemSlotMainHand},
	} {
		t.Run(tc.name, func(t *testing.T) {
			itemIndex := slices.IndexFunc(db.GetItems(), func(item *GearItem) bool { return item.GetId() == tc.itemID })
			if itemIndex < 0 {
				t.Fatalf("item %d is missing from the pinned database", tc.itemID)
			}
			item := db.GetItems()[itemIndex]
			suffixIndex := slices.IndexFunc(db.GetRandomSuffixes(), func(suffix *RandomSuffix) bool { return suffix.GetId() == tc.suffixID })
			if suffixIndex < 0 || !slices.Contains(item.GetRandomSuffixOptions(), tc.suffixID) {
				t.Fatalf("item %d is missing suffix %d", tc.itemID, tc.suffixID)
			}
			suffix := db.GetRandomSuffixes()[suffixIndex]
			switch tc.suffixID {
			case ofStrength:
				// The breastplate's 30 points at 85% allocation give exactly 25.5 Strength.
				points := item.GetScalingOptions()[0].GetRandPropPoints()
				allocations := suffix.GetUnitStats().GetStats()
				if len(allocations) == 0 || allocations[proto.Stat_StatStrength]*float64(points) != 255_000 {
					t.Fatal("fixture must allocate exactly 25.5 Strength before rounding")
				}
			case ofEluding:
				dodge := proto.PseudoStat_PseudoStatDodgePercent
				if values := suffix.GetUnitStats().GetPseudoStats(); len(values) <= int(dodge) || values[dodge] != 1 {
					t.Fatal("fixture must grant 1 percentage point of flat dodge")
				}
			case ofTheSorcerer:
				// Half-up rounds 66.5 to 67, while half-to-even rounds it to 66.
				points := item.GetScalingOptions()[0].GetRandPropPoints()
				spellDamage := proto.Stat_StatSpellDamage
				if allocations := suffix.GetUnitStats().GetStats(); len(allocations) <= int(spellDamage) || allocations[spellDamage]*float64(points) != 665_000 {
					t.Fatal("fixture must allocate exactly 66.5 spell damage before rounding")
				}
			}

			gear := make([]*proto.ItemSpec, len(proto.ItemSlot_name))
			for i := range gear {
				gear[i] = &proto.ItemSpec{}
			}
			gear[tc.slot] = &proto.ItemSpec{Id: tc.itemID, RandomSuffix: tc.suffixID}
			player := &proto.Player{
				Class: proto.Class_ClassWarrior,
				Race:  proto.Race_RaceHuman,
				Spec: &proto.Player_DpsWarrior{DpsWarrior: &proto.DpsWarrior{
					Options: &proto.DpsWarrior_Options{ClassOptions: &proto.WarriorOptions{}},
				}},
				Equipment: &proto.EquipmentSpec{Items: gear},
			}
			request := &proto.ComputeStatsRequest{
				Raid:         &proto.Raid{Parties: []*proto.Party{{Players: []*proto.Player{player}}}},
				SkipRotation: true,
			}
			equipped := core.ComputeStats(request).GetRaidStats().GetParties()[0].GetPlayers()[0].GetFinalStats()

			// Feed the adapter's raw item stats back as bonuses on the same
			// character so base stats and derived conversions match on both sides.
			candidate := StatsForItem(item, suffix)
			// ComputeStats expects bonus pseudo-stats to include zero-valued entries.
			pseudoStats := make([]float64, len(proto.PseudoStat_name))
			copy(pseudoStats, candidate.PseudoStats)
			gear[tc.slot] = &proto.ItemSpec{}
			player.BonusStats = &proto.UnitStats{Stats: candidate.Stats, PseudoStats: pseudoStats}
			asBonuses := core.ComputeStats(request).GetRaidStats().GetParties()[0].GetPlayers()[0].GetFinalStats()
			approx := cmpopts.EquateApprox(0, 1e-9)
			var diff string
			if tc.suffixID == ofTheSorcerer {
				// ComputeStats derives weapon damage pseudo-stats from equipped gear.
				// Bonus stats cannot supply that weapon damage, so compare Stats only.
				diff = cmp.Diff(equipped.GetStats(), asBonuses.GetStats(), approx)
			} else {
				diff = cmp.Diff(equipped, asBonuses, protocmp.Transform(), approx)
			}
			if diff != "" {
				t.Errorf("ComputeStats differs (-equipped item +adapter stats as bonuses):\n%s", diff)
			}
		})
	}
}
