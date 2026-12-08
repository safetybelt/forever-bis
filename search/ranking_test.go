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
