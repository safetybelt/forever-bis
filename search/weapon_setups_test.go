package search

import (
	"fmt"
	"math"
	"slices"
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
				beam, err := e.search(start)
				if err != nil || beam[0].gear != want {
					t.Fatalf("gear search from %v: %v, %v", start, beam, err)
				}
				local, err := e.localSearch(start, pool.Pool{})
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
	e.all.enchants[oh][high.Gear.Id] = []*adapter.Enchant{{EffectId: 2563, Stats: []float64{3}}}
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
	next, err := e.improve(start, e.moves(start, e.selected, false))
	if err != nil || next != want {
		t.Fatalf("descent missed pair: %v, %v", next, err)
	}
	rows, err := e.screenSlot(start, mh)
	if err != nil || len(rows) != 1 || rows[0].gear != want {
		t.Fatalf("local-optimum screen missed pair: %v, %v", rows, err)
	}
}
