// Package pool builds the available gear candidates for each configured spec.
package pool

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

const newItemWindow = 7 * 24 * time.Hour

type Item struct {
	Gear              *adapter.GearItem    `json:"gear"`
	Sources           []adapter.ItemSource `json:"sources"`
	UnsimulatedEffect bool                 `json:"unsimulated_effect"`
	NewItem           bool                 `json:"new_item"`
}

// Pool groups candidates by their actual equip slots, ordered by item ID.
// An item that fits two slots appears in both. The entries are read-only.
type Pool struct {
	BySlot map[adapter.ItemSlot][]*Item
}

// Build creates one pool for each spec in a resolved catalog. Pass the run's
// timestamp as asOf so first-seen flags can be reproduced on a rerun.
func Build(catalog *config.Catalog, upstream adapter.Presets, asOf time.Time) (map[string]Pool, error) {
	return build(catalog, upstream, adapter.LoadItemDatabase(), asOf)
}

func build(catalog *config.Catalog, upstream adapter.Presets, db *adapter.ItemDatabase, asOf time.Time) (map[string]Pool, error) {
	rules, err := upstream.EquipmentRules()
	if err != nil {
		return nil, err
	}
	tracking, err := upstream.TrackItems()
	if err != nil {
		return nil, err
	}
	gear := availableItems(db, catalog, tracking, asOf)
	pools := make(map[string]Pool, len(catalog.Scenarios))
	for _, scenario := range catalog.Scenarios {
		if len(scenario.Builds) == 0 {
			return nil, fmt.Errorf("%s: no resolved talent builds", scenario.Spec)
		}
		// All builds in a configured scenario have the same spec and class.
		equipment, err := rules.ForSpec(scenario.Spec, scenario.Builds[0].Settings)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", scenario.Spec, err)
		}
		pools[scenario.Spec] = forSpec(gear, equipment)
	}
	return pools, nil
}

func forSpec(items []*Item, rules adapter.EquipRules) Pool {
	p := Pool{BySlot: make(map[adapter.ItemSlot][]*Item)}
	for _, item := range items {
		for _, slot := range rules.Slots(item.Gear) {
			p.BySlot[slot] = append(p.BySlot[slot], item)
		}
	}
	return p
}

func availableItems(db *adapter.ItemDatabase, catalog *config.Catalog, tracking adapter.ItemTracking, asOf time.Time) []*Item {
	overrides := make(map[int32]string, len(catalog.ItemOverrides))
	for _, override := range catalog.ItemOverrides {
		overrides[override.ItemID] = override.Action
	}
	sources := adapter.ItemSources(db)
	items := make([]*Item, 0, len(db.GetItems()))
	for _, gear := range db.GetItems() {
		id := gear.GetId()
		if id <= 0 || !available(int(gear.GetPhase()), catalog.CurrentPhase, overrides[id]) {
			continue
		}
		seen, known := tracking.FirstSeen[id]
		age := asOf.Sub(seen)
		items = append(items, &Item{
			Gear: gear, Sources: sources[id],
			UnsimulatedEffect: tracking.Missing[id] || tracking.MissingSets[gear.GetSetId()],
			NewItem:           known && age >= 0 && age <= newItemWindow,
		})
	}
	slices.SortFunc(items, func(a, b *Item) int { return cmp.Compare(a.Gear.GetId(), b.Gear.GetId()) })
	return items
}

func available(phase, currentPhase int, override string) bool {
	switch override {
	case "include":
		return true
	case "exclude":
		return false
	default:
		return phase > 0 && phase <= currentPhase
	}
}
