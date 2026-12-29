package search

import (
	"cmp"
	"fmt"
	"iter"
	"log"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/rank"
)

type swapResult struct {
	slot adapter.ItemSlot
	contender
}

// Offer the retained enchant, the optimizer's choice for the changed slot,
// and each compatible proc. Preserve that order to break equal scores.
func (e *engine) alternativeVariants(winner loadout, slot adapter.ItemSlot, item *pool.Item, enchants []*adapter.Enchant) ([]loadout, error) {
	g := e.withPartner(e.all.swapItem(winner, slot, item), slot)
	if !e.all.legal(g, e.limit) {
		return nil, nil
	}
	if _, ok := e.pair(g); !ok {
		g[slot].enchant = 0
		if _, ok = e.pair(g); !ok {
			return nil, nil
		}
	}
	variants := []loadout{g}
	if len(enchants) == 0 {
		return variants, nil
	}
	opt, err := e.optimizedGear(g, []adapter.ItemSlot{slot})
	if err != nil {
		return nil, err
	}
	if opt != g {
		variants = append(variants, opt)
	}
	for _, enchant := range enchants {
		if enchant.GetProcKind() == 0 && enchant.GetProcRate() == nil {
			continue
		}
		variant := g
		variant[slot].enchant = enchant.GetEffectId()
		if _, ok := e.pair(variant); ok && !slices.Contains(variants, variant) {
			variants = append(variants, variant)
		}
	}
	return variants, nil
}

// Screen every legal replacement together before confirming a slot leader.
func (e *engine) screenSlot(winner loadout, slot adapter.ItemSlot) ([]contender, error) {
	choices := []loadout{winner}
	for _, item := range e.selected.BySlot[slot] {
		if item.Key() == winner[slot].ItemKey {
			continue
		}
		variants, err := e.alternativeVariants(winner, slot, item, e.all.enchants[slot][item.Key().ID])
		if err != nil {
			return nil, err
		}
		choices = append(choices, variants...)
	}
	if slot == adapter.MainHand && e.twoHand(winner) {
		return e.rankWithOneHandPairs(winner, choices[:1], choices[1:])
	}
	if len(choices) == 1 {
		return nil, nil
	}
	return e.rankWith(choices, 1)
}

// A profession-restricted winner also needs a finalist that is wearable without
// that profession, even when no source or faction group would select one.
func (e *engine) selectionGroups(item, winner *pool.Item, restrictions []pool.Restriction) map[string]int {
	groups := map[string]int{"all": e.selection.Top}
	for _, source := range item.Sources {
		groups["source/"+string(source.Category)] = e.selection.PerSource
	}
	for _, faction := range []adapter.Faction{adapter.Alliance, adapter.Horde} {
		if !slices.ContainsFunc(restrictions, func(r pool.Restriction) bool { return r.Faction != "" && r.Faction != faction }) {
			groups["faction/"+string(faction)] = e.selection.Top
			if e.finalPolicy {
				for _, source := range item.Sources {
					groups["intersection/"+string(source.Category)+"/"+string(faction)] = e.selection.PerSource
				}
			}
		}
	}
	if winner != nil {
		for _, r := range winner.Restrictions {
			if r.Kind == pool.ProfessionRestriction && usableWithout(restrictions, r) {
				groups["without/"+r.Profession] = 1
			}
		}
	}
	return groups
}

type selectionGroup struct {
	variants   []loadout
	size       int
	candidates int
}

// In the worst case all variants of the N-1 most heavily enchanted
// candidates precede the best variant of candidate N.
func variantCutoff(gear []loadout, slot adapter.ItemSlot, n int) int {
	counts := map[pool.ItemKey]int{}
	for _, g := range gear {
		counts[g[slot].ItemKey]++
	}
	largest := slices.SortedFunc(maps.Values(counts), func(a, b int) int { return cmp.Compare(b, a) })
	if len(largest) == 0 || n == 0 {
		return 0
	}
	count := 1
	for _, v := range largest[:min(n, len(largest))-1] {
		count += v
	}
	return count
}

type screenRanking func([]loadout, int32) ([]contender, error)

// When the group exceeds the call budget, split by enchant first. In each
// partition every row is a distinct candidate, so the bulk ranker only needs
// N survivors. Rank their union together for the group's final comparison.
func narrowEnchantPartitions(gear []loadout, slot adapter.ItemSlot, n int, rank screenRanking, eq enchantEquivalence) ([]loadout, error) {
	partitions := map[int32][]loadout{}
	for _, g := range gear {
		id := g[slot].enchant
		partitions[id] = append(partitions[id], g)
	}
	var survivors []loadout
	type screenedPartition struct {
		inputs, finalists []loadout
	}
	var inactivePartitions []screenedPartition
	for _, id := range slices.Sorted(maps.Keys(partitions)) {
		batch := partitions[id]
		inactive := len(eq.inactive) != 0 && (id == 0 || eq.inactive[id])
		if inactive {
			match := slices.IndexFunc(inactivePartitions, func(prev screenedPartition) bool { return eq.samePartition(prev.inputs, batch) })
			if match >= 0 {
				// Replay these finalists at their original positions. The full
				// survivor union determines the next call's budget and tie order.
				for _, g := range inactivePartitions[match].finalists {
					g[slot].enchant = id
					survivors = append(survivors, g)
				}
				continue
			}
		}
		start := len(survivors)
		if len(batch) <= n {
			survivors = append(survivors, batch...)
		} else {
			rows, err := rank(batch, int32(n))
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				survivors = append(survivors, row.gear)
			}
		}
		if inactive {
			inactivePartitions = append(inactivePartitions, screenedPartition{batch, survivors[start:]})
		}
	}
	return survivors, nil
}

// The bulk ranker chunks large inputs, but its final comparison must fit all
// requested finalists in one call. When even the finalists exceed that
// budget, score all variants in batches and merge their screened scores.
func (e *engine) rankAlternativeScreen(gear []loadout, finalists int32) ([]contender, error) {
	count := int(finalists)
	pct := e.policy.Search.ScreenErrorPct
	if !adapter.BulkNeedsChunks(min(len(gear), count+1), count, pct) || count <= 1 {
		return e.rankWith(gear, finalists)
	}
	batchSize := count
	for batchSize > 1 && adapter.BulkNeedsChunks(batchSize, batchSize, pct) {
		batchSize /= 2
	}
	var rows []contender
	for batch := range slices.Chunk(gear, batchSize) {
		ranked, err := e.rankWith(batch, int32(len(batch)))
		if err != nil {
			return nil, err
		}
		rows = append(rows, ranked...)
	}
	slices.SortStableFunc(rows, func(a, b contender) int { return cmp.Compare(b.score, a.score) })
	return rows[:min(len(rows), count)], nil
}

func (e *engine) rankDistinct(slot adapter.ItemSlot, gear []loadout, limit int, rank screenRanking, eq enchantEquivalence) ([]contender, error) {
	n := min(limit, len(gear))
	if n == 0 {
		return nil, nil
	}
	count := variantCutoff(gear, slot, n)
	if count > n && adapter.BulkNeedsChunks(len(gear), count, e.policy.Search.ScreenErrorPct) {
		var err error
		gear, err = narrowEnchantPartitions(gear, slot, n, rank, eq)
		if err != nil {
			return nil, err
		}
		count = variantCutoff(gear, slot, n)
	}
	if len(eq.inactive) > 0 {
		if !adapter.BulkNeedsChunks(len(gear), count, e.policy.Search.ScreenErrorPct) {
			gear = eq.distinct(gear)
		} else if count == 1 {
			gear = eq.chunkedWinner(gear)
		}
		count = variantCutoff(gear, slot, n)
	}
	rows, err := rank(gear, int32(count))
	if err != nil {
		return nil, err
	}
	var finalists []contender
	seen := map[pool.ItemKey]bool{}
	for _, row := range rows {
		key := row.gear[slot].ItemKey
		if seen[key] {
			continue
		}
		seen[key] = true
		finalists = append(finalists, row)
		if len(finalists) == n {
			break
		}
	}
	return finalists, nil
}

// Exhaustive mode uses the kept pool directly. Fast mode uses the weapon screen.
func (e *engine) oneHandPairs(winner loadout) iter.Seq[loadout] {
	return func(yield func(loadout) bool) {
		hands := e.hands
		if hands == nil {
			hands = e.selected.BySlot
		}
		for _, main := range hands[adapter.MainHand] {
			if adapter.IsTwoHanded(main.Gear) {
				continue
			}
			for _, g := range e.swaps(winner, adapter.MainHand, main) {
				for _, off := range hands[adapter.OffHand] {
					for _, pair := range e.swaps(g, adapter.OffHand, off) {
						if !yield(pair) {
							return
						}
					}
				}
			}
		}
	}
}

// Bound both raw loadouts and the subsequent ranking of batch winners. Small
// screens still compare all moves together, in their original tie-break order.
const weaponPairBatchLimit = 1024

func (e *engine) rankWithOneHandPairs(winner loadout, before, after []loadout) ([]contender, error) {
	return e.rankSwapBatches(1, nil, slices.Values(before), e.oneHandPairs(winner), slices.Values(after))
}

// Keep the requested shortlist from every batch, including the final partial
// batch. Compact the accumulated finalists before another batch would exceed
// the same limit. Callers request at most half the batch size.
func (e *engine) rankSwapBatches(width int32, rejected map[loadout]bool, sequences ...iter.Seq[loadout]) ([]contender, error) {
	var batch, finalists []loadout
	for _, moves := range sequences {
		for g := range moves {
			if rejected[g] {
				continue
			}
			if len(batch) == weaponPairBatchLimit {
				rows, err := e.rankWith(batch, width)
				if err != nil {
					return nil, err
				}
				for _, row := range rows {
					finalists = append(finalists, row.gear)
				}
				if len(finalists)+int(width) > weaponPairBatchLimit {
					rows, err = e.rankWith(finalists, width)
					if err != nil {
						return nil, err
					}
					finalists = finalists[:0]
					for _, row := range rows {
						finalists = append(finalists, row.gear)
					}
				}
				batch = batch[:0]
			}
			batch = append(batch, g)
		}
	}
	rows, err := e.rankWith(batch, width)
	if err != nil || len(finalists) == 0 {
		return rows, err
	}
	for _, row := range rows {
		finalists = append(finalists, row.gear)
	}
	return e.rankWith(finalists, width)
}

func (e *engine) bestOneHandPair(winner loadout, promotion *promotionCheck) (loadout, error) {
	if !e.twoHand(winner) {
		return loadout{}, nil
	}
	// Both selectors construct the opening shortlist on the same build start
	// and final kept pool, using the weapon screen's configured precision.
	source := e
	if e.openingPolicy != nil {
		if e.openingScreen == nil {
			screen := *e
			screen.policy = e.openingPolicy
			screen.effects = nil
			if err := screen.prepareScreens(e.all.seed(fromProto(e.base.Player.Equipment), e.limit)); err != nil {
				return loadout{}, err
			}
			e.openingScreen = &screen
		}
		source = e.openingScreen
	}
	opening := *source
	opening.hands = maps.Clone(source.hands)
	for {
		rows, err := opening.rankWithOneHandPairs(winner, nil, nil)
		if err != nil {
			return loadout{}, err
		}
		if len(rows) > 0 {
			pair, err := e.optimizeWithCheck(rows[0].gear, []adapter.ItemSlot{adapter.MainHand, adapter.OffHand}, func(g loadout, m Metrics) { promotion.consider(adapter.MainHand, g, m) })
			return pair.gear, err
		}
		if !opening.extendPairShortlists() {
			return loadout{}, nil
		}
	}
}

func (e *engine) extendPairShortlists() bool {
	if e.hands == nil {
		return false
	}
	if e.partners == nil {
		e.preparePartners()
	}
	extended := false
	for _, slot := range []adapter.ItemSlot{adapter.MainHand, adapter.OffHand} {
		items := slices.Clone(e.hands[slot])
		remaining := 0
		for _, it := range items {
			if !adapter.IsTwoHanded(it.Gear) {
				remaining++
			}
		}
		remaining = max(1, remaining)
		for _, p := range e.partners[slot] {
			it := e.all.items[slot][p.ItemKey]
			if slices.Contains(items, it) {
				continue
			}
			items = append(items, it)
			extended = true
			remaining--
			if remaining == 0 {
				break
			}
		}
		e.hands[slot] = items
	}
	return extended
}

func (e *engine) alternativeBase(winner loadout, slot adapter.ItemSlot, item *pool.Item) loadout {
	if e.bestPair[adapter.OffHand].ID != 0 && (slot == adapter.OffHand || slot == adapter.MainHand && !adapter.IsTwoHanded(item.Gear)) {
		return e.bestPair
	}
	return winner
}

func (e *engine) alternatives(winner loadout, promotion *promotionCheck) ([]swapResult, error) {
	if e.singletons != nil {
		// A two-handed pass can skip an ordinary hand table altogether.
		delete(e.admitted, adapter.MainHand)
		delete(e.admitted, adapter.OffHand)
	}
	e.passCounts = append(e.passCounts, AlternativesPassCounts{})
	pair, err := e.bestOneHandPair(winner, promotion)
	if err != nil {
		return nil, err
	}
	e.finishOffHand = nil
	e.bestPair = pair
	e.screened = make(map[adapter.ItemSlot]map[pool.ItemKey]bool)
	bySlot := make([][]swapResult, len(winner))
	for i := range winner {
		slot := adapter.ItemSlot(i)
		if e.twoHand(winner) && (slot == adapter.MainHand || slot == adapter.OffHand) {
			continue
		}
		bySlot[i], err = e.slotAlternatives(winner, slot, promotion)
		if err != nil {
			return nil, err
		}
	}
	if e.twoHand(winner) {
		if pair[adapter.OffHand].ID == 0 {
			bySlot[adapter.MainHand], err = e.slotAlternatives(winner, adapter.MainHand, promotion)
			if err == nil && e.finalPolicy && len(e.history[adapter.OffHand.String()]) > 0 {
				bySlot[adapter.OffHand], err = e.slotAlternatives(winner, adapter.OffHand, promotion)
			}
		} else {
			err = e.ascendPair(winner, bySlot, promotion)
			if err == nil && e.finishOffHand != nil {
				bySlot[adapter.OffHand], err = e.finishOffHand(bySlot[adapter.OffHand])
			}
			e.finishOffHand = nil
		}
	}
	return slices.Concat(bySlot...), err
}

func (e *engine) ascendPair(winner loadout, bySlot [][]swapResult, promotion *promotionCheck) error {
	counts := &e.passCounts[len(e.passCounts)-1]
	limit := e.selection.MaxPairSteps
	if limit == 0 {
		limit = config.DefaultMaxPairSteps
	}
	hand := adapter.MainHand
	for step := 1; ; step++ {
		rows, err := e.slotAlternatives(winner, hand, promotion)
		if err != nil {
			return err
		}
		bySlot[hand] = rows
		counts.PairSteps++
		previous := e.bestPair
		best := contender{previous, e.measured[previous].metrics.DPS.Mean}
		for _, r := range rows {
			if r.gear[adapter.OffHand].ID == 0 || r.gear[otherHand(hand)] != previous[otherHand(hand)] {
				continue
			}
			if r.score > best.score || r.score == best.score && best.gear != previous && e.comparePiece(hand, r.gear[hand], best.gear[hand]) < 0 {
				best = r.contender
			}
		}
		if step > limit {
			if best.gear != previous {
				other := otherHand(hand)
				bySlot[other] = append(bySlot[other], swapResult{other, best})
			}
			e.bestPair = best.gear
			return nil
		}
		e.bestPair = best.gear
		if step == limit {
			counts.Warning = fmt.Sprintf("pair ascent reached alternatives.max_pair_steps=%d", limit)
		}
		if step >= 2 && best.gear == previous {
			return nil
		}
		hand = otherHand(hand)
	}
}

func (e *engine) comparePiece(slot adapter.ItemSlot, a, b piece) int {
	if d := cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.SuffixID, b.SuffixID)); d != 0 {
		return d
	}
	return cmp.Or(cmp.Compare(e.all.entry(slot, a).EnchantSpellID, e.all.entry(slot, b).EnchantSpellID), cmp.Compare(a.enchant, b.enchant))
}

// Canonical rows carry their actual partner. Earlier selectors only record
// one-hand alternatives to a two-handed winner.
func (e *engine) pairedItem(winner, gear loadout, slot adapter.ItemSlot) *pool.Item {
	if (slot != adapter.MainHand && slot != adapter.OffHand) || !e.finalPolicy && (!e.twoHand(winner) || e.twoHand(gear)) {
		return nil
	}
	other := otherHand(slot)
	return e.all.items[other][gear[other].ItemKey]
}

func (e *engine) slotAlternatives(winner loadout, slot adapter.ItemSlot, promotion *promotionCheck) ([]swapResult, error) {
	if e.singletons != nil {
		e.singletons.activeScreens = e.singletons.screens[slot]
		defer func() { e.singletons.activeScreens = nil }()
	}
	groups := make(map[string]*selectionGroup)
	candidates := make(map[pool.ItemKey][]loadout)
	eq := enchantEquivalence{slot, adapter.InactiveWeaponEnchants(e.upstreamPin, e.base, slot)}
	procOptions := make(map[int32][]*adapter.Enchant)
	e.screened[slot] = make(map[pool.ItemKey]bool)
	items := e.selected.BySlot[slot]
	history := map[pool.ItemKey][]loadout{}
	if e.finalPolicy {
		items, history = e.admitAlternatives(winner, slot)
		if e.admitted == nil {
			e.admitted = map[adapter.ItemSlot][]*pool.Item{}
		}
		e.admitted[slot] = items
	}
	if journal := e.journal; journal != nil {
		var admitted []pool.ItemKey
		for _, it := range items {
			admitted = append(admitted, it.Key())
		}
		journal(map[string]any{"pass": len(e.passCounts), "slot": slot.String(), "admitted": admitted, "reference": winner.equipment(), "pair": e.bestPair.equipment()})
	}
	// A finding is entitled to a current measurement even outside the bulk window.
	for _, row := range e.history[slot.String()] {
		if !e.finalPolicy || row.Origin != "finding" {
			continue
		}
		g := exactSetup(winner, slot, row.Item, row.Partner)
		if e.unavailable(g) != "" || g == winner {
			continue
		}
		if e.sampled != nil {
			// An identical item may already have populated the search cache by folding.
			// The audit needs samples for this exact request.
			if prior, exact := e.sampled[g]; !exact || !prior.sampleOrigin.Matches(e.auditRun, e.upstreamPin) {
				delete(e.measured, g)
			}
		}
		restore := adapter.RequireCurrentSamples()
		_, err := e.measure(g)
		restore()
		if err != nil {
			return nil, err
		}
		key := g[slot].ItemKey
		if !slices.Contains(candidates[key], g) {
			candidates[key] = append(candidates[key], g)
		}
	}
	for _, item := range items {
		if e.policy != nil && item.Key() == winner[slot].ItemKey && len(history[item.Key()]) == 0 {
			continue
		}
		base := e.alternativeBase(winner, slot, item)
		id := item.Key().ID
		options := e.all.enchants[slot][id]
		if e.policy != nil {
			if _, ok := procOptions[id]; !ok {
				procOptions[id] = remaining(options)
			}
			options = procOptions[id]
		}
		variants, err := e.alternativeVariants(base, slot, item, options)
		if err != nil {
			return nil, err
		}
		if e.twoHand(winner) && e.bestPair[adapter.OffHand].ID == 0 && slot == adapter.OffHand || item.Key() == winner[slot].ItemKey && e.policy != nil {
			variants = nil
		}
		for _, g := range history[item.Key()] {
			if g != winner && !slices.Contains(variants, g) {
				variants = append(variants, g)
			}
		}
		if len(variants) == 0 {
			continue
		}
		e.screened[slot][item.Key()] = true
		// The retained pair always gets a row. Measure its enchant variants
		// against the retained setup, even if another item wins every group.
		if e.policy == nil || base != winner && base[slot].ItemKey == item.Key() {
			for _, g := range eq.distinct(variants) {
				if !slices.Contains(candidates[item.Key()], g) {
					candidates[item.Key()] = append(candidates[item.Key()], g)
				}
			}
		}
		if e.policy == nil {
			continue
		}
		for _, variant := range variants {
			restrictions := item.Restrictions
			if partner := e.pairedItem(winner, variant, slot); partner != nil {
				restrictions = slices.Concat(restrictions, partner.Restrictions)
			}
			sizes := e.selectionGroups(item, e.all.items[slot][winner[slot].ItemKey], restrictions)
			if slot == adapter.MainHand && winner[adapter.OffHand].ID != 0 && adapter.IsTwoHanded(item.Gear) {
				sizes["two-hand"] = 1
			}
			for name, size := range sizes {
				g := groups[name]
				if g == nil {
					g = &selectionGroup{size: size}
					groups[name] = g
				}
				g.variants = append(g.variants, variant)
				if variant == variants[0] {
					g.candidates++
				}
			}
		}
	}

	// Pool order is also the tie-breaker for equal measured scores.
	twins := newTwinMeasurements()
	if item := e.all.items[slot][winner[slot].ItemKey]; item != nil {
		if _, ok := e.measured[winner]; ok {
			if _, err := twins.measure(e, slot, item, winner); err != nil {
				return nil, err
			}
		}
	}
	if e.policy != nil {
		base := e.measured[winner].metrics
		window := slotWindow{pair: e.bestPair, e: e, slot: slot, winner: winner, base: base, twins: twins, candidates: candidates}
		window.counts = &AlternativesPassCounts{}
		if n := len(e.passCounts); n > 0 {
			window.counts = &e.passCounts[n-1]
		}
		relativeMargin := math.Hypot(e.cfg.TargetErrorPct/100, base.DPS.Error95/base.DPS.Mean)
		if len(base.iterations) >= 2 {
			// Residuals on shared seeds can be negatively correlated.
			relativeMargin = e.cfg.TargetErrorPct/100 + base.DPS.Error95/base.DPS.Mean
		}
		window.tieEdge = base.DPS.Mean / (1 + relativeMargin)
		if slot == adapter.OffHand && e.twoHand(winner) {
			window.rankings = make(map[*selectionGroup]variantRanking)
			e.finishOffHand = func(rows []swapResult) ([]swapResult, error) {
				if window.floor == nil || window.pair == e.bestPair {
					return rows, nil
				}
				finalFloor, err := e.slotFloor(e.bestPair, slot)
				if err != nil {
					return nil, err
				}
				for _, variants := range candidates {
					for _, g := range variants {
						m := e.measured[g].metrics
						if aboveFloor(m, *window.floor) && !aboveFloor(m, finalFloor) {
							// Continue the original rankings against their original partner.
							// The refresh can change which rows pass the publication floor.
							window.floor = &finalFloor
							window.counts.ReusedFactions -= window.reused
							window.reused = 0
							if err := window.screen(groups, eq); err != nil {
								return nil, err
							}
							completed, err := e.measuredSlot(winner, slot, window.pair, promotion, twins, candidates)
							for _, r := range rows {
								if r.gear[adapter.MainHand] != window.pair[adapter.MainHand] {
									completed = append(completed, r)
								}
							}
							return completed, err
						}
					}
				}
				return rows, nil
			}
		}
		if err := window.screen(groups, eq); err != nil {
			return nil, err
		}
	}
	return e.measuredSlot(winner, slot, e.bestPair, promotion, twins, candidates)
}

func (e *engine) measuredSlot(winner loadout, slot adapter.ItemSlot, pair loadout, promotion *promotionCheck, twins twinMeasurements, candidates map[pool.ItemKey][]loadout) ([]swapResult, error) {
	var results []swapResult
	items := e.selected.BySlot[slot]
	if e.finalPolicy {
		// A deferred pair refresh can finish an earlier admission generation.
		// The candidate map selects precisely its items in catalog order.
		items = e.all.BySlot[slot]
	}
	for _, item := range items {
		key := item.Key()
		bests := map[piece]contender{}
		var partners []piece
		for _, variant := range candidates[key] {
			m, err := twins.measure(e, slot, item, variant)
			if err != nil {
				return nil, err
			}
			promotion.consider(slot, variant, m.metrics)
			partner := piece{}
			if e.finalPolicy && (slot == adapter.MainHand || slot == adapter.OffHand) {
				partner = variant[otherHand(slot)]
			}
			best, seen := bests[partner]
			if !seen {
				partners = append(partners, partner)
			}
			if !seen || m.metrics.DPS.Mean > best.score || m.metrics.DPS.Mean == best.score && pair[adapter.OffHand].ID != 0 && (slot == adapter.MainHand || slot == adapter.OffHand) && (variant == pair || best.gear != pair && e.comparePiece(slot, variant[slot], best.gear[slot]) < 0) {
				bests[partner] = contender{variant, m.metrics.DPS.Mean}
			}
		}
		for _, partner := range partners {
			best := bests[partner]
			if best.gear != winner {
				results = append(results, swapResult{slot, best})
			}
		}
	}
	return results, nil
}

// A late enchant change or an interaction across slots can improve a beam
// finalist. Repeat around the improved winner until every legal swap ties or loses.
func (e *engine) refine(finalists []contender) (loadout, []swapResult, error) {
	return e.refineWithAlternatives(finalists[0].gear)
}

// Collect promotion evidence across the complete pass, including hand tables
// that a later partner re-screen replaces. Published rows still use mean DPS.
type promotionCheck struct {
	prior  *Metrics
	base   Metrics
	best   swapResult
	change dpsComparison
}

func (p *promotionCheck) consider(slot adapter.ItemSlot, g loadout, m Metrics) {
	if p == nil || m.DPS.Mean <= p.best.score {
		return
	}
	d := compareDPS(m, p.base)
	if d.gap > d.margin && (p.prior == nil || !promotes(*p.prior, m)) {
		p.best = swapResult{slot, contender{g, m.DPS.Mean}}
		p.change = d
	}
}

func (e *engine) refineWithAlternatives(start loadout) (loadout, []swapResult, error) {
	e.limitCheck = nil
	for round := 1; ; round++ {
		winner := start
		if e.policy != nil {
			var err error
			winner, err = e.fastRefine(start)
			if err != nil {
				return loadout{}, nil, err
			}
		}
		base, err := e.measure(winner)
		if err != nil {
			return loadout{}, nil, err
		}
		promotion := promotionCheck{base: base.metrics, prior: e.prior}
		e.refinementStage("alternatives")
		swaps, err := e.alternatives(winner, &promotion)
		if err != nil {
			return loadout{}, nil, err
		}
		if err := e.coverSingletons(winner, &promotion); err != nil {
			return loadout{}, nil, err
		}
		best := promotion.best
		if journal := e.journal; journal != nil {
			journal(map[string]any{"pass": round, "reference": winner.equipment(), "candidate": best.gear.equipment(), "candidate_mean": best.score, "comparison": promotion.change.gap, "margin": promotion.change.margin, "repeat": best.score != 0 && (e.policy == nil || round < e.policy.Search.RefineRounds)})
		}
		// Paired wins on different sample prefixes can cycle. Exhaustive
		// refine has no round cap, so its full-sample mean must rise.
		if best.score == 0 || (e.policy == nil && best.score <= base.metrics.DPS.Mean) {
			return winner, swaps, nil
		}
		if e.policy != nil && round >= e.policy.Search.RefineRounds {
			log.Printf("%s: reached search.refine_rounds=%d with a measured alternative beating the winner", e.id, e.policy.Search.RefineRounds)
			if !slices.Contains(swaps, best) {
				item := e.all.entry(best.slot, best.gear[best.slot])
				check := swapCheck(item, promotion.change, base.metrics.DPS.Mean, best.score)
				e.limitCheck = &check
			}
			return winner, swaps, nil
		}
		if e.singletons != nil && e.singletons.added[best.gear] {
			// Winner confirmation must read this exact final even if a folded
			// ordinary alternative previously occupied the measurement cache.
			delete(e.measured, best.gear)
			if _, err := e.measure(best.gear); err != nil {
				return loadout{}, nil, err
			}
		}
		start = best.gear
	}
}

// Read the objective and its paired samples without retaining a full set.
// Empty weapon slots can legitimately deal zero DPS.
func (e *engine) objectiveMetrics(g loadout) (Metrics, error) {
	if e.auditCache != nil {
		if m, ok := e.cachedAuditMetrics(g); ok {
			return m, nil
		}
		key, err := e.auditRequest(g)
		if err != nil {
			return Metrics{}, err
		}
		if sample, ok := e.currentAuditSample(key); ok {
			m := Metrics{sampleOrigin: sample.Origin, scenario: e.id, iterations: sample.Values, DPS: sample.DPS}
			e.auditCache[g] = m
			return m, nil
		}
	} else if m, ok := e.measured[g]; ok {
		return m.metrics, nil
	}
	pair, ok := e.pair(g)
	if !ok {
		return Metrics{}, fmt.Errorf("invalid professions for objective measurement")
	}
	m, err := e.sims.loadout(e.id, withGear(e.base, g, pair), e.cfg)
	if err != nil {
		return Metrics{}, err
	}
	if m.DPS.Samples == 0 {
		return Metrics{}, fmt.Errorf("%s: objective sim has no samples", e.id)
	}
	// Floor probes deliberately bypass the search measurement cache. Their
	// paired weapon evidence can still be published without making them inputs
	// to a later search decision.
	if e.weaponFinals != nil && g[adapter.MainHand].ID != 0 {
		if _, ok := e.weaponFinals[g]; !ok {
			e.weaponFinals[g] = weaponFinal{measurement: measurement{pair: pair, metrics: Metrics{scenario: e.id, iterations: m.Iterations, DPS: m.DPS, TPS: m.TPS, SecondsOOM: m.SecondsOOM, MetPrecision: m.DPS.Error95 <= m.DPS.Mean*e.cfg.TargetErrorPct/100}}}
		}
	}
	result := Metrics{sampleOrigin: m.Origin, scenario: e.id, iterations: m.Iterations, DPS: m.DPS}
	if e.currentEvidence && !m.Origin.Matches(e.auditRun, e.upstreamPin) {
		return Metrics{}, fmt.Errorf("no current-run samples for %s", e.id)
	}
	if e.currentEvidence && !result.auditSample().valid(e.cfg) {
		return Metrics{}, fmt.Errorf("incomplete current-run sample block for %s", e.id)
	}
	if e.auditCache != nil && m.Origin.Matches(e.auditRun, e.upstreamPin) {
		e.auditCache[g] = result
	}
	if e.sampled != nil {
		e.sampled[g] = result
	}
	return result, nil
}

type floorKey struct {
	base   *adapter.Settings
	winner loadout
	slot   adapter.ItemSlot
}

func (e *engine) slotFloor(winner loadout, slot adapter.ItemSlot) (Metrics, error) {
	key := floorKey{e.base, winner, slot}
	if floor, ok := e.floors[key]; ok {
		return floor, nil
	}
	floor, err := e.measureSlotFloor(winner, slot)
	if err == nil {
		if e.floors == nil {
			e.floors = map[floorKey]Metrics{}
		}
		e.floors[key] = floor
	}
	return floor, err
}

func (e *engine) measureSlotFloor(winner loadout, slot adapter.ItemSlot) (Metrics, error) {
	empty, bare := winner, winner
	empty[slot] = piece{}
	bare[slot].enchant = 0
	emptySlot, err := e.slotMetrics(empty, slot)
	if err != nil {
		return Metrics{}, err
	}
	withoutEnchant, err := e.slotMetrics(bare, slot)
	if err != nil {
		return Metrics{}, err
	}
	if bare == winner {
		return emptySlot, nil
	}
	best, err := e.slotMetrics(winner, slot)
	if err != nil {
		return Metrics{}, err
	}
	floor := Metrics{scenario: best.scenario}
	floor.DPS.Mean = emptySlot.DPS.Mean + (best.DPS.Mean - withoutEnchant.DPS.Mean)
	floor.DPS.Error95 = math.Hypot(emptySlot.DPS.Error95, math.Hypot(best.DPS.Error95, withoutEnchant.DPS.Error95))
	for i := range min(len(best.iterations), len(emptySlot.iterations), len(withoutEnchant.iterations)) {
		floor.iterations = append(floor.iterations, emptySlot.iterations[i]+(best.iterations[i]-withoutEnchant.iterations[i]))
	}
	return floor, nil
}

// Keep the best measured setup of the other weapon type even below the floor
// or outside the ordinary selection groups. Pool order breaks measured ties.
func (e *engine) requiredWeaponRow(winner loadout, slot adapter.ItemSlot, swaps []swapResult) loadout {
	if slot != adapter.MainHand && slot != adapter.OffHand {
		return loadout{}
	}
	if slot == adapter.MainHand && winner[adapter.OffHand].ID != 0 {
		best := contender{score: math.Inf(-1)}
		for _, swap := range swaps {
			if swap.slot == slot && e.twoHand(swap.gear) && swap.score > best.score {
				best = swap.contender
			}
		}
		return best.gear
	}
	return e.bestPair
}

func (e *engine) report(build string, winner loadout, finalists []contender, swaps []swapResult, publish bool) (BuildSearch, error) {
	best, err := e.set(winner)
	if err != nil {
		return BuildSearch{}, err
	}
	r := BuildSearch{Build: build, Race: e.base.Player.Race.String(), Best: best, AlternativeSlots: map[string]AlternativeSlot{}, Alternatives: map[string][]Alternative{}}
	seen := map[loadout]bool{winner: true}
	for _, row := range finalists {
		if seen[row.gear] {
			continue
		}
		seen[row.gear] = true
		if difference(e.measured[row.gear].metrics, best.Metrics).Tie {
			s, err := e.set(row.gear)
			if err != nil {
				return BuildSearch{}, err
			}
			r.Ties = append(r.Ties, s)
		}
	}
	for _, swap := range swaps {
		m := e.measured[swap.gear].metrics
		item := e.all.entry(swap.slot, swap.gear[swap.slot])
		r.checks = append(r.checks, swapCheck(item, compareDPS(m, best.Metrics), best.Metrics.DPS.Mean, m.DPS.Mean))
	}
	if e.limitCheck != nil {
		r.checks = append(r.checks, *e.limitCheck)
	}
	if !publish {
		return r, nil
	}
	r.LongCooldownAlternatives = map[string][]Alternative{adapter.Trinket1.String(): {}, adapter.Trinket2.String(): {}}
	if e.finalPolicy {
		r.AlternativesPolicy = 1
	}
	for i, p := range winner {
		slot := adapter.ItemSlot(i)
		items := e.selected.BySlot[slot]
		if e.finalPolicy {
			items = e.admitted[slot]
		}
		if len(items) == 0 && p.ID == 0 && len(e.all.LongCooldown[slot]) == 0 {
			continue
		}
		floorBase := winner
		if slot == adapter.OffHand && e.bestPair[slot].ID != 0 {
			floorBase = e.bestPair
		}
		floor, err := e.slotFloor(floorBase, slot)
		if err != nil {
			return BuildSearch{}, err
		}
		name := slot.String()
		if len(e.all.LongCooldown[slot]) != 0 {
			if e.cooldownFloors == nil {
				e.cooldownFloors = map[adapter.ItemSlot]Metrics{}
			}
			e.cooldownFloors[slot] = floor
		}
		r.AlternativeSlots[name] = AlternativeSlot{Candidates: len(e.selected.BySlot[slot]), FloorPct: difference(floor, best.Metrics).DPSPct}
		if slot == adapter.OffHand && len(e.selected.BySlot[slot]) > 0 {
			r.Alternatives[name] = []Alternative{}
		}
		var options []Alternative
		required := e.requiredWeaponRow(winner, slot, swaps)
		for _, swap := range swaps {
			partnerChanged := e.finalPolicy && (slot == adapter.MainHand || slot == adapter.OffHand) && swap.gear[otherHand(slot)] != winner[otherHand(slot)]
			if swap.slot != slot || swap.gear[i].ItemKey == p.ItemKey && !partnerChanged {
				continue
			}
			m := e.measured[swap.gear]
			// Compare in units of DPS so even a zero or negative synthetic floor
			// has a well-defined margin.
			qualifies := aboveFloor(m.metrics, floor)
			if swap.gear != required && !qualifies {
				if e.journal != nil {
					e.journal(map[string]any{"floor_reject": gearDelta(winner, swap.gear), "slot": name, "floor": floor.DPS, "candidate": m.metrics.DPS})
				}
				continue
			}
			item := e.all.entry(slot, swap.gear[i])
			row := Alternative{belowFloor: e.finalPolicy && !qualifies, Item: item, Metrics: m.metrics, Change: difference(m.metrics, best.Metrics), Lost: lost(best.Bonuses, m.sets)}
			if slot == adapter.MainHand || slot == adapter.OffHand {
				other := otherHand(slot)
				if e.pairedItem(winner, swap.gear, slot) != nil {
					partner := e.all.entry(other, swap.gear[other])
					row.PairedWith = &partner
				}
				row.EmptyPartner = e.finalPolicy && swap.gear[other].ID == 0
				row.ReplacesOffHand = winner[adapter.OffHand].ID != 0 && e.twoHand(swap.gear)
			}
			options = append(options, row)
		}
		slices.SortStableFunc(options, func(a, b Alternative) int { return cmp.Compare(b.Metrics.DPS.Mean, a.Metrics.DPS.Mean) })
		e.publishSlot(&r, slot, e.all.items[i][p.ItemKey], options, required)
		if e.finalPolicy && (slot == adapter.MainHand || slot == adapter.OffHand) {
			for j := range r.Alternatives[name] {
				row := &r.Alternatives[name][j]
				gear := winner
				gear[slot] = auditPiece(&row.Item)
				gear[otherHand(slot)] = auditPiece(row.PairedWith)
				if e.weaponFinals != nil {
					if e.rankedWeapons == nil {
						e.rankedWeapons = map[loadout]bool{}
					}
					e.rankedWeapons[gear] = true
				}
				link, err := adapter.SimLink(e.directory, withGear(e.base, gear, e.measured[gear].pair))
				if err != nil {
					return BuildSearch{}, err
				}
				row.WowsimsLink = link
			}
		}
	}
	return r, nil
}

// A screened build can run both local and full searches. Measure its swaps
// only after choosing which winner will actually be published.
func (r *buildRun) publishLongCooldown() error {
	for _, slot := range []adapter.ItemSlot{adapter.Trinket1, adapter.Trinket2} {
		floor, ok := r.cooldownFloors[slot]
		if !ok {
			continue
		}
		rows, err := r.longCooldownRows(r.best, r.report.Best, slot, r.all.LongCooldown[slot], floor)
		if err != nil {
			return err
		}
		r.report.LongCooldownAlternatives[slot.String()] = rows
	}
	return nil
}

// Only the reporting engine can equip these candidates, and only in this slot.
func (e engine) longCooldownRows(winner loadout, best Set, slot adapter.ItemSlot, items []*pool.Item, floor Metrics) ([]Alternative, error) {
	catalog := *e.all
	catalog.BySlot = maps.Clone(catalog.BySlot)
	catalog.BySlot[slot] = items
	catalog.indexSlot(slot)
	e.all = &catalog
	e.measured = map[loadout]measurement{}
	var candidates []loadout
	for _, item := range items {
		g := catalog.swapItem(winner, slot, item)
		if _, ok := e.pair(g); ok && catalog.legal(g, bonusLimit{}) {
			candidates = append(candidates, g)
		}
	}
	if e.policy != nil && len(candidates) > 0 {
		var err error
		candidates, err = e.screenLongCooldown(candidates, floor)
		if err != nil {
			return nil, err
		}
	}
	var options []Alternative
	for _, gear := range candidates {
		m, err := e.measure(gear)
		if err != nil {
			return nil, err
		}
		if !aboveFloor(m.metrics, floor) {
			continue
		}
		item := catalog.entry(slot, gear[slot])
		item.LongCooldownSeconds = catalog.items[slot][gear[slot].ItemKey].OnUseCooldownSeconds
		d := compareDPS(m.metrics, best.Metrics)
		row := Alternative{Item: item, Metrics: m.metrics, Change: formatChange(m.metrics, best.Metrics, d), Lost: lost(best.Bonuses, m.sets), BetterThanBiS: d.gap > d.margin}
		options = append(options, row)
	}
	result := []Alternative{}
	for _, group := range identicalGroups(options) {
		result = append(result, groupRepresentative(group))
	}
	slices.SortStableFunc(result, func(a, b Alternative) int {
		return cmp.Or(cmp.Compare(b.Metrics.DPS.Mean, a.Metrics.DPS.Mean), compareID(a.Item, b.Item))
	})
	return result, nil
}

func (e *engine) screenLongCooldown(gear []loadout, floor Metrics) ([]loadout, error) {
	// Use the most frequent effective pair so a single batch covers as many
	// swaps as possible with exactly their final simulation settings.
	pairs := make([]professions, len(gear))
	counts := map[professions]int{}
	var shared professions
	for i, g := range gear {
		pairs[i], _ = e.pair(g) // longCooldownRows already checked feasibility.
		counts[pairs[i]]++
		if counts[pairs[i]] > counts[shared] {
			shared = pairs[i]
		}
	}
	var inputs []*adapter.EquipmentSpec
	var screened []loadout
	var finalists []loadout
	for i, g := range gear {
		if pairs[i] != shared {
			// A score with different professions cannot rule out this swap.
			finalists = append(finalists, g)
			continue
		}
		inputs = append(inputs, g.equipment())
		screened = append(screened, g)
	}
	cfg := e.cfg
	cfg.Finalists = int32(len(inputs))
	cfg.TargetErrorPct = e.policy.Search.ScreenErrorPct
	rows, err := e.sims.bulk(rank.Bulk{ScenarioID: e.id, Settings: withGear(e.base, screened[0], shared), Config: cfg}, inputs)
	if err != nil {
		return nil, err
	}
	// A missing bulk result cannot establish that the candidate is below the floor.
	below := map[int]bool{}
	for _, r := range rows {
		d := r.Metrics.DPS
		below[r.Index] = floor.DPS.Mean-d.Mean > math.Hypot(d.Error95, floor.DPS.Error95)
	}
	for i, g := range screened {
		if !below[i] {
			finalists = append(finalists, g)
		}
	}
	return finalists, nil
}

// Use the common seed prefix for the confidence interval on (swap - floor).
func aboveFloor(row, floor Metrics) bool {
	if min(len(row.iterations), len(floor.iterations)) < 2 {
		return row.DPS.Mean-floor.DPS.Mean > math.Hypot(row.DPS.Error95, floor.DPS.Error95)
	}
	gain := pairedGain(row.iterations, floor.iterations)
	return gain.Mean > gain.Error95
}

func pairedGain(candidate, floor []float64) adapter.Estimate {
	n := min(len(candidate), len(floor))
	var mean, squares float64
	for i := range n {
		d := candidate[i] - floor[i]
		delta := d - mean
		mean += delta / float64(i+1)
		squares += delta * (d - mean)
	}
	return adapter.Estimate{Mean: mean, Error95: 1.96 * math.Sqrt(squares/(float64(n)*float64(n-1))), Samples: int32(n)}
}

func restrictionOption(slot string, restriction pool.Restriction, options []Alternative) RestrictedOption {
	r := RestrictedOption{Slot: slot, Restriction: restriction}
	for i := range options {
		if usableWithout(options[i].restrictions(), restriction) {
			r.Best = &options[i]
			break
		}
	}
	return r
}

// The public ComputeStats result identifies each active threshold as "Name (Npc)".
func parseBonus(label string) (bonusLimit, error) {
	name, count, ok := strings.Cut(label, " (")
	if ok && strings.HasSuffix(count, "pc)") {
		n, err := strconv.Atoi(strings.TrimSuffix(count, "pc)"))
		if err == nil && n > 0 {
			return bonusLimit{name, n}, nil
		}
	}
	return bonusLimit{}, fmt.Errorf("unrecognized active bonus %q", label)
}

func (e *engine) bestBreakingSwaps(winner loadout, swaps []swapResult) map[string]contender {
	best := map[string]contender{}
	for _, name := range e.measured[winner].sets {
		limit, err := parseBonus(name)
		if err != nil {
			// withoutBonus reports malformed upstream labels.
			continue
		}
		for _, swap := range swaps {
			if swap.score > best[name].score && !slices.Contains(e.measured[swap.gear].sets, name) && e.all.legal(swap.gear, limit) {
				best[name] = swap.contender
			}
		}
	}
	return best
}

func (e *buildRun) withoutBonuses(report *BuildSearch, winner loadout) error {
	for _, name := range report.Best.Bonuses {
		row, err := e.withoutBonus(name, winner, report.Best.Metrics, e.breaking[name])
		if err != nil {
			return err
		}
		report.Without = append(report.Without, row)
	}
	return nil
}

func (e *engine) withoutBonus(name string, winner loadout, baseline Metrics, breaking contender) (WithoutBonus, error) {
	limit, err := parseBonus(name)
	if err != nil {
		return WithoutBonus{}, err
	}
	constrained := *e
	constrained.singletons = nil
	// A constrained set competes only against other sets without this bonus.
	constrained.prior, constrained.priorStats = nil, nil
	constrained.limit = limit
	constrained.openingScreen = nil
	constrained.effects = nil
	var rows []contender
	if constrained.policy != nil {
		start := constrained.breakBonus(winner)
		rows, err = constrained.localSearch(start, constrained.selected, nil)
	} else {
		rows, err = constrained.search(winner, nil)
	}
	if err != nil {
		return WithoutBonus{}, err
	}
	if breaking.score > rows[0].score && constrained.all.legal(breaking.gear, limit) {
		rows = append([]contender{breaking}, rows...)
	}
	g := rows[0].gear
	if constrained.policy == nil {
		g, _, err = constrained.refine(rows)
	} else {
		g, err = constrained.fastRefine(g)
	}
	if err != nil {
		return WithoutBonus{}, err
	}
	best, err := constrained.set(g)
	if err != nil {
		return WithoutBonus{}, err
	}
	if slices.Contains(best.Bonuses, name) {
		return WithoutBonus{}, fmt.Errorf("best set without %s still activates bonus", name)
	}
	return WithoutBonus{name, best, difference(best.Metrics, baseline)}, nil
}
