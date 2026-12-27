package search

import (
	"cmp"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/pool"
)

// Recompute coverage on each final pass. The gear-search pool and beam remain
// available for refinement if a measured challenger changes the reference.
func (e *engine) admitAlternatives(winner loadout, slot adapter.ItemSlot) ([]*pool.Item, map[pool.ItemKey][]loadout) {
	admitted := map[pool.ItemKey]bool{}
	for _, it := range e.selected.BySlot[slot] {
		admitted[it.Key()] = true
	}
	history := map[pool.ItemKey][]loadout{}
	for _, row := range e.history[slot.String()] {
		p := auditPiece(&row.Item)
		if e.all.items[slot][p.ItemKey] == nil || slices.ContainsFunc(e.all.LongCooldown[slot], func(it *pool.Item) bool { return it.Key().ID == p.ID }) {
			if e.journal != nil {
				e.journal(map[string]any{"slot": slot.String(), "item": p.ItemKey, "origin": row.Origin, "reject": "unavailable item"})
			}
			continue
		}
		g := winner
		g[slot] = p
		if slot == adapter.MainHand || slot == adapter.OffHand {
			g[otherHand(slot)] = auditPiece(row.Partner)
		}
		reason := e.unavailable(g)
		if e.journal != nil {
			e.journal(map[string]any{"slot": slot.String(), "origin": row.Origin, "setup": gearDelta(winner, g), "reject": reason})
		}
		if row.Origin != "finding" || reason == "" {
			admitted[p.ItemKey] = true
		}
		if reason == "" && !slices.Contains(history[p.ItemKey], g) {
			history[p.ItemKey] = append(history[p.ItemKey], g)
		}
	}
	type scored struct {
		it    *pool.Item
		score float64
	}
	var candidates []scored
	for _, it := range e.all.BySlot[slot] {
		if it.Key() == winner[slot].ItemKey {
			continue
		}
		if score := e.weights.Score(slot, it.Gear, it.Stats); score > 0 {
			candidates = append(candidates, scored{it, score})
		}
	}
	slices.SortStableFunc(candidates, func(a, b scored) int { return cmp.Compare(b.score, a.score) })
	covered := map[string]map[int32]bool{}
	for _, c := range candidates {
		it := c.it
		open := false
		for _, src := range it.Sources {
			for _, side := range []adapter.Faction{"", adapter.Alliance, adapter.Horde} {
				group := covered[string(src.Category)+"/"+string(side)]
				if len(group) < e.selection.PerSource && !group[it.Key().ID] {
					open = true
					break
				}
			}
		}
		if !open {
			continue
		}
		g := e.all.swapItem(e.alternativeBase(winner, slot, it), slot, it)
		if slot == adapter.OffHand && e.twoHand(g) {
			continue
		}
		if e.unavailable(g) != "" {
			g[slot].enchant = 0
			if e.unavailable(g) != "" {
				continue
			}
		}
		restrictions := it.Restrictions
		if partner := e.pairedItem(winner, g, slot); partner != nil {
			restrictions = slices.Concat(restrictions, partner.Restrictions)
		}
		for _, src := range it.Sources {
			for _, side := range []adapter.Faction{"", adapter.Alliance, adapter.Horde} {
				if side != "" && slices.ContainsFunc(restrictions, func(r pool.Restriction) bool { return r.Faction != "" && r.Faction != side }) {
					continue
				}
				k := string(src.Category) + "/" + string(side)
				if covered[k] == nil {
					covered[k] = map[int32]bool{}
				}
				if !covered[k][it.Key().ID] && len(covered[k]) < e.selection.PerSource {
					if e.journal != nil {
						e.journal(map[string]any{"coverage": k, "slot": slot.String(), "item": it.Key(), "score": c.score, "overlap": admitted[it.Key()]})
					}
					covered[k][it.Key().ID] = true
					admitted[it.Key()] = true
				}
			}
		}
	}
	var items []*pool.Item
	for _, it := range e.all.BySlot[slot] {
		if admitted[it.Key()] {
			items = append(items, it)
		}
	}
	return items, history
}

// Each batch is relative to one complete loadout. A zero item explicitly
// clears a slot. Array fields are slot, item ID, suffix ID and enchant.
func gearDelta(base, g loadout) [][4]int32 {
	var out [][4]int32
	for slot, p := range g {
		if p != base[slot] {
			out = append(out, [4]int32{int32(slot), p.ID, p.SuffixID, p.enchant})
		}
	}
	return out
}
