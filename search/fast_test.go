package search

import (
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
)

func TestEnchantDominance(t *testing.T) {
	weak := &adapter.Enchant{EffectId: 100001, Stats: []float64{1}}
	strong := &adapter.Enchant{EffectId: 100002, Stats: []float64{2}}
	proc := &adapter.Enchant{EffectId: 1900}
	if !adapter.HasEnchantEffect(proc.EffectId) {
		t.Fatal("expected registered Crusader enchant")
	}
	pseudo := &adapter.Enchant{EffectId: 100003, PseudoStats: []float64{1}}
	flat := &adapter.Enchant{EffectId: 100004, WeaponDamage: 1}
	profession := &adapter.Enchant{EffectId: 100005, Stats: []float64{4}, RequiredProfession: 1}
	got := remaining([]*adapter.Enchant{weak, strong, proc, pseudo, flat, profession})
	if slices.Contains(got, weak) || len(got) != 5 || dominates(profession, strong) {
		t.Fatalf("remaining options: %v", got)
	}
}

func TestBuildScreenAndPromotion(t *testing.T) {
	r := classifyBuilds([]float64{96, 100, 97}, 3)
	if !slices.Equal(r.order, []int{1, 2, 0}) || !slices.Equal(r.screened, []bool{true, false, false}) {
		t.Fatal(r)
	}
	full := Metrics{DPS: adapter.Estimate{Mean: 100, Error95: .1}}
	local := full
	local.DPS.Mean = 100.01
	if promotes(local, full) {
		t.Fatal("promoted a tie")
	}
	local.DPS.Mean = 101
	if !promotes(local, full) {
		t.Fatal("missed a winning screened build")
	}
}

func TestLocalSearchSetAndIncumbent(t *testing.T) {
	head := &pool.Item{Gear: &adapter.GearItem{Id: 12640}}
	hood := &pool.Item{Gear: &adapter.GearItem{Id: 22267, SetId: 1}}
	neck := &pool.Item{Gear: &adapter.GearItem{Id: 15411}}
	amulet := &pool.Item{Gear: &adapter.GearItem{Id: 22403, SetId: 1}}
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{0: {head, hood}, 1: {neck, amulet}}}
	var start, win loadout
	start[0], start[1] = piece{ItemKey: head.Key()}, piece{ItemKey: neck.Key()}
	win[0], win[1] = piece{ItemKey: hood.Key()}, piece{ItemKey: amulet.Key()}
	for _, want := range []loadout{start, win} {
		score := func(g loadout) float64 {
			if g == want {
				return 130
			}
			if g == start {
				return 100
			}
			return 80
		}
		e := fixtureEngine(t, full, score)
		e.policy = &config.SearchPolicy{Local: config.LocalSearch{Seeds: 1, Rounds: 3, SetCombos: 1}, Search: config.Search{WeaponsPerHand: 1, ScreenErrorPct: 1}}
		for _, h := range []*pool.Item{head, hood} {
			for _, n := range []*pool.Item{neck, amulet} {
				g := start
				g[0].ItemKey = h.Key()
				g[1].ItemKey = n.Key()
				e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: score(g)}}}
			}
		}
		rows, err := e.localSearch(start, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{0: {hood}}})
		if err != nil || len(rows) == 0 || rows[0].gear != want {
			t.Fatalf("local search: %v, %v", rows, err)
		}
	}
}

func TestLocalSearchFindsKnockOnSwap(t *testing.T) {
	head := &pool.Item{Gear: &adapter.GearItem{Id: 12640}}
	hood := &pool.Item{Gear: &adapter.GearItem{Id: 22267}}
	neck := &pool.Item{Gear: &adapter.GearItem{Id: 15411}}
	amulet := &pool.Item{Gear: &adapter.GearItem{Id: 22403}}
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{0: {head, hood}, 1: {neck, amulet}}}
	var start, want loadout
	start[0].ItemKey, start[1].ItemKey = head.Key(), neck.Key()
	want[0].ItemKey, want[1].ItemKey = hood.Key(), amulet.Key()
	score := func(g loadout) float64 {
		if g == want {
			return 120
		}
		if g[0] == want[0] {
			return 110
		}
		if g == start {
			return 100
		}
		return 90
	}
	e := fixtureEngine(t, full, score)
	e.policy = &config.SearchPolicy{Local: config.LocalSearch{Seeds: 1, Rounds: 1, SetCombos: 1}, Search: config.Search{WeaponsPerHand: 1, ScreenErrorPct: 1}}
	for _, h := range []*pool.Item{head, hood} {
		for _, n := range []*pool.Item{neck, amulet} {
			g := start
			g[0].ItemKey = h.Key()
			g[1].ItemKey = n.Key()
			e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: score(g)}}}
		}
	}
	rows, err := e.localSearch(start, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{0: {hood}}})
	if err != nil || len(rows) == 0 || rows[0].gear != want {
		t.Fatalf("knock-on swap missed: %v, %v", rows, err)
	}
}
