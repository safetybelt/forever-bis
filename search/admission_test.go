package search

import (
	"cmp"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
)

type savedOption struct {
	Item Item
	Mean float64
}
type savedPanel struct {
	Best        Item
	BestMean    float64 `json:"best_mean"`
	Ordinary    []savedOption
	Provisional savedOption
}

func savedRelease(t *testing.T, key string, out any) {
	t.Helper()
	data, err := os.ReadFile("testdata/alternatives-51003459615.json")
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(keys[key], out); err != nil {
		t.Fatal(err)
	}
}
func TestSavedAlternativesFinalPass(t *testing.T) {
	for _, build := range []string{"holy-shock", "demo-shadow-brand"} {
		t.Run(build, func(t *testing.T) {
			var f savedPanel
			savedRelease(t, build, &f)
			slot := adapter.ItemSlot(0)
			if build == "demo-shadow-brand" {
				slot = 7
			}
			var all, kept []*pool.Item
			scores := map[pool.ItemKey]float64{}
			add := func(opt savedOption, ordinary bool) {
				it := &pool.Item{Gear: &adapter.GearItem{Id: opt.Item.ID, Icon: opt.Item.Name}, SuffixID: opt.Item.SuffixID, DisplayName: opt.Item.Name, Sources: opt.Item.Sources, Restrictions: opt.Item.Restrictions}
				scores[it.Key()] = opt.Mean
				all = append(all, it)
				if ordinary {
					kept = append(kept, it)
				}
			}
			add(savedOption{f.Best, f.BestMean}, true)
			for _, r := range f.Ordinary {
				add(r, true)
			}
			add(f.Provisional, false)
			// The first positive-score Quest ID already survived gear pruning.
			// The second has no history; the third fails the paired floor.
			add(savedOption{Item: Item{ID: 12427, Name: "kept quest item", Sources: []adapter.ItemSource{{Category: adapter.SourceQuest}}}, Mean: f.Provisional.Mean - 24}, true)
			all[len(all)-1].Stats.Stats = []float64{4}
			for index, id := range []int32{11729, 11735} {
				opt := savedOption{Item: Item{ID: id, Name: "new", Sources: []adapter.ItemSource{{Category: adapter.SourceQuest}}}, Mean: f.Provisional.Mean - 25}
				if index == 1 {
					opt.Mean = 45
				}
				add(opt, false)
				all[len(all)-1].Stats.Stats = []float64{float64(3 - index)}
			}
			slices.SortFunc(all, func(a, b *pool.Item) int {
				return cmp.Or(cmp.Compare(a.Key().ID, b.Key().ID), cmp.Compare(a.SuffixID, b.SuffixID))
			})
			e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: all}}, nil)
			e.selected.BySlot = map[adapter.ItemSlot][]*pool.Item{slot: kept}
			e.finalPolicy = true
			e.policy = &config.SearchPolicy{}
			e.weights.Stats = []float64{1}
			e.history = map[string][]priorAlternative{slot.String(): {{Item: f.Provisional.Item, Origin: "provisional"}, {Item: Item{ID: 999999}, Origin: "ordinary"}}}
			for _, r := range append(slices.Clone(f.Ordinary), f.Provisional) {
				if r.Item.Enchant != 0 {
					e.all.enchants[slot][r.Item.ID] = []*adapter.Enchant{{EffectId: r.Item.Enchant}}
				}
			}
			score := func(g loadout) float64 {
				if g[slot].ID == 0 {
					return 50
				}
				v := scores[g[slot].ItemKey]
				if g[slot].ID == f.Provisional.Item.ID && g[slot].enchant != f.Provisional.Item.Enchant {
					return v - 8
				}
				return v
			}
			sim := &differentialSim{weaponRanking: weaponRanking{score: score}, precise: score}
			e.sims = fixedFixtureSim{simulations: sim, load: func(_ string, s *adapter.Settings, _ config.Ranking) (adapter.DPSMeasurement, error) {
				g := fromProto(s.Player.Equipment)
				sim.calls = append(sim.calls, g)
				m := score(g)
				return adapter.DPSMeasurement{RankMetrics: adapter.RankMetrics{DPS: adapter.Estimate{Mean: m, Samples: 4, Error95: 1}}, Iterations: []float64{m - 1, m + 1, m - 1, m + 1}}, nil
			}}
			var winner loadout
			winner[slot] = auditPiece(&f.Best)
			if _, err := e.measure(winner); err != nil {
				t.Fatal(err)
			}
			swaps, err := e.alternatives(winner, nil)
			if err != nil {
				t.Fatal(err)
			}
			result, err := e.report(build, winner, nil, swaps, true)
			if err != nil {
				t.Fatal(err)
			}
			rows := result.Alternatives[slot.String()]
			find := func(id int32) int {
				return slices.IndexFunc(rows, func(row Alternative) bool { return row.Item.ID == id })
			}
			idx := find(f.Provisional.Item.ID)
			if idx < 0 || rows[idx].Item.Enchant != f.Provisional.Item.Enchant || rows[idx].Metrics.DPS.Mean != f.Provisional.Mean || find(11729) < 0 || find(11735) >= 0 {
				t.Fatalf("wrong final selection: %+v", rows)
			}
			if build == "holy-shock" && (idx != 0 || len(rows) < 5 || rows[4].Item.ID != f.Ordinary[3].Item.ID) {
				t.Fatal("Stalwart did not earn its overall rank")
			}
			if build == "demo-shadow-brand" && !slices.ContainsFunc(rows, func(row Alternative) bool { return row.Item.ID == 279473 }) {
				t.Fatal("missing Horde quest belt")
			}
			// A fresh current measurement can promote the admitted item. Recheck every
			// published delta against its new reference rather than the archived BiS.
			if build == "holy-shock" {
				scores[auditPiece(&f.Provisional.Item).ItemKey] = f.BestMean + 25
				e.measured = map[loadout]measurement{}
				e.floors = nil
				e.policy.Search.RefineRounds = 3
				if _, err := e.measure(winner); err != nil {
					t.Fatal(err)
				}
				final, swaps, err := e.refineWithAlternatives(winner)
				if err != nil {
					t.Fatal(err)
				}
				if final[slot] != auditPiece(&f.Provisional.Item) {
					t.Fatal("carry-forward promotion lost")
				}
				report, err := e.report(build, final, nil, swaps, true)
				if err != nil {
					t.Fatal(err)
				}
				for _, row := range report.Alternatives[slot.String()] {
					if !reflect.DeepEqual(row.Change, difference(row.Metrics, report.Best.Metrics)) {
						t.Fatal("stale comparison after promotion", row.Item.ID)
					}
				}
			}

		})
	}
}

func TestArchivedSagebladePartnerRoundTrip(t *testing.T) {
	const mh, oh = adapter.MainHand, adapter.OffHand
	var saved struct {
		Gear     []Item `json:"historical_gear"`
		Ordinary savedOption
		Main     MeasuredHand `json:"main_hand"`
		Off      MeasuredHand `json:"off_hand"`
		Request  string       `json:"request_id"`
	}
	savedRelease(t, "sageblade", &saved)
	old := Alternative{Item: saved.Ordinary.Item}
	prior := priorAlternative{Item: old.Item, Partner: historicalPartner(mh.String(), old, saved.Gear), Origin: "ordinary"}
	if saved.Request != "9afb45cf9e0890e701eb283362269344f80efebbac1c2055bb867b58c3e087b2" || auditPiece(&prior.Item) != saved.Main.piece() || auditPiece(prior.Partner) != saved.Off.piece() {
		t.Fatal("legacy implicit pair disagrees with archived request")
	}
	sword := fixtureWeapon(t, 22383, "MainHand", "Sword")
	sword.Sources = prior.Item.Sources
	winning := fixtureWeapon(t, 278221, "MainHand", "Sword")
	grimoire := fixtureWeapon(t, 17067, "OffHand", "OffHand")
	y := fixtureWeapon(t, 19366, "OffHand", "OffHand")
	y.Restrictions = []pool.Restriction{{Kind: pool.FactionRestriction, Faction: adapter.Horde}}
	helm := &pool.Item{Gear: &adapter.GearItem{Id: 12640}}
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{0: {helm}, mh: {sword, winning}, oh: {grimoire, y}}}
	e := fixtureEngine(t, full, nil)
	e.finalPolicy = true
	e.policy = &config.SearchPolicy{}
	e.selected.BySlot = map[adapter.ItemSlot][]*pool.Item{0: {helm}, mh: {winning}, oh: {y}}
	e.history = map[string][]priorAlternative{mh.String(): {prior}}
	e.all.enchants[mh][sword.Key().ID] = []*adapter.Enchant{{EffectId: 8217}}
	e.all.enchants[oh][grimoire.Key().ID] = []*adapter.Enchant{{EffectId: 7659}}
	var winner loadout
	winner[0].ItemKey = helm.Key()
	winner[mh] = piece{winning.Key(), 8217}
	winner[oh].ItemKey = y.Key()
	score := func(g loadout) float64 {
		if g[mh].ID == winner[mh].ID && g[oh] == winner[oh] {
			return 120
		}
		if g[mh].ID == 22383 && g[mh].enchant == 8217 {
			switch g[oh].ID {
			case 19366:
				return 110
			case 17067:
				return 105
			case 0:
				return 115
			}
		}
		return 85
	}
	sim := &differentialSim{weaponRanking: weaponRanking{score: score}, precise: score}
	e.sims = sim
	if _, err := e.measure(winner); err != nil {
		t.Fatal(err)
	}
	for _, empty := range []bool{false, true} {
		if empty {
			e.history[mh.String()] = []priorAlternative{{Item: old.Item, Origin: "ordinary"}}
		}
		swaps, err := e.alternatives(winner, nil)
		if err != nil {
			t.Fatal(err)
		}
		list, err := e.report("demo-shadow-brand", winner, nil, swaps, true)
		if err != nil {
			t.Fatal(err)
		}
		bytes, err := json.Marshal(list)
		if err != nil {
			t.Fatal(err)
		}
		var published BuildSearch
		if err := json.Unmarshal(bytes, &published); err != nil {
			t.Fatal(err)
		}
		found := map[piece]bool{}
		for _, row := range published.Alternatives[mh.String()] {
			if row.Item.ID != 22383 {
				continue
			}
			g := e.auditRowGear(winner, mh, row)
			link, err := adapter.ReadSimLink(e.directory, row.WowsimsLink)
			if err != nil || fromProto(link.GetPlayer().GetEquipment()) != g || row.Metrics.DPS.Mean != score(g) {
				t.Fatal("ranked setup did not round trip", err)
			}
			next := historicalPartner(mh.String(), row, published.Best.Gear)
			if auditPiece(next) != g[oh] || !slices.Contains(sim.calls, g) {
				t.Fatal("changed hand on carry-forward", g)
			}
			nextRun := *e
			nextRun.history = map[string][]priorAlternative{mh.String(): {{Item: row.Item, Partner: next, Origin: "ordinary"}}}
			_, admitted := nextRun.admitAlternatives(winner, mh)
			if !slices.Contains(admitted[g[mh].ItemKey], g) {
				t.Fatal("following run lost ranked setup", g)
			}
			if !empty && g[oh] == saved.Off.piece() {
				changed := row
				partner := e.all.entry(oh, winner[oh])
				changed.PairedWith = &partner
				if e.auditRowGear(winner, mh, changed) == g {
					t.Fatal("audit accepted substituted off hand")
				}
			}
			found[g[oh]] = true
		}
		if empty && !found[piece{}] || !empty && (!found[saved.Off.piece()] || !found[winner[oh]]) {
			t.Fatalf("missing measured setups: %v", found)
		}
	}
}
