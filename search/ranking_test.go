package search

import (
	"cmp"
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/rank"
	"google.golang.org/protobuf/encoding/protojson"
)

type weaponRanking struct {
	liveSimulations
	slot    adapter.ItemSlot
	score   func(loadout) float64
	batches [][]loadout
}

func (w *weaponRanking) bulk(r rank.Bulk, gear []*adapter.EquipmentSpec) ([]rank.Result, error) {
	var batch []loadout
	var rows []rank.Result
	for i, spec := range gear {
		g := fromProto(spec)
		batch = append(batch, g)
		weapon := g[w.slot]
		score := float64(g[0].ID*10 + weapon.SuffixID + weapon.enchant)
		if w.score != nil {
			score = w.score(g)
		}
		rows = append(rows, rank.Result{Index: i, Metrics: adapter.RankMetrics{DPS: adapter.Estimate{Mean: score}}})
	}
	w.batches = append(w.batches, batch)
	slices.SortStableFunc(rows, func(a, b rank.Result) int { return cmp.Compare(b.Metrics.DPS.Mean, a.Metrics.DPS.Mean) })
	return rows[:min(len(rows), int(r.Config.Finalists))], nil
}

func TestWeaponRankingIncludesEveryParentAndEnchant(t *testing.T) {
	for _, slot := range []adapter.ItemSlot{adapter.MainHand, adapter.OffHand} {
		base := &adapter.Settings{}
		if err := protojson.Unmarshal([]byte(`{"player":{}}`), base); err != nil {
			t.Fatal(err)
		}
		heads := []*pool.Item{{Gear: &adapter.GearItem{Id: 1}}, {Gear: &adapter.GearItem{Id: 2}}}
		items := []*pool.Item{{Gear: &adapter.GearItem{Id: 3}, SuffixID: 4}, {Gear: &adapter.GearItem{Id: 3}, SuffixID: 5}}
		c := indexPool(pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{0: heads, slot: items}})
		c.enchants[slot][3] = []*adapter.Enchant{{EffectId: 8}}
		sims := &weaponRanking{slot: slot}
		e := engine{base: base, all: &c, sims: sims, cfg: config.Ranking{Finalists: 2}}
		var beam []contender
		for _, head := range heads {
			var g loadout
			g[0] = piece{ItemKey: head.Key()}
			beam = append(beam, contender{gear: g})
		}
		rows, err := e.rankSlot(beam, slot, items)
		if err != nil || len(rows) != 2 || len(sims.batches) != 3 {
			t.Fatalf("%s: %d rankings, %d finalists, %v", slot, len(sims.batches), len(rows), err)
		}
		for i, parent := range beam {
			batch := sims.batches[i]
			if len(batch) != 5 || !slices.Contains(batch, parent.gear) {
				t.Fatalf("%s: missing incumbent or variants in parent %d", slot, i)
			}
			for _, it := range items {
				for _, enchant := range []int32{0, 8} {
					want := parent.gear
					want[slot] = piece{ItemKey: it.Key(), enchant: enchant}
					if !slices.Contains(batch, want) {
						t.Fatalf("%s: missing item %+v, enchant %d in parent %d", slot, it.Key(), enchant, i)
					}
				}
			}
		}
		best := rows[0].gear
		if len(sims.batches[2]) != 4 || best[0].ID != 2 || best[slot] != (piece{ItemKey: items[1].Key(), enchant: 8}) {
			t.Fatalf("%s: incorrect merged finalists %+v", slot, rows)
		}
	}
}

func fixtureEngine(t *testing.T, full pool.Pool, score func(loadout) float64) *engine {
	t.Helper()
	base := &adapter.Settings{}
	if err := protojson.Unmarshal([]byte(`{"player":{"class":"ClassWarrior","race":"RaceOrc","dpsWarrior":{"options":{"classOptions":{}}}},"encounter":{"duration":20,"targets":[{"level":63}]}}`), base); err != nil {
		t.Fatal(err)
	}
	c := indexPool(full)
	return &engine{selection: config.Alternatives{Top: 5, PerSource: 3, ScreenMargin: 2}, all: &c, selected: full, base: base, measured: map[loadout]measurement{}, sims: &weaponRanking{score: score}, cfg: config.Ranking{Finalists: 1}}
}

func TestSearchScoresWeaponPairsBeforeNarrowing(t *testing.T) {
	twoHand := &pool.Item{Gear: &adapter.GearItem{}}
	if err := protojson.Unmarshal([]byte(`{"id":647,"handType":"HandTypeTwoHand"}`), twoHand.Gear); err != nil {
		t.Fatal(err)
	}
	main := &pool.Item{Gear: &adapter.GearItem{Id: 22384}}
	off := &pool.Item{Gear: &adapter.GearItem{Id: 871}}
	score := func(g loadout) float64 {
		if g[adapter.MainHand].ID == twoHand.Gear.Id {
			return 100
		}
		if g[adapter.MainHand].ID == 0 || g[adapter.OffHand].ID == 0 {
			return 60
		}
		return 120
	}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{
		adapter.MainHand: {twoHand, main}, adapter.OffHand: {off},
	}}, score)
	var seed, pair loadout
	seed[adapter.MainHand] = piece{ItemKey: twoHand.Key()}
	pair[adapter.MainHand], pair[adapter.OffHand] = piece{ItemKey: main.Key()}, piece{ItemKey: off.Key()}
	for _, g := range []loadout{seed, pair} {
		e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: score(g)}}}
	}
	rows, err := e.search(seed, nil)
	if err != nil || len(rows) == 0 || rows[0].gear != pair {
		t.Fatalf("one-finalist search from a two-hander: %v, %v", rows, err)
	}
	e.policy = &config.SearchPolicy{Local: config.LocalSearch{Seeds: 1, Rounds: 1, SetCombos: 1}, Search: config.Search{WeaponsPerHand: 2, ScreenErrorPct: 1}}
	rows, err = e.localSearch(seed, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{adapter.MainHand: {main}}}, nil)
	if err != nil || len(rows) == 0 || rows[0].gear != pair {
		t.Fatalf("local search missed weapon pair: %v,%v", rows, err)
	}
}

func TestWithoutBonusKeepsMeasuredSwapAndRefinesIt(t *testing.T) {
	const name = "Fixture (2pc)"
	head := &pool.Item{Gear: &adapter.GearItem{Id: 12640, SetName: "Fixture"}}
	hood := &pool.Item{Gear: &adapter.GearItem{Id: 22267}}
	neck := &pool.Item{Gear: &adapter.GearItem{Id: 15411, SetName: "Fixture"}}
	otherNeck := &pool.Item{Gear: &adapter.GearItem{Id: 22403}}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{
		0: {head, hood}, 1: {neck, otherNeck},
	}}, func(loadout) float64 { return 1 }) // Tied bulk scores keep the beam's first candidate.
	var winner loadout
	winner[0], winner[1] = piece{ItemKey: head.Key()}, piece{ItemKey: neck.Key()}
	seed := e.all.seed(winner, bonusLimit{"Fixture", 2})
	swap := e.all.swapItem(winner, 0, hood)
	improvement := e.all.swapItem(swap, 1, otherNeck)
	for _, h := range []piece{winner[0], swap[0]} {
		for _, n := range []piece{{}, winner[1], improvement[1]} {
			var g loadout
			g[0], g[1] = h, n
			e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: 75}}}
		}
	}
	for g, dps := range map[loadout]float64{winner: 150, seed: 90, swap: 100, improvement: 110} {
		e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: dps}}}
	}
	e.measured[winner] = measurement{metrics: e.measured[winner].metrics, sets: []string{name}}
	breaking := e.bestBreakingSwaps(winner, []swapResult{{slot: 0, contender: contender{swap, 100}}})
	row, err := e.withoutBonus(name, winner, e.measured[winner].metrics, breaking[name])
	if err != nil || row.Best.Metrics.DPS.Mean != 110 {
		t.Fatalf("expected refined 110 DPS without the bonus: %+v, %v", row, err)
	}
}
