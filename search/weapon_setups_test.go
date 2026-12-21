package search

import (
	"bytes"
	"fmt"
	"log"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"google.golang.org/protobuf/encoding/protojson"
)

func fixtureWeapon(t *testing.T, id int32, hand, kind string) *pool.Item {
	t.Helper()
	it := &pool.Item{Gear: &adapter.GearItem{}, DisplayName: fmt.Sprintf("Weapon %d", id)}
	data := fmt.Sprintf(`{"id":%d,"type":"ItemTypeWeapon","handType":"HandType%s","weaponType":"WeaponType%s"}`, id, hand, kind)
	if err := protojson.Unmarshal([]byte(data), it.Gear); err != nil {
		t.Fatal(err)
	}
	// These fixtures plant distinct weapon effects in the synthetic scorer.
	// Give each a distinct record even when the hand and weapon types match.
	it.Gear.Icon = fmt.Sprintf("weapon-%d", id)
	return it
}

func TestWeaponSetups(t *testing.T) {
	tree, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	capabilities, err := tree.EquipmentRules()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, spec, class, kind string
		staffWins               bool
	}{
		{"caster pair", "mage", "Mage", "OffHand", false},
		{"caster staff", "mage", "Mage", "OffHand", true},
		{"dual wield", "dps_warrior", "Warrior", "Dagger", false},
		{"without dual wield", "enhancement_shaman", "Shaman", "Shield", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := &adapter.Settings{}
			if err := protojson.Unmarshal([]byte(fmt.Sprintf(`{"player":{"class":"Class%s"}}`, tc.class)), settings); err != nil {
				t.Fatal(err)
			}
			rules, err := capabilities.ForSpec(tc.spec, settings)
			if err != nil {
				t.Fatal(err)
			}
			staff := fixtureWeapon(t, 647, "TwoHand", "Staff")
			dagger := fixtureWeapon(t, 22384, "MainHand", "Dagger")
			off := fixtureWeapon(t, 19366, "OffHand", tc.kind)
			hands := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{}}
			for _, it := range []*pool.Item{staff, off, dagger} {
				for _, s := range rules.Slots(it.Gear) {
					hands.BySlot[s] = append(hands.BySlot[s], it)
				}
			}
			oneHand := fixtureWeapon(t, 871, "OneHand", "Dagger")
			if got := slices.Contains(rules.Slots(oneHand.Gear), adapter.OffHand); got != (tc.spec == "dps_warrior") {
				t.Fatalf("dual wield = %t", got)
			}
			var two, pair, solo loadout
			two[adapter.MainHand] = piece{ItemKey: staff.Key()}
			solo[adapter.MainHand] = piece{ItemKey: dagger.Key()}
			pair = solo
			pair[adapter.OffHand] = piece{ItemKey: off.Key()}
			want := pair
			if tc.staffWins {
				want = two
			}
			score := func(g loadout) float64 {
				switch g {
				case want:
					return 120
				case pair, two:
					return 108
				case solo:
					return 95
				}
				return 80
			}
			for _, start := range []loadout{two, solo} {
				e := fixtureEngine(t, hands, score)
				e.policy = &config.SearchPolicy{Search: config.Search{WeaponsPerHand: 1, ScreenErrorPct: 1, RefineRounds: 2}, Local: config.LocalSearch{Seeds: 1, Rounds: 2, SetCombos: 1}}
				for _, m := range []piece{{}, two[adapter.MainHand], solo[adapter.MainHand]} {
					for _, o := range []piece{{}, pair[adapter.OffHand]} {
						var g loadout
						g[adapter.MainHand], g[adapter.OffHand] = m, o
						e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: score(g), Samples: 100}}}
					}
				}
				if err := e.prepareScreens(start); err != nil {
					t.Fatal(err)
				}
				if len(e.hands[adapter.MainHand]) != 2 || len(e.hands[adapter.OffHand]) != 1 {
					t.Fatalf("missing weapon group: %v", e.hands)
				}
				for _, batch := range e.sims.(*weaponRanking).batches {
					for _, g := range batch {
						if g != two && g != pair {
							t.Fatalf("weapon screened without partner: %v", g)
						}
					}
				}
				beam, err := e.search(start, nil)
				if err != nil || beam[0].gear != want {
					t.Fatalf("gear search from %v: %v, %v", start, beam, err)
				}
				local, err := e.localSearch(start, pool.Pool{}, nil)
				if err != nil || local[0].gear != want {
					t.Fatalf("descent from %v: %v, %v", start, local, err)
				}
				final, swaps, err := e.refine([]contender{{start, score(start)}})
				if err != nil || final != want {
					t.Fatalf("local optimum from %v: %v, %v", start, final, err)
				}
				report, err := e.report("fixture", final, nil, swaps, true)
				if err != nil {
					t.Fatal(err)
				}
				for _, slot := range []adapter.ItemSlot{adapter.MainHand, adapter.OffHand} {
					rows := report.Alternatives[slot.String()]
					if tc.staffWins {
						if len(rows) != 1 || rows[0].Item.ID != pair[slot].ID || rows[0].PairedWith == nil || rows[0].PairedWith.ID != pair[otherHand(slot)].ID || math.Abs(rows[0].Change.DPSPct+10) > 1e-10 {
							t.Fatalf("%s pair rows: %+v", slot, rows)
						}
					} else if slot == adapter.MainHand && (len(rows) != 1 || !rows[0].ReplacesOffHand || rows[0].Item.ID != staff.Gear.Id) {
						t.Fatalf("two-hander row: %+v", rows)
					}
				}
				if tc.staffWins {
					got := report.AlternativeSlots[adapter.OffHand.String()]
					if got.Candidates != 1 || got.FloorPct != difference(e.measured[solo].metrics, e.measured[two].metrics).DPSPct {
						t.Fatalf("off-hand floor: %+v", got)
					}
				}
			}
		})
	}
}

func TestWeaponScreenDistinctVariants(t *testing.T) {
	const slot = adapter.MainHand
	var items []*pool.Item
	for _, suffix := range []int32{1, 2, 3} {
		items = append(items, &pool.Item{Gear: &adapter.GearItem{Id: 100001}, SuffixID: suffix})
	}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: items}}, func(g loadout) float64 {
		score := 100 - 10*float64(g[slot].SuffixID)
		if g[slot].enchant == 1900 {
			score++
		}
		return score
	})
	e.all.enchants[slot][100001] = []*adapter.Enchant{{EffectId: 1900}, {EffectId: 2563}}
	e.policy = &config.SearchPolicy{Search: config.Search{WeaponsPerHand: 2, WeaponEffectEnchantsPerSlot: 1, ScreenErrorPct: 1}}
	if err := e.prepareScreens(loadout{}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.hands[slot], items[:2]) {
		t.Fatalf("distinct shortlist = %v", e.hands[slot])
	}
	for _, it := range items[:2] {
		variants := e.swaps(loadout{}, slot, it)
		if len(variants) != 1 || variants[0][slot].enchant != 1900 {
			t.Fatalf("variants = %v", variants)
		}
	}
}

// Neither half wins with its highest-weight partner. The full cross product
// must reach the same bulk call as the ordinary main-hand replacements.
func TestLocalOptimumCrossesShortlistedHands(t *testing.T) {
	const mh, oh = adapter.MainHand, adapter.OffHand
	staff := fixtureWeapon(t, 647, "TwoHand", "Staff")
	first, second := fixtureWeapon(t, 871, "MainHand", "Dagger"), fixtureWeapon(t, 22384, "MainHand", "Dagger")
	low, high := fixtureWeapon(t, 13351, "OffHand", "OffHand"), fixtureWeapon(t, 19366, "OffHand", "OffHand")
	second.Stats.Stats = []float64{10}
	high.Stats.Stats = []float64{20}
	var start, want loadout
	start[mh] = piece{ItemKey: staff.Key()}
	want[mh], want[oh] = piece{ItemKey: first.Key()}, piece{ItemKey: low.Key()}
	score := func(g loadout) float64 {
		switch g {
		case start:
			return 100
		case want:
			return 130
		}
		return 90
	}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{mh: {staff, first, second}, oh: {low, high}}}, score)
	e.policy = &config.SearchPolicy{Search: config.Search{WeaponsPerHand: 2, ScreenErrorPct: 1}}
	e.weights.Stats = []float64{1}
	e.all.enchants[oh][high.Gear.Id] = []*adapter.Enchant{{EffectId: 2563, UnitStats: &adapter.UnitStats{Stats: []float64{3}}}}
	if err := e.prepareScreens(start); err != nil {
		t.Fatal(err)
	}
	partner := e.setupSwaps(start, mh, first)
	if len(partner) != 1 || partner[0][oh] != (piece{high.Key(), 2563}) {
		t.Fatalf("expected highest weighted off hand and stat enchant, got %v", partner)
	}
	for _, g := range []loadout{start, want} {
		e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: score(g)}}}
	}
	next, err := e.descend(start)
	if err != nil || next != want {
		t.Fatalf("descent missed pair: %v, %v", next, err)
	}
	rows, err := e.screenSlot(start, mh)
	if err != nil || len(rows) != 1 || rows[0].gear != want {
		t.Fatalf("local-optimum screen missed pair: %v, %v", rows, err)
	}
}

func TestBestPairOwnWeaponProc(t *testing.T) {
	const mh, oh = adapter.MainHand, adapter.OffHand
	for _, hand := range []adapter.ItemSlot{mh, oh} {
		t.Run(hand.String(), func(t *testing.T) {
			staff := fixtureWeapon(t, 647, "TwoHand", "Staff")
			main := fixtureWeapon(t, 22384, "MainHand", "Dagger")
			off := fixtureWeapon(t, 19366, "OffHand", "OffHand")
			if hand == oh {
				off = fixtureWeapon(t, 871, "OneHand", "Dagger")
			}
			var winner, bare loadout
			winner[mh] = piece{ItemKey: staff.Key()}
			bare[mh], bare[oh] = piece{ItemKey: main.Key()}, piece{ItemKey: off.Key()}
			proc := bare
			proc[hand].enchant = 1900
			e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{mh: {staff, main}, oh: {off}}}, nil)
			e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1}}
			e.hands = e.selected.BySlot
			e.variants = map[adapter.ItemSlot]map[int32][]int32{}
			e.handEnchants = map[adapter.ItemSlot]map[pool.ItemKey]int32{mh: {main.Key(): 0}, oh: {off.Key(): 0}}
			e.all.enchants[hand][bare[hand].ID] = []*adapter.Enchant{{EffectId: 1900, ProcKind: 1}}
			solo := bare
			solo[oh] = piece{}
			scores := map[loadout]float64{winner: 100, bare: 90, proc: 99, solo: 60, {}: 10}
			wantFloor := -31.0 // 60 + (99 - 90), relative to 100 DPS.
			if hand == mh {
				solo[mh] = proc[mh]
				scores[solo] = 84
				wantFloor = -16
			}
			e.sims.(*weaponRanking).score = func(g loadout) float64 { return scores[g] }
			for g, dps := range scores {
				e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: dps, Samples: 100}}}
			}
			swaps, err := e.alternatives(winner, nil)
			if err != nil {
				t.Fatal(err)
			}
			if e.bestPair != proc {
				t.Errorf("best pair = %v, want %v", e.bestPair, proc)
			}
			report, err := e.report("fixture", winner, nil, swaps, true)
			if err != nil {
				t.Fatal(err)
			}
			for _, slot := range []adapter.ItemSlot{mh, oh} {
				rows := report.Alternatives[slot.String()]
				partner := proc[otherHand(slot)]
				if len(rows) != 1 || rows[0].Item.ID != proc[slot].ID || rows[0].Item.Enchant != proc[slot].enchant ||
					rows[0].PairedWith == nil || rows[0].PairedWith.ID != partner.ID || rows[0].PairedWith.Enchant != partner.enchant ||
					math.Abs(rows[0].Change.DPSPct+1) > 1e-10 {
					t.Errorf("%s rows = %+v, want proc pair at 1%% loss", slot, rows)
				}
			}
			if got := report.AlternativeSlots[oh.String()].FloorPct; math.Abs(got-wantFloor) > 1e-10 {
				t.Errorf("off-hand floor = %g%%, want %g%%", got, wantFloor)
			}
		})
	}
}

func TestPairPublishesBestMeasuredTwoHander(t *testing.T) {
	const mh, oh = adapter.MainHand, adapter.OffHand
	main := fixtureWeapon(t, 22384, "MainHand", "Dagger")
	off := fixtureWeapon(t, 19366, "OffHand", "OffHand")
	weaker := fixtureWeapon(t, 647, "TwoHand", "Staff")
	stronger := fixtureWeapon(t, 943, "TwoHand", "Staff")
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{
		mh: {weaker, fixtureWeapon(t, 871, "MainHand", "Dagger"), stronger, fixtureWeapon(t, 18832, "MainHand", "Dagger"), main},
		oh: {off},
	}}
	var winner loadout
	winner[mh], winner[oh] = piece{ItemKey: main.Key()}, piece{ItemKey: off.Key()}
	solo, emptyMain := winner, winner
	solo[oh], emptyMain[mh] = piece{}, piece{}
	scores := map[loadout]float64{winner: 100, solo: 40, emptyMain: 85}
	for _, item := range full.BySlot[mh] {
		item.Sources = []adapter.ItemSource{{Category: "raid"}}
		g := winner
		g[mh] = piece{ItemKey: item.Key()}
		if adapter.IsTwoHanded(item.Gear) {
			g[oh] = piece{}
			scores[g] = 75
		} else if g != winner {
			scores[g] = 95
		}
	}
	var best loadout
	best[mh] = piece{ItemKey: stronger.Key()}
	scores[best] = 80
	e := fixtureEngine(t, full, func(g loadout) float64 {
		if g == best {
			return 70 // Screen runner-up, high-precision winner.
		}
		return scores[g]
	})
	e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1}}
	e.selection = config.Alternatives{Top: 1, PerSource: 1, ScreenMargin: 1}
	for g, dps := range scores {
		e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: dps, Samples: 100}}}
	}
	swaps, err := e.alternatives(winner, nil)
	if err != nil {
		t.Fatal(err)
	}
	report, err := e.report("fixture", winner, nil, swaps, true)
	if err != nil {
		t.Fatal(err)
	}
	rows := report.Alternatives[mh.String()]
	if len(rows) != 2 || rows[0].Metrics.DPS.Mean != 95 || rows[1].Item.ID != best[mh].ID ||
		!rows[1].ReplacesOffHand || math.Abs(rows[1].Change.DPSPct+20) > 1e-10 {
		t.Fatalf("main-hand rows = %+v, want leading one-hander and best two-hander at 20%% loss", rows)
	}
}

func TestMeasuredProcPairSetsBothTablesAndFloor(t *testing.T) {
	const mh, oh = adapter.MainHand, adapter.OffHand
	staff := fixtureWeapon(t, 647, "TwoHand", "Staff")
	first := fixtureWeapon(t, 871, "MainHand", "Dagger")
	second := fixtureWeapon(t, 22384, "MainHand", "Dagger")
	tome := fixtureWeapon(t, 19366, "OffHand", "OffHand")
	book := fixtureWeapon(t, 13351, "OffHand", "OffHand")
	var winner, screened, proc, best loadout
	winner[mh] = piece{ItemKey: staff.Key()}
	screened[mh], screened[oh] = piece{ItemKey: first.Key()}, piece{ItemKey: tome.Key()}
	proc = screened
	proc[mh] = piece{second.Key(), 1900}
	best = proc
	best[oh] = piece{ItemKey: book.Key()}
	score := func(g loadout) float64 {
		switch g {
		case winner:
			return 100
		case screened:
			return 90
		case proc:
			return 96
		case best:
			return 99
		}
		if g[oh].ID == 0 {
			if g[mh] == best[mh] {
				return 84
			}
			return 60
		}
		return 88
	}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{mh: {staff, first, second}, oh: {book, tome}}}, score)
	e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1}}
	e.hands = e.selected.BySlot
	e.variants = map[adapter.ItemSlot]map[int32][]int32{}
	e.handEnchants = map[adapter.ItemSlot]map[pool.ItemKey]int32{mh: {first.Key(): 0, second.Key(): 0}, oh: {tome.Key(): 0, book.Key(): 0}}
	e.all.enchants[mh][second.Key().ID] = []*adapter.Enchant{{EffectId: 1900, ProcKind: 1}}
	for _, m := range []piece{{}, winner[mh], screened[mh], {ItemKey: second.Key()}, proc[mh]} {
		for _, o := range []piece{{}, screened[oh], best[oh]} {
			var g loadout
			g[mh], g[oh] = m, o
			e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: score(g), Samples: 100}}}
		}
	}
	if got, err := e.bestOneHandPair(winner, nil); err != nil || got != screened {
		t.Fatalf("initial pair = %v, %v, want %v", got, err, screened)
	}
	swaps, err := e.alternatives(winner, nil)
	if err != nil {
		t.Fatal(err)
	}
	report, err := e.report("fixture", winner, nil, swaps, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, slot := range []adapter.ItemSlot{mh, oh} {
		rows := report.Alternatives[slot.String()]
		if len(rows) != 2 || rows[0].Item.ID != best[slot].ID || rows[0].Item.Enchant != best[slot].enchant || math.Abs(rows[0].Change.DPSPct+1) > 1e-10 {
			t.Errorf("%s: expected the measured 99 DPS pair first, got %+v", slot, rows)
		}
		for _, row := range rows {
			partner := best[otherHand(slot)]
			if row.PairedWith == nil || row.PairedWith.ID != partner.ID || row.PairedWith.Enchant != partner.enchant {
				t.Errorf("%s: wrong partner for %d: %+v", slot, row.Item.ID, row.PairedWith)
			}
		}
	}
	if floor := report.AlternativeSlots[oh.String()].FloorPct; math.Abs(floor+16) > 1e-10 {
		t.Errorf("off-hand floor = %g%%, want -16%% from proc main hand alone", floor)
	}
}

// Each improvement exposes the next one in the opposite table. The final
// round must produce a coherent report even when a single-slot loop would
// need more than two additional passes.
func TestMeasuredPairAtRoundLimit(t *testing.T) {
	const mh, oh = adapter.MainHand, adapter.OffHand
	staff := fixtureWeapon(t, 647, "TwoHand", "Staff")
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{mh: {staff}}}
	var mains, offs []piece
	for _, id := range []int32{871, 18832, 19346, 22384} {
		item := fixtureWeapon(t, id, "MainHand", "Dagger")
		full.BySlot[mh] = append(full.BySlot[mh], item)
		main := piece{ItemKey: item.Key()}
		if len(mains) > 0 {
			main.enchant = 1900
		}
		mains = append(mains, main)
	}
	for _, id := range []int32{13351, 19366, 19891, 22329} {
		item := fixtureWeapon(t, id, "OffHand", "OffHand")
		full.BySlot[oh] = append(full.BySlot[oh], item)
		offs = append(offs, piece{ItemKey: item.Key()})
	}
	var winner loadout
	winner[mh] = piece{ItemKey: staff.Key()}
	for _, fast := range []bool{false, true} {
		e := fixtureEngine(t, full, nil)
		e.hands = map[adapter.ItemSlot][]*pool.Item{mh: {full.BySlot[mh][1]}, oh: {full.BySlot[oh][0]}}
		e.measured[winner] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: 100}}}
		if fast {
			e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1}}
		}
		e.variants = map[adapter.ItemSlot]map[int32][]int32{}
		e.handEnchants = map[adapter.ItemSlot]map[pool.ItemKey]int32{mh: {}, oh: {}}
		for _, m := range mains {
			e.handEnchants[mh][m.ItemKey] = 0
			if m.enchant != 0 {
				e.all.enchants[mh][m.ID] = []*adapter.Enchant{{EffectId: m.enchant, ProcKind: 1}}
			}
			for _, o := range offs {
				e.handEnchants[oh][o.ItemKey] = 0
				var g loadout
				g[mh], g[oh] = m, o
				bare := g
				bare[mh].enchant = 0
				e.measured[bare] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: 70}}}
				e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: 75}}}
			}
		}
		var want loadout
		for i, hands := range [][2]int{{0, 0}, {1, 0}, {1, 1}, {2, 1}, {2, 2}, {3, 2}} {
			want[mh], want[oh] = mains[hands[0]], offs[hands[1]]
			e.measured[want] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: float64(90 + i)}}}
		}
		// Only the sixth step sees the strongest off hand with the last main hand.
		want[oh] = offs[3]
		delete(e.measured, want)
		sim := &alternativeSim{weaponRanking: weaponRanking{score: func(g loadout) float64 {
			if g == want {
				return 101
			}
			if v, ok := e.measured[g]; ok {
				return v.metrics.DPS.Mean
			}
			return 50
		}}}
		e.sims = sim
		var output bytes.Buffer
		oldLog := log.Writer()
		log.SetOutput(&output)
		t.Cleanup(func() { log.SetOutput(oldLog) })
		rows, err := e.alternatives(winner, nil)
		if err != nil {
			t.Fatal(err)
		}
		// Count distinct partners used to screen the off-hand pool. Each pass
		// ranks every off-hand candidate against one main hand. Each off-hand step follows a main-hand improvement.
		var partners []piece
		for _, batch := range sim.batches {
			if slices.EqualFunc(batch, offs, func(g loadout, off piece) bool {
				return g[mh] == batch[0][mh] && g[oh] == off
			}) && !slices.Contains(partners, batch[0][mh]) {
				partners = append(partners, batch[0][mh])
			}
		}
		if fast && !slices.Equal(partners, mains[1:]) {
			t.Fatalf("off-hand pool screened against %v, want three successive improved main hands %v", partners, mains[1:])
		}
		if strings.Contains(output.String(), "pair finalists compared") {
			t.Fatal("retired finalist-only ranking ran")
		}
		if e.passCounts[0].PairSteps != 7 || e.bestPair != want {
			t.Fatalf("best measured pair = %v, want %v", e.bestPair, want)
		}
		for _, hand := range []adapter.ItemSlot{mh, oh} {
			count := 0
			found := false
			for _, row := range rows {
				if row.slot != hand {
					continue
				}
				count++
				found = found || row.gear == want && row.score == 101
				if other := otherHand(hand); row.gear[other] != want[other] {
					t.Fatalf("stale %s partner for %v", hand, row.gear[hand])
				}
			}
			wantCount := len(mains)
			if hand == oh {
				wantCount = len(offs)
			}
			if !found || count != wantCount {
				t.Fatalf("%s: found best = %t, measured rows = %d", hand, found, count)
			}
		}
	}
}

func TestExhaustiveOneHandPairBatches(t *testing.T) {
	const mh, oh = adapter.MainHand, adapter.OffHand
	staff := fixtureWeapon(t, 647, "TwoHand", "Staff")
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{mh: {staff}}}
	// Cross both enchanted and bare main hands with every off-hand suffix.
	for suffix := int32(0); int(suffix*suffix) <= weaponPairBatchLimit; suffix++ {
		main := fixtureWeapon(t, 22384, "MainHand", "Dagger")
		off := fixtureWeapon(t, 19366, "OffHand", "OffHand")
		main.SuffixID, off.SuffixID = suffix, suffix
		full.BySlot[mh] = append(full.BySlot[mh], main)
		full.BySlot[oh] = append(full.BySlot[oh], off)
	}
	var start, want loadout
	start[mh] = piece{ItemKey: staff.Key()}
	mains, offs := full.BySlot[mh], full.BySlot[oh]
	want[mh] = piece{mains[len(mains)-1].Key(), 1900}
	want[oh] = piece{ItemKey: offs[len(offs)-1].Key()}
	score := func(g loadout) float64 {
		if g == want {
			return 120
		}
		return 100
	}
	e := fixtureEngine(t, full, score)
	e.all.enchants[mh][want[mh].ID] = []*adapter.Enchant{{EffectId: 1900}}
	bare := want
	bare[mh].enchant = 0
	for _, g := range []loadout{start, want, bare} {
		e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: score(g)}}}
	}
	check := func(t *testing.T, got loadout, err error) {
		t.Helper()
		if err != nil || got != want {
			t.Fatalf("ranked %v, %v, want %v", got, err, want)
		}
		ranker := e.sims.(*weaponRanking)
		for _, batch := range ranker.batches {
			if len(batch) > weaponPairBatchLimit {
				t.Fatalf("ranked %d loadouts in one call, limit %d", len(batch), weaponPairBatchLimit)
			}
		}
		ranker.batches = nil
	}
	t.Run("best pair", func(t *testing.T) {
		got, err := e.bestOneHandPair(start, nil)
		check(t, got, err)
	})
	t.Run("early batch", func(t *testing.T) {
		early := want
		early[mh].ItemKey, early[oh].ItemKey = mains[1].Key(), offs[0].Key()
		e.sims.(*weaponRanking).score = func(g loadout) float64 {
			if g == early {
				return 130
			}
			return score(g)
		}
		defer func() { e.sims.(*weaponRanking).score = score }()
		rows, err := e.rankWithOneHandPairs(start, nil, nil)
		if err != nil || len(rows) != 1 || rows[0].gear != early {
			t.Fatalf("early batch winner lost: %v, %v", rows, err)
		}
	})
	t.Run("widened shortlist", func(t *testing.T) {
		// Both eligible runners-up are in the first batch. The rejected leader
		// comes from the last batch and must stay excluded on the retry.
		first := want
		first[mh].ItemKey = mains[1].Key()
		first[oh].ItemKey = offs[0].Key()
		second := first
		second[oh].ItemKey = offs[1].Key()
		ranker := e.sims.(*weaponRanking)
		ranker.batches = nil
		ranker.score = func(g loadout) float64 {
			switch g {
			case want:
				return 140
			case first:
				return 130
			case second:
				return 125
			}
			return 100
		}
		defer func() { ranker.score = score }()
		rows, err := e.rankSwapBatches(2, map[loadout]bool{want: true}, e.oneHandPairs(start))
		if err != nil || len(rows) != 2 || rows[0].gear != first || rows[1].gear != second {
			t.Fatalf("widened pair ranking %v, %v", rows, err)
		}
		for _, batch := range ranker.batches {
			if len(batch) > weaponPairBatchLimit || slices.Contains(batch, want) {
				t.Fatal("oversized batch or retried rejected pair")
			}
		}
		ranker.batches = nil
	})
	t.Run("slot screen", func(t *testing.T) {
		rows, err := e.screenSlot(start, mh)
		if err != nil || len(rows) != 1 {
			t.Fatalf("screen returned %d rows, %v", len(rows), err)
		}
		check(t, rows[0].gear, nil)
	})
	t.Run("local descent", func(t *testing.T) {
		got, err := e.descend(start)
		check(t, got, err)
	})
}

func TestGearSearchWinsWithEmptyOffHand(t *testing.T) {
	const mh, oh = adapter.MainHand, adapter.OffHand
	main := fixtureWeapon(t, 871, "OneHand", "Dagger")
	off := fixtureWeapon(t, 19366, "OffHand", "OffHand")
	var start, solo loadout
	solo[mh] = piece{ItemKey: main.Key()}
	start = solo
	start[oh] = piece{ItemKey: off.Key()}
	score := func(g loadout) float64 {
		if g == solo {
			return 120
		}
		return 100
	}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{mh: {main}, oh: {off}}}, score)
	e.policy = &config.SearchPolicy{Search: config.Search{WeaponsPerHand: 1, ScreenErrorPct: 1}}
	for _, g := range []loadout{start, solo} {
		e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: score(g)}}}
	}
	rows, err := e.search(start, nil)
	if err != nil || len(rows) == 0 || rows[0].gear != solo {
		t.Fatalf("gear search winner = %v, %v, want main hand alone", rows, err)
	}
}

// Exercise screen membership, measured group slots and the restricted BiS
// annotation separately. Only the weaker staff is usable by Alliance.
func TestPairedFactionEligibility(t *testing.T) {
	const mh, oh = adapter.MainHand, adapter.OffHand
	staff := fixtureWeapon(t, 647, "TwoHand", "Staff")
	dagger := fixtureWeapon(t, 871, "MainHand", "Dagger")
	otherStaff := fixtureWeapon(t, 943, "TwoHand", "Staff")
	off := fixtureWeapon(t, 19366, "OffHand", "OffHand")
	staff.Restrictions = []pool.Restriction{{Kind: pool.FactionRestriction, Faction: adapter.Horde}}
	off.Restrictions = []pool.Restriction{{Kind: pool.FactionSourceRestriction, Faction: adapter.Horde}}
	var winner, pair, usable loadout
	winner[mh], usable[mh] = piece{ItemKey: staff.Key()}, piece{ItemKey: otherStaff.Key()}
	pair[mh], pair[oh] = piece{ItemKey: dagger.Key()}, piece{ItemKey: off.Key()}
	scores := map[loadout]float64{winner: 100, pair: 95, usable: 85}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{mh: {staff, dagger, otherStaff}, oh: {off}}}, func(g loadout) float64 { return scores[g] })
	e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1}}
	e.selection = config.Alternatives{Top: 1, PerSource: 1}
	for g, score := range scores {
		e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: score}}}
	}
	for _, g := range []loadout{{}, {mh: pair[mh]}} {
		e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: 50}}}
	}
	swaps, err := e.alternatives(winner, nil)
	if err != nil {
		t.Fatal(err)
	}
	report, err := e.report("fixture", winner, nil, swaps, true)
	if err != nil {
		t.Fatal(err)
	}
	rows := report.Alternatives[mh.String()]
	if len(rows) != 2 || rows[0].Item.ID != dagger.Key().ID || rows[1].Item.ID != otherStaff.Key().ID {
		t.Errorf("expected pair and Alliance staff, got %+v", rows)
	}
	if len(report.Restricted) != 1 || report.Restricted[0].Best == nil || report.Restricted[0].Best.Item.ID != otherStaff.Key().ID {
		t.Errorf("expected the unrestricted staff as best without, got %+v", report.Restricted)
	}
}

func TestBestPairWhenShortlistsShareUniqueWeapon(t *testing.T) {
	const mh, oh = adapter.MainHand, adapter.OffHand
	staff := fixtureWeapon(t, 647, "TwoHand", "Staff")
	unique := fixtureWeapon(t, 871, "OneHand", "Dagger")
	unique.Gear.Unique = true
	other := fixtureWeapon(t, 22384, "OneHand", "Dagger")
	var winner, pair loadout
	winner[mh] = piece{ItemKey: staff.Key()}
	pair[mh], pair[oh] = piece{ItemKey: unique.Key()}, piece{ItemKey: other.Key()}
	score := func(g loadout) float64 {
		switch {
		case g == winner:
			return 100
		case g[mh].ID != 0 && g[oh].ID != 0:
			return 95
		case g[mh] == pair[mh]:
			return 65
		default:
			return 40
		}
	}
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{mh: {staff, unique, other}, oh: {unique, other}}}
	for _, fast := range []bool{true, false} {
		e := fixtureEngine(t, full, score)
		if fast {
			e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1}}
		}
		e.hands = map[adapter.ItemSlot][]*pool.Item{mh: {unique}, oh: {unique}}
		e.sims = &alternativeSim{weaponRanking: weaponRanking{score: score}}
		if _, err := e.measure(winner); err != nil {
			t.Fatal(err)
		}
		opening, err := e.bestOneHandPair(winner, nil)
		if err != nil || opening != pair {
			t.Fatalf("widened opening pair %v, %v", opening, err)
		}
		batches := e.sims.(*alternativeSim).batches
		if len(batches) != 1 || !slices.Contains(batches[0], pair) {
			t.Fatalf("expected one ranking of legal widened pairs, got %v", batches)
		}
		swaps, err := e.alternatives(winner, nil)
		if err != nil {
			t.Fatal(err)
		}
		report, err := e.report("fixture", winner, nil, swaps, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, slot := range []adapter.ItemSlot{mh, oh} {
			rows := report.Alternatives[slot.String()]
			if len(rows) == 0 || rows[0].Item.ID != pair[slot].ID || rows[0].PairedWith == nil || rows[0].PairedWith.ID != pair[otherHand(slot)].ID || math.Abs(rows[0].Change.DPSPct+5) > 1e-9 {
				t.Fatalf("%s rows = %+v, want measured pair at 5%% loss", slot, rows)
			}
			for _, row := range rows {
				if row.PairedWith == nil || row.PairedWith.ID != pair[otherHand(slot)].ID {
					t.Fatalf("%s row has stale partner: %+v", slot, row)
				}
			}
		}
		if got := report.AlternativeSlots[oh.String()].FloorPct; math.Abs(got+35) > 1e-9 {
			t.Errorf("off-hand floor = %g%%, want -35%% from main hand alone", got)
		}
	}
}

func TestRetainedPairOutsideEveryMainHandGroup(t *testing.T) {
	const mh, oh = adapter.MainHand, adapter.OffHand
	staff := fixtureWeapon(t, 647, "TwoHand", "Staff")
	main := fixtureWeapon(t, 871, "MainHand", "Dagger")
	rival := fixtureWeapon(t, 943, "TwoHand", "Staff")
	off := fixtureWeapon(t, 19366, "OffHand", "OffHand")
	for _, item := range []*pool.Item{main, rival} {
		item.Sources = []adapter.ItemSource{{Category: adapter.SourceRaid}}
	}
	var winner, pair, runnerUp loadout
	winner[mh], runnerUp[mh] = piece{ItemKey: staff.Key()}, piece{ItemKey: rival.Key()}
	pair[mh], pair[oh] = piece{ItemKey: main.Key()}, piece{ItemKey: off.Key()}
	scores := map[loadout]float64{winner: 100, runnerUp: 95, pair: 80, {mh: pair[mh]}: 50, {}: 40}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{mh: {staff, main, rival}, oh: {off}}}, func(g loadout) float64 { return scores[g] })
	e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1}}
	e.selection = config.Alternatives{Top: 1, PerSource: 1}
	for g, score := range scores {
		e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: score}}}
	}
	swaps, err := e.alternatives(winner, nil)
	if err != nil {
		t.Fatal(err)
	}
	report, err := e.report("fixture", winner, nil, swaps, true)
	if err != nil {
		t.Fatal(err)
	}
	rows := report.Alternatives[mh.String()]
	if len(rows) != 2 || rows[0].Item.ID != rival.Key().ID || rows[1].Item.ID != main.Key().ID || rows[1].PairedWith == nil || rows[1].PairedWith.ID != off.Key().ID {
		t.Fatalf("expected leading staff and forced pair, got %+v", rows)
	}
}
func TestPairAscentBoundRefresh(t *testing.T) {
	const mh, oh = adapter.MainHand, adapter.OffHand
	staff := fixtureWeapon(t, 647, "TwoHand", "Staff")
	a := fixtureWeapon(t, 871, "OneHand", "Axe")
	b := fixtureWeapon(t, 22384, "OneHand", "Mace")
	b.Restrictions = []pool.Restriction{{Kind: pool.FactionRestriction, Faction: adapter.Horde}}
	y := fixtureWeapon(t, 15805, "OffHand", "OffHand")
	x := fixtureWeapon(t, 19366, "OffHand", "OffHand")
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{mh: {staff, a, b}, oh: {y, x}}}
	var staffSet, ay, ax, bx loadout
	staffSet[mh].ItemKey = staff.Key()
	ay[mh].ItemKey, ay[oh].ItemKey = a.Key(), y.Key()
	ax = ay
	ax[oh].ItemKey = x.Key()
	bx = ax
	bx[mh].ItemKey = b.Key()
	for _, refreshed := range []float64{90, 101} {
		for _, fast := range []bool{false, true} {
			score := func(g loadout) float64 {
				switch g {
				case staffSet:
					return 100
				case ay:
					return 80
				case ax:
					return 85
				case bx:
					return refreshed
				}
				return 50
			}
			e := fixtureEngine(t, full, nil)
			e.selection = config.Alternatives{Top: 1, PerSource: 1, ScreenMargin: 1, MaxPairSteps: 2}
			e.hands = map[adapter.ItemSlot][]*pool.Item{mh: {a}, oh: {y}}
			if fast {
				e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1, RefineRounds: 3}}
			}
			sim := &differentialSim{weaponRanking: weaponRanking{score: score}, precise: score}
			e.sims = sim
			if _, err := e.measure(staffSet); err != nil {
				t.Fatal(err)
			}
			promotion := promotionCheck{base: e.measured[staffSet].metrics}
			rows, err := e.alternatives(staffSet, &promotion)
			if err != nil {
				t.Fatal(err)
			}
			count := e.passCounts[0]
			if count.Warning == "" || count.PairSteps != 3 || e.bestPair != bx || !slices.Contains(sim.calls, bx) {
				t.Fatalf("fast=%t counters %+v or missing BX", fast, count)
			}
			if (promotion.best.gear == bx) != (refreshed > 100) {
				t.Fatalf("fast=%t missed refresh promotion at %.0f", fast, refreshed)
			}
			report, err := e.report("fixture", staffSet, nil, rows, true)
			if err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				slot  adapter.ItemSlot
				g     loadout
				score float64
			}{{mh, bx, refreshed}, {oh, bx, refreshed}, {oh, ax, 85}} {
				if !slices.ContainsFunc(report.Alternatives[tc.slot.String()], func(r Alternative) bool {
					return r.Item.ID == tc.g[tc.slot].ID && r.PairedWith != nil && r.PairedWith.ID == tc.g[otherHand(tc.slot)].ID && r.Metrics.DPS.Mean == tc.score
				}) {
					t.Fatalf("fast=%t missing %s row at %.0f", fast, tc.slot, tc.score)
				}
			}
		}
	}
}
func TestPairAscentTieBreakAndOffHandOnly(t *testing.T) {
	const mh, oh = adapter.MainHand, adapter.OffHand
	staff := fixtureWeapon(t, 647, "TwoHand", "Staff")
	first := fixtureWeapon(t, 871, "OneHand", "Axe")
	lower := fixtureWeapon(t, 15278, "OneHand", "Mace")
	higher := fixtureWeapon(t, 22384, "OneHand", "Mace")
	shield := fixtureWeapon(t, 15805, "OffHand", "OffHand")
	other := fixtureWeapon(t, 19366, "OffHand", "OffHand")
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{mh: {staff, first, lower, higher}, oh: {shield, other}}}
	var winner, opening, good, bad, want loadout
	winner[mh].ItemKey = staff.Key()
	opening[mh].ItemKey, opening[oh].ItemKey = first.Key(), shield.Key()
	good = opening
	good[mh].ItemKey = lower.Key()
	bad = opening
	bad[mh].ItemKey = higher.Key()
	for _, offOnly := range []bool{false, true} {
		for _, reverse := range []bool{false, true} {
			for _, fast := range []bool{false, true} {
				want = good
				if offOnly {
					want = opening
				}
				want[oh].ItemKey = other.Key()
				score := func(g loadout) float64 {
					switch g {
					case winner:
						return 100
					case opening:
						return 80
					case want:
						return 101
					case good, bad:
						if !offOnly {
							return 85
						}
					}
					return 60
				}
				sim := &groupScreenSim{}
				sim.precise = score
				sim.estimate = func(_ []loadout, g loadout) float64 {
					if reverse && g == bad && !offOnly {
						return 85.1
					}
					return score(g)
				}
				e := fixtureEngine(t, full, nil)
				e.sims = sim
				e.selection = config.Alternatives{Top: 1, PerSource: 1, ScreenMargin: 1, MaxPairSteps: 2}
				e.hands = map[adapter.ItemSlot][]*pool.Item{mh: {first}, oh: {shield}}
				if fast {
					e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1, RefineRounds: 3}}
				}
				best, _, err := e.refine([]contender{{winner, 100}})
				if err != nil || best != want || !slices.Contains(sim.calls, want) {
					t.Fatalf("offOnly=%t reverse=%t fast=%t: unexpected pair %v/%v, %v", offOnly, reverse, fast, best[mh], best[oh], err)
				}
			}
		}
	}
}
func TestRefreshedBestPairPublicationFloor(t *testing.T) {
	const mh, oh = adapter.MainHand, adapter.OffHand
	staff := fixtureWeapon(t, 647, "TwoHand", "Staff")
	a := fixtureWeapon(t, 871, "OneHand", "Axe")
	b := fixtureWeapon(t, 22384, "OneHand", "Mace")
	opening := fixtureWeapon(t, 15805, "OffHand", "OffHand")
	final := fixtureWeapon(t, 19366, "OffHand", "OffHand")
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{mh: {staff, a, b}}}
	quest := []int32{11735, 12427, 12587}
	for _, id := range quest {
		it := fixtureWeapon(t, id, "OffHand", "OffHand")
		it.Sources = []adapter.ItemSource{{Category: adapter.SourceQuest}}
		full.BySlot[oh] = append(full.BySlot[oh], it)
	}
	full.BySlot[oh] = append(full.BySlot[oh], opening, final)
	var winner loadout
	winner[mh].ID = 647
	for _, fast := range []bool{false, true} {
		e := fixtureEngine(t, full, nil)
		e.hands = map[adapter.ItemSlot][]*pool.Item{mh: {a}, oh: {opening}}
		e.selection = config.Alternatives{Top: 1, PerSource: 1, ScreenMargin: 1, MaxPairSteps: 2}
		e.cfg.TargetErrorPct = .2
		s := &groupScreenSim{}
		e.sims = s
		s.precise = func(g loadout) float64 {
			if g == winner {
				return 100
			}
			if g[mh].ID == a.Key().ID {
				switch g[oh].ID {
				case 15805:
					return 80
				case 19366:
					return 85
				case 11735:
					return 75.14
				case 12427:
					return 75.13
				case 12587:
					return 75.03
				}
			}
			if g[mh].ID == b.Key().ID {
				switch g[oh].ID {
				case 19366:
					return 90
				case 0:
					return 75
				}
			}
			return 50
		}
		s.estimate = func(_ []loadout, g loadout) float64 {
			score := s.precise(g)
			if g[mh].ID == a.Key().ID {
				switch g[oh].ID {
				case 11735:
					score = 75.89
				case 12427:
					score = 75.79
				case 12587:
					score = 74.29
				}
			}
			if math.Abs(score-s.precise(g)) > s.precise(g)*.01 {
				t.Fatal("screen outside 1%")
			}
			return score
		}
		s.error95 = func(g loadout) float64 {
			if g[mh].ID == 871 && (g[oh].ID == 11735 || g[oh].ID == 12427) {
				return .15
			}
			return .001
		}
		if fast {
			e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1}}
		}
		if _, err := e.measure(winner); err != nil {
			t.Fatal(err)
		}
		swaps, err := e.alternatives(winner, nil)
		if err != nil {
			t.Fatal(err)
		}
		report, err := e.report("fixture", winner, nil, swaps, true)
		if err != nil {
			t.Fatal(err)
		}
		rows := report.Alternatives[oh.String()]
		if !slices.ContainsFunc(rows, func(r Alternative) bool {
			return r.Item.ID == 12587 && r.PairedWith.ID == 871 && r.Metrics.DPS.Mean == 75.03
		}) {
			t.Fatalf("fast=%t published %d off-hand rows, omitted the only quest row clearing final floor 75", fast, len(rows))
		}
	}
}
