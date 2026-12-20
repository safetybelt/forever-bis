// Package pool builds the available gear candidates for each configured spec.
package pool

import (
	"fmt"
	"slices"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

const newItemWindow = 7 * 24 * time.Hour

type Item struct {
	OnUseCooldownSeconds int32                `json:"on_use_cooldown_seconds,omitempty"`
	Gear                 *adapter.GearItem    `json:"gear"`
	SuffixID             int32                `json:"random_suffix_id,omitempty"`
	SuffixName           string               `json:"suffix_name,omitempty"`
	DisplayName          string               `json:"display_name"`
	Stats                adapter.GearStats    `json:"stats"`
	Sources              []adapter.ItemSource `json:"sources"`
	Restrictions         []Restriction        `json:"restrictions"`
	UnsimulatedEffect    bool                 `json:"unsimulated_effect"`
	NewItem              bool                 `json:"new_item"`
}

// Pool groups candidates by their actual equip slots, ordered by item and suffix ID.
// An item that fits two slots appears in both. The entries are read-only.
type Pool struct {
	LongCooldown   map[adapter.ItemSlot][]*Item
	EffectPass     map[adapter.ItemSlot]map[int32]bool // Item IDs retained by the effect screen, by slot.
	BySlot         map[adapter.ItemSlot][]*Item
	Enchants       map[adapter.ItemSlot][]*adapter.Enchant
	SetBonusPieces map[int32]int
}

// Build creates one pool for each spec in a resolved catalog. Pass the run's
// timestamp as asOf so first-seen flags can be reproduced on a rerun.
func Build(catalog *config.Catalog, upstream adapter.Presets, asOf time.Time) (map[string]Pool, error) {
	include := make(map[int32]bool)
	for _, override := range catalog.ItemOverrides {
		if override.Action == "include" {
			include[override.ItemID] = true
		}
	}
	db, cooldowns, err := upstream.PoolDatabaseWithCooldowns(include)
	if err != nil {
		return nil, err
	}
	return buildPools(catalog, upstream, db, cooldowns, asOf)
}

func buildPools(catalog *config.Catalog, upstream adapter.Presets, db *adapter.ItemDatabase, cooldowns map[int32]int32, asOf time.Time) (map[string]Pool, error) {
	rules, err := upstream.EquipmentRules()
	if err != nil {
		return nil, err
	}
	tracking, err := upstream.TrackItems()
	if err != nil {
		return nil, err
	}
	gear, err := availableItems(db, catalog, tracking, cooldowns, asOf)
	if err != nil {
		return nil, err
	}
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
		p := forSpec(gear, equipment)
		p.separateLongCooldown(catalog.LongCooldownTrinkets.MinCooldownSeconds)
		p.SetBonusPieces = tracking.SetBonusPieces
		p.Enchants = enchantSlots(p, equipment.AvailableEnchants(db, catalog.CurrentPhase))
		pools[scenario.Spec] = p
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

func (p *Pool) separateLongCooldown(threshold int32) {
	if threshold <= 0 {
		return
	}
	p.LongCooldown = make(map[adapter.ItemSlot][]*Item)
	for _, slot := range []adapter.ItemSlot{adapter.Trinket1, adapter.Trinket2} {
		p.BySlot[slot] = slices.DeleteFunc(p.BySlot[slot], func(item *Item) bool {
			if item.OnUseCooldownSeconds < threshold {
				return false
			}
			p.LongCooldown[slot] = append(p.LongCooldown[slot], item)
			return true
		})
	}
}

func availableItems(db *adapter.ItemDatabase, catalog *config.Catalog, tracking adapter.ItemTracking, cooldowns map[int32]int32, asOf time.Time) ([]*Item, error) {
	overrides := make(map[int32]string, len(catalog.ItemOverrides))
	for _, override := range catalog.ItemOverrides {
		overrides[override.ItemID] = override.Action
	}
	sources := adapter.ItemSources(db)
	suffixes := make(map[int32]*adapter.RandomSuffix, len(db.GetRandomSuffixes()))
	for _, suffix := range db.GetRandomSuffixes() {
		suffixes[suffix.GetId()] = suffix
	}
	items := make([]*Item, 0, len(db.GetItems()))
	for _, gear := range db.GetItems() {
		id := gear.GetId()
		if id <= 0 || !available(int(gear.GetPhase()), catalog.CurrentPhase, overrides[id]) {
			continue
		}
		seen, known := tracking.FirstSeen[id]
		age := asOf.Sub(seen)
		item := Item{
			OnUseCooldownSeconds: cooldowns[id], Gear: gear, Sources: sources[id], DisplayName: gear.GetName(),
			Restrictions:      itemRestrictions(gear, sources[id], tracking.SetProfessions),
			UnsimulatedEffect: tracking.Missing[id] || tracking.MissingSets[gear.GetSetId()],
			NewItem:           known && age >= 0 && age <= newItemWindow,
		}
		options := gear.GetRandomSuffixOptions()
		if len(options) == 0 {
			item.Stats = adapter.StatsForItem(gear, nil)
			items = append(items, &item)
			continue
		}
		for _, suffixID := range slices.Compact(slices.Sorted(slices.Values(options))) {
			suffix := suffixes[suffixID]
			if suffixID <= 0 || suffix == nil {
				return nil, fmt.Errorf("item %d (%s) references unknown random suffix %d", id, gear.GetName(), suffixID)
			}
			candidate := item
			candidate.SuffixID = suffixID
			candidate.SuffixName = suffix.GetName()
			candidate.DisplayName += " " + candidate.SuffixName
			candidate.Stats = adapter.StatsForItem(gear, suffix)
			items = append(items, &candidate)
		}
	}
	slices.SortFunc(items, func(a, b *Item) int { return compareItemKeys(a.Key(), b.Key()) })
	return items, nil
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
