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

func (e *engine) screenGroup(slot adapter.ItemSlot, group *selectionGroup, bis float64) ([]contender, error) {
	if len(group.variants) == 1 {
		return []contender{{gear: group.variants[0]}}, nil
	}
	eq := enchantEquivalence{slot, adapter.InactiveWeaponEnchants(e.upstreamPin, e.base, slot)}
	cutoff := bis * (1 - e.policy.Search.ScreenErrorPct/100)
	limit := group.size + e.selection.ScreenMargin
	// Ask for a lookahead candidate so members tied at the last counted
	// score are recovered even when upstream truncates a run of duplicates.
	for n := min(limit+1, group.candidates); ; n = min(n*2, group.candidates) {
		rows, err := e.rankDistinct(slot, group.variants, n, e.rankAlternativeScreen, eq)
		if err != nil {
			return nil, err
		}
		if len(rows) < n {
			e.challenger.shortRanking()
		}
		distinct := 0
		var previous uint64
		for i, row := range rows {
			score := math.Float64bits(row.score)
			if i > 0 && score == previous {
				continue
			}
			if distinct == limit {
				if rows[i-1].score < cutoff {
					return rows[:i], nil
				}
				limit *= 2
			}
			distinct++
			previous = score
		}
		if n == group.candidates || len(rows) < n {
			return rows, nil
		}
	}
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
	var batch, finalists []loadout
	for _, moves := range []iter.Seq[loadout]{slices.Values(before), e.oneHandPairs(winner), slices.Values(after)} {
		for g := range moves {
			if len(batch) == weaponPairBatchLimit {
				rows, err := e.rankWith(batch, 1)
				if err != nil {
					return nil, err
				}
				if len(rows) > 0 {
					finalists = append(finalists, rows[0].gear)
				}
				if len(finalists) == weaponPairBatchLimit {
					rows, err = e.rankWith(finalists, 1)
					if err != nil {
						return nil, err
					}
					finalists = append(finalists[:0], rows[0].gear)
				}
				batch = batch[:0]
			}
			batch = append(batch, g)
		}
	}
	rows, err := e.rankWith(batch, 1)
	if err != nil || len(finalists) == 0 {
		return rows, err
	}
	if len(rows) > 0 {
		finalists = append(finalists, rows[0].gear)
	}
	return e.rankWith(finalists, 1)
}

func (e *engine) bestOneHandPair(winner loadout) (loadout, error) {
	if !e.twoHand(winner) {
		return loadout{}, nil
	}
	rows, err := e.rankWithOneHandPairs(winner, nil, nil)
	if err != nil || len(rows) == 0 {
		return loadout{}, err
	}
	pair, err := e.optimize(rows[0].gear, []adapter.ItemSlot{adapter.MainHand, adapter.OffHand})
	return pair.gear, err
}

func (e *engine) alternativeBase(winner loadout, slot adapter.ItemSlot, item *pool.Item) loadout {
	if e.bestPair[adapter.OffHand].ID != 0 && (slot == adapter.OffHand || slot == adapter.MainHand && !adapter.IsTwoHanded(item.Gear)) {
		return e.bestPair
	}
	return winner
}

func (e *engine) alternatives(winner loadout, confirmed map[adapter.ItemSlot]loadout) ([]swapResult, error) {
	c := e.challenger
	checkPartners := e.eligibleForPartnerScreen(winner) && c.decision == nil
	first := 0
	if checkPartners {
		first = len(c.finalists)
		c.checkingHands, c.incomplete = true, false
	}
	pair, err := e.bestOneHandPair(winner)
	if err != nil {
		return nil, err
	}
	e.bestPair = pair
	e.screened = make(map[adapter.ItemSlot]map[pool.ItemKey]bool)
	bySlot := make([][]swapResult, len(winner))
	for i := range winner {
		slot := adapter.ItemSlot(i)
		if checkPartners {
			c.checkingHands = slot == adapter.MainHand || slot == adapter.OffHand
		}
		bySlot[i], err = e.slotAlternatives(winner, slot, confirmed)
		if err != nil {
			return nil, err
		}
	}
	if checkPartners {
		c.checkingHands = false
	}
	// A proc or a weapon outside the shortlist can beat the bulk winner.
	// Only the opposite hand's rows were measured with an obsolete partner.
	var rebuilds [len(winner)]int
	for e.twoHand(winner) {
		hadPair := e.bestPair[adapter.OffHand].ID != 0
		var best contender
		if hadPair {
			best = contender{e.bestPair, e.measured[e.bestPair].metrics.DPS.Mean}
		}
		var changed adapter.ItemSlot
		for _, hand := range []adapter.ItemSlot{adapter.MainHand, adapter.OffHand} {
			for _, row := range bySlot[hand] {
				if row.gear[adapter.MainHand].ID != 0 && row.gear[adapter.OffHand].ID != 0 && row.score > best.score {
					best, changed = row.contender, hand
				}
			}
		}
		if best.gear == e.bestPair {
			break
		}
		if checkPartners && c.decision == nil {
			screen := partnerScreen{}
			if hadPair && !c.incomplete && e.handCoverageComplete(winner) {
				screen = e.partnerScreen(winner, pair, c.finalists[first:])
			}
			c.decision = &screen
			if screen.stop() {
				break
			}
		}
		e.bestPair = best.gear
		if !hadPair {
			// No legal shortlisted pair. The provisional rows may have
			// different partners, even within the table that supplied best.
			bySlot[changed], err = e.slotAlternatives(winner, changed, confirmed)
			if err != nil {
				return nil, err
			}
		}
		other := otherHand(changed)
		// Each extra round can re-screen each hand once. If the last round
		// is still improving, finish its fixed finalists together.
		if rebuilds[other] == 2 {
			if err := e.finishPairFinalists(bySlot); err != nil {
				return nil, err
			}
			break
		}
		rebuilds[other]++
		bySlot[other], err = e.slotAlternatives(winner, other, confirmed)
		if err != nil {
			return nil, err
		}
	}
	return slices.Concat(bySlot...), nil
}

// Once the two rounds of pool screening are spent, the finalist weapons and
// their enchants are fixed. Compare their legal pairs at reporting precision
// so the winning row and column can be published without another pool screen.
func (e *engine) finishPairFinalists(bySlot [][]swapResult) error {
	const mh, oh = adapter.MainHand, adapter.OffHand
	restore := adapter.StageScope("pair finalists")
	defer restore()
	comparisons, sims := 0, 0
	legal := func(g loadout) bool {
		_, ok := e.pair(g)
		return ok && e.all.legal(g, e.limit)
	}
	best := contender{e.bestPair, e.measured[e.bestPair].metrics.DPS.Mean}
	for _, main := range bySlot[mh] {
		if main.gear[oh].ID == 0 {
			continue
		}
		for _, off := range bySlot[oh] {
			g := main.gear
			g[oh] = off.gear[oh]
			if !legal(g) {
				continue
			}
			// Read just the paired objective. The simulation cache retains
			// the request, without holding a matrix of samples in memory.
			comparisons++
			if _, measured := e.measured[g]; !measured {
				sims++
			}
			m, err := e.objectiveMetrics(g)
			if err != nil {
				return err
			}
			if m.DPS.Mean > best.score {
				best = contender{g, m.DPS.Mean}
			}
		}
	}
	log.Printf("%s: pair finalists compared %d legal pairs (objective sims requested: %d)", e.id, comparisons, sims)
	e.bestPair = best.gear
	for _, hand := range []adapter.ItemSlot{mh, oh} {
		rows := bySlot[hand][:0]
		for _, row := range bySlot[hand] {
			if row.gear[oh].ID != 0 {
				g := best.gear
				g[hand] = row.gear[hand]
				if !legal(g) {
					continue
				}
				m, err := e.measure(g)
				if err != nil {
					return err
				}
				row.contender = contender{g, m.metrics.DPS.Mean}
				e.challenger.retain(row.contender)
			}
			rows = append(rows, row)
		}
		bySlot[hand] = rows
	}
	return nil
}

// Only a one-hand setup measured against a two-hander has a paired row.
func (e *engine) pairedItem(winner, gear loadout, slot adapter.ItemSlot) *pool.Item {
	if (slot != adapter.MainHand && slot != adapter.OffHand) || !e.twoHand(winner) || e.twoHand(gear) {
		return nil
	}
	other := otherHand(slot)
	return e.all.items[other][gear[other].ItemKey]
}

func (e *engine) slotAlternatives(winner loadout, slot adapter.ItemSlot, confirmed map[adapter.ItemSlot]loadout) ([]swapResult, error) {
	var results []swapResult
	groups := make(map[string]*selectionGroup)
	candidates := make(map[pool.ItemKey][]loadout)
	eq := enchantEquivalence{slot, adapter.InactiveWeaponEnchants(e.upstreamPin, e.base, slot)}
	procOptions := make(map[int32][]*adapter.Enchant)
	e.screened[slot] = make(map[pool.ItemKey]bool)
	for _, item := range e.selected.BySlot[slot] {
		if e.policy != nil && item.Key() == winner[slot].ItemKey {
			continue
		}
		base := e.alternativeBase(winner, slot, item)
		var variants []loadout
		if leader, ok := confirmed[slot]; ok && base == winner && leader[slot].ItemKey == item.Key() {
			// Refine already screened every enchant on this candidate and confirmed its leader.
			variants = []loadout{leader}
		} else {
			var err error
			id := item.Key().ID
			options := e.all.enchants[slot][id]
			if e.policy != nil {
				if _, ok := procOptions[id]; !ok {
					procOptions[id] = remaining(options)
				}
				options = procOptions[id]
			}
			variants, err = e.alternativeVariants(base, slot, item, options)
			if err != nil {
				return nil, err
			}
		}
		if len(variants) == 0 {
			continue
		}
		e.screened[slot][item.Key()] = true
		// The retained pair always gets a row. Measure its enchant variants
		// against the retained setup, even if another item wins every group.
		if e.policy == nil || base != winner && base[slot].ItemKey == item.Key() {
			candidates[item.Key()] = eq.distinct(variants)
		}
		if e.policy == nil {
			continue
		}
		restrictions := item.Restrictions
		if partner := e.pairedItem(winner, variants[0], slot); partner != nil {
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
			g.variants = append(g.variants, variants...)
			g.candidates++
		}
	}
	leaders := map[pool.ItemKey]contender{}
	advancing := map[pool.ItemKey][]loadout{}
	for _, name := range slices.Sorted(maps.Keys(groups)) {
		rows, err := e.screenGroup(slot, groups[name], e.measured[winner].metrics.DPS.Mean)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			key := row.gear[slot].ItemKey
			if prev, ok := leaders[key]; !ok || row.score > prev.score {
				leaders[key] = row
			}
			if e.challenger != nil && e.challenger.checkingHands {
				advancing[key] = append(advancing[key], row.gear)
			}
		}
	}
	for key, row := range leaders {
		if _, retained := candidates[key]; !retained {
			candidates[key] = []loadout{row.gear}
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
	for _, item := range e.selected.BySlot[slot] {
		key := item.Key()
		ordinary := candidates[key]
		variants := ordinary
		for _, g := range advancing[key] {
			if !slices.Contains(variants, g) {
				variants = append(variants, g)
			}
		}
		var best contender
		for i, variant := range variants {
			m, err := twins.measure(e, slot, item, variant)
			if err != nil {
				return nil, err
			}
			e.challenger.retain(contender{variant, m.metrics.DPS.Mean})
			// All variants are finalists. Only the ordinary candidates choose
			// the partner for the next hand pass.
			if i < len(ordinary) && m.metrics.DPS.Mean > best.score {
				best = contender{variant, m.metrics.DPS.Mean}
			}
		}
		if len(ordinary) > 0 && best.gear != winner {
			results = append(results, swapResult{slot, best})
		}
	}
	return results, nil
}

// A late enchant change or an interaction across slots can improve a beam
// finalist. Repeat around the improved winner until every legal swap ties or loses.
func (e *engine) refine(finalists []contender) (loadout, []swapResult, error) {
	winner := finalists[0].gear
	if e.policy != nil {
		return e.refineWithAlternatives(winner)
	}
	for {
		swaps, err := e.alternatives(winner, nil)
		if err != nil {
			return loadout{}, nil, err
		}
		base := e.measured[winner].metrics
		best := winner
		highest := base.DPS.Mean
		for _, swap := range swaps {
			change := difference(e.measured[swap.gear].metrics, base)
			if change.DPSPct > change.ErrorPct && swap.score > highest {
				best, highest = swap.gear, swap.score
			}
		}
		if best == winner {
			return winner, swaps, nil
		}
		winner = best
	}
}

func (e *engine) refineWithAlternatives(start loadout) (loadout, []swapResult, error) {
	for round := 1; ; round++ {
		winner, confirmed, err := e.fastRefine(start)
		if err != nil {
			return loadout{}, nil, err
		}
		adapter.SimulationStage("alternatives")
		compareFinalists := e.eligibleForPartnerScreen(winner)
		first := 0
		if compareFinalists {
			first = len(e.challenger.finalists)
		}
		swaps, err := e.alternatives(winner, confirmed)
		if err != nil {
			return loadout{}, nil, err
		}
		// A screened slot leader can lose while its measured runner-up wins.
		best := contender{gear: winner}
		consider := func(row contender) {
			if e.beats(row.gear, winner) && row.score > best.score {
				best = row
			}
		}
		for _, swap := range swaps {
			consider(swap.contender)
		}
		// A higher-mean enchant can tie while a more precise variant wins.
		// Include this round's measured finalists even if a rerun replaced
		// their hand table. Ordinary rows keep precedence on equal means.
		if compareFinalists {
			for _, row := range e.challenger.finalists[first:] {
				consider(row)
			}
		}
		if best.gear == winner {
			return winner, swaps, nil
		}
		if round >= e.policy.Search.RefineRounds {
			log.Printf("%s: reached search.refine_rounds=%d with a measured alternative beating the winner", e.id, e.policy.Search.RefineRounds)
			// The local-optimum check needs the exact improving loadout even
			// when a different enchant or partner occupies its ordinary row.
			if !slices.ContainsFunc(swaps, func(s swapResult) bool { return s.gear == best.gear }) {
				for slot, p := range best.gear {
					if p != winner[slot] {
						swaps = append(swaps, swapResult{adapter.ItemSlot(slot), best})
						break
					}
				}
			}
			return winner, swaps, nil
		}
		start = best.gear
	}
}

// Read the objective and its paired samples without retaining a full set.
// Empty weapon slots can legitimately deal zero DPS.
func (e *engine) objectiveMetrics(g loadout) (Metrics, error) {
	if m, ok := e.measured[g]; ok {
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
	return Metrics{scenario: e.id, iterations: m.Iterations, DPS: m.DPS}, nil
}

func (e *engine) slotFloor(winner loadout, slot adapter.ItemSlot) (Metrics, error) {
	empty, bare := winner, winner
	empty[slot] = piece{}
	bare[slot].enchant = 0
	emptySlot, err := e.objectiveMetrics(empty)
	if err != nil {
		return Metrics{}, err
	}
	withoutEnchant, err := e.objectiveMetrics(bare)
	if err != nil {
		return Metrics{}, err
	}
	best := e.measured[winner].metrics
	if bare == winner {
		return emptySlot, nil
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
		r.checks = append(r.checks, swapCheck(item, difference(m, best.Metrics), best.Metrics.DPS.Mean, m.DPS.Mean))
	}
	if !publish {
		return r, nil
	}
	r.LongCooldownAlternatives = map[string][]Alternative{adapter.Trinket1.String(): {}, adapter.Trinket2.String(): {}}
	for i, p := range winner {
		slot := adapter.ItemSlot(i)
		if len(e.selected.BySlot[slot]) == 0 && p.ID == 0 && len(e.all.LongCooldown[slot]) == 0 {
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
			if swap.slot != slot || swap.gear[i].ItemKey == p.ItemKey {
				continue
			}
			m := e.measured[swap.gear]
			// Compare in units of DPS so even a zero or negative synthetic floor
			// has a well-defined margin.
			if swap.gear != required && !aboveFloor(m.metrics, floor) {
				continue
			}
			item := e.all.entry(slot, swap.gear[i])
			row := Alternative{Item: item, Metrics: m.metrics, Change: difference(m.metrics, best.Metrics), Lost: lost(best.Bonuses, m.sets)}
			if slot == adapter.MainHand || slot == adapter.OffHand {
				other := otherHand(slot)
				if e.pairedItem(winner, swap.gear, slot) != nil {
					partner := e.all.entry(other, swap.gear[other])
					row.PairedWith = &partner
				}
				row.ReplacesOffHand = winner[adapter.OffHand].ID != 0 && e.twoHand(swap.gear)
			}
			options = append(options, row)
		}
		slices.SortStableFunc(options, func(a, b Alternative) int { return cmp.Compare(b.Metrics.DPS.Mean, a.Metrics.DPS.Mean) })
		e.publishSlot(&r, slot, e.all.items[i][p.ItemKey], options, required[slot])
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
		change := difference(m.metrics, best.Metrics)
		row := Alternative{Item: item, Metrics: m.metrics, Change: change, Lost: lost(best.Bonuses, m.sets), BetterThanBiS: change.DPSPct > 0 && !change.Tie}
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
	// One bulk request has one player. Reconcile required professions first,
	// filling free slots from the player defaults only after every swap fits.
	var required []adapter.Profession
	requirements := make([]professions, len(gear))
	for i, g := range gear {
		requirements[i], _ = e.all.professions(g, professions{})
		for _, p := range requirements[i] {
			if p != 0 && !slices.Contains(required, p) {
				required = append(required, p)
			}
		}
	}
	for _, p := range []adapter.Profession{e.base.Player.Profession1, e.base.Player.Profession2} {
		if p != 0 && !slices.Contains(required, p) {
			required = append(required, p)
		}
	}
	var shared professions
	copy(shared[:], required)
	var inputs []*adapter.EquipmentSpec
	var screened []loadout
	var finalists []loadout
	for i, g := range gear {
		if slices.ContainsFunc(requirements[i][:], func(p adapter.Profession) bool { return p != 0 && !slices.Contains(shared[:], p) }) {
			// A single bulk player cannot wear this swap. Keep it for the precise
			// measurement with its own professions rather than discarding it.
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
	constrained.limit = limit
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
		g, _, err = constrained.fastRefine(g)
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
