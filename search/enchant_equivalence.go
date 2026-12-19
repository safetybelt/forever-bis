package search

import (
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
)

// Only the varying hand is normalized. Its original variant supplies the
// displayed enchant, including a retained enchant that precedes a lower ID.
type enchantEquivalence struct {
	slot     adapter.ItemSlot
	inactive map[int32]bool
}

func (eq enchantEquivalence) key(g loadout) loadout {
	id := g[eq.slot].enchant
	if eq.inactive[id] && (eq.slot == adapter.Ranged || g[adapter.Ranged].enchant != id) {
		g[eq.slot].enchant = 0
	}
	return g
}

func (eq enchantEquivalence) distinct(gear []loadout) []loadout {
	if len(eq.inactive) == 0 || len(gear) < 2 {
		return gear
	}
	seen := make(map[loadout]bool, len(gear))
	out := make([]loadout, 0, len(gear))
	for _, g := range gear {
		key := eq.key(g)
		if !seen[key] {
			seen[key] = true
			out = append(out, g)
		}
	}
	return out
}

// Partitions compete independently. Skip a whole ranking only when an
// earlier partition has exactly the same legal inputs in the same order.
// In particular the no-enchant partition can include both shields and
// held items. It cannot stand in for the shield-only spike partition.
func (eq enchantEquivalence) samePartition(a, b []loadout) bool {
	return slices.EqualFunc(a, b, func(x, y loadout) bool { return eq.key(x) == eq.key(y) })
}
