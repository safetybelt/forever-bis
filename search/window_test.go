package search

import (
	"math"
	"reflect"
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
)

// Each row lists the bulk and precise score of the retained enchant, then
// optionally the stat optimizer's variant. No proc exception applies here.
type windowItem struct {
	id                 int32
	screen, mean       float64
	optScreen, optMean float64
}

type windowCase struct {
	name         string
	items        []windowItem
	first        int32
	enchant      int32
	promote, tie bool
	outside      int32
}

var selectionWindows = []windowCase{
	{name: "folded anchor", items: []windowItem{{15278, 100, 100, 0, 0}, {17182, 95, 95, 0, 0}, {18531, 94.7, 95.5, 0, 0}}, first: 18531},
	{name: "variant reversal", items: []windowItem{{15278, 95, 94.4, 94.8, 95.5}, {17182, 95.1, 95.1, 0, 0}}, first: 15278, enchant: 2563},
	{name: "BiS variant reversal", items: []windowItem{{15278, 99.7, 99, 99.6, 100.6}}, first: 15278, enchant: 2563, promote: true},
	{name: "all items before best variant", items: []windowItem{{15278, 95.1, 95.1, 0, 0}, {17182, 95, 94.4, 94.8, 95.5}}, first: 17182, enchant: 2563},
	{name: "window edges", items: []windowItem{{15278, 95, 94.0599, 0, 0}, {17182, 93.12, 94.06, 0, 0}, {18531, 93.099, 93.5, 0, 0}}, first: 17182, outside: 18531},
	{name: "tie below BiS", items: []windowItem{{15278, 100.99, 100, 0, 0}, {17182, 98.96, 98.5, 0, 0}, {18531, 98.90, 99.85, 0, 0}}, first: 18531, tie: true},
}

func TestAlternativesCutoffWindows(t *testing.T) {
	for _, tc := range selectionWindows {
		t.Run(tc.name, func(t *testing.T) { checkSelectionWindow(t, tc) })
	}
}

func checkSelectionWindow(t *testing.T, tc windowCase) {
	t.Helper()
	const slot = adapter.MainHand
	ref := fixtureWeapon(t, 647, "TwoHand", "Staff")
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: {ref}}}
	var start loadout
	start[slot].ItemKey = ref.Key()
	screen := map[loadout]float64{start: 100, {}: 50}
	means := map[loadout]float64{start: 100, {}: 50}
	var withEnchant []int32
	for _, r := range tc.items {
		it := fixtureWeapon(t, r.id, "TwoHand", "Staff")
		full.BySlot[slot] = append(full.BySlot[slot], it)
		var g loadout
		g[slot].ItemKey = it.Key()
		screen[g], means[g] = r.screen, r.mean
		if r.optScreen != 0 {
			g[slot].enchant = 2563
			screen[g], means[g] = r.optScreen, r.optMean
			withEnchant = append(withEnchant, r.id)
		}
	}
	run := func(fast bool) BuildSearch {
		e := fixtureEngine(t, full, nil)
		e.selection = config.Alternatives{Top: 1, PerSource: 1, ScreenMargin: 1}
		for _, en := range adapter.LoadItemDatabase().Enchants {
			if en.EffectId == 2563 {
				for _, id := range withEnchant {
					e.all.enchants[slot][id] = []*adapter.Enchant{en}
				}
				e.weights.Stats = adapter.StatsForEnchant(en).Stats
				break
			}
		}
		s := &groupScreenSim{}
		s.precise = func(g loadout) float64 {
			if v, ok := means[g]; ok {
				return v
			}
			return 50
		}
		s.error95 = func(g loadout) float64 {
			if tc.tie && g[slot].ID == 15278 {
				return .19
			}
			return .14142
		}
		s.estimate = func(_ []loadout, g loadout) float64 {
			v, ok := screen[g]
			if !ok {
				v = 50
			}
			if math.Abs(v-s.precise(g)) > s.precise(g)*.01 {
				t.Fatalf("screen error on %v", g[slot])
			}
			return v
		}
		e.cfg.TargetErrorPct = .14142
		if fast {
			e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1, RefineRounds: 3}}
		}
		e.sims = s
		if _, err := e.measure(start); err != nil {
			t.Fatal(err)
		}
		best := start
		var rows []swapResult
		var err error
		if tc.promote {
			best, rows, err = e.refine([]contender{{start, 100}})
		} else {
			rows, err = e.alternatives(start, nil)
		}
		if err != nil {
			t.Fatal(err)
		}
		if tc.promote && (best[slot].ID != tc.first || best[slot].enchant != tc.enchant) {
			t.Fatalf("fast=%t got BiS %v", fast, best[slot])
		}
		for g := range means {
			if g == (loadout{}) {
				continue
			}
			shouldMeasure := !fast || g[slot].ID != tc.outside
			if slices.Contains(s.calls, g) != shouldMeasure {
				t.Fatalf("fast=%t measured %v = %t", fast, g[slot], !shouldMeasure)
			}
		}
		if fast && tc.name == "all items before best variant" {
			if len(s.batches) != 2 {
				t.Fatalf("expected two global requests and two reused factions, got %d calls", len(s.batches))
			}
		}
		report, err := e.report("fixture", best, nil, rows, true)
		if err != nil {
			t.Fatal(err)
		}
		if !tc.promote {
			rows := report.Alternatives[slot.String()]
			if tc.tie {
				if !slices.ContainsFunc(rows, func(r Alternative) bool { return r.Item.ID == tc.first && r.Change.Tie }) {
					t.Fatalf("fast=%t: missing published tie", fast)
				}
			} else if len(rows) == 0 || rows[0].Item.ID != tc.first || rows[0].Item.Enchant != tc.enchant {
				t.Fatalf("fast=%t: wrong first alternative: %v", fast, rows)
			}
		}
		return report
	}
	exhaustive, fast := run(false), run(true)
	if !reflect.DeepEqual(exhaustive.Alternatives, fast.Alternatives) {
		t.Fatal("published rows differ from exhaustive")
	}
}

// Only the dedicated two-hander group publishes either staff. All ordinary
// selection groups publish the 98 DPS one-hander. Screen scores are exact.
func TestDedicatedTwoHandRowMatchesExhaustive(t *testing.T) {
	checkDedicatedTwoHandRow(t)
}

func checkDedicatedTwoHandRow(t *testing.T) {
	t.Helper()
	const mh, oh = adapter.MainHand, adapter.OffHand
	main := fixtureWeapon(t, 22384, "MainHand", "Dagger")
	off := fixtureWeapon(t, 19366, "OffHand", "OffHand")
	ref := fixtureWeapon(t, 647, "TwoHand", "Staff")
	target := fixtureWeapon(t, 15278, "TwoHand", "Staff")
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{
		mh: {ref, fixtureWeapon(t, 871, "MainHand", "Dagger"), target, fixtureWeapon(t, 17182, "MainHand", "Dagger"), main},
		oh: {off},
	}}
	for _, it := range full.BySlot[mh] {
		it.Sources = []adapter.ItemSource{{Category: adapter.SourceRaid}}
	}
	var winner loadout
	winner[mh].ItemKey, winner[oh].ItemKey = main.Key(), off.Key()
	score := func(g loadout) float64 {
		switch g[mh].ID {
		case 647:
			if g[mh].enchant == 1900 {
				return 70
			}
			return 80
		case 15278:
			if g[mh].enchant == 1900 {
				return 85
			}
			return 78
		case 871:
			return 98
		case 17182:
			return 96
		}
		if g == winner {
			return 100
		}
		return 40
	}
	run := func(fast bool) Alternative {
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
		e.selection = config.Alternatives{Top: 1, PerSource: 1, ScreenMargin: 1}
		if fast {
			e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1}}
		}
		if _, err := e.measure(winner); err != nil {
			t.Fatal(err)
		}
		rows, err := e.alternatives(winner, nil)
		if err != nil {
			t.Fatal(err)
		}
		report, err := e.report("fixture", winner, nil, rows, true)
		if err != nil {
			t.Fatal(err)
		}
		if fast {
			var reference, full, source int
			for _, batch := range sim.batches {
				hasTarget, hasProc, hasOneHand := false, false, false
				for _, g := range batch {
					hasTarget = hasTarget || g[mh].ID == target.Key().ID
					hasProc = hasProc || g[mh] == (piece{target.Key(), 1900})
					hasOneHand = hasOneHand || g[mh].ID == 871
				}
				switch {
				case len(batch) == 2 && batch[0][mh].ID == ref.Key().ID && batch[1][mh].ID == ref.Key().ID && batch[0][mh].enchant != batch[1][mh].enchant:
					reference++
				case hasTarget && hasProc && !hasOneHand:
					full++
				case hasTarget && !hasProc && hasOneHand:
					source++
				}
			}
			if reference != 1 || full == 0 || source == 0 {
				t.Fatalf("two-hander reference calls=%d, full dedicated calls=%d, reduced source calls=%d", reference, full, source)
			}
		}
		published := report.Alternatives[mh.String()]
		if len(published) != 2 || published[0].Item.ID != 871 || published[0].Metrics.DPS.Mean != 98 {
			t.Fatalf("fast=%t expected the shared 98 DPS row and the dedicated two-hander, got %v", fast, published)
		}
		for _, row := range published {
			if row.ReplacesOffHand {
				return row
			}
		}
		t.Fatalf("fast=%t missing dedicated two-hander row", fast)
		return Alternative{}
	}
	want, got := run(false), run(true)
	if want.Item.ID != 15278 || want.Item.Enchant != 1900 || !reflect.DeepEqual(want, got) {
		t.Fatalf("dedicated two-hander: exhaustive %d/%d at %.2f, fast %d/%d at %.2f", want.Item.ID, want.Item.Enchant, want.Metrics.DPS.Mean, got.Item.ID, got.Item.Enchant, got.Metrics.DPS.Mean)
	}
}
