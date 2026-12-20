package search

import (
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
)

func TestAuditDroppedRowsAndPreviousBiS(t *testing.T) {
	const mh, oh = adapter.MainHand, adapter.OffHand
	staff := fixtureWeapon(t, 647, "TwoHand", "Staff")
	ax := fixtureWeapon(t, 871, "OneHand", "Axe")
	left := fixtureWeapon(t, 15278, "TwoHand", "Staff")
	oldMain := fixtureWeapon(t, 22384, "OneHand", "Mace")
	shield := fixtureWeapon(t, 15805, "OffHand", "OffHand")
	oldShield := fixtureWeapon(t, 19366, "OffHand", "OffHand")
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{mh: {staff, ax, left, oldMain}, oh: {shield, oldShield}}}
	var winner, pair, oldPair, missing, other loadout
	winner[mh].ItemKey = staff.Key()
	pair[mh].ItemKey, pair[oh].ItemKey = ax.Key(), shield.Key()
	oldPair = pair
	oldPair[oh].ItemKey = oldShield.Key()
	missing[mh].ItemKey = left.Key()
	other = pair
	other[mh].ItemKey = oldMain.Key()
	score := func(g loadout) float64 {
		switch g {
		case winner:
			return 100
		case pair:
			return 90
		case oldPair:
			return 97
		case missing:
			return 102
		case other:
			return 88
		}
		return 40
	}
	e := fixtureEngine(t, full, nil)
	e.bestPair = pair
	e.selection = config.Alternatives{Top: 1, PerSource: 1}
	e.selected.BySlot = map[adapter.ItemSlot][]*pool.Item{mh: {staff, ax, oldMain}, oh: {shield, oldShield}}
	sim := &differentialSim{weaponRanking: weaponRanking{score: score}, precise: score}
	e.sims = sim
	if _, err := e.measure(winner); err != nil {
		t.Fatal(err)
	}
	entry := func(slot adapter.ItemSlot, g loadout) Item { return e.all.entry(slot, g[slot]) }
	row := func(g loadout) Alternative {
		r := Alternative{Item: entry(mh, g), Metrics: Metrics{DPS: adapter.Estimate{Mean: score(g)}}}
		if g[oh].ID != 0 {
			p := entry(oh, g)
			r.PairedWith = &p
		}
		return r
	}
	prev := BuildSearch{Best: Set{Gear: []Item{entry(mh, missing)}}, Alternatives: map[string][]Alternative{mh.String(): {row(missing), row(oldPair), row(other)}}}
	cur := BuildSearch{Alternatives: map[string][]Alternative{mh.String(): {row(pair), row(other)}}}
	// The old enchanted version still needs a measurement even when the item
	// and partner appear in the current rows.
	for _, en := range adapter.LoadItemDatabase().Enchants {
		if en.EffectId == 1900 {
			e.all.enchants[mh][oldMain.Key().ID] = []*adapter.Enchant{en}
			break
		}
	}
	enchanted := other
	enchanted[mh].enchant = 1900
	prev.Alternatives[mh.String()] = append(prev.Alternatives[mh.String()], row(enchanted))
	entries, err := e.auditBuild("arms", prev, cur, winner)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 || !entries[0].Miss || !entries[1].Miss || !entries[1].LeftPool || !entries[2].Miss || entries[2].Original.DPS.Mean != 97 || entries[2].Optimized.DPS.Mean != 90 || !slices.Contains(sim.calls, enchanted) || entries[3].Miss || entries[3].LeftPool {
		t.Fatalf("wrong audits or extra measurements: %+v", entries)
	}
}

func TestArmsReplayReportsAllWeaponRowChanges(t *testing.T) {
	const slot = adapter.MainHand
	ax := fixtureWeapon(t, 871, "OneHand", "Axe")
	sword := fixtureWeapon(t, 22384, "OneHand", "Mace")
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: {ax, sword}}}, nil)
	a := Alternative{Item: Item{ID: 871}, Change: Change{DPSPct: -3}}
	b := Alternative{Item: Item{ID: 22384}, Change: Change{DPSPct: 1, ErrorPct: .1}}
	old := BuildSearch{Alternatives: map[string][]Alternative{slot.String(): {a, b}}}
	newRows := BuildSearch{Alternatives: map[string][]Alternative{slot.String(): {b, a}}}
	diffs := e.compareWeaponRows(loadout{}, old, newRows).Differences
	groups := e.selectionGroups(ax, nil, nil)
	if len(diffs) != 2*len(groups) {
		t.Fatalf("got %d differences for %d groups", len(diffs), len(groups))
	}
	for i, d := range diffs {
		if _, ok := groups[d.Group]; !ok || d.Promotion != (i < len(groups)) || d.Old.Item.ID == d.New.Item.ID {
			t.Fatalf("incorrect replay difference %+v", d)
		}
	}
	if r := e.compareWeaponRows(loadout{}, old, old); len(r.Differences) != 0 {
		t.Fatalf("identical selectors reported %+v", r)
	}
}
func TestAuditPublishedEnchantAndPairedCutoff(t *testing.T) {
	for _, oldMean := range []float64{90, 98, 99, 99.5} {
		const slot = adapter.MainHand
		var items []*pool.Item
		for _, id := range []int32{647, 871, 15278, 22384} {
			items = append(items, fixtureWeapon(t, id, "TwoHand", "Staff"))
		}
		e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: items}}, nil)
		e.id = "fixture/paired-audit"
		e.selection = config.Alternatives{Top: 2, PerSource: 2}
		for _, en := range adapter.LoadItemDatabase().Enchants {
			if en.EffectId == 1900 {
				e.all.enchants[slot][15278] = []*adapter.Enchant{en}
				break
			}
		}
		var winner loadout
		winner[slot].ID = 647
		calls := map[piece]int{}
		e.sims = fixedFixtureSim{load: func(_ string, settings *adapter.Settings, _ config.Ranking) (adapter.DPSMeasurement, error) {
			p := fromProto(settings.Player.Equipment)[slot]
			calls[p]++
			mean := map[int32]float64{647: 100, 15278: 99, 871: 95, 22384: 95.1}[p.ID]
			if p.enchant == 1900 {
				mean = oldMean
			}
			return adapter.DPSMeasurement{RankMetrics: adapter.RankMetrics{DPS: adapter.Estimate{Mean: mean, Error95: 4, Samples: 4}}, Iterations: []float64{mean - 4, mean + 4, mean - 4, mean + 4}}, nil
		}}
		if _, err := e.measure(winner); err != nil {
			t.Fatal(err)
		}
		row := func(id, enchant int32, mean float64) Alternative {
			return Alternative{Item: e.all.entry(slot, piece{pool.ItemKey{ID: id}, enchant}), Metrics: Metrics{DPS: adapter.Estimate{Mean: mean, Error95: 4, Samples: 4}}}
		}
		old := BuildSearch{Best: Set{Gear: []Item{e.all.entry(slot, winner[slot])}}, Alternatives: map[string][]Alternative{slot.String(): {row(15278, 1900, oldMean), row(22384, 0, 95.1)}}}
		current := BuildSearch{Alternatives: map[string][]Alternative{slot.String(): {row(15278, 0, 99), row(871, 0, 95)}}}
		got, err := e.auditBuild("paired", old, current, winner)
		if err != nil || len(got) != 3 {
			t.Fatalf("audit %v: %+v", err, got)
		}
		if got[1].Original == nil || got[1].Optimized == nil || got[1].Miss != (oldMean > 99) || got[1].Original.DPS.Mean != oldMean || got[1].Optimized.DPS.Mean != 99 {
			t.Fatalf("published enchant flagged: %+v", got[1])
		}
		if !got[2].Miss || calls[piece{ItemKey: pool.ItemKey{ID: 871}}] != 1 {
			t.Fatalf("paired cutoff miss %+v; calls %v", got[2], calls)
		}
	}
}
