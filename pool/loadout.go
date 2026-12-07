package pool

import (
	"cmp"
	"fmt"
	"maps"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
)

// ValidateLoadout checks slot membership and equip limits across a partial or
// complete loadout. Omitted slots and item ID zero both mean an empty slot.
func (p Pool) ValidateLoadout(gear map[adapter.ItemSlot]int32) error {
	itemSlots, categories := map[int32]adapter.ItemSlot{}, map[int32]adapter.ItemSlot{}
	for _, slot := range slices.Sorted(maps.Keys(gear)) {
		id := gear[slot]
		if id == 0 {
			continue
		}
		items := p.BySlot[slot]
		index, found := slices.BinarySearchFunc(items, id, func(item *Item, id int32) int {
			return cmp.Compare(item.Gear.GetId(), id)
		})
		if !found {
			return fmt.Errorf("item %d is not available in %s", id, slot)
		}
		item := items[index].Gear
		if item.GetUnique() {
			if previous, exists := itemSlots[id]; exists {
				return fmt.Errorf("unique-equipped item %d occupies %s and %s", id, previous, slot)
			}
			itemSlots[id] = slot
		}
		if category := item.GetLimitCategory(); category != 0 {
			if previous, exists := categories[category]; exists {
				return fmt.Errorf("unique category %d occupies %s and %s", category, previous, slot)
			}
			categories[category] = slot
		}
		if slot == adapter.MainHand && adapter.IsTwoHanded(item) && gear[adapter.OffHand] != 0 {
			return fmt.Errorf("two-handed item %d cannot be equipped with an off-hand item", id)
		}
	}
	return nil
}
