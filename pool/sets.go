package pool

import (
	"maps"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
)

type setKey struct {
	id   int32
	name string
}

// PossibleSetItems finds the items that can participate in an available set
// bonus. Each participating piece has a legal assignment to an equip slot.
func (p Pool) PossibleSetItems() map[int32]bool {
	sets := make(map[setKey]map[adapter.ItemSlot][]ItemKey)
	for slot, items := range p.BySlot {
		var previousID int32
		for _, item := range items {
			key := item.Key()
			if key.ID == previousID {
				continue // Suffix variants have identical set and equip rules.
			}
			previousID = key.ID
			set := setKey{id: item.Gear.GetSetId()}
			if set.id == 0 {
				set.name = item.Gear.GetSetName()
			}
			if set == (setKey{}) {
				continue
			}
			if sets[set] == nil {
				sets[set] = make(map[adapter.ItemSlot][]ItemKey)
			}
			sets[set][slot] = append(sets[set][slot], key)
		}
	}
	possible := make(map[int32]bool)
	for set, choices := range sets {
		minimum := p.SetBonusPieces[set.id]
		if minimum == 0 {
			// The database has no bonus table for hand-written sets. Preserve
			// any pair that could contribute to a bonus.
			minimum = 2
		}
		if len(choices) < minimum {
			continue
		}
		slots := slices.Sorted(maps.Keys(choices))
		for slot, keys := range choices {
			for _, key := range keys {
				if !possible[key.ID] && p.canReachSetBonus(choices, slots, map[adapter.ItemSlot]ItemKey{slot: key}, minimum) {
					possible[key.ID] = true
				}
			}
		}
	}
	return possible
}

func (p Pool) canReachSetBonus(choices map[adapter.ItemSlot][]ItemKey, slots []adapter.ItemSlot, gear map[adapter.ItemSlot]ItemKey, minimum int) bool {
	if len(gear) >= minimum {
		return true
	}
	if len(slots) == 0 || len(gear)+len(slots) < minimum {
		return false
	}
	slot := slots[0]
	if _, occupied := gear[slot]; !occupied {
		for _, key := range choices[slot] {
			gear[slot] = key
			completes := p.ValidateLoadout(gear) == nil && p.canReachSetBonus(choices, slots[1:], gear, minimum)
			delete(gear, slot)
			if completes {
				return true
			}
		}
	}
	return p.canReachSetBonus(choices, slots[1:], gear, minimum)
}
