package search

import (
	"fmt"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/prune"
	"github.com/safetybelt/forever-bis/rank"
)

// effectScreen builds candidate and floor loadouts together so a partner changes
// both sides of the comparison. Each distinct loadout is measured once per slot.
func (e *engine) effectScreen(current *adapter.Settings, partners pool.Pool, weights adapter.GearWeights, metric prune.Metric, slot adapter.ItemSlot, items []*pool.Item, precision float64) ([]prune.ScreenResult, error) {
	restore := adapter.StageScope("pruning effect screen")
	defer restore()
	screen := engine{id: e.id, base: current, selected: partners, weights: weights, all: e.all, cfg: e.cfg, sims: e.sims}
	if metric == prune.TMI {
		screen.weights = weights.Negated()
	}
	start := fromProto(current.Player.Equipment)
	type swap struct {
		key         pool.ItemKey
		gear, floor loadout
	}
	var swaps []swap
	groups := map[professions][]loadout{}
	var order []professions
	seen := map[loadout]bool{}
	add := func(g loadout, p professions) {
		if seen[g] {
			return
		}
		seen[g] = true
		if len(groups[p]) == 0 {
			order = append(order, p)
		}
		groups[p] = append(groups[p], g)
	}
	for _, item := range items {
		g := screen.withPartner(e.all.swapItem(start, slot, item), slot)
		if !e.all.legal(g, bonusLimit{}) {
			continue
		}
		floor := g
		floor[slot] = piece{}
		pair, ok := screen.pair(g)
		if !ok {
			continue
		}
		fp, ok := screen.pair(floor)
		if !ok {
			continue
		}
		add(g, pair)
		add(floor, fp)
		swaps = append(swaps, swap{item.Key(), g, floor})
	}
	estimates := map[loadout]adapter.Estimate{}
	equipment := map[loadout]*adapter.EquipmentSpec{}
	for _, p := range order {
		gear := groups[p]
		input := make([]*adapter.EquipmentSpec, len(gear))
		for i, g := range gear {
			input[i] = g.equipment()
			equipment[g] = input[i]
		}
		base := withGear(current, start, p)
		size := len(input)
		for metric == prune.DPS && size > 1 && adapter.BulkNeedsChunks(size, size, precision) {
			size = (size + 1) / 2
		}
		offset := 0
		for batch := range slices.Chunk(input, size) {
			rows, err := e.rankEffects(base, batch, metric, precision)
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				value := row.Metrics.DPS
				switch metric {
				case prune.TPS:
					value = row.Metrics.TPS
				case prune.TMI:
					value = row.Metrics.TMI
				}
				estimates[gear[offset+row.Index]] = value
			}
			offset += len(batch)
		}
		for _, g := range gear {
			if _, ok := estimates[g]; !ok {
				return nil, fmt.Errorf("missing %s estimate for %s", metric, slot)
			}
		}
	}
	out := make([]prune.ScreenResult, 0, len(swaps))
	for _, s := range swaps {
		out = append(out, prune.ScreenResult{Key: s.key, Value: estimates[s.gear], Floor: estimates[s.floor], FloorGear: equipment[s.floor]})
	}
	return out, nil
}

func (e *engine) rankEffects(base *adapter.Settings, gear []*adapter.EquipmentSpec, metric prune.Metric, precision float64) ([]rank.Result, error) {
	cfg := e.cfg
	cfg.Finalists = int32(len(gear))
	cfg.TargetErrorPct = precision
	cfg.TMITargetErrorPct = precision
	if metric == prune.DPS {
		return e.sims.bulk(rank.Bulk{ScenarioID: e.id, Settings: base, Config: cfg}, gear)
	}
	objective := rank.TPS
	if metric == prune.TMI {
		objective = rank.TMI
	}
	return (rank.SuccessiveHalving{ScenarioID: e.id, Settings: base, Config: cfg}).Rank(gear, objective, rank.Constraints{})
}
