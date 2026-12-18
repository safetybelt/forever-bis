package search

import (
	"fmt"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/prune"
	"github.com/safetybelt/forever-bis/rank"
)

// effectScreen builds candidate and floor loadouts together so a partner changes
// both sides of the comparison. Each distinct loadout is measured once per slot.
func (e *engine) effectScreen(current *adapter.Settings, partners pool.Pool, weights adapter.GearWeights, metric prune.Metric, slot adapter.ItemSlot, items []*pool.Item, cfg config.Pruning) ([]prune.ScreenResult, error) {
	restore := adapter.StageScope("pruning effect screen")
	defer restore()
	// Resolve each swap's professions and ranks from the scenario defaults,
	// including floors that no longer activate the incumbent's set bonus.
	screen := engine{id: e.id, base: e.base, selected: partners, weights: weights, all: e.all, cfg: e.cfg, sims: e.sims}
	if metric == prune.TMI {
		screen.weights = weights.Negated()
	}
	precision := cfg.EffectScreenErrorPct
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
		g := e.all.swapItem(start, slot, item)
		g[slot].enchant = 0
		g = screen.withPartner(g, slot)
		if !e.all.legal(g, bonusLimit{}) {
			continue
		}
		floor := g
		floor[slot] = piece{}
		if partner := e.all.items[adapter.OffHand][floor[adapter.OffHand].ItemKey]; slot == adapter.MainHand && partner != nil && adapter.MovesToEmptyMainHand(partner.Gear) {
			floor[adapter.MainHand], floor[adapter.OffHand] = floor[adapter.OffHand], piece{}
		}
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
	context := fmt.Sprintf("%s %s effect screen for %s: eligible=%d illegal=%d", e.id, metric, slot, len(items), len(items)-len(swaps))
	estimates := map[loadout]adapter.Estimate{}
	equipment := map[loadout]*adapter.EquipmentSpec{}
	for _, p := range order {
		gear := groups[p]
		input := make([]*adapter.EquipmentSpec, len(gear))
		for i, g := range gear {
			input[i] = g.equipment()
			equipment[g] = input[i]
		}
		base := withGear(screen.base, start, p)
		size := len(input)
		for metric == prune.DPS && size > 1 && adapter.BulkNeedsChunks(size, size, precision) {
			size = (size + 1) / 2
		}
		offset := 0
		for batch := range slices.Chunk(input, size) {
			rows, err := e.rankEffects(base, batch, metric, precision)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", context, err)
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
	}
	out := make([]prune.ScreenResult, 0, len(swaps))
	cache := confirmFloors{samples: map[loadout][]float64{}, precise: map[loadout]adapter.Estimate{}}
	for _, s := range swaps {
		value, ranked := estimates[s.gear]
		floor, rankedFloor := estimates[s.floor]
		if !ranked || !rankedFloor {
			continue
		}
		r := prune.ScreenResult{Key: s.key, Value: value, Floor: floor, FloorGear: equipment[s.floor]}
		if gain := r.Gain(metric); gain.Mean > 0 && gain.Mean <= gain.Error95 {
			gain, err := screen.confirmEffect(s.gear, s.floor, metric, cfg.EffectConfirmIterations, cache)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", context, err)
			}
			r.Confirmation = &gain
		}
		out = append(out, r)
	}
	if len(out) != len(swaps) || len(items) > 0 && len(out) == 0 {
		return nil, fmt.Errorf("%s evaluated=%d", context, len(out))
	}
	return out, nil
}

// Within a slot many swaps share the same floor and seed stream.
type confirmFloors struct {
	samples map[loadout][]float64
	precise map[loadout]adapter.Estimate
}

func (e *engine) confirmEffect(gear, floorGear loadout, metric prune.Metric, iterations int32, cache confirmFloors) (adapter.Estimate, error) {
	samples := func(g loadout) ([]float64, error) {
		p, _ := e.pair(g)
		m, err := e.sims.loadout(e.id, withGear(e.base, g, p), config.Ranking{MaxIterations: iterations})
		switch metric {
		case prune.TPS:
			return m.TPSIterations, err
		case prune.TMI:
			return m.TMIIterations, err
		default:
			return m.Iterations, err
		}
	}
	precise := func(g loadout) (adapter.Estimate, error) {
		p, _ := e.pair(g)
		target := e.cfg.TargetErrorPct
		if metric == prune.TMI {
			target = e.cfg.TMITargetErrorPct
		}
		rows, err := e.rankEffects(withGear(e.base, g, p), []*adapter.EquipmentSpec{g.equipment()}, metric, target)
		if err != nil {
			return adapter.Estimate{}, err
		}
		if metric == prune.TMI {
			return rows[0].Metrics.TMI, nil
		}
		return rows[0].Metrics.TPS, nil
	}

	values, err := samples(gear)
	if err != nil {
		return adapter.Estimate{}, err
	}
	floor, ok := cache.samples[floorGear]
	if !ok {
		floor, err = samples(floorGear)
		if err != nil {
			return adapter.Estimate{}, err
		}
		cache.samples[floorGear] = floor
	}
	if len(values) == int(iterations) && len(floor) == len(values) {
		gain := pairedGain(values, floor)
		if metric == prune.TMI {
			gain.Mean = -gain.Mean
		}
		return gain, nil
	}

	if metric == prune.DPS {
		return adapter.Estimate{}, fmt.Errorf("incomplete DPS confirmation for gear %+v", gear)
	}
	value, err := precise(gear)
	if err != nil {
		return adapter.Estimate{}, err
	}
	baseline, ok := cache.precise[floorGear]
	if !ok {
		baseline, err = precise(floorGear)
		if err != nil {
			return adapter.Estimate{}, err
		}
		cache.precise[floorGear] = baseline
	}
	return (prune.ScreenResult{Value: value, Floor: baseline}).Gain(metric), nil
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
