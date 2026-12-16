package search

import (
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/prune"
	"github.com/safetybelt/forever-bis/rank"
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
		rows, err := e.effectScreen(e.base, all, e.weights, prune.DPS, c.slot, []*pool.Item{c.item}, config.Pruning{EffectScreenErrorPct: .5})
		if err != nil || len(rows) != 1 {
			t.Fatalf("screen %d: %v, %v", c.item.Key().ID, rows, err)
		}
		if r := rows[0]; r.Floor.Mean != c.floor || r.Value.Mean != c.floor+float64(c.item.Key().ID) || r.FloorGear.GetItems()[c.slot].GetId() != 0 {
			t.Fatalf("bad paired comparison %+v", r)
		}
	}
}

func TestEffectScreenRecordsLoneWeaponInMainHand(t *testing.T) {
	main := fixtureWeapon(t, 101, "OneHand", "Sword")
	partner := fixtureWeapon(t, 102, "OneHand", "Axe")
	partners := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{adapter.MainHand: {main, partner}, adapter.OffHand: {partner}}}
	e := fixtureEngine(t, partners, func(g loadout) float64 {
		return float64(g[adapter.MainHand].ID*2 + g[adapter.OffHand].ID)
	})
	var start loadout
	start[adapter.OffHand] = piece{ItemKey: partner.Key(), enchant: 42}
	e.base.Player.Equipment = start.equipment()
	rows, err := e.effectScreen(e.base, partners, e.weights, prune.DPS, adapter.MainHand, []*pool.Item{main}, config.Pruning{EffectScreenErrorPct: .5})
	if err != nil || len(rows) != 1 {
		t.Fatalf("screen: %v, %v", rows, err)
	}
	var want loadout
	want[adapter.MainHand] = start[adapter.OffHand]
	if fromProto(rows[0].FloorGear) != want || rows[0].Floor.Mean != 204 {
		t.Fatalf("unexpected floor %+v", rows[0])
	}
}

type confirmFixture struct {
	t     *testing.T
	calls map[int32]int
}

func (f *confirmFixture) bulk(_ rank.Bulk, gears []*adapter.EquipmentSpec) ([]rank.Result, error) {
	means := []float64{100, 110, 101, 101, 100, 99, 104}
	var rows []rank.Result
	for i, g := range gears {
		id := fromProto(g)[0].ID
		rows = append(rows, rank.Result{Index: i, Metrics: adapter.RankMetrics{DPS: adapter.Estimate{Mean: means[id], Error95: 1}}})
	}
	return rows, nil
}

func (f *confirmFixture) loadout(id string, settings *adapter.Settings, cfg config.Ranking) (adapter.DPSMeasurement, error) {
	f.t.Helper()
	if id != "shared" || cfg.MaxIterations != 3 || cfg.TargetErrorPct != 0 {
		f.t.Fatalf("confirmation request %s %+v", id, cfg)
	}
	key := fromProto(settings.Player.Equipment)[0].ID
	f.calls[key]++
	values := map[int32][]float64{0: {80, 100, 120}, 2: {85, 105, 125}, 3: {80, 103, 119}}[key]
	m := adapter.DPSMeasurement{Iterations: values}
	// TPS rises by five while TMI falls by five on the same seeds.
	if key == 0 {
		m.TPSIterations, m.TMIIterations = values, values
	} else {
		m.TPSIterations, m.TMIIterations = []float64{85, 105, 125}, []float64{75, 95, 115}
	}
	return m, nil
}

func TestEffectConfirmationBeforeCap(t *testing.T) {
	var items []*pool.Item
	for id := int32(1); id <= 6; id++ {
		items = append(items, &pool.Item{Gear: &adapter.GearItem{Id: id}, UnsimulatedEffect: true})
	}
	items[0].Stats.Stats = []float64{1}
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{0: items}}
	e := fixtureEngine(t, full, nil)
	e.weights.Stats = []float64{1}
	f := &confirmFixture{t: t, calls: map[int32]int{}}
	e.id, e.sims = "shared", f
	cfg := config.Pruning{ItemsPerSlot: 1, SuffixesPerItem: 1, EffectItemsPerSlot: 1, EffectScreenErrorPct: .5, EffectConfirmIterations: 3}
	kept, report, err := prune.Select("fixture", e.base, full, nil, e.weights, prune.DPS, cfg, e.effectScreen)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 3 || f.calls[0] != 1 || f.calls[2] != 1 || f.calls[3] != 1 {
		t.Fatalf("unexpected confirmation calls: %v", f.calls)
	}
	// The precise five-point gain beats the clear four-point bulk gain.
	if !slices.Equal(kept.BySlot[0], []*pool.Item{items[0], items[1]}) {
		t.Fatalf("kept %+v", kept.BySlot[0])
	}
	if counts := report.Counts[0]["effect"]; counts.Confirmed != 2 || counts.Passed != 1 {
		t.Fatal(counts)
	}
}

func TestTankEffectConfirmationUsesObjectiveSamples(t *testing.T) {
	e := fixtureEngine(t, pool.Pool{}, nil)
	e.id, e.sims = "shared", &confirmFixture{t: t, calls: map[int32]int{}}
	var gear loadout
	gear[0].ID = 2
	for _, metric := range []prune.Metric{prune.TPS, prune.TMI} {
		gain, err := e.confirmEffect(gear, loadout{}, metric, 3, confirmFloors{samples: map[loadout][]float64{}})
		if err != nil || gain.Mean != 5 || gain.Error95 != 0 || gain.Samples != 3 {
			t.Fatalf("%s gain %+v: %v", metric, gain, err)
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
