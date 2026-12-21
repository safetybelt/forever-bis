package search

import (
	"cmp"
	"maps"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/pool"
)

func addedCandidates(previous, current pool.Pool) pool.Pool {
	focus := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{}}
	for slot, items := range current.BySlot {
		seen := map[pool.ItemKey]bool{}
		for _, item := range previous.BySlot[slot] {
			seen[item.Key()] = true
		}
		for _, item := range items {
			if !seen[item.Key()] || current.EffectPass[slot][item.Gear.Id] && !previous.EffectPass[slot][item.Gear.Id] {
				focus.BySlot[slot] = append(focus.BySlot[slot], item)
			}
		}
	}
	return focus
}

func (e *engine) beats(g, base loadout) bool {
	d := difference(e.measured[g].metrics, e.measured[base].metrics)
	return d.DPSPct > d.ErrorPct
}

func (e *engine) breakBonus(g loadout) loadout {
	var slots []adapter.ItemSlot
	for i, p := range g {
		item := e.all.items[i][p.ItemKey]
		if item != nil && item.Gear.GetSetName() == e.limit.name {
			slots = append(slots, adapter.ItemSlot(i))
		}
	}
	value := func(s adapter.ItemSlot, item *pool.Item) float64 { return e.weights.Score(s, item.Gear, item.Stats) }
	slices.SortStableFunc(slots, func(a, b adapter.ItemSlot) int {
		return cmp.Compare(value(a, e.all.items[a][g[a].ItemKey]), value(b, e.all.items[b][g[b].ItemKey]))
	})
	for _, slot := range slots {
		if e.all.legal(g, e.limit) {
			break
		}
		g[slot] = piece{}
		var best *pool.Item
		for _, item := range e.selected.BySlot[slot] {
			if item.Gear.GetSetName() == e.limit.name {
				continue
			}
			candidate := e.all.swapItem(g, slot, item)
			if _, ok := e.pair(candidate); !ok || !e.all.legal(candidate, bonusLimit{}) {
				continue
			}
			if best == nil || value(slot, item) > value(slot, best) {
				best = item
			}
		}
		if best != nil {
			g = e.all.swapItem(g, slot, best)
		}
	}
	return g
}

func (e *engine) moves(start loadout, focus pool.Pool, interactions bool) []loadout {
	choices := []loadout{start}
	together := start
	for i := range start {
		slot := adapter.ItemSlot(i)
		items := focus.BySlot[slot]
		var best *pool.Item
		for _, item := range items {
			variants := e.setupSwaps(start, slot, item)
			choices = append(choices, variants...)
			if !interactions {
				continue
			}
			if best == nil || e.weights.Score(slot, item.Gear, item.Stats) > e.weights.Score(slot, best.Gear, best.Stats) {
				best = item
			}
			for _, g := range variants {
				if e.all.legal(g, e.limit) {
					continue
				}
				for j, p := range start {
					if j == i || p.ID == 0 {
						continue
					}
					cleared := g
					cleared[j] = piece{}
					if !e.all.legal(cleared, e.limit) {
						continue
					}
					other := adapter.ItemSlot(j)
					for _, replacement := range e.selected.BySlot[other] {
						choices = append(choices, e.swaps(cleared, other, replacement)...)
					}
				}
			}
			if item.Gear.GetSetId() != 0 {
				choices = append(choices, e.setCombinations(start, slot, item, item.Gear.GetSetId())...)
			}
			if old := e.all.items[i][start[i].ItemKey]; old != nil && old.Gear.GetSetId() != 0 && old.Gear.GetSetId() != item.Gear.GetSetId() {
				choices = append(choices, e.setCombinations(start, slot, item, old.Gear.GetSetId())...)
			}
		}
		if best != nil {
			if v := e.setupSwaps(together, slot, best); len(v) > 0 {
				together = v[0]
			}
		}
	}
	if !interactions {
		return choices
	}
	choices = append(choices, together)
	// The weapon screen defines which weapons enter a combinatorial gear search.
	for _, hand := range []adapter.ItemSlot{adapter.MainHand, adapter.OffHand} {
		focusKeys := map[pool.ItemKey]bool{}
		for _, it := range focus.BySlot[hand] {
			focusKeys[it.Key()] = true
		}
		var focused []*pool.Item
		for _, it := range e.hands[hand] {
			if focusKeys[it.Key()] {
				focused = append(focused, it)
			}
		}
		if hand == adapter.OffHand && len(focus.BySlot[adapter.MainHand]) == len(e.selected.BySlot[adapter.MainHand]) {
			continue
		}
		if len(focused) == 0 {
			continue
		}
		if hand == adapter.MainHand {
			choices = append(choices, e.weaponPairs(start, focused, e.hands[adapter.OffHand])...)
		} else {
			choices = append(choices, e.weaponPairs(start, e.hands[adapter.MainHand], focused)...)
		}
	}
	return choices
}

// Keep the best weighted combinations at each piece count with the focus slot fixed.
func (e *engine) setCombinations(start loadout, fixed adapter.ItemSlot, item *pool.Item, id int32) []loadout {
	seed := e.all.swapItem(start, fixed, item)
	states := [][]contender{{{gear: seed}}}
	for i := range start {
		slot := adapter.ItemSlot(i)
		if slot == fixed {
			continue
		}
		var pieces []*pool.Item
		for _, it := range e.selected.BySlot[slot] {
			if it.Gear.GetSetId() == id {
				pieces = append(pieces, it)
			}
		}
		if len(pieces) == 0 {
			continue
		}
		next := make([][]contender, len(states)+1)
		for count, group := range states {
			for _, r := range group {
				original := e.all.items[i][r.gear[i].ItemKey]
				if original == nil || original.Gear.GetSetId() != id {
					next[count] = append(next[count], r)
				}
				for _, it := range pieces {
					g := e.all.swapItem(r.gear, slot, it)
					if !e.all.legal(g, e.limit) {
						continue
					}
					score := e.weights.Score(slot, it.Gear, it.Stats)
					if original != nil {
						score -= e.weights.Score(slot, original.Gear, original.Stats)
					}
					next[count+1] = append(next[count+1], contender{g, r.score + score})
				}
			}
		}
		for n, group := range next {
			slices.SortStableFunc(group, func(a, b contender) int { return cmp.Compare(b.score, a.score) })
			next[n] = group[:min(len(group), e.policy.Local.SetCombos)]
		}
		states = next
	}
	var out []loadout
	for _, group := range states {
		for _, r := range group {
			out = append(out, r.gear)
		}
	}
	return out
}

func (e *engine) descend(start loadout) (loadout, error) {
	focus := e.selected
	if e.tank != nil {
		// Keep the beam's weapon shortlist when descending from a promoted enchant.
		focus.BySlot = maps.Clone(focus.BySlot)
		maps.Copy(focus.BySlot, e.hands)
		return e.confirmThreatDescent(start, e.moves(start, focus, false))
	}
	choices := e.moves(start, focus, false)
	var rows []contender
	var err error
	if e.twoHand(start) {
		rows, err = e.rankWithOneHandPairs(start, choices, nil)
	} else {
		rows, err = e.rankWith(choices, 1)
	}
	if err != nil || len(rows) == 0 {
		return start, err
	}
	best := rows[0].gear
	return e.confirmSwap(start, best)
}

func (e *engine) confirmSwap(start, best loadout) (loadout, error) {
	if best == start {
		return start, nil
	}
	if e.tank != nil {
		return e.tank.confirmSwap(e, start, best)
	}
	if _, err := e.measure(start); err != nil {
		return start, err
	}
	if _, err := e.measure(best); err != nil {
		return start, err
	}
	// A confirmed enchant on the incumbent's item will be skipped by
	// the slot screen. Compare it with the final challenger winner too.
	if e.refineFinalists != nil {
		*e.refineFinalists = append(*e.refineFinalists, contender{best, e.measured[best].metrics.DPS.Mean})
	}
	if e.beats(best, start) && e.meetsPrior(e.measured[best].metrics) {
		return best, nil
	}
	return start, nil
}

// Check swaps in screen order. Reaching the incumbent ends the search.
func (e *engine) firstConfirmedSwap(start loadout, rows []contender) (loadout, error) {
	for _, row := range rows {
		if row.gear == start {
			break
		}
		next, err := e.confirmSwap(start, row.gear)
		if err != nil {
			return next, err
		}
		if next != start {
			return next, nil
		}
	}
	return start, nil
}

func (e *engine) localSearch(start loadout, focus pool.Pool, daggers *daggerPair) ([]contender, error) {
	start = e.all.seed(start, e.limit)
	if err := e.prepareScreens(start); err != nil {
		return nil, err
	}
	ordinary := e.moves(start, focus, true)
	seeds, err := e.rankWith(daggers.include(e, start, ordinary), int32(e.policy.Local.Seeds))
	if err != nil {
		return nil, err
	}
	ends := []loadout{start}
	for _, seed := range seeds {
		g := seed.gear
		for range e.policy.Local.Rounds {
			next, err := e.descend(g)
			if err != nil {
				return nil, err
			}
			if next == g {
				break
			}
			g = next
		}
		ends = append(ends, g)
	}
	rows, err := e.rank(ends)
	if err != nil {
		return nil, err
	}
	finals, err := e.finish(rows, start)
	if err != nil {
		return nil, err
	}
	if !e.beats(finals[0].gear, start) {
		m, err := e.measure(start)
		if err != nil {
			return nil, err
		}
		finals = append([]contender{{start, m.metrics.DPS.Mean}}, finals...)
	}
	return finals, nil
}

// A truncated ranking can hide the first real improvement behind noisy leaders.
func (e *engine) checkEnchants(start loadout, choices []loadout) (loadout, error) {
	for n := min(len(choices), max(1, int(e.cfg.Finalists))); ; n = min(len(choices), n*2) {
		rows, err := e.rankWith(choices, int32(n))
		if err != nil {
			return start, err
		}
		next, err := e.firstConfirmedSwap(start, rows)
		if err != nil || next != start || n == len(choices) || len(rows) < n || slices.ContainsFunc(rows, func(r contender) bool { return r.gear == start }) {
			return next, err
		}
	}
}

func (e *engine) checkWinnerEnchants(start loadout) (loadout, error) {
	e.refinementStage("enchant check")
	choices := []loadout{start}
	for i, p := range start {
		for _, en := range remaining(e.all.enchants[i][p.ID]) {
			g := start
			g[i].enchant = en.EffectId
			choices = append(choices, g)
		}
	}
	if len(choices) == 1 {
		return start, nil
	}
	return e.checkEnchants(start, choices)
}

func (e *engine) fastRefine(start loadout) (loadout, error) {
	for {
		next, err := e.checkWinnerEnchants(start)
		if err != nil {
			return start, err
		}
		e.refinementStage("refine")
		// Include coupled weapon moves alongside the single-slot challengers.
		var leaders []contender
		for i := range next {
			slot := adapter.ItemSlot(i)
			rows, err := e.screenSlot(next, slot)
			if err != nil {
				return start, err
			}
			if len(rows) > 0 && rows[0].gear != next {
				leaders = append(leaders, rows[0])
			}
		}
		// Confirm the best remaining screened swap. A false positive in one
		// slot must not hide an improvement already found in another slot.
		slices.SortStableFunc(leaders, func(a, b contender) int { return cmp.Compare(b.score, a.score) })
		g, err := e.firstConfirmedSwap(next, leaders)
		if err != nil {
			return start, err
		}
		if g == start {
			return g, nil
		}
		start = g
	}
}
