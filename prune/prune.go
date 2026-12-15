// Package prune selects candidates for a scenario search using stat weights.
package prune

import (
	"cmp"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
)

type Metric string

const (
	DPS Metric = "dps"
	TPS Metric = "tps"
	TMI Metric = "tmi"
)

func candidates(full pool.Pool, sets map[int32]bool, weights adapter.GearWeights, metric Metric, cfg config.Pruning) pool.Pool {
	result := pool.Pool{
		BySlot:   make(map[adapter.ItemSlot][]*pool.Item, len(full.BySlot)),
		Enchants: full.Enchants, SetBonusPieces: full.SetBonusPieces,
	}
	for slot, items := range full.BySlot {
		limit := cfg.ItemsPerSlot
		if adapter.IsRingOrTrinketSlot(slot) {
			limit = cfg.ItemsPerRingOrTrinketSlot
		}
		result.BySlot[slot] = pruneSlot(slot, items, sets, weights, metric, limit, cfg.SuffixesPerItem)
	}
	return result
}

type scoredItem struct {
	item  *pool.Item
	score float64
}

func sortedScores(slot adapter.ItemSlot, items []*pool.Item, weights adapter.GearWeights, metric Metric) []scoredItem {
	scored := make([]scoredItem, 0, len(items))
	for _, item := range items {
		score := weights.Score(slot, item.Gear, item.Stats)
		if metric == TMI {
			score = -score
		}
		scored = append(scored, scoredItem{item, score})
	}
	// The pool is already ordered by item ID and suffix ID. Stable ties give
	// every rule the same winner, independent of iteration order elsewhere.
	slices.SortStableFunc(scored, func(a, b scoredItem) int { return cmp.Compare(b.score, a.score) })
	return scored
}

// Exhaustive mode uses the original must-keeps and unconditional coverage.
func pruneSlot(slot adapter.ItemSlot, items []*pool.Item, sets map[int32]bool, weights adapter.GearWeights, metric Metric, limit, suffixLimit int) []*pool.Item {
	scored := sortedScores(slot, items, weights, metric)
	suffixes := make(map[int32]int)
	coverage := slotCoverage{sources: make(map[adapter.SourceCategory]bool)}
	kept := make(map[pool.ItemKey]bool)
	for _, row := range scored {
		item := row.item
		key := item.Key()
		count, seen := suffixes[key.ID]
		if !seen {
			covers := coverage.add(item)
			mustKeep := item.UnsimulatedEffect || sets[key.ID] || adapter.IsWeapon(item.Gear) || adapter.HasItemEffects(item.Gear)
			if len(suffixes) < limit || mustKeep || covers {
				kept[key] = true
				count++
			}
		} else if count > 0 && count < suffixLimit {
			kept[key] = true
			count++
		}
		suffixes[key.ID] = count
	}
	var result []*pool.Item
	for _, item := range items {
		if kept[item.Key()] {
			result = append(result, item)
		}
	}
	return result
}

type slotCoverage struct {
	sources                       map[adapter.SourceCategory]bool
	unrestricted, alliance, horde bool
}

// add records the categories first reached by this item. The caller visits
// item IDs by their highest scoring suffix, so first in any category is best.
func (coverage *slotCoverage) add(item *pool.Item) bool {
	first := false
	for _, source := range item.Sources {
		if !coverage.sources[source.Category] {
			coverage.sources[source.Category] = true
			first = true
		}
	}
	if len(item.Sources) == 0 && !coverage.sources[adapter.SourceUnknown] {
		coverage.sources[adapter.SourceUnknown] = true
		first = true
	}
	if len(item.Restrictions) == 0 && !coverage.unrestricted {
		coverage.unrestricted, first = true, true
	}
	alliance, horde := true, true
	for _, restriction := range item.Restrictions {
		switch restriction.Kind {
		case pool.FactionRestriction, pool.FactionSourceRestriction:
			alliance = alliance && restriction.Faction != adapter.Horde
			horde = horde && restriction.Faction != adapter.Alliance
		}
	}
	if alliance && !coverage.alliance {
		coverage.alliance, first = true, true
	}
	if horde && !coverage.horde {
		coverage.horde, first = true, true
	}
	return first
}
