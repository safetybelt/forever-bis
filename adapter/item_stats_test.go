package adapter

import (
	"slices"
	"testing"

	"github.com/wowsims/forever/sim/core"
	"github.com/wowsims/forever/sim/core/proto"
)

func TestSuffixedItemStatsContract(t *testing.T) {
	const ringID = 862 // Runed Ring
	db := LoadItemDatabase()
	i := slices.IndexFunc(db.GetItems(), func(item *GearItem) bool { return item.GetId() == ringID })
	if i < 0 {
		t.Fatal("Runed Ring is missing from the pinned database")
	}
	ring := db.GetItems()[i]
	slot := proto.ItemSlot_ItemSlotFinger1
	gear := make([]*proto.ItemSpec, len(proto.ItemSlot_name))
	for i := range gear {
		gear[i] = &proto.ItemSpec{}
	}
	player := &proto.Player{
		Class:     proto.Class_ClassMage,
		Race:      proto.Race_RaceGnome,
		Spec:      &proto.Player_Mage{Mage: &proto.Mage{Options: &proto.Mage_Options{}}},
		Equipment: &proto.EquipmentSpec{Items: gear},
	}
	request := &proto.ComputeStatsRequest{
		Raid:         &proto.Raid{Parties: []*proto.Party{{Players: []*proto.Player{player}}}},
		SkipRotation: true,
	}
	// These suffixes only change damage and healing, so the gear delta
	// includes the full item stats without derived player stats.
	for _, id := range []int32{13053, 13054} { // of Magic, of Healing
		i := slices.IndexFunc(db.GetRandomSuffixes(), func(suffix *RandomSuffix) bool { return suffix.GetId() == id })
		if i < 0 || !slices.Contains(ring.GetRandomSuffixOptions(), id) {
			t.Fatalf("Runed Ring is missing suffix %d", id)
		}
		suffix := db.GetRandomSuffixes()[i]
		t.Run(suffix.GetName(), func(t *testing.T) {
			gear[slot] = &proto.ItemSpec{Id: ringID, RandomSuffix: suffix.GetId()}
			stats := core.ComputeStats(request).GetRaidStats().GetParties()[0].GetPlayers()[0]
			want := stats.GetGearStats().GetStats()
			for i, base := range stats.GetBaseStats().GetStats() {
				want[i] -= base
			}
			got := StatsForItem(ring, suffix)
			if !slices.Equal(got.Stats, want) {
				t.Errorf("candidate stats = %v, ComputeStats gear delta = %v", got.Stats, want)
			}
		})
	}
}
