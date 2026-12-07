package pool

import (
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
)

func enchantSlots(p Pool, enchants []*adapter.Enchant) map[adapter.ItemSlot][]*adapter.Enchant {
	result := make(map[adapter.ItemSlot][]*adapter.Enchant)
	for slot, items := range p.BySlot {
		for _, enchant := range enchants {
			if slices.ContainsFunc(items, func(item *Item) bool { return adapter.EnchantApplies(enchant, item.Gear) }) {
				result[slot] = append(result[slot], enchant)
			}
		}
	}
	return result
}

// EnchantsFor returns the available enchant choices for an item in its equip
// slot. The caller can also simulate the item without an enchant.
func (p Pool) EnchantsFor(slot adapter.ItemSlot, item *Item) []*adapter.Enchant {
	var result []*adapter.Enchant
	for _, enchant := range p.Enchants[slot] {
		if adapter.EnchantApplies(enchant, item.Gear) {
			result = append(result, enchant)
		}
	}
	return result
}
