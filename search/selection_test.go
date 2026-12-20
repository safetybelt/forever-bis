package search

import (
	"math"
	"slices"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/rank"
)

func TestAlternativesSelection(t *testing.T) {
	// IDs are in pool order. Three tied raid helms occupy the overall screen;
	// Horde, professions and multi-source helms exercise independent cutoffs.
	const enchant = 8691
	ids := []int32{11729, 11735, 12427, 12587, 12640, 13404, 16707, 16727, 16731, 20521, 226860, 226869}
	scores := []float64{200, 200, 200, 200, 175, 170, 165, 160, 120, 110, 105, 101}
	tailoring := pool.Restriction{Kind: pool.ProfessionRestriction, Profession: "Tailoring"}
	alliance := pool.Restriction{Kind: pool.FactionSourceRestriction, Faction: adapter.Alliance}
	horde := pool.Restriction{Kind: pool.FactionRestriction, Faction: adapter.Horde}
	items := make([]*pool.Item, len(ids))
	scoreByID := map[int32]float64{}
	for i, id := range ids {
		it := &pool.Item{Gear: &adapter.GearItem{Id: id}, Sources: []adapter.ItemSource{{Category: adapter.SourceRaid}}, Restrictions: []pool.Restriction{tailoring}}
		switch {
		case i <= 3:
			it.Restrictions = append(it.Restrictions, alliance)
		case i <= 5:
			it.Restrictions = append(it.Restrictions, horde)
		case i == 6:
			it.Restrictions = nil
		case i == 7:
			it.Sources = []adapter.ItemSource{{Category: adapter.SourceCrafted}, {Category: adapter.SourceQuest}}
		case i == 8:
			it.Sources = []adapter.ItemSource{{Category: adapter.SourceQuest}, {Category: adapter.SourceUnknown}}
		}
		items[i] = it
		scoreByID[id] = scores[i]
	}
	const slot adapter.ItemSlot = 0
	for _, fast := range []bool{true, false} {
		e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: items}}, nil)
		e.selection = config.Alternatives{Top: 2, PerSource: 2, ScreenMargin: 1}
		if fast {
			e.policy = &config.SearchPolicy{}
		}
		for _, id := range ids {
			e.all.enchants[slot][id] = []*adapter.Enchant{{EffectId: enchant}}
		}
		var winner loadout
		winner[slot] = piece{items[0].Key(), enchant}
		sim := &alternativeSim{weaponRanking: weaponRanking{score: func(g loadout) float64 {
			if g[slot].ID == 0 {
				return 100
			}
			score := scoreByID[g[slot].ID]
			if g[slot].enchant == 0 {
				return score - 20
			}
			return score
		}}}
		e.sims = sim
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
		if got := report.AlternativeSlots[slot.String()]; got.Candidates != len(ids) || math.Abs(got.FloorPct+40) > 1e-9 {
			t.Fatalf("fast=%v slot summary %+v", fast, got)
		}
		var published []int32
		for _, row := range report.Alternatives[slot.String()] {
			published = append(published, row.Item.ID)
			g := winner
			g[slot] = piece{pool.ItemKey{ID: row.Item.ID}, row.Item.Enchant}
			if !slices.Contains(sim.measured, g) {
				t.Fatalf("unmeasured row %+v", row)
			}
		}
		if !slices.Equal(published, ids[4:8]) {
			t.Errorf("fast=%v published IDs %v, want %v", fast, published, ids[4:8])
		}
		if got := report.Best.Gear[0].Identical; len(got) != 3 || got[0].ID != ids[1] || got[1].ID != ids[2] || got[2].ID != ids[3] {
			t.Fatalf("fast=%v BiS identical members %v", fast, got)
		}
		if len(report.Restricted) != 2 || report.Restricted[0].Best == nil || report.Restricted[1].Best == nil || report.Restricted[0].Best.Item.ID != ids[6] || report.Restricted[1].Best.Item.ID != ids[4] {
			t.Fatalf("best without: %+v", report.Restricted)
		}
		measured := map[int32]int{}
		for _, g := range sim.measured {
			measured[g[slot].ID]++
		}
		if measured[0] != 1 || measured[ids[0]] != 2 {
			t.Fatalf("unexpected floor calls %v", measured)
		}
		for i, id := range ids[1:] {
			// All+raid+Alliance return the three ties. Horde adds its two
			// leaders and its margin row. Source screens also return the floor item.
			want := 0
			if i < 8 {
				want = 1
			}
			if fast && measured[id] != want {
				t.Errorf("unexpected finalist %d calls: %v", id, measured)
			}
			if !fast && measured[id] == 0 {
				t.Errorf("exhaustive missed %d", id)
			}
		}
	}
}

func TestGroupCutoffCountsDistinctSuffixes(t *testing.T) {
	const slot = adapter.MainHand
	const weaponID = 15278
	var items []*pool.Item
	group := selectionGroup{size: 1, candidates: 3}
	for _, suffix := range []int32{12907, 12918, 12919} {
		item := &pool.Item{Gear: &adapter.GearItem{Id: weaponID}, SuffixID: suffix}
		items = append(items, item)
		for _, enchant := range []int32{0, 1900, 2563} {
			var g loadout
			g[slot] = piece{item.Key(), enchant}
			group.variants = append(group.variants, g)
		}
	}
	// Every enchant on the leader beats every enchant on the next suffix.
	// The margin still has to admit that second suffix, with its best enchant.
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: items}}, func(g loadout) float64 {
		return 1000 - float64(g[slot].SuffixID-12907)*10 + float64(g[slot].enchant)/1000
	})
	e.selection = config.Alternatives{Top: 1, PerSource: 1, ScreenMargin: 1}
	e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1}}
	for _, chunked := range []bool{false, true} {
		ranker := e.sims.(*weaponRanking)
		ranker.batches = nil
		if chunked {
			session := adapter.SimulationSession{Directory: t.TempDir(), MaxCall: 7 * time.Second, BulkPerIteration: time.Millisecond}
			closeSession, err := session.Install()
			if err != nil {
				t.Fatal(err)
			}
			defer closeSession()
		}
		rows, err := e.rankDistinct(slot, group.variants, 2, e.rankAlternativeScreen, enchantEquivalence{})
		if err != nil || len(rows) != 2 {
			t.Fatalf("rows %v, error %v", rows, err)
		}
		for i, row := range rows {
			if row.gear[slot] != (piece{items[i].Key(), 2563}) {
				t.Errorf("finalist %d: %+v", i, row.gear[slot])
			}
		}
		wantBatches := 1
		if chunked {
			wantBatches = 4
			for _, batch := range ranker.batches[:len(ranker.batches)-1] {
				seen := map[pool.ItemKey]bool{}
				for _, g := range batch {
					if seen[g[slot].ItemKey] {
						t.Fatal("repeated suffix in a budget partition")
					}
					seen[g[slot].ItemKey] = true
				}
			}
		}
		if len(ranker.batches) != wantBatches {
			t.Fatalf("got %d bulk requests, want %d", len(ranker.batches), wantBatches)
		}
		// Exercise the complete group screen as well, including its lookahead.
		finalists, err := e.screenGroup(slot, &group, 1000)
		if err != nil || !slices.Equal(finalists, rows) {
			t.Fatalf("group finalists %v, error %v", finalists, err)
		}
	}
}

// Six raid helms, five alternatives tied with the winner, two initial finalists.
func TestGroupScreenPublishesEveryBiSTie(t *testing.T) {
	const slot adapter.ItemSlot = 0
	var items []*pool.Item
	for _, id := range []int32{11729, 11735, 12427, 12587, 12640, 13404} {
		items = append(items, &pool.Item{Gear: &adapter.GearItem{Id: id}, Sources: []adapter.ItemSource{{Category: adapter.SourceRaid}}})
	}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: items}}, nil)
	e.selection = config.Alternatives{Top: 1, PerSource: 1, ScreenMargin: 1}
	e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1}}
	// Distinct screened scores are all within the BiS cutoff. Distinct TPS
	// measurements keep every tie as its own published row.
	sim := &alternativeSim{weaponRanking: weaponRanking{score: func(g loadout) float64 { return 99 + float64(g[slot].ID-11735)/10000 }}}
	e.sims = sim
	for i, item := range items {
		var g loadout
		g[slot] = piece{ItemKey: item.Key()}
		e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: 100}, TPS: adapter.Estimate{Mean: float64(i)}}}
	}
	var winner loadout
	winner[slot] = piece{ItemKey: items[0].Key()}
	e.measured[loadout{}] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: 50}}}
	swaps, err := e.alternatives(winner, nil)
	if err != nil {
		t.Fatal(err)
	}
	report, err := e.report("fixture", winner, nil, swaps, true)
	if err != nil {
		t.Fatal(err)
	}
	rows := report.Alternatives[slot.String()]
	if len(rows) != 5 {
		t.Fatalf("published %d ties, want all five", len(rows))
	}
	for i, row := range rows {
		if !row.Change.Tie || row.Item.ID != items[i+1].Key().ID {
			t.Errorf("tie %d = %+v", i, row)
		}
	}
	// Even the lowest finalist is exactly one screen error below BiS.
	if !slices.Equal(sim.finalists, []int32{2, 4, 5, 2, 4, 5}) {
		t.Fatalf("group screen sizes = %v, want 2, 4, 5 for all and source, with both factions reusing all", sim.finalists)
	}
	// The same widening must work when all five finalists cannot fit in
	// one bulk call. The initial two finalists still fit normally.
	session := adapter.SimulationSession{Directory: t.TempDir(), MaxCall: 5 * time.Second, BulkPerIteration: time.Millisecond}
	closeSession, err := session.Install()
	if err != nil {
		t.Fatal(err)
	}
	defer closeSession()
	sim.batches, sim.finalists = nil, nil
	swaps, err = e.alternatives(winner, nil)
	if err != nil || len(swaps) != 5 {
		t.Fatalf("budgeted screen measured %d ties, %v", len(swaps), err)
	}
	for i, batch := range sim.batches {
		if adapter.BulkNeedsChunks(len(batch), int(sim.finalists[i]), 1) {
			t.Errorf("over-budget screen of %d candidates for %d finalists", len(batch), sim.finalists[i])
		}
	}

}

func TestLongCooldownFloorAndIdenticalGroups(t *testing.T) {
	const slot = adapter.Trinket1
	const ordinaryID = 11815
	scores := map[int32]float64{0: 100, ordinaryID: 130, 7734: 130, 10725: 145, 13164: 145, 16022: 85, 260819: 100}
	for _, exhaustive := range []bool{false, true} {
		full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: {{Gear: &adapter.GearItem{Id: ordinaryID}}}}, LongCooldown: map[adapter.ItemSlot][]*pool.Item{}}
		for _, id := range []int32{7734, 10725, 13164, 16022, 260819} {
			item := &pool.Item{Gear: &adapter.GearItem{Id: id}, OnUseCooldownSeconds: 1800}
			full.LongCooldown[slot] = append(full.LongCooldown[slot], item)
		}
		e := fixtureEngine(t, full, nil)
		e.id = "warrior/cooldown"
		if !exhaustive {
			e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1}}
		}
		sim := &alternativeSim{weaponRanking: weaponRanking{score: func(g loadout) float64 { return scores[g[slot].ID] }}}
		e.sims = sim
		var winner loadout
		winner[slot] = piece{ItemKey: pool.ItemKey{ID: ordinaryID}}
		best := Set{Metrics: Metrics{scenario: e.id, DPS: adapter.Estimate{Mean: 130, Samples: 100}}}
		rows, err := e.longCooldownRows(winner, best, slot, full.LongCooldown[slot], Metrics{DPS: adapter.Estimate{Mean: 100}})
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 2 || rows[0].Item.ID != 10725 || !rows[0].BetterThanBiS || len(rows[0].Item.Identical) != 1 || rows[0].Item.Identical[0].ID != 13164 || rows[0].Item.Identical[0].LongCooldownSeconds != 1800 || rows[1].Item.ID != 7734 || !rows[1].Change.Tie || rows[1].BetterThanBiS {
			t.Fatalf("exhaustive=%t: %+v", exhaustive, rows)
		}
		if exhaustive {
			if len(sim.batches) != 0 || len(sim.measured) != 5 {
				t.Errorf("exhaustive screen/measure counts: %d/%d", len(sim.batches), len(sim.measured))
			}
		} else if len(sim.batches) != 1 || len(sim.batches[0]) != 5 || len(sim.measured) != 4 || slices.ContainsFunc(sim.measured, func(g loadout) bool { return g[slot].ID == 16022 }) {
			t.Error("screen must measure candidates at the floor but drop those clearly below it")
		}
	}
}

type cooldownProfessionSim struct {
	alternativeSim
	bulkPair professions
}

func (s *cooldownProfessionSim) bulk(r rank.Bulk, gear []*adapter.EquipmentSpec) ([]rank.Result, error) {
	player := r.Settings.Player
	s.bulkPair = professions{player.Profession1, player.Profession2}
	return s.alternativeSim.bulk(r, gear)
}

func (s *cooldownProfessionSim) loadout(_ string, settings *adapter.Settings, _ config.Ranking) (adapter.DPSMeasurement, error) {
	g := fromProto(settings.Player.Equipment)
	s.measured = append(s.measured, g)
	score := 80.0
	tailoring, _ := adapter.ParseProfession("Tailoring")
	if settings.Player.Profession2 == tailoring {
		score = 150
	}
	return adapter.DPSMeasurement{RankMetrics: adapter.RankMetrics{DPS: adapter.Estimate{Mean: score, Samples: 100}}}, nil
}

func TestLongCooldownScreenUsesEffectiveProfessions(t *testing.T) {
	const slot = adapter.Trinket1
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{}}, nil)
	e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1}}
	e.base.Player.Profession1, _ = adapter.ParseProfession("Enchanting")
	e.base.Player.Profession2, _ = adapter.ParseProfession("Tailoring")
	engineering, _ := adapter.ParseProfession("Engineering")
	var items []*pool.Item
	for _, id := range []int32{7734, 10725, 16022} {
		item := &pool.Item{Gear: &adapter.GearItem{Id: id}, OnUseCooldownSeconds: 1800}
		if id != 7734 {
			item.Restrictions = []pool.Restriction{{Kind: pool.ProfessionRestriction, Profession: "Engineering"}}
		}
		items = append(items, item)
	}
	sim := &cooldownProfessionSim{alternativeSim: alternativeSim{weaponRanking: weaponRanking{score: func(loadout) float64 { return 80 }}}}
	e.sims = sim
	rows, err := e.longCooldownRows(loadout{}, Set{Metrics: Metrics{DPS: adapter.Estimate{Mean: 120, Samples: 100}}}, slot, items, Metrics{DPS: adapter.Estimate{Mean: 100}})
	if err != nil {
		t.Fatal(err)
	}
	if len(sim.batches) != 1 || len(sim.batches[0]) != 2 || !slices.Contains(sim.bulkPair[:], engineering) {
		t.Fatalf("unexpected bulk screen: pair %v, batches %v", sim.bulkPair, sim.batches)
	}
	if len(sim.measured) != 1 || sim.measured[0][slot].ID != 7734 || len(rows) != 1 || rows[0].Item.ID != 7734 || !rows[0].BetterThanBiS {
		t.Fatalf("expected the Tailoring swap to advance directly and beat BiS: %+v", rows)
	}
}
