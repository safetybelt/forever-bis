package search

import (
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/pool"
	"google.golang.org/protobuf/encoding/protojson"
)

// The pin's optimizer chooses +7 stamina over +3 with stamina weights.
// Cached DPS measurements then exercise both possible simulation outcomes.
func TestFinalistKeepsHigherSimulatedEnchant(t *testing.T) {
	base := new(adapter.Settings)
	if err := protojson.Unmarshal([]byte(`{"player":{"class":"ClassMage","race":"RaceGnome","mage":{"options":{"classOptions":{}}}},"encounter":{"duration":20,"targets":[{"level":63}]}}`), base); err != nil {
		t.Fatal(err)
	}
	db := adapter.LoadItemDatabase()
	var wrist *adapter.GearItem
	var enchants []*adapter.Enchant
	for _, item := range db.Items {
		if item.GetType().String() == "ItemTypeWrist" && item.GetId() > 0 && len(item.GetRandomSuffixOptions()) == 0 {
			wrist = item
			break
		}
	}
	for _, ench := range db.Enchants {
		if (ench.EffectId == 66 || ench.EffectId == 929) && adapter.EnchantApplies(ench, wrist) {
			enchants = append(enchants, ench)
		}
	}
	if wrist == nil || len(enchants) < 2 {
		t.Fatal("missing pinned wrist/enchant fixtures")
	}
	item := &pool.Item{Gear: wrist}
	var slotOption adapter.SlotEnchants
	if err := protojson.Unmarshal([]byte(`{"slot":"ItemSlotWrist"}`), &slotOption); err != nil {
		t.Fatal(err)
	}
	slot := slotOption.Slot
	index := indexPool(pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: {item}}, Enchants: map[adapter.ItemSlot][]*adapter.Enchant{slot: enchants}})
	var searched loadout
	searched[slot] = piece{item.Key(), 66}
	optimized := searched
	optimized[slot].enchant = 929
	weights := adapter.GearWeights{Stats: make([]float64, len(enchants[0].GetStats()))}
	// Drive the solver using the positive stat in these stamina-only rows.
	for _, e := range enchants {
		for i, x := range e.GetStats() {
			if x > 0 {
				weights.Stats[i] = 1
			}
		}
	}
	for _, tc := range []struct {
		score float64
		want  loadout
	}{{90, searched}, {100, searched}, {110, optimized}} {
		e := engine{all: &index, base: base, weights: weights, measured: map[loadout]measurement{
			searched: {metrics: Metrics{DPS: adapter.Estimate{Mean: 100}}}, optimized: {metrics: Metrics{DPS: adapter.Estimate{Mean: tc.score}}}}}
		row, err := e.optimize(searched, &slot)
		if err != nil || row.gear != tc.want {
			t.Fatalf("optimizer DPS %g: got enchant %d error %v, want %d", tc.score, row.gear[slot].enchant, err, tc.want[slot].enchant)
		}
	}
}
