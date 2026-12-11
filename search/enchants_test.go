package search

import (
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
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
	var wrists []*adapter.GearItem
	var enchants []*adapter.Enchant
	for _, item := range db.Items {
		if item.GetType().String() == "ItemTypeWrist" && item.GetId() > 0 && len(item.GetRandomSuffixOptions()) == 0 {
			wrists = append(wrists, item)
			if len(wrists) == 2 {
				break
			}
		}
	}
	if len(wrists) != 2 {
		t.Fatal("missing pinned wrist items")
	}
	wrist := wrists[0]
	for _, ench := range db.Enchants {
		if (ench.EffectId == 66 || ench.EffectId == 929) && adapter.EnchantApplies(ench, wrist) {
			enchants = append(enchants, ench)
		}
	}
	if len(enchants) < 2 {
		t.Fatal("missing pinned wrist/enchant fixtures")
	}
	item := &pool.Item{Gear: wrist}
	replacement := &pool.Item{Gear: wrists[1]}
	var slotOption adapter.SlotEnchants
	if err := protojson.Unmarshal([]byte(`{"slot":"ItemSlotWrist"}`), &slotOption); err != nil {
		t.Fatal(err)
	}
	slot := slotOption.Slot
	index := indexPool(pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: {item, replacement}}, Enchants: map[adapter.ItemSlot][]*adapter.Enchant{slot: enchants}})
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
	t.Run("fast alternatives retain the better enchant and exclude the winner", func(t *testing.T) {
		e := engine{policy: &config.SearchPolicy{}, selected: index.Pool, all: &index, base: base, weights: weights, measured: map[loadout]measurement{}}
		for _, gear := range []*pool.Item{item, replacement} {
			for _, enchant := range []int32{66, 929} {
				g := searched
				g[slot] = piece{gear.Key(), enchant}
				dps := 90.0
				if enchant == 66 {
					dps = 100
				}
				e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: dps}}}
			}
		}
		rows, err := e.alternatives(searched)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.gear[row.slot].ItemKey == searched[row.slot].ItemKey {
				t.Errorf("winner returned as its own alternative: %+v", row)
			}
		}
		if len(rows) != 1 || rows[0].gear[slot] != (piece{replacement.Key(), 66}) || rows[0].score != 100 {
			t.Fatalf("expected one 100 DPS replacement with retained enchant 66, got %+v", rows)
		}
	})
}

func TestReplacementKeepsItsBestProcEnchant(t *testing.T) {
	db := adapter.LoadItemDatabase()
	items := make([]*pool.Item, 0, 2)
	for _, id := range []int32{871, 22384} {
		for _, row := range db.Items {
			if row.Id == id {
				items = append(items, &pool.Item{Gear: row})
				break
			}
		}
	}
	var enchants []*adapter.Enchant
	for _, row := range db.Enchants {
		if row.EffectId == 1900 || row.EffectId == 2563 {
			enchants = append(enchants, row)
		}
	}
	slot := adapter.MainHand
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: items}, Enchants: map[adapter.ItemSlot][]*adapter.Enchant{slot: enchants}}, nil)
	var winner loadout
	winner[slot] = piece{ItemKey: items[0].Key(), enchant: 2563}
	for i, item := range items {
		for _, id := range []int32{0, 2563, 1900} {
			g := winner
			g[slot] = piece{item.Key(), id}
			dps := 90.0
			if g == winner {
				dps = 100
			}
			if i == 1 && id == 1900 {
				dps = 110
			}
			e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: dps}}}
		}
	}
	swaps, err := e.alternatives(winner)
	if err != nil || len(swaps) != 1 || swaps[0].score != 110 || swaps[0].gear[slot].enchant != 1900 {
		t.Fatalf("expected one 110 DPS Crusader replacement: %+v, %v", swaps, err)
	}
	g, _, err := e.refine([]contender{{winner, 100}})
	if err != nil || g != swaps[0].gear {
		t.Fatalf("refinement missed the replacement's proc upgrade: %v, %v", g, err)
	}
	e.policy = &config.SearchPolicy{}
	fast, err := e.alternatives(winner)
	if err != nil || len(fast) != 1 || fast[0] != swaps[0] {
		t.Fatalf("fast alternatives missed the proc upgrade: %+v, %v", fast, err)
	}
}

type raceEnchantSim struct{ liveSimulations }

func (raceEnchantSim) loadout(_ string, settings *adapter.Settings, _ config.Ranking) (adapter.DPSMeasurement, error) {
	dps := 100.0
	if fromProto(settings.Player.Equipment)[adapter.MainHand].enchant == 2563 {
		dps = 110
	}
	return adapter.DPSMeasurement{RankMetrics: adapter.RankMetrics{DPS: adapter.Estimate{Mean: dps, Samples: 2}}, Iterations: []float64{dps - 5, dps + 5}}, nil
}

func TestRaceComparisonReoptimizesDefaultBeforeChallenger(t *testing.T) {
	slot := adapter.MainHand
	item := &pool.Item{Gear: &adapter.GearItem{}}
	if err := protojson.Unmarshal([]byte(`{"id":22384,"type":"ItemTypeWeapon"}`), item.Gear); err != nil {
		t.Fatal(err)
	}
	var enchants []*adapter.Enchant
	for _, row := range adapter.LoadItemDatabase().Enchants {
		if row.EffectId == 2563 && adapter.EnchantApplies(row, item.Gear) {
			enchants = append(enchants, row)
			item.Stats.Stats = row.GetStats()
		}
	}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: {item}}, Enchants: map[adapter.ItemSlot][]*adapter.Enchant{slot: enchants}}, nil)
	e.id, e.sims = "warrior/fury", raceEnchantSim{}
	run := buildRun{engine: *e}
	run.best[slot] = piece{ItemKey: item.Key()}
	if _, err := run.measure(run.best); err != nil {
		t.Fatal(err)
	}
	run.report.Best = run.set(run.best)
	orc := run.base.Player.Race
	troll, _ := adapter.ParseRace("RaceTroll")
	races, best, _, err := run.compareRaces(config.Scenario{DefaultRace: orc, EligibleRaces: []adapter.Race{troll, orc}}, config.Pruning{StatWeightIterations: 12})
	if err != nil || len(races) != 2 || best != orc {
		t.Fatalf("equally optimized races: best %s, %v, %v", best, races, err)
	}
	for _, r := range races {
		if r.Gear.Metrics.DPS.Mean != 110 || r.Change.DPSPct != 0 || r.Change.ErrorPct != 0 || !r.Change.Tie {
			t.Errorf("%s: unequal baseline or self-comparison: %+v", r.Race, r)
		}
	}
}
