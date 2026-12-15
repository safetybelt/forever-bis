package search

import (
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/prune"
)

func TestEffectScreenWeaponFloors(t *testing.T) {
	staff := fixtureWeapon(t, 101, "TwoHand", "Staff")
	sword := fixtureWeapon(t, 102, "OneHand", "Sword")
	off := fixtureWeapon(t, 103, "OffHand", "OffHand")
	all := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{adapter.MainHand: {staff, sword}, adapter.OffHand: {off}}}
	e := fixtureEngine(t, all, func(g loadout) float64 { return float64(g[adapter.MainHand].ID + g[adapter.OffHand].ID) })
	var start loadout
	start[adapter.MainHand] = piece{ItemKey: staff.Key()}
	e.base.Player.Equipment = start.equipment()
	for _, c := range []struct {
		slot  adapter.ItemSlot
		item  *pool.Item
		floor float64
	}{
		{adapter.MainHand, staff, 0}, {adapter.MainHand, sword, 103}, {adapter.OffHand, off, 102},
	} {
		rows, err := e.effectScreen(e.base, all, e.weights, prune.DPS, c.slot, []*pool.Item{c.item}, .5)
		if err != nil || len(rows) != 1 {
			t.Fatalf("screen %d: %v, %v", c.item.Key().ID, rows, err)
		}
		if r := rows[0]; r.Floor.Mean != c.floor || r.Value.Mean != c.floor+float64(c.item.Key().ID) || r.FloorGear.GetItems()[c.slot].GetId() != 0 {
			t.Fatalf("bad paired comparison %+v", r)
		}
	}
}

func TestWeaponScreenKeepsSetAndPassedEffects(t *testing.T) {
	sl := adapter.MainHand
	var items []*pool.Item
	for id := int32(201); id < 205; id++ {
		items = append(items, fixtureWeapon(t, id, "OneHand", "Sword"))
	}
	items[1].UnsimulatedEffect = true
	items[2].Gear.SetId = 25
	items[3].UnsimulatedEffect = true
	selected := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{sl: items}, EffectPass: map[adapter.ItemSlot]map[int32]bool{sl: {204: true}}}
	e := fixtureEngine(t, selected, func(g loadout) float64 { return 1000 - float64(g[sl].ID) })
	e.policy = &config.SearchPolicy{Search: config.Search{WeaponsPerHand: 1, ScreenErrorPct: 1}}
	if err := e.prepareScreens(loadout{}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.hands[sl], []*pool.Item{items[0], items[2], items[3]}) {
		t.Fatalf("unexpected weapon shortlist %v", e.hands[sl])
	}
}
