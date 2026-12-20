package search

import (
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
)

func TestEnchantDominance(t *testing.T) {
	weak := &adapter.Enchant{EffectId: 100001, UnitStats: &adapter.UnitStats{Stats: []float64{1}}}
	strong := &adapter.Enchant{EffectId: 100002, UnitStats: &adapter.UnitStats{Stats: []float64{2}}}
	proc := &adapter.Enchant{EffectId: 1900}
	if !adapter.HasEnchantEffect(proc.EffectId) {
		t.Fatal("expected registered Crusader enchant")
	}
	pseudo := &adapter.Enchant{EffectId: 100003, UnitStats: &adapter.UnitStats{PseudoStats: []float64{1}}}
	flat := &adapter.Enchant{EffectId: 100004, WeaponDamage: 1}
	profession := &adapter.Enchant{EffectId: 100005, UnitStats: &adapter.UnitStats{Stats: []float64{4}}, RequiredProfession: 1}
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

func TestScreenedBuildsUseBestFullSearch(t *testing.T) {
	base := fixtureEngine(t, pool.Pool{}, nil).base
	builds := []config.TalentBuild{{ID: "full", Settings: base}, {ID: "narrow", Settings: base}, {ID: "significant", Settings: base}}
	screen := classifyBuilds([]float64{100, 90, 80}, 3)
	var calls []string
	runs, winner, err := searchTalentBuilds(builds, screen, func(b config.TalentBuild, local bool) (*buildRun, error) {
		calls = append(calls, b.ID)
		score, item := 100.0, int32(1)
		if local {
			if seed := fromProto(b.Settings.Player.Equipment)[0].ID; seed != 1 {
				t.Errorf("%s started from item %d, want the full winner's item 1", b.ID, seed)
			}
			score, item = 100.1, 2
			if b.ID == "significant" {
				score = 100.2 // Significant against 100, within the margin against 100.1.
			}
		}
		run := &buildRun{}
		run.best[0].ID = item
		run.report.Best.Metrics.DPS = adapter.Estimate{Mean: score, Error95: .1}
		return run, nil
	})
	if err != nil || !slices.Equal(calls, []string{"full", "narrow", "significant", "significant"}) {
		t.Fatalf("searches %v, error %v", calls, err)
	}
	if winner != 2 || runs[2].report.Best.Metrics.DPS.Mean != 100.2 || runs[2].best[0].ID != 2 || !runs[1].report.Screened || runs[2].report.Screened {
		t.Fatalf("published build %d, screened flags %v, %v", winner, runs[1].report.Screened, runs[2].report.Screened)
	}
}

func TestPromotionsUseOriginalBestFullWinner(t *testing.T) {
	base := fixtureEngine(t, pool.Pool{}, nil).base
	builds := []config.TalentBuild{{ID: "leader", Settings: base}, {ID: "best-full", Settings: base}, {ID: "first", Settings: base}, {ID: "second", Settings: base}}
	screen := classifyBuilds([]float64{100, 99, 80, 70}, 3)
	var promoted []string
	runs, winner, err := searchTalentBuilds(builds, screen, func(b config.TalentBuild, local bool) (*buildRun, error) {
		scores := map[string]float64{"leader": 100, "best-full": 110, "first": 130, "second": 120}
		score := scores[b.ID]
		if local {
			if seed := fromProto(b.Settings.Player.Equipment)[0].ID; seed != 110 {
				t.Errorf("%s started from %d, want best-full item 110", b.ID, seed)
			}
		} else if b.ID == "first" || b.ID == "second" {
			promoted = append(promoted, b.ID)
			score++
		}
		run := &buildRun{}
		run.best[0].ID = int32(score)
		run.report.Best.Metrics.DPS = adapter.Estimate{Mean: score}
		return run, nil
	})
	if err != nil || !slices.Equal(promoted, []string{"first", "second"}) || winner != 2 || runs[winner].best[0].ID != 131 {
		t.Fatalf("promoted %v, winner %d, error %v", promoted, winner, err)
	}
}

func TestRefineTriesNextScreenedLeaderAfterFalsePositive(t *testing.T) {
	head := &pool.Item{Gear: &adapter.GearItem{Id: 12640}}
	neck := &pool.Item{Gear: &adapter.GearItem{Id: 15411}}
	wand := &pool.Item{Gear: &adapter.GearItem{Id: 18761}}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{
		0: {head}, 1: {neck}, adapter.Ranged: {wand},
	}}, nil)
	e.policy = &config.SearchPolicy{}
	var incumbent, falsePositive, upgrade, weaker loadout
	falsePositive[1].ItemKey = neck.Key()
	upgrade[adapter.Ranged].ItemKey = wand.Key()
	weaker[0].ItemKey = head.Key()
	screen := map[loadout]float64{incumbent: 100, falsePositive: 103, upgrade: 102, weaker: 101}
	e.sims = &weaponRanking{score: func(g loadout) float64 { return screen[g] }}
	for g, score := range map[loadout]float64{incumbent: 100, falsePositive: 99, upgrade: 101} {
		e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: score}}}
	}
	final, err := e.fastRefine(incumbent)
	if err != nil || final != upgrade {
		t.Fatalf("missed the winning ranged swap after the neck swap lost at high precision: %v, %v", final, err)
	}
	if _, measured := e.measured[weaker]; measured {
		t.Fatal("measured a lower-ranked swap after finding an improvement")
	}
}

func TestRefineTriesNextScreenedEnchantAfterFalsePositive(t *testing.T) {
	slot := adapter.MainHand
	weapon := &pool.Item{Gear: &adapter.GearItem{Id: 871}}
	var incumbent loadout
	incumbent[slot].ItemKey = weapon.Key()
	leader, runnerUp := incumbent, incumbent
	leader[slot].enchant, runnerUp[slot].enchant = 1900, 2563
	screen := map[loadout]float64{incumbent: 100, leader: 103, runnerUp: 102}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: {weapon}}},
		func(g loadout) float64 { return screen[g] })
	e.all.enchants[slot][weapon.Key().ID] = []*adapter.Enchant{{EffectId: 1900}, {EffectId: 2563}}
	e.policy = &config.SearchPolicy{Search: config.Search{RefineRounds: 1}}
	for g, dps := range map[loadout]float64{incumbent: 100, leader: 99, runnerUp: 101} {
		e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: dps, Error95: 0.2}}}
	}
	final, _, err := e.refine([]contender{{incumbent, 100}})
	if err != nil || final != runnerUp {
		t.Fatalf("refine returned enchant %d, want the 101 DPS enchant %d, error %v", final[slot].enchant, runnerUp[slot].enchant, err)
	}
}

func TestRefinePromotesHighestMeasuredAlternativeAcrossSlots(t *testing.T) {
	helm := &pool.Item{Gear: &adapter.GearItem{Id: 12640}}
	neck := &pool.Item{Gear: &adapter.GearItem{Id: 15411}}
	var incumbent, first, later, both loadout
	first[0].ItemKey, later[1].ItemKey = helm.Key(), neck.Key()
	both[0], both[1] = first[0], later[1]
	// Both single swaps lose the screen, so promotion depends on the measured rows.
	screen := map[loadout]float64{incumbent: 100, first: 99, later: 98, both: 95}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{0: {helm}, 1: {neck}}},
		func(g loadout) float64 { return screen[g] })
	e.policy = &config.SearchPolicy{Search: config.Search{RefineRounds: 2}}
	for g, dps := range map[loadout]float64{incumbent: 100, first: 101, later: 102, both: 95} {
		e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: dps, Error95: 0.2}}}
	}
	final, _, err := e.refineWithAlternatives(incumbent)
	if err != nil || final != later {
		t.Fatalf("promoted head %d, neck %d, want the 102 DPS neck swap, error %v", final[0].ID, final[1].ID, err)
	}
}

func TestRefinePromotesMeasuredRunnerUpInSameSlot(t *testing.T) {
	helm := &pool.Item{Gear: &adapter.GearItem{Id: 12640}, DisplayName: "Helm"}
	hood := &pool.Item{Gear: &adapter.GearItem{Id: 22267}, DisplayName: "Hood"}
	var incumbent, screenLeader, runnerUp loadout
	screenLeader[0].ItemKey = helm.Key()
	runnerUp[0].ItemKey = hood.Key()
	screen := map[loadout]float64{incumbent: 100, screenLeader: 103, runnerUp: 102}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{0: {helm, hood}}},
		func(g loadout) float64 { return screen[g] })
	e.id = "warrior/fury"
	e.policy = &config.SearchPolicy{Search: config.Search{RefineRounds: 2}}
	for g, dps := range map[loadout]float64{incumbent: 100, screenLeader: 99, runnerUp: 101} {
		e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: dps, Error95: 0.2}}}
	}

	final, rows, err := e.refine([]contender{{incumbent, 100}})
	if err != nil {
		t.Fatal(err)
	}
	if final != runnerUp {
		t.Fatalf("refine returned head item %d, want measured runner-up %d", final[0].ID, runnerUp[0].ID)
	}
	if len(rows) != 1 || rows[0].gear != screenLeader || rows[0].score != 99 {
		t.Fatalf("expected the losing helm as the only alternative to the hood, got %+v", rows)
	}

	e.policy.Search.RefineRounds = 1
	final, rows, err = e.refine([]contender{{incumbent, 100}})
	if err != nil {
		t.Fatal(err)
	}
	if final != incumbent || len(rows) != 2 || !slices.Contains(rows, swapResult{0, contender{screenLeader, 99}}) ||
		!slices.Contains(rows, swapResult{0, contender{runnerUp, 101}}) {
		t.Fatalf("expected the round-1 incumbent and both measured alternatives, got head %d and %v", final[0].ID, rows)
	}
	report, err := e.report("test", final, nil, rows, true)
	if err != nil {
		t.Fatal(err)
	}
	checks := report.checks
	if !slices.ContainsFunc(checks, func(c Check) bool {
		return c.Name == "local optimum" && c.Subject == "ItemSlotHead Hood" && !c.Passed
	}) {
		t.Fatalf("expected the beating hood to fail the local-optimum check, got %+v", checks)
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
		rows, err := e.localSearch(start, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{0: {hood}}}, nil)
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
	rows, err := e.localSearch(start, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{0: {hood}}}, nil)
	if err != nil || len(rows) == 0 || rows[0].gear != want {
		t.Fatalf("knock-on swap missed: %v, %v", rows, err)
	}
}

func TestExhaustiveRefineRequiresIncreasingFullSampleMean(t *testing.T) {
	const slot adapter.ItemSlot = 0
	items := []*pool.Item{
		{Gear: &adapter.GearItem{Id: 11729, Name: "A"}},
		{Gear: &adapter.GearItem{Id: 12427, Name: "B"}},
		{Gear: &adapter.GearItem{Id: 12640, Name: "C"}},
	}
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: items}}
	e := fixtureEngine(t, full, nil)
	setSamples := func(item *pool.Item, blocks ...float64) loadout {
		var g loadout
		g[slot].ItemKey = item.Key()
		var samples []float64
		var sum float64
		for _, value := range blocks {
			samples = append(samples, slices.Repeat([]float64{value}, 500)...)
			sum += 500 * value
		}
		e.measured[g] = measurement{metrics: Metrics{
			scenario: "cycle", iterations: samples,
			DPS: adapter.Estimate{Mean: sum / float64(len(samples)), Samples: int32(len(samples))},
		}}
		return g
	}
	refine := func(start, want loadout) {
		t.Helper()
		got, _, err := e.refine([]contender{{start, e.measured[start].metrics.DPS.Mean}})
		if err != nil || got != want {
			t.Fatalf("from %v got %v, want %v: %v", start[slot], got[slot], want[slot], err)
		}
	}

	a := setSamples(items[0], 100, 100)
	b := setSamples(items[1], 104, 104, 98)
	c := setSamples(items[2], 99, 99, 120, 82)
	// Check the closing edge on its own first, so a regression fails
	// immediately instead of hanging the test in the three-item loop.
	e.selected.BySlot = map[adapter.ItemSlot][]*pool.Item{slot: {items[0], items[2]}}
	refine(c, c) // A wins the shared prefix but ties C's full mean.
	setSamples(items[2], 99, 99, 120, 100)
	refine(c, c) // A's full mean is now lower.
	if !e.beats(b, a) || !e.beats(c, b) || !e.beats(a, c) {
		t.Fatal("expected significant paired wins B over A, C over B and A over C")
	}
	e.selected = full
	refine(a, c)
}

func TestShortEnchantCheckWidensOnlyAfterRejections(t *testing.T) {
	const slot = adapter.MainHand
	item := fixtureWeapon(t, 871, "OneHand", "Axe")
	for _, tc := range []struct {
		name        string
		leader      float64
		wantEnchant int32
		counts      []int32
	}{
		{"accepted leader", 103, 1900, []int32{1}},
		{"rejected leader", 99, 2563, []int32{1, 2}},
		{"incumbent leads", 90, 0, []int32{1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: {item}}}, nil)
			e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1}}
			e.cfg.Finalists = 1
			var start loadout
			start[slot].ItemKey = item.Key()
			first, second := start, start
			first[slot].enchant, second[slot].enchant = 1900, 2563
			scores := map[loadout]float64{start: 100, first: 103, second: 102}
			if tc.wantEnchant == 0 {
				scores[start] = 104
			}
			s := &alternativeSim{weaponRanking: weaponRanking{score: func(g loadout) float64 { return scores[g] }}}
			e.sims = s
			for g, m := range map[loadout]float64{start: 100, first: tc.leader, second: 101} {
				e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: m}}}
			}
			choices := []loadout{start, first, second}
			got, err := e.checkEnchants(start, choices)
			if err != nil || got[slot].enchant != tc.wantEnchant || !slices.Equal(s.finalists, tc.counts) {
				t.Fatalf("enchant %d, requested %v, error %v", got[slot].enchant, s.finalists, err)
			}
			rows, err := e.rankWith(choices, int32(len(choices)))
			if err != nil {
				t.Fatal(err)
			}
			want, err := e.firstConfirmedSwap(start, rows)
			if err != nil || got != want {
				t.Fatal("differs from full ranking", err)
			}
		})
	}
}
