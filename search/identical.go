package search

import (
	"cmp"
	"math"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/pool"
)

// IdenticalItem describes another way to obtain the measured result.
type IdenticalItem struct {
	LongCooldownSeconds int32 `json:"long_cooldown_seconds,omitempty"`
	adapter.ItemAppearance
	Stats             map[string]float64   `json:"stats,omitzero"`
	Weapon            *Weapon              `json:"weapon,omitempty"`
	ID                int32                `json:"id"`
	SuffixID          int32                `json:"random_suffix_id,omitempty"`
	SuffixName        string               `json:"suffix_name,omitempty"`
	Name              string               `json:"name"`
	WeaponType        string               `json:"weapon_type,omitempty"`
	ArmorType         string               `json:"armor_type,omitempty"`
	Sources           []adapter.ItemSource `json:"sources"`
	Restrictions      []pool.Restriction   `json:"restrictions"`
	UnsimulatedEffect bool                 `json:"unsimulated_effect,omitempty"`
	NewItem           bool                 `json:"new_item,omitempty"`
}

func member(i Item) IdenticalItem {
	return IdenticalItem{LongCooldownSeconds: i.LongCooldownSeconds, Stats: i.Stats, Weapon: i.Weapon, ItemAppearance: i.ItemAppearance, ID: i.ID, SuffixID: i.SuffixID, SuffixName: i.SuffixName, Name: i.Name,
		WeaponType: i.WeaponType, ArmorType: i.ArmorType, Sources: i.Sources, Restrictions: i.Restrictions,
		UnsimulatedEffect: i.UnsimulatedEffect, NewItem: i.NewItem}
}

type estimateBits struct {
	mean, error95 uint64
	samples       int32
}

func bits(e adapter.Estimate) estimateBits {
	return estimateBits{math.Float64bits(e.Mean), math.Float64bits(e.Error95), e.Samples}
}

type measurementKey struct {
	seed                                       string
	dps, tps, tmi                              estimateBits
	hasTMI, hasDeath, precise, replacesOffHand bool
	death, mana, oom, change, errorPct         uint64
	manaSamples                                int
	enchant                                    int32
	partner                                    piece
}

func identicalKey(r Alternative) measurementKey {
	m := r.Metrics
	k := measurementKey{seed: m.scenario, dps: bits(m.DPS), tps: bits(m.TPS), mana: math.Float64bits(m.ManaLeft), manaSamples: m.ManaSamples,
		oom: math.Float64bits(m.SecondsOOM), precise: m.MetPrecision, enchant: r.Item.Enchant, replacesOffHand: r.ReplacesOffHand,
		change: math.Float64bits(r.Change.DPSPct), errorPct: math.Float64bits(r.Change.ErrorPct)}
	if m.TMI != nil {
		k.hasTMI, k.tmi = true, bits(*m.TMI)
	}
	if m.ChanceOfDeath != nil {
		k.hasDeath, k.death = true, math.Float64bits(*m.ChanceOfDeath)
	}
	if p := r.PairedWith; p != nil {
		k.partner = piece{pool.ItemKey{ID: p.ID, SuffixID: p.SuffixID}, p.Enchant}
	}
	return k
}

func compareID(a, b Item) int {
	return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.SuffixID, b.SuffixID))
}

func representative(a, b Item) int {
	if (len(a.Restrictions) == 0) != (len(b.Restrictions) == 0) {
		return cmp.Compare(len(a.Restrictions), len(b.Restrictions))
	}
	nonPvP := func(s adapter.ItemSource) bool { return s.Category != adapter.SourcePvP }
	if slices.ContainsFunc(a.Sources, nonPvP) != slices.ContainsFunc(b.Sources, nonPvP) {
		if slices.ContainsFunc(a.Sources, nonPvP) {
			return -1
		}
		return 1
	}
	return compareID(a, b)
}

// Keep metric order across groups and item-ID order within each group.
func identicalGroups(options []Alternative) [][]Alternative {
	groups := [][]Alternative{}
	indices := map[measurementKey]int{}
	for _, row := range options {
		key := identicalKey(row)
		idx, ok := indices[key]
		if !ok {
			idx = len(groups)
			indices[key] = idx
			groups = append(groups, nil)
		}
		groups[idx] = append(groups[idx], row)
	}
	for _, g := range groups {
		slices.SortFunc(g, func(a, b Alternative) int { return compareID(a.Item, b.Item) })
	}
	return groups
}

func groupRepresentative(group []Alternative) Alternative {
	row := slices.MinFunc(group, func(a, b Alternative) int { return representative(a.Item, b.Item) })
	for _, alt := range group {
		if compareID(alt.Item, row.Item) != 0 {
			row.Item.Identical = append(row.Item.Identical, member(alt.Item))
		}
	}
	return row
}

func (e *engine) publishSlot(r *BuildSearch, slot adapter.ItemSlot, equipped *pool.Item, options []Alternative, required loadout) {
	name := slot.String()
	var best *Item
	var bisKey measurementKey
	for i := range r.Best.Gear {
		if r.Best.Gear[i].Slot == name {
			best = &r.Best.Gear[i]
			reference := Alternative{Item: *best, Metrics: r.Best.Metrics, Change: difference(r.Best.Metrics, r.Best.Metrics)}
			if e.finalPolicy && (slot == adapter.MainHand || slot == adapter.OffHand) {
				for _, it := range r.Best.Gear {
					if it.Slot == otherHand(slot).String() {
						reference.PairedWith = &it
					}
				}
			}
			bisKey = identicalKey(reference)
			break
		}
	}
	counts := map[string]int{}
	seen := map[string]map[pool.ItemKey]bool{}
	for _, group := range identicalGroups(options) {
		if best != nil && identicalKey(group[0]) == bisKey {
			for _, r := range group {
				best.Identical = append(best.Identical, member(r.Item))
			}
			continue
		}
		row := groupRepresentative(group)
		selection := map[string]int{}
		keep := row.Change.Tie
		for _, alt := range group {
			id := pool.ItemKey{ID: alt.Item.ID, SuffixID: alt.Item.SuffixID}
			keep = keep || auditPiece(&alt.Item) == required[slot] && (alt.PairedWith == nil || auditPiece(alt.PairedWith) == required[otherHand(slot)])
			if alt.belowFloor {
				continue
			}
			for name, size := range e.selectionGroups(e.all.items[slot][id], equipped, alt.restrictions()) {
				if e.finalPolicy {
					if seen[name] == nil {
						seen[name] = map[pool.ItemKey]bool{}
					}
					if seen[name][id] {
						continue
					}
					seen[name][id] = true
				}
				selection[name] = size
			}
		}
		for group, limit := range selection {
			counts[group]++
			keep = keep || counts[group] <= limit
		}
		if keep {
			r.Alternatives[name] = append(r.Alternatives[name], row)
		}
	}
	// Pick the actual wearable member, including one folded into BiS.
	if equipped != nil {
		for _, restriction := range equipped.Restrictions {
			r.Restricted = append(r.Restricted, restrictionOption(name, restriction, options))
		}
	}
}
