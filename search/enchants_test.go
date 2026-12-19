package search

import (
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/rank"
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
	for _, enchant := range enchants {
		got := index.entry(slot, piece{item.Key(), enchant.GetEffectId()})
		if got.EnchantName == "" || got.EnchantName != enchant.GetName() {
			t.Fatalf("enchant %d: got %q, want %q", got.Enchant, got.EnchantName, enchant.GetName())
		}
	}
	var searched loadout
	searched[slot] = piece{item.Key(), 66}
	optimized := searched
	optimized[slot].enchant = 929
	weights := adapter.GearWeights{Stats: make([]float64, len(adapter.StatsForEnchant(enchants[0]).Stats))}
	// Drive the solver using the positive stat in these stamina-only rows.
	for _, e := range enchants {
		for i, x := range adapter.StatsForEnchant(e).Stats {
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
		row, err := e.optimize(searched, []adapter.ItemSlot{slot})
		if err != nil || row.gear != tc.want {
			t.Fatalf("optimizer DPS %g: got enchant %d error %v, want %d", tc.score, row.gear[slot].enchant, err, tc.want[slot].enchant)
		}
	}
	t.Run("fast alternatives retain the better enchant and exclude the winner", func(t *testing.T) {
		e := engine{selection: config.Alternatives{Top: 2, PerSource: 1}, policy: &config.SearchPolicy{}, selected: index.Pool, all: &index, base: base, weights: weights, measured: map[loadout]measurement{}}
		e.sims = &weaponRanking{score: func(g loadout) float64 { return e.measured[g].metrics.DPS.Mean }}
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
		rows, err := e.alternatives(searched, nil)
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
		// The refinement screen can select a different variant on a close
		// bulk score. Its high-precision measurement is the published row.
		confirmed := rows[0].gear
		confirmed[slot].enchant = 929
		sim := &weaponRanking{score: func(g loadout) float64 { return e.measured[g].metrics.DPS.Mean }}
		e.sims = sim
		rows, err = e.alternatives(searched, map[adapter.ItemSlot]loadout{slot: confirmed})
		if err != nil || len(rows) != 1 || rows[0].gear != confirmed || rows[0].score != 90 || len(sim.batches) != 0 {
			t.Fatalf("already measured slot leader was screened again: %+v, %v", rows, err)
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
	swaps, err := e.alternatives(winner, nil)
	if err != nil || len(swaps) != 1 || swaps[0].score != 110 || swaps[0].gear[slot].enchant != 1900 {
		t.Fatalf("expected one 110 DPS Crusader replacement: %+v, %v", swaps, err)
	}
	g, _, err := e.refine([]contender{{winner, 100}})
	if err != nil || g != swaps[0].gear {
		t.Fatalf("refinement missed the replacement's proc upgrade: %v, %v", g, err)
	}
	e.policy = &config.SearchPolicy{}
	e.sims = &weaponRanking{score: func(g loadout) float64 { return e.measured[g].metrics.DPS.Mean }}
	fast, err := e.alternatives(winner, nil)
	if err != nil || len(fast) != 1 || fast[0] != swaps[0] {
		t.Fatalf("fast alternatives missed the proc upgrade: %+v, %v", fast, err)
	}
	// The beam kept only stat enchants. Refinement must still screen the proc.
	e.variants = map[adapter.ItemSlot]map[int32][]int32{slot: {871: {2563}, 22384: {2563}}}
	final, _, err := e.fastRefine(winner)
	if err != nil || final != swaps[0].gear {
		t.Fatalf("fast refinement missed the replacement's proc upgrade: %v, %v", final, err)
	}
}

type alternativeSim struct {
	weaponRanking
	measured  []loadout
	finalists []int32
}

func (s *alternativeSim) bulk(r rank.Bulk, gear []*adapter.EquipmentSpec) ([]rank.Result, error) {
	s.finalists = append(s.finalists, r.Config.Finalists)
	return s.weaponRanking.bulk(r, gear)
}

func (s *alternativeSim) loadout(_ string, settings *adapter.Settings, _ config.Ranking) (adapter.DPSMeasurement, error) {
	g := fromProto(settings.Player.Equipment)
	s.measured = append(s.measured, g)
	return adapter.DPSMeasurement{RankMetrics: adapter.RankMetrics{DPS: adapter.Estimate{Mean: s.score(g), Samples: 100}}}, nil
}

func TestFastAlternativesMeasureOneVariantPerItemSuffix(t *testing.T) {
	slot := adapter.MainHand
	staff := &adapter.GearItem{Id: 15278}
	items := []*pool.Item{{Gear: &adapter.GearItem{Id: 871}}, {Gear: staff, SuffixID: 12907}, {Gear: staff, SuffixID: 12918}}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: items}}, nil)
	e.policy = &config.SearchPolicy{Search: config.Search{RefineRounds: 1}}
	for _, en := range adapter.LoadItemDatabase().Enchants {
		if en.EffectId == 1900 || en.EffectId == 2563 || en.EffectId == 1899 {
			for _, item := range items[:2] {
				e.all.enchants[slot][item.Gear.Id] = append(e.all.enchants[slot][item.Gear.Id], en)
			}
		}
	}
	var winner loadout
	winner[slot] = piece{items[0].Key(), 2563}
	sim := &alternativeSim{weaponRanking: weaponRanking{score: func(g loadout) float64 {
		if g == winner {
			return 120
		}
		if (g[slot].SuffixID == 12907 && g[slot].enchant == 1900) || (g[slot].SuffixID == 12918 && g[slot].enchant == 2563) {
			return 100
		}
		return 90
	}}}
	e.sims = sim
	e.measured[winner] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: 120}}}
	final, rows, err := e.refine([]contender{{winner, 120}})
	if err != nil || final != winner || len(rows) != 2 || len(sim.measured) != 2 {
		t.Fatalf("published %d rows with %d high-precision calls, error %v", len(rows), len(sim.measured), err)
	}
	// Refinement screens both suffixes and both enchant choices together.
	var slotScreens int
	for i, batch := range sim.batches {
		hasReplacement := slices.ContainsFunc(batch, func(g loadout) bool { return g[slot].ItemKey != winner[slot].ItemKey })
		if !slices.Contains(batch, winner) && slices.ContainsFunc(batch, func(g loadout) bool { return g[slot].enchant == 1899 }) {
			t.Fatal("group screen included a dominated proc option")
		}
		if hasReplacement && slices.Contains(batch, winner) && sim.finalists[i] != 1 {
			t.Fatalf("requested %d bulk finalists for replacements, want one", sim.finalists[i])
		}
		if !slices.Contains(batch, winner) || len(batch) < 5 {
			continue
		}
		slotScreens++
		for _, item := range items[1:] {
			for _, enchant := range []int32{1900, 2563} {
				g := winner
				g[slot] = piece{item.Key(), enchant}
				if !slices.Contains(batch, g) {
					t.Fatalf("slot screen missed %+v", g[slot])
				}
			}
		}
	}
	if slotScreens != 1 {
		t.Fatalf("got %d joint slot screens, want one", slotScreens)
	}
	want := map[piece]bool{{items[1].Key(), 1900}: true, {items[2].Key(), 2563}: true}
	for _, row := range rows {
		if !want[row.gear[slot]] || row.score != 100 {
			t.Errorf("unexpected alternative %+v", row)
		}
		delete(want, row.gear[slot])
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
			item.Stats.Stats = adapter.StatsForEnchant(row).Stats
		}
	}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: {item}}, Enchants: map[adapter.ItemSlot][]*adapter.Enchant{slot: enchants}}, nil)
	e.id, e.sims = "warrior/fury", raceEnchantSim{}
	run := buildRun{engine: *e}
	run.best[slot] = piece{ItemKey: item.Key()}
	if _, err := run.measure(run.best); err != nil {
		t.Fatal(err)
	}
	var err error
	run.report.Best, err = run.set(run.best)
	if err != nil {
		t.Fatal(err)
	}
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
