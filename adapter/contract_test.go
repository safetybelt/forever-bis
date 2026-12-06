package adapter

import (
	"fmt"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/wowsims/forever/sim/core/proto"
	"google.golang.org/protobuf/encoding/protojson"
	pb "google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/testing/protocmp"
)

func TestAdapterContract(t *testing.T) {
	for _, tc := range []struct {
		class, race, spec string
		spell             int
		weight            proto.Stat
	}{
		{"Druid", "NightElf", "balanceDruid", 9912, proto.Stat_StatSpellDamage},       // Wrath
		{"Hunter", "Orc", "hunter", 14287, proto.Stat_StatRangedAttackPower},          // Arcane Shot
		{"Mage", "Gnome", "mage", 10181, proto.Stat_StatSpellDamage},                  // Frostbolt
		{"Paladin", "Human", "retributionPaladin", 20271, proto.Stat_StatAttackPower}, // Judgement
		{"Priest", "Human", "dpsPriest", 10934, proto.Stat_StatSpellDamage},           // Smite
		{"Rogue", "Human", "rogue", 11294, proto.Stat_StatAttackPower},                // Sinister Strike
		{"Shaman", "Troll", "elementalShaman", 15208, proto.Stat_StatSpellDamage},     // Lightning Bolt
		{"Warlock", "Orc", "warlock", 11659, proto.Stat_StatSpellDamage},              // Shadow Bolt
		{"Warrior", "Orc", "dpsWarrior", 11567, proto.Stat_StatAttackPower},           // Heroic Strike
	} {
		t.Run(tc.spec, func(t *testing.T) {
			player := &proto.Player{}
			fixture := fmt.Sprintf(`{
				"class":"Class%s", "race":"Race%s", "%s":{"options":{"classOptions":{}}},
				"rotation":{"type":"TypeAPL","priorityList":[{"action":{"castSpell":{"spellId":{"spellId":%d}}}}]}
			}`, tc.class, tc.race, tc.spec, tc.spell)
			if err := protojson.Unmarshal([]byte(fixture), player); err != nil {
				t.Fatal(err)
			}
			gear := &proto.EquipmentSpec{Items: make([]*proto.ItemSpec, len(proto.ItemSlot_name))}
			for i := range gear.Items {
				gear.Items[i] = &proto.ItemSpec{}
			}
			gear.Items[proto.ItemSlot_ItemSlotWrist].Id = 18497    // Sublime Wristguards
			gear.Items[proto.ItemSlot_ItemSlotMainHand].Id = 12791 // Barman Shanker
			if tc.class == "Paladin" {
				gear.Items[proto.ItemSlot_ItemSlotMainHand].Id = 18376 // Timeworn Mace
			}
			if tc.class == "Hunter" {
				gear.Items[proto.ItemSlot_ItemSlotRanged].Id = 12651 // Blackcrow
				player.DistanceFromTarget = 20
			}
			player.Equipment = gear
			base := &RaidSimRequest{
				Raid:       &proto.Raid{Parties: []*proto.Party{{Players: []*proto.Player{player}}}},
				Encounter:  &proto.Encounter{Duration: 15, Targets: []*proto.Target{{Level: 63}}},
				SimOptions: &proto.SimOptions{Iterations: 16},
			}
			original := pb.CloneOf(base)
			t.Run("raid", func(t *testing.T) {
				result := RaidSim(tc.spec, base)
				if err := result.GetError(); err != nil {
					t.Fatal(err)
				}
				dps := result.GetRaidMetrics().GetDps().GetAvg()
				if !(dps > 0) {
					t.Fatalf("raid DPS = %v", dps)
				}
				repeat := RaidSim(tc.spec, base)
				if diff := cmp.Diff(result, repeat, protocmp.Transform(), cmpopts.EquateNaNs(),
					protocmp.SortRepeatedFields(&proto.UnitMetrics{}, "actions", "auras", "resources")); diff != "" {
					t.Fatalf("seeded raid result changed (-first +second):\n%s", diff)
				}
			})
			t.Run("weights", func(t *testing.T) {
				result := StatWeights(tc.spec, &StatWeightsRequest{
					Player: player, Encounter: base.Encounter, SimOptions: base.SimOptions,
					StatsToWeigh: []proto.Stat{tc.weight}, EpReferenceStat: tc.weight, HpsReferenceStat: tc.weight,
				})
				if err := result.GetError(); err != nil {
					t.Fatal(err)
				}
				samples := result.GetSampleCounts().GetStats()
				if len(samples) <= int(tc.weight) || samples[tc.weight] <= 0 || result.GetDps().GetWeights() == nil {
					t.Fatalf("missing DPS weight or samples for %s", tc.weight)
				}
			})
			t.Run("bulk", func(t *testing.T) {
				candidate := pb.CloneOf(gear)
				candidate.Items[proto.ItemSlot_ItemSlotWrist].Enchant = 929
				result := BulkSim(tc.spec, &BulkSimRequest{BaseRequest: base,
					Candidates: []*proto.BulkGearCandidate{{Index: 7, Gear: candidate}}})
				if err := result.GetError(); err != nil {
					t.Fatal(err)
				}
				rows := result.GetTopResults()
				if len(rows) != 1 || rows[0].CandidateIndex != 7 || !pb.Equal(rows[0].Gear, candidate) ||
					!(rows[0].GetDpsMetrics().GetAvg() > 0) || !pb.Equal(result.GetBaseline().GetGear(), gear) {
					t.Fatalf("unexpected bulk ranking: %v", result)
				}
			})
			t.Run("reforge", func(t *testing.T) {
				ep := &proto.UnitStats{Stats: make([]float64, len(proto.Stat_name))}
				ep.Stats[proto.Stat_StatStamina] = 1
				result := OptimizeReforge(&ReforgeRequest{Raid: base.Raid, PreCapEpWeights: ep,
					EnchantOptions: []*proto.BulkEnchantSlotOptions{
						{Slot: proto.ItemSlot_ItemSlotWrist, EffectIds: []int32{66, 929}}, // +3 and +7 stamina
					}})
				if err := result.GetError(); err != nil {
					t.Fatal(err)
				}
				expected := pb.CloneOf(gear)
				expected.Items[proto.ItemSlot_ItemSlotWrist].Enchant = 929
				if !pb.Equal(result.GetOptimizedGear(), expected) || result.GetPassesDone() == 0 {
					t.Fatalf("expected the +7 stamina enchant: %v", result)
				}
			})
			if !pb.Equal(base, original) {
				t.Fatal("adapter mutated the caller's request")
			}
		})
	}
}

func TestLoadItemDatabase(t *testing.T) {
	db := LoadItemDatabase()
	if len(db.GetItems()) == 0 || len(db.GetEnchants()) == 0 {
		t.Fatal("upstream item or enchant database is empty")
	}
}

func TestScenarioSeed(t *testing.T) {
	a := seededOptions("mage/frost", nil).RandomSeed
	if a == 0 || a != seededOptions("mage/frost", nil).RandomSeed || a == seededOptions("mage/fire", nil).RandomSeed {
		t.Fatal("expected a stable nonzero seed specific to each scenario")
	}
}
