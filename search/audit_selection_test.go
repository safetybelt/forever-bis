package search

import (
	"encoding/json"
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
	// A prior publication or provisional row can also name a carried pair.
	// An underfilled group must reach the same verdict through either intake.
	cur.AlternativesPolicy = 1
	e.auditRun, e.upstreamPin, e.id = "three", "fixture-pin", "warrior/arms"
	e.cfg.MaxIterations = 4
	prev.Alternatives[mh.String()] = []Alternative{row(oldPair)}
	for _, mean := range []float64{85, 97} {
		sim := &findingSim{weaponRanking: weaponRanking{score: func(g loadout) float64 {
			if g == oldPair {
				return mean
			}
			return score(g)
		}}, calls: map[loadout]int{}}
		e.sims = sim
		rows, err := e.auditBuild("arms", prev, cur, winner)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 2 {
			t.Fatal(rows)
		}
		f := rows[1]
		d := f.Groups["all"]
		if f.Miss != (mean > 90) || d.Comparator != "published_pairing" || fromProto(d.Reference) != pair || d.Gain == nil || d.Gain.Mean != mean-90 || sim.calls[oldPair] != 1 {
			t.Fatal(mean, f, d)
		}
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

// The corrupted producer takes its cutoff from the unrestricted Quest group.
// The audit receives only serialized rows and current catalog identities.
func TestIndependentIntersectionCutoffMutation(t *testing.T) {
	const slot adapter.ItemSlot = 0
	ids := []int32{11729, 11735, 12427, 12587, 12640, 13404, 16707, 16727, 16731, 20521, 220001, 220002, 220003, 220004}
	means := []float64{120, 110, 109, 108, 100, 99, 98, 104, 98, 115, 114, 113, 112, 111}
	var items []*pool.Item
	scores := map[int32]float64{0: 90}
	for i, id := range ids {
		side := adapter.Alliance
		if i >= 1 && i <= 3 {
			side = adapter.Horde
		}
		items = append(items, &pool.Item{Gear: &adapter.GearItem{Id: id}, Sources: []adapter.ItemSource{{Category: adapter.SourceQuest}}, Restrictions: []pool.Restriction{{Kind: pool.FactionRestriction, Faction: side}}})
		if i >= 9 {
			items[i].Sources[0].Category = adapter.SourceRaid
		}
		scores[id] = means[i]
	}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: items}}, nil)
	e.sims = fixedFixtureSim{load: func(_ string, s *adapter.Settings, _ config.Ranking) (adapter.DPSMeasurement, error) {
		m := scores[fromProto(s.Player.Equipment)[slot].ID]
		return adapter.DPSMeasurement{RankMetrics: adapter.RankMetrics{DPS: adapter.Estimate{Mean: m, Samples: 4}}, Iterations: []float64{m, m, m, m}}, nil
	}}
	var winner loadout
	winner[slot].ID = ids[0]
	if _, err := e.measure(winner); err != nil {
		t.Fatal(err)
	}
	makeRow := func(i int) Alternative {
		return Alternative{Item: e.all.entry(slot, piece{ItemKey: items[i].Key()}), Metrics: Metrics{DPS: adapter.Estimate{Mean: means[i]}}}
	}
	old := BuildSearch{Best: Set{Gear: []Item{makeRow(0).Item}}, Alternatives: map[string][]Alternative{slot.String(): {makeRow(7)}}}
	rows := []Alternative{makeRow(1), makeRow(2), makeRow(3), makeRow(4), makeRow(5), makeRow(6)}
	for j := 9; j < len(ids); j++ {
		rows = append(rows, makeRow(j))
	}
	rows[5].Item.Identical = []IdenticalItem{member(makeRow(8).Item)}
	for _, underfilled := range []bool{false, true} {
		if underfilled {
			items[6].Restrictions[0].Faction = adapter.Horde
			items[8].Sources[0].Category = adapter.SourceRaid
		}
		// Put the wrong threshold alongside the rows, just as a corrupted producer could.
		wire, err := json.Marshal(map[string]any{"alternatives": map[string][]Alternative{slot.String(): rows}, "cutoffs": map[string]float64{"intersection/quest/Alliance": 108}})
		if err != nil {
			t.Fatal(err)
		}
		var current BuildSearch
		if err := json.Unmarshal(wire, &current); err != nil {
			t.Fatal(err)
		}
		got, err := e.auditBuild("fixture", old, current, winner)
		if err != nil {
			t.Fatal(err)
		}
		cutoff := got[1].Cutoffs["intersection/quest/Alliance"]
		want := auditCutoff{Count: 3, Threshold: 98}
		if underfilled {
			want = auditCutoff{Count: 2, Threshold: 90, Floor: true}
		}
		if !got[1].Miss || cutoff != want {
			t.Fatalf("omitted 104: miss=%v cutoff=%+v want=%+v", got[1].Miss, cutoff, want)
		}
	}
}

func TestDistinctCutoffCountsFoldOnceAcrossPartners(t *testing.T) {
	member := func(row int, id, partner int32, mean float64) measuredCutoff {
		var g loadout
		g[adapter.MainHand].ID, g[adapter.OffHand].ID = id, partner
		return measuredCutoff{cutoffMember{g, row}, Metrics{DPS: adapter.Estimate{Mean: mean}}}
	}
	ranked := qualifyingRows([]measuredCutoff{member(0, 11, 20, 105), member(0, 12, 20, 105), member(1, 12, 21, 103), member(2, 13, 21, 100)}, adapter.MainHand)
	if len(ranked) != 2 || ranked[1].metrics.DPS.Mean != 100 {
		t.Fatal(ranked)
	}
}
