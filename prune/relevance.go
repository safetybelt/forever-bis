package prune

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
)

// Screen ranks a slot's eligible swaps and their empty-slot floors at the current gear.
// The provisional pool contains the score and weapon picks used for partners.
// A successful screen returns one result per legal swap, including losses.
type Screen func(*adapter.Settings, pool.Pool, adapter.GearWeights, Metric, adapter.ItemSlot, []*pool.Item, config.Pruning) ([]ScreenResult, error)

type ScreenResult struct {
	Confirmation *adapter.Estimate // gain in objective units, before the cap
	Key          pool.ItemKey
	Value, Floor adapter.Estimate
	FloorGear    *adapter.EquipmentSpec
}

// Gain is positive for an improvement, including a reduction in TMI.
func (r ScreenResult) Gain(metric Metric) adapter.Estimate {
	if r.Confirmation != nil {
		return *r.Confirmation
	}
	mean := r.Value.Mean - r.Floor.Mean
	if metric == TMI {
		mean = -mean
	}
	return adapter.Estimate{Mean: mean, Error95: math.Hypot(r.Value.Error95, r.Floor.Error95)}
}

type ConfirmationCount struct {
	Confirmed int `json:"confirmed"`
	Passed    int `json:"passed"`
}

type StepCount struct {
	*ConfirmationCount
	Kept    int `json:"kept"`
	Dropped int `json:"dropped"`
	Illegal int `json:"illegal,omitempty"`
}

type Floor struct {
	Gear  *adapter.EquipmentSpec `json:"gear"`
	Value adapter.Estimate       `json:"value"`
}

type Counts map[adapter.ItemSlot]map[string]StepCount

type Round struct {
	Counts Counts                       `json:"counts"`
	Gear   *adapter.EquipmentSpec       `json:"gear"`
	Floors map[adapter.ItemSlot][]Floor `json:"floors"`
}

type itemRank struct {
	item     *pool.Item
	score    float64
	suffixes []*pool.Item
	reason   string
	passed   bool
}

func scoreItems(slot adapter.ItemSlot, items []*pool.Item, weights adapter.GearWeights, metric Metric) []*itemRank {
	rows := sortedScores(slot, items, weights, metric)
	var result []*itemRank
	byID := map[int32]*itemRank{}
	for _, row := range rows {
		id := row.item.Gear.Id
		r := byID[id]
		if r == nil {
			r = &itemRank{item: row.item, score: row.score}
			byID[id] = r
			result = append(result, r)
		}
		r.suffixes = append(r.suffixes, row.item)
	}
	return result
}

func materialize(full pool.Pool, ranks map[adapter.ItemSlot][]*itemRank, suffixLimit int) pool.Pool {
	out := full
	out.BySlot = make(map[adapter.ItemSlot][]*pool.Item, len(ranks))
	out.EffectPass = make(map[adapter.ItemSlot]map[int32]bool)
	for slot, rows := range ranks {
		kept := map[pool.ItemKey]bool{}
		out.EffectPass[slot] = map[int32]bool{}
		for _, r := range rows {
			if r.reason == "" {
				continue
			}
			if r.passed {
				out.EffectPass[slot][r.item.Gear.Id] = true
			}
			for _, i := range r.suffixes[:min(suffixLimit, len(r.suffixes))] {
				kept[i.Key()] = true
			}
		}
		out.BySlot[slot] = nil
		for _, item := range full.BySlot[slot] {
			if kept[item.Key()] {
				out.BySlot[slot] = append(out.BySlot[slot], item)
			}
		}
	}
	return out
}

func keepScores(slot adapter.ItemSlot, rows []*itemRank, cfg config.Pruning) {
	limit := cfg.ItemsPerSlot
	if adapter.IsRingOrTrinketSlot(slot) {
		limit = cfg.ItemsPerRingOrTrinketSlot
	}
	scoreCount := map[bool]int{}
	weapons := map[adapter.WeaponGroup]int{}
	for _, r := range rows {
		if r.score <= 0 {
			continue
		}
		twoHand := slot == adapter.MainHand && adapter.IsTwoHanded(r.item.Gear)
		if scoreCount[twoHand] < limit {
			scoreCount[twoHand]++
			r.reason = "score"
		}
		if adapter.IsWeapon(r.item.Gear) {
			g := adapter.GroupWeapon(r.item.Gear)
			weapons[g]++
			if weapons[g] <= cfg.WeaponsPerGroup && r.reason == "" {
				r.reason = "weapon"
			}
		}
	}
}

func eligible(r *itemRank, sets map[int32]bool, encounter adapter.EffectTags) bool {
	g := r.item.Gear
	return sets[g.Id] && r.score <= 0 || r.reason == "" && (r.item.UnsimulatedEffect || adapter.HasSimulatedEffect(g) || adapter.ConditionalTags(g).Matches(encounter))
}

func applyScreen(rows []*itemRank, results []ScreenResult, metric Metric, limit int) {
	values := map[int32]float64{}
	for _, v := range results {
		gain := v.Gain(metric)
		if gain.Mean <= gain.Error95 {
			continue
		}
		if prev, ok := values[v.Key.ID]; !ok || gain.Mean > prev {
			values[v.Key.ID] = gain.Mean
		}
	}
	ids := slices.Sorted(maps.Keys(values))
	slices.SortStableFunc(ids, func(a, b int32) int { return cmp.Compare(values[b], values[a]) })
	byID := map[int32]*itemRank{}
	for _, r := range rows {
		byID[r.item.Gear.Id] = r
	}
	counts := map[adapter.WeaponGroup]int{}
	for _, id := range ids {
		r := byID[id]
		r.passed = true
		var g adapter.WeaponGroup
		if adapter.IsWeapon(r.item.Gear) {
			g = adapter.GroupWeapon(r.item.Gear)
		}
		if counts[g] >= limit {
			continue
		}
		counts[g]++
		if r.reason == "" {
			r.reason = "effect"
		}
	}
}

type setKey struct {
	id   int32
	name string
}

func setOf(i *pool.Item) setKey {
	if id := i.Gear.GetSetId(); id != 0 {
		return setKey{id: id}
	}
	return setKey{name: i.Gear.GetSetName()}
}

// Counts are cumulative at the end of the named step. A later rule can add
// an item that was outside an earlier budget, or remove an irrelevant set.
func countKept(rows []*itemRank, total, suffixLimit int, reasons ...string) StepCount {
	kept := 0
	for _, row := range rows {
		if slices.Contains(reasons, row.reason) {
			kept += min(suffixLimit, len(row.suffixes))
		}
	}
	return StepCount{Kept: kept, Dropped: total - kept}
}

// Select applies the relevance rules at exactly the gear used for weights.
func Select(spec string, current *adapter.Settings, full pool.Pool, sets map[int32]bool, weights adapter.GearWeights, metric Metric, cfg config.Pruning, screen Screen) (pool.Pool, Round, error) {
	round := Round{Counts: map[adapter.ItemSlot]map[string]StepCount{}, Gear: current.GetPlayer().GetEquipment(), Floors: map[adapter.ItemSlot][]Floor{}}
	ranks := map[adapter.ItemSlot][]*itemRank{}
	slots := slices.Sorted(maps.Keys(full.BySlot))
	for _, slot := range slots {
		ranks[slot] = scoreItems(slot, full.BySlot[slot], weights, metric)
		keepScores(slot, ranks[slot], cfg)
		rows, total := ranks[slot], len(full.BySlot[slot])
		scores := countKept(rows, total, cfg.SuffixesPerItem, "score")
		weapons := countKept(rows, total, cfg.SuffixesPerItem, "score", "weapon")
		counts := map[string]StepCount{"score": scores, "weapon": weapons, "conditional": weapons}
		round.Counts[slot] = counts
	}
	initial := materialize(full, ranks, cfg.SuffixesPerItem)
	encounter := adapter.EncounterTags(current.GetEncounter())
	relevantSets := map[setKey]bool{}
	for _, slot := range slots {
		rows := ranks[slot]
		var inputs []*pool.Item
		var confirmed, passed, illegal int
		for _, r := range rows {
			if eligible(r, sets, encounter) {
				inputs = append(inputs, r.suffixes...)
			}
		}
		if len(inputs) > 0 {
			if screen == nil {
				return pool.Pool{}, round, fmt.Errorf("missing effect screen for %s", slot)
			}
			results, err := screen(current, initial, weights, metric, slot, inputs, cfg)
			if err != nil {
				return pool.Pool{}, round, fmt.Errorf("effect screen %s: %w", slot, err)
			}
			illegal = len(inputs) - len(results)
			limit := cfg.EffectItemsPerSlot
			if adapter.IsRingOrTrinketSlot(slot) {
				limit = cfg.EffectItemsPerRingOrTrinketSlot
			}
			applyScreen(rows, results, metric, limit)
			seen := map[*adapter.EquipmentSpec]bool{}
			for _, v := range results {
				if v.Confirmation != nil {
					confirmed++
					if v.Confirmation.Mean > v.Confirmation.Error95 {
						passed++
					}
				}
				if v.FloorGear != nil && !seen[v.FloorGear] {
					round.Floors[slot] = append(round.Floors[slot], Floor{v.FloorGear, v.Floor})
					seen[v.FloorGear] = true
				}
			}
		}
		effect := countKept(rows, len(full.BySlot[slot]), cfg.SuffixesPerItem, "score", "weapon", "effect")
		effect.ConfirmationCount = &ConfirmationCount{Confirmed: confirmed, Passed: passed}
		effect.Illegal = illegal
		round.Counts[slot]["effect"] = effect
		for _, r := range rows {
			if sets[r.item.Gear.Id] && (r.score > 0 || r.passed) {
				relevantSets[setOf(r.item)] = true
			}
		}
	}
	forced := map[int32]bool{}
	for _, entry := range cfg.ForceKeep {
		if entry.Spec == "*" || entry.Spec == spec {
			forced[entry.ItemID] = true
		}
	}
	for _, slot := range slots {
		rows := ranks[slot]
		coverage := slotCoverage{sources: map[adapter.SourceCategory]bool{}}
		for _, r := range rows {
			id := r.item.Gear.Id
			if sets[id] {
				if !relevantSets[setOf(r.item)] {
					r.reason = ""
				} else if r.reason == "" {
					r.reason = "set"
				}
			}
			if (r.score > 0 || r.passed) && coverage.add(r.item) && r.reason == "" {
				r.reason = "coverage"
			}
			if forced[id] && r.reason == "" {
				r.reason = "force_keep"
			}
		}
		counts := round.Counts[slot]
		total := len(full.BySlot[slot])
		counts["set"] = countKept(rows, total, cfg.SuffixesPerItem, "score", "weapon", "effect", "set")
		counts["coverage"] = countKept(rows, total, cfg.SuffixesPerItem, "score", "weapon", "effect", "set", "coverage")
		counts["force_keep"] = countKept(rows, total, cfg.SuffixesPerItem, "score", "weapon", "effect", "set", "coverage", "force_keep")

	}
	return materialize(full, ranks, cfg.SuffixesPerItem), round, nil
}
