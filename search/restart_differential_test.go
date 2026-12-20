package search

import (
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
)

// Keep screen scores independent of the high-precision measurements.
type differentialSim struct {
	weaponRanking
	precise func(loadout) float64
	calls   []loadout
	error95 func(loadout) float64
}

func (s *differentialSim) loadout(_ string, settings *adapter.Settings, _ config.Ranking) (adapter.DPSMeasurement, error) {
	g := fromProto(settings.Player.Equipment)
	s.calls = append(s.calls, g)
	halfWidth := 0.2
	if s.error95 != nil {
		halfWidth = s.error95(g)
	}
	return adapter.DPSMeasurement{RankMetrics: adapter.RankMetrics{DPS: adapter.Estimate{
		Mean: s.precise(g), Error95: halfWidth, Samples: 100,
	}}}, nil
}

func TestCrossSlotRestartAgainstExhaustive(t *testing.T) {
	for seed := uint64(0); seed < 200; seed++ {
		checkCompleteRefinePasses(t, seed)
	}
}

func checkCompleteRefinePasses(t *testing.T, seed uint64) {
	t.Helper()
	head := &pool.Item{Gear: &adapter.GearItem{Id: 12640}}
	neck := &pool.Item{Gear: &adapter.GearItem{Id: 15411}}
	spare := &pool.Item{Gear: &adapter.GearItem{Id: 18404}, UnsimulatedEffect: true}
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{0: {head}, 1: {neck, spare}}}
	var start, first, later, both, spareNeck loadout
	first[0].ItemKey, later[1].ItemKey = head.Key(), neck.Key()
	both[0], both[1] = first[0], later[1]
	spareNeck[1].ItemKey = spare.Key()
	screen := map[loadout]float64{start: 100, first: 99.95, later: 99.94, both: 95, spareNeck: 85}
	rng := rand.New(rand.NewPCG(seed, 325))
	firstScore := 100.4 + 0.07*rng.Float64()
	means := map[loadout]float64{start: 100, first: firstScore, later: firstScore + 0.37 + 0.02*rng.Float64(), both: 95, spareNeck: 85}
	run := func(rounds int) []swapResult {
		sim := &differentialSim{weaponRanking: weaponRanking{score: func(g loadout) float64 { return screen[g] }},
			precise: func(g loadout) float64 { return means[g] }}
		e := fixtureEngine(t, full, nil)
		e.sims = sim
		if rounds > 0 {
			e.policy = &config.SearchPolicy{Search: config.Search{RefineRounds: rounds}}
		}
		if _, err := e.measure(start); err != nil {
			t.Fatal(err)
		}
		winner, rows, err := e.refine([]contender{{start, means[start]}})
		if err != nil {
			t.Fatalf("seed %d rounds %d: %v", seed, rounds, err)
		}
		want := later
		expected := []loadout{start, first, later, spareNeck, both}
		if rounds == 1 {
			want = start
			expected = expected[:4]
		}
		if winner != want || !slices.Equal(sim.calls, expected) {
			t.Fatalf("seed %d rounds %d: winner %v, measurements %v, want %v, %v", seed, rounds, winner, sim.calls, want, expected)
		}
		// Each complete pass returns both candidate-bearing slots. A cache
		// hit on the spare neck in the second pass still produces its row.
		var slots []adapter.ItemSlot
		for _, row := range rows {
			slots = append(slots, row.slot)
		}
		if !slices.Contains(slots, 0) || !slices.Contains(slots, 1) {
			t.Fatalf("seed %d rounds %d: incomplete final pass %v", seed, rounds, slots)
		}
		return rows
	}
	exhaustive := run(0)
	if fast := run(2); !reflect.DeepEqual(fast, exhaustive) {
		t.Fatalf("seed %d: fast and exhaustive final rows differ", seed)
	}
	run(1)
}

// Refine screens the slot with every enchant, but only confirms the leader.
// A near-tie that loses that screen can still win a complete alternatives pass.
func TestSpeedupsAgainstExhaustiveSelection(t *testing.T) {
	checkCutoffFloor(t)
	checkDedicatedTwoHandRow(t)
	checkSourceProcPair(t, false)
	checkSourceProcPair(t, true)
	db := adapter.LoadItemDatabase()
	const retained, proc = 2563, 1900
	var enchants []*adapter.Enchant
	var weights adapter.GearWeights
	for _, en := range db.Enchants {
		if en.EffectId == retained {
			weights.Stats = adapter.StatsForEnchant(en).Stats
		}
		if en.EffectId == retained || en.EffectId == proc {
			enchants = append(enchants, en)
		}
	}
	for seed := uint64(0); seed < 200; seed++ {
		checkSelectionWindow(t, selectionWindows[int(seed)%len(selectionWindows)])
		checkCompleteRefinePasses(t, seed)
		checkFactionGroup(t, seed, false)
		checkFactionGroup(t, seed, true)
		checkPairRescreen(t, seed)
		checkSubgroupEnchant(t, seed)
		for _, twoHanded := range []bool{true, false} {
			hand, kind := "OneHand", "Axe"
			refID, altID := int32(871), int32(22384)
			if twoHanded {
				hand, kind = "TwoHand", "Staff"
				refID, altID = 647, 15278
			}
			ref := fixtureWeapon(t, refID, hand, kind)
			alt := fixtureWeapon(t, altID, hand, kind)
			alt.Restrictions = []pool.Restriction{{Kind: pool.FactionRestriction, Faction: adapter.Horde}}
			slot := adapter.MainHand
			full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: {ref, alt}},
				Enchants: map[adapter.ItemSlot][]*adapter.Enchant{slot: enchants}}
			var start loadout
			if !twoHanded {
				off := fixtureWeapon(t, 19366, "OffHand", "Dagger")
				full.BySlot[adapter.OffHand] = []*pool.Item{off}
				start[adapter.OffHand].ItemKey = off.Key()
			}
			start[slot] = piece{ref.Key(), retained}
			want := start
			want[slot] = piece{alt.Key(), proc}
			rng := rand.New(rand.NewPCG(seed, 110))
			refProcScore := 98.5 + 0.49*rng.Float64()
			altScreen := 99.85 + 0.1*rng.Float64()
			altMean := 100.5 + 0.25*rng.Float64()
			score := func(g loadout) float64 {
				if g == want {
					return altMean
				}
				if g == start {
					return 100
				}
				if g[slot] == (piece{ref.Key(), proc}) {
					return refProcScore
				}
				if g[slot].ID == 0 {
					return 70
				}
				return 90
			}
			run := func(fast bool) BuildSearch {
				e := fixtureEngine(t, full, nil)
				e.weights = weights
				e.sims = &differentialSim{weaponRanking: weaponRanking{score: func(g loadout) float64 {
					if g == want {
						return altScreen
					}
					return score(g)
				}}, precise: score}
				if fast {
					e.policy = &config.SearchPolicy{Search: config.Search{RefineRounds: 2, ScreenErrorPct: 1, WeaponsPerHand: 2}}
				}
				if _, err := e.measure(start); err != nil {
					t.Fatal(err)
				}
				opt, err := e.optimizedGear(e.all.swapItem(start, slot, alt), []adapter.ItemSlot{slot})
				if err != nil || opt[slot].enchant == proc {
					t.Fatalf("seed %d: fixture needs a non-proc optimizer choice, got %v, %v", seed, opt[slot], err)
				}
				best, rows, err := e.refine([]contender{{start, 100}})
				if err != nil || best != want {
					t.Fatalf("seed %d fast=%t: got %v, want %v; reference proc %.3f, challenger screen %.3f, measured %.3f, error %v", seed, fast, best[slot], want[slot], refProcScore, altScreen, altMean, err)
				}
				report, err := e.report("fixture", best, nil, rows, true)
				if err != nil {
					t.Fatal(err)
				}
				return report
			}
			exhaustive, fast := run(false), run(true)
			if len(exhaustive.Alternatives[slot.String()]) == 0 {
				t.Fatalf("seed %d: missing published main-hand comparison", seed)
			}
			if !reflect.DeepEqual(fast.Alternatives, exhaustive.Alternatives) {
				t.Fatalf("seed %d: published alternatives differ: fast %+v, exhaustive %+v", seed, fast.Alternatives, exhaustive.Alternatives)
			}
		}
	}
}
