package pool

import (
	"cmp"
	"fmt"
	"maps"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
)

// ItemKey identifies a gear candidate. Non-suffixed items have a zero SuffixID.
type ItemKey struct {
	ID       int32
	SuffixID int32
}

func (item *Item) Key() ItemKey {
	return ItemKey{ID: item.Gear.GetId(), SuffixID: item.SuffixID}
}

func compareItemKeys(a, b ItemKey) int {
	if a.ID == b.ID {
		return cmp.Compare(a.SuffixID, b.SuffixID)
	}
	return cmp.Compare(a.ID, b.ID)
}

// ValidateLoadout checks slot membership and equip limits across a partial or
// complete loadout. Omitted slots and zero keys both mean an empty slot.
func (p Pool) ValidateLoadout(gear map[adapter.ItemSlot]ItemKey) error {
	itemSlots := map[int32]adapter.ItemSlot{}
	categories := map[int32]int32{}
	for _, slot := range slices.Sorted(maps.Keys(gear)) {
		key := gear[slot]
		if key == (ItemKey{}) {
			continue
		}
		items := p.BySlot[slot]
		index, found := slices.BinarySearchFunc(items, key, func(item *Item, key ItemKey) int {
			return compareItemKeys(item.Key(), key)
		})
		if !found {
			return fmt.Errorf("item %d with suffix %d is not available in %s", key.ID, key.SuffixID, slot)
		}
		item := items[index].Gear
		id := key.ID
		if item.GetUnique() {
			if previous, exists := itemSlots[id]; exists {
				return fmt.Errorf("unique-equipped item %d occupies %s and %s", id, previous, slot)
			}
			itemSlots[id] = slot
		}
		if category := item.GetLimitCategory(); category != 0 {
			categories[category]++
			limit := max(item.GetLimitQuantity(), 1)
			if categories[category] > limit {
				return fmt.Errorf("unique category %d exceeds its limit of %d at %s", category, limit, slot)
			}
		}
		if slot == adapter.MainHand && adapter.IsTwoHanded(item) && gear[adapter.OffHand] != (ItemKey{}) {
			return fmt.Errorf("two-handed item %d cannot be equipped with an off-hand item", id)
		}
	}
	return nil
}
