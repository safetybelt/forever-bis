package search

import (
	"math"
	"reflect"
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/rank"
)

// Independent bulk requests can return different estimates inside the same
// error target. High-precision measurements always use the same true value.
type groupScreenSim struct {
	differentialSim
	estimate func([]loadout, loadout) float64
}

func (s *groupScreenSim) bulk(r rank.Bulk, gear []*adapter.EquipmentSpec) ([]rank.Result, error) {
	batch := make([]loadout, len(gear))
	for i, g := range gear {
		batch[i] = fromProto(g)
	}
	s.score = func(g loadout) float64 { return s.estimate(batch, g) }
	return s.weaponRanking.bulk(r, gear)
}

func TestFactionGroupReusePublishedRows(t *testing.T) {
	checkFactionGroup(t, 0, false)
}

func TestRestrictedTieExtensionPromotion(t *testing.T) {
	checkFactionGroup(t, 0, true)
}

func checkFactionGroup(t *testing.T, seed uint64, promotion bool) {
	t.Helper()
	const slot adapter.ItemSlot = 0
	ids := []int32{11729, 11735, 12427, 12587, 12640}
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{}}
	for i, id := range ids {
		item := &pool.Item{Gear: &adapter.GearItem{Id: id}, Sources: []adapter.ItemSource{{Category: adapter.SourceRaid}}, UnsimulatedEffect: true}
		if i != 0 {
			faction := adapter.Alliance
			if i == 4 {
				faction = adapter.Horde
			}
			item.Restrictions = []pool.Restriction{{Kind: pool.FactionRestriction, Faction: faction}}
		}
		full.BySlot[slot] = append(full.BySlot[slot], item)
	}
	var start loadout
	start[slot].ID = ids[0]
	// The first two all-candidates finalists qualify for Alliance. All
	// three Alliance candidates are well below BiS in the reuse case.
	truth := map[int32]float64{0: 50, ids[0]: 100, ids[1]: 95, ids[2]: 94.9, ids[3]: 95.5, ids[4]: 92}
	if promotion {
		truth[ids[1]], truth[ids[2]], truth[ids[3]] = 99.92, 99.85, 100.5
	}
	noise := float64(seed%100) / 1000
	run := func(fast bool) BuildSearch {
		e := fixtureEngine(t, full, nil)
		e.selection = config.Alternatives{Top: 1, PerSource: 1, ScreenMargin: 1}
		s := &groupScreenSim{}
		s.precise = func(g loadout) float64 { return truth[g[slot].ID] }
		s.estimate = func(batch []loadout, g loadout) float64 {
			score := s.precise(g)
			if g[slot].ID == ids[3] && slices.ContainsFunc(batch, func(g loadout) bool { return g[slot].ID == ids[4] }) {
				score -= .8 + noise
			}
			if math.Abs(score-s.precise(g)) > s.precise(g)*.01 {
				t.Fatalf("fixture exceeded 1%% screen error")
			}
			return score
		}
		e.sims = s
		if fast {
			e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1, RefineRounds: 3}}
		}
		if _, err := e.measure(start); err != nil {
			t.Fatal(err)
		}
		best, rows, err := e.refine([]contender{{start, 100}})
		want := start
		if promotion {
			want[slot].ID = ids[3]
		}
		if err != nil || best != want {
			t.Fatalf("seed %d promotion=%t fast=%t got %v want %v: %v", seed, promotion, fast, best[slot], want[slot], err)
		}
		if fast && !promotion {
			for _, batch := range s.batches {
				if len(batch) == 3 && batch[0][slot].ID == ids[1] && batch[1][slot].ID == ids[2] && batch[2][slot].ID == ids[3] {
					t.Fatal("covered Alliance group issued an independent bulk call")
				}
			}
		}
		report, err := e.report("fixture", best, nil, rows, true)
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	reference, got := run(false), run(true)
	if !promotion && reference.Alternatives[slot.String()][0].Item.ID != ids[3] {
		t.Fatal("exhaustive missed the best Alliance helm")
	}
	if !reflect.DeepEqual(got.Alternatives, reference.Alternatives) {
		t.Fatalf("seed %d promotion=%t: fast published %d first; exhaustive published %d", seed, promotion, got.Alternatives[slot.String()][0].Item.ID, reference.Alternatives[slot.String()][0].Item.ID)
	}
}

func TestBestPairChangeRescreensOffHand(t *testing.T) {
	checkPairRescreen(t, 0)
}

func checkPairRescreen(t *testing.T, seed uint64) {
	t.Helper()
	const mh, oh = adapter.MainHand, adapter.OffHand
	staff := fixtureWeapon(t, 647, "TwoHand", "Staff")
	first := fixtureWeapon(t, 871, "OneHand", "Axe")
	second := fixtureWeapon(t, 22384, "OneHand", "Mace")
	book := fixtureWeapon(t, 15805, "OffHand", "OffHand")
	tome := fixtureWeapon(t, 19366, "OffHand", "OffHand")
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{mh: {staff, first, second}, oh: {book, tome}}}
	var start, opening, improved, want loadout
	start[mh].ItemKey = staff.Key()
	opening[mh].ItemKey, opening[oh].ItemKey = first.Key(), tome.Key()
	improved = opening
	improved[mh].ItemKey = second.Key()
	want = improved
	want[oh].ItemKey = book.Key()
	precise := func(g loadout) float64 {
		switch g {
		case start:
			return 100
		case opening:
			return 90
		case improved:
			return 97
		case want:
			return 101 + float64(seed%100)/1000
		}
		if g[mh].ID == 0 {
			return 40
		}
		if g[oh].ID == 0 {
			return 60
		}
		return 80
	}
	run := func(fast bool) BuildSearch {
		e := fixtureEngine(t, full, nil)
		e.selection = config.Alternatives{Top: 1, PerSource: 1}
		s := &differentialSim{weaponRanking: weaponRanking{score: precise}, precise: precise}
		e.sims = s
		e.hands = map[adapter.ItemSlot][]*pool.Item{mh: {first}, oh: {tome}}
		e.handEnchants = map[adapter.ItemSlot]map[pool.ItemKey]int32{mh: {first.Key(): 0}, oh: {tome.Key(): 0}}
		if fast {
			e.policy = &config.SearchPolicy{Search: config.Search{RefineRounds: 3, ScreenErrorPct: 1, WeaponsPerHand: 1}}
		}
		if _, err := e.measure(start); err != nil {
			t.Fatal(err)
		}
		best, rows, err := e.refine([]contender{{start, 100}})
		if err != nil || best != want {
			t.Fatalf("seed %d fast=%t: got %v/%v: %v", seed, fast, best[mh], best[oh], err)
		}
		if fast {
			rescreens := 0
			for _, b := range s.batches {
				if slices.Contains(b, improved) && slices.Contains(b, want) {
					rescreens++
				}
			}
			if rescreens == 0 || !slices.Contains(s.calls, want) {
				t.Fatalf("seed %d: winning pair never re-screened and measured", seed)
			}
		}
		report, err := e.report("fixture", best, nil, rows, true)
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	exhaustive, fast := run(false), run(true)
	if !reflect.DeepEqual(fast.Alternatives, exhaustive.Alternatives) {
		t.Fatalf("seed %d: final weapon rows differ", seed)
	}
}

func TestAllCandidatesProcSurvivesSourceRanking(t *testing.T) {
	checkSubgroupEnchant(t, 0)
}

func checkSubgroupEnchant(t *testing.T, seed uint64) {
	t.Helper()
	checkEnchantPromotion(t, seed, false, false)
}

func TestRejectedRefineLeaderKeepsProcVariant(t *testing.T) {
	checkEnchantPromotion(t, 0, true, false)
}

func TestPromotionChecksSignificanceBeforeCollapsingEnchants(t *testing.T) {
	checkEnchantPromotion(t, 0, false, true)
}

func checkEnchantPromotion(t *testing.T, seed uint64, rejectLeader, higherMeanTies bool) {
	t.Helper()
	const slot = adapter.MainHand
	ref := fixtureWeapon(t, 647, "TwoHand", "Staff")
	target := fixtureWeapon(t, 15278, "TwoHand", "Staff")
	marker := fixtureWeapon(t, 17182, "TwoHand", "Mace")
	target.Sources = []adapter.ItemSource{{Category: adapter.SourceRaid}}
	var enchants []*adapter.Enchant
	var weights adapter.GearWeights
	for _, en := range adapter.LoadItemDatabase().Enchants {
		if en.EffectId == 2563 {
			weights.Stats = adapter.StatsForEnchant(en).Stats
		}
		if en.EffectId == 1900 || en.EffectId == 2563 {
			enchants = append(enchants, en)
		}
	}
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: {ref, target, marker}}, Enchants: map[adapter.ItemSlot][]*adapter.Enchant{slot: enchants}}
	var start, want, stat loadout
	start[slot] = piece{ref.Key(), 0}
	want[slot] = piece{target.Key(), 1900}
	stat[slot] = piece{target.Key(), 2563}
	precise := func(g loadout) float64 {
		switch g {
		case start:
			return 100
		case want:
			if higherMeanTies {
				return 100.12
			}
			return 100.55 + float64(seed%100)/1000
		case stat:
			if higherMeanTies {
				return 100.14
			}
			return 99.4
		}
		if g[slot].ID == 0 {
			return 50
		}
		return 91
	}
	run := func(rounds int) BuildSearch {
		e := fixtureEngine(t, full, nil)
		e.weights = weights
		s := &groupScreenSim{}
		s.precise = precise
		if higherMeanTies {
			s.error95 = func(g loadout) float64 {
				if g == stat {
					return .2
				}
				return .01
			}
		}
		s.estimate = func(batch []loadout, g loadout) float64 {
			singleItem := !slices.ContainsFunc(batch, func(row loadout) bool { return row[slot].ID != target.Gear.Id })
			switch {
			case g == want:
				return 99.9
			case g == stat && slices.Contains(batch, start) && rejectLeader:
				// The refine screen favors the stat enchant, but confirmation rejects it.
				return 100.05
			case g == stat && !singleItem:
				return 99.8
			case singleItem && g == stat:
				return 100.05
			default:
				return precise(g)
			}
		}
		e.sims = s
		if rounds > 0 {
			e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1, RefineRounds: rounds}}
		}
		if _, err := e.measure(start); err != nil {
			t.Fatal(err)
		}
		best, rows, err := e.refine([]contender{{start, 100}})
		expected := want
		if rounds == 1 {
			expected = start
		}
		if err != nil || best != expected {
			t.Fatalf("seed %d rounds=%d: got %v want %v: %v", seed, rounds, best[slot], expected[slot], err)
		}
		statCalls := 0
		for _, g := range s.calls {
			if g == stat {
				statCalls++
			}
		}
		if statCalls != 1 || !slices.Contains(s.calls, want) {
			t.Fatalf("seed %d: both distinct finalist variants must be measured", seed)
		}
		report, err := e.report("fixture", best, nil, rows, true)
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	exhaustive, fast := run(0), run(3)
	if higherMeanTies {
		capped := run(1)
		var targetRows []Alternative
		for _, row := range capped.Alternatives[slot.String()] {
			if row.Item.ID == target.Gear.Id {
				targetRows = append(targetRows, row)
			}
		}
		if len(targetRows) != 1 || targetRows[0].Item.Enchant != stat[slot].enchant || !slices.ContainsFunc(capped.checks, func(c Check) bool {
			return c.Name == "local optimum" && !c.Passed && c.Numbers["alternative_dps"] == precise(want)
		}) {
			t.Fatalf("capped pass lost the measured upgrade or duplicated the published row: %+v, %+v", targetRows, capped.checks)
		}
	}
	if !reflect.DeepEqual(fast.Alternatives, exhaustive.Alternatives) {
		t.Fatalf("seed %d: published rows differ", seed)
	}
}

func TestChallengerTargetRefinesWithoutAlternatives(t *testing.T) {
	head := &pool.Item{Gear: &adapter.GearItem{Id: 12640}}
	neck := &pool.Item{Gear: &adapter.GearItem{Id: 15411}}
	spare := &pool.Item{Gear: &adapter.GearItem{Id: 18404}}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{0: {head}, 1: {neck, spare}}}, nil)
	e.all.enchants[0][head.Key().ID] = []*adapter.Enchant{{EffectId: 8691}}
	e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1, RefineRounds: 2}}
	var start, enchanted, best loadout
	start[0].ItemKey = head.Key()
	enchanted = start
	enchanted[0].enchant = 8691
	best = enchanted
	best[1].ItemKey = neck.Key()
	score := func(g loadout) float64 {
		switch g {
		case start:
			return 100
		case enchanted:
			return 102
		case best:
			return 104
		default:
			return 90
		}
	}
	s := &differentialSim{weaponRanking: weaponRanking{score: score}, precise: score}
	e.sims = s
	winner, rows, err := e.refineBuildTarget(challengerGearSearch, []contender{{start, 100}})
	if err != nil || winner != best || len(rows) != 0 {
		t.Fatalf("winner %v, rows %v, error %v", winner, rows, err)
	}
	if !slices.Equal(s.calls, []loadout{start, enchanted, best}) || len(s.batches) != 4 || e.screened != nil {
		t.Fatalf("got %d precise and %d bulk calls, alternatives selected %t", len(s.calls), len(s.batches), e.screened != nil)
	}
}

// A source finalist can change the retained pair even when it loses to BiS.
// That change is what lets the opposite hand compete next to the new partner.
func TestSourceProcUnlocksOppositeHandPromotion(t *testing.T) {
	checkSourceProcPair(t, false)
}

func TestCrowdedPairWindow(t *testing.T) { checkSourceProcPair(t, true) }

func checkSourceProcPair(t *testing.T, crowded bool) {
	t.Helper()
	const mh, oh = adapter.MainHand, adapter.OffHand
	staff := fixtureWeapon(t, 647, "TwoHand", "Staff")
	ref := fixtureWeapon(t, 871, "OneHand", "Axe")
	target := fixtureWeapon(t, 22384, "OneHand", "Mace")
	target.Sources = []adapter.ItemSource{{Category: adapter.SourceRaid}}
	off := fixtureWeapon(t, 15805, "OffHand", "OffHand")
	other := fixtureWeapon(t, 19366, "OffHand", "OffHand")
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{mh: {staff, ref, fixtureWeapon(t, 15278, "TwoHand", "Staff"), fixtureWeapon(t, 17182, "TwoHand", "Mace"), target}, oh: {off, other}}}
	if crowded {
		for _, it := range full.BySlot[mh] {
			it.Sources = target.Sources
		}
	}
	var start, pair, bridge, want loadout
	start[mh].ItemKey = staff.Key()
	pair[mh].ItemKey, pair[oh].ItemKey = ref.Key(), off.Key()
	bridge = pair
	bridge[mh] = piece{target.Key(), 1900}
	want = bridge
	want[oh].ItemKey = other.Key()
	score := func(g loadout) float64 {
		switch g {
		case start:
			return 100
		case bridge:
			return 85
		case want:
			return 101
		}
		switch g[mh].ID {
		case 15278:
			return 98
		case 17182:
			return 97
		case 871:
			if g[mh].enchant == 1900 {
				return 70
			}
			if g[oh].ID == off.Key().ID {
				return 80
			}
		case 22384:
			return 75
		}
		return 50
	}
	var reference BuildSearch
	for _, fast := range []bool{false, true} {
		e := fixtureEngine(t, full, nil)
		for _, en := range adapter.LoadItemDatabase().Enchants {
			if en.EffectId == 1900 || en.EffectId == 2563 {
				for _, it := range []*pool.Item{ref, target} {
					e.all.enchants[mh][it.Key().ID] = append(e.all.enchants[mh][it.Key().ID], en)
				}
				if en.EffectId == 2563 {
					e.weights.Stats = adapter.StatsForEnchant(en).Stats
				}
			}
		}
		sim := &differentialSim{weaponRanking: weaponRanking{score: score}, precise: score}
		e.sims = sim
		e.hands = map[adapter.ItemSlot][]*pool.Item{mh: {ref}, oh: {off}}
		e.handEnchants = map[adapter.ItemSlot]map[pool.ItemKey]int32{mh: {ref.Key(): 0}, oh: {off.Key(): 0}}
		e.selection = config.Alternatives{Top: 1, PerSource: 1, ScreenMargin: 1}
		if fast {

			e.policy = &config.SearchPolicy{Search: config.Search{RefineRounds: 3, ScreenErrorPct: 1}}
		}
		best, swaps, err := e.refine([]contender{{start, 100}})
		if fast && (!slices.Contains(sim.calls, bridge) || !slices.Contains(sim.calls, want)) {
			t.Fatalf("measured source pair=%t, measured winning pair=%t, final BiS=%v/%v at %.0f", slices.Contains(sim.calls, bridge), slices.Contains(sim.calls, want), best[mh], best[oh], score(best))
		}
		if err != nil || best != want {
			t.Fatalf("fast=%t BiS %v/%v at %.0f DPS; want %v/%v at 101 DPS; %v", fast, best[mh], best[oh], score(best), want[mh], want[oh], err)
		}
		report, err := e.report("fixture", best, nil, swaps, true)
		if err != nil {
			t.Fatal(err)
		}
		if !fast {
			reference = report
		} else if !reflect.DeepEqual(reference.Alternatives, report.Alternatives) {
			t.Fatal("published pair rows differ from exhaustive")
		}
		if fast && crowded && e.passCounts[0].PairWindowSims != 1 {
			t.Fatalf("pair window measured %d extra variants, want just the improving one-hander", e.passCounts[0].PairWindowSims)
		}

	}
}
