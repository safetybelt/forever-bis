package search

import (
	"fmt"
	"log"
	"maps"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/pool"
)

// The pre-325 selector is used only by the explicit publish replay (#334).
func (e *engine) legacyGroups(slot adapter.ItemSlot, groups map[string]*selectionGroup, candidates map[pool.ItemKey][]loadout, bis float64) error {
	leaders := map[pool.ItemKey]contender{}
	for _, name := range slices.Sorted(maps.Keys(groups)) {
		rows, err := e.screenGroup(slot, groups[name], bis)
		if err != nil {
			return err
		}
		for _, row := range rows {
			key := row.gear[slot].ItemKey
			if prev, ok := leaders[key]; !ok || row.score > prev.score {
				leaders[key] = row
			}
		}
	}
	for key, row := range leaders {
		if _, ok := candidates[key]; !ok {
			candidates[key] = []loadout{row.gear}
		}
	}
	return nil
}

func (e *engine) legacyWeaponRows(winner loadout) ([]swapResult, error) {
	bySlot := make([][]swapResult, len(winner))
	var err error
	for _, slot := range []adapter.ItemSlot{adapter.MainHand, adapter.OffHand, adapter.Ranged} {
		bySlot[slot], err = e.slotAlternatives(winner, slot, nil)
		if err != nil {
			return nil, err
		}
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
		e.bestPair = best.gear
		if !hadPair {
			// No legal shortlisted pair. The provisional rows may have
			// different partners, even within the table that supplied best.
			bySlot[changed], err = e.slotAlternatives(winner, changed, nil)
			if err != nil {
				return nil, err
			}
		}
		other := otherHand(changed)
		// Each extra round can re-screen each hand once. If the last round
		// is still improving, finish its fixed finalists together.
		if rebuilds[other] == 2 {
			if err := e.finishReplayFinalists(bySlot, nil); err != nil {
				return nil, err
			}
			break
		}
		rebuilds[other]++
		bySlot[other], err = e.slotAlternatives(winner, other, nil)
		if err != nil {
			return nil, err
		}
	}
	return slices.Concat(bySlot...), nil
}

// Once the two rounds of pool screening are spent, the finalist weapons and
// their enchants are fixed. Compare their legal pairs at reporting precision
// so the winning row and column can be published without another pool screen.
func (e *engine) finishReplayFinalists(bySlot [][]swapResult, promotion *promotionCheck) error {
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
			promotion.consider(mh, g, m)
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
				promotion.consider(hand, g, m.metrics)
				row.contender = contender{g, m.metrics.DPS.Mean}
			}
			rows = append(rows, row)
		}
		bySlot[hand] = rows
	}
	return nil
}

type replayDifference struct {
	Slot      string       `json:"slot"`
	Group     string       `json:"group"`
	Rank      int          `json:"rank"`
	Old       *Alternative `json:"old,omitempty"`
	New       *Alternative `json:"new,omitempty"`
	Promotion bool         `json:"promotion"`
}
type weaponReplay struct {
	Seconds     float64            `json:"runner_seconds"`
	Differences []replayDifference `json:"differences"`
}

func (e *engine) replayGroups(winner loadout, slot adapter.ItemSlot, rows []Alternative) map[string][]Alternative {
	groups := map[string][]Alternative{}
	for _, row := range rows {
		seen := map[string]bool{}
		add := func(k pool.ItemKey, restrictions []pool.Restriction) {
			if row.PairedWith != nil {
				restrictions = slices.Concat(restrictions, row.PairedWith.Restrictions)
			}
			for name := range e.selectionGroups(e.all.items[slot][k], e.all.items[slot][winner[slot].ItemKey], restrictions) {
				seen[name] = true
			}
		}
		add(auditPiece(&row.Item).ItemKey, row.Item.Restrictions)
		for _, it := range row.Item.Identical {
			add(pool.ItemKey{ID: it.ID, SuffixID: it.SuffixID}, it.Restrictions)
		}
		for name := range seen {
			groups[name] = append(groups[name], row)
		}
	}
	return groups
}

func (e *engine) compareWeaponRows(winner loadout, old, current BuildSearch) weaponReplay {
	r := weaponReplay{Differences: []replayDifference{}}
	for _, slot := range []adapter.ItemSlot{adapter.MainHand, adapter.OffHand, adapter.Ranged} {
		a, b := e.replayGroups(winner, slot, old.Alternatives[slot.String()]), e.replayGroups(winner, slot, current.Alternatives[slot.String()])
		names := slices.AppendSeq(slices.Sorted(maps.Keys(a)), maps.Keys(b))
		slices.Sort(names)
		for _, group := range slices.Compact(names) {
			for i := range max(len(a[group]), len(b[group])) {
				d := replayDifference{Slot: slot.String(), Group: group, Rank: i + 1}
				if i < len(a[group]) {
					d.Old = &a[group][i]
					d.Promotion = d.Old.Change.DPSPct > d.Old.Change.ErrorPct
				}
				if i < len(b[group]) {
					d.New = &b[group][i]
				}
				if d.Old != nil && d.New != nil && auditPiece(&d.Old.Item) == auditPiece(&d.New.Item) && auditPiece(d.Old.PairedWith) == auditPiece(d.New.PairedWith) && d.Old.Change.Tie == d.New.Change.Tie && d.Old.Change.DPSPct == d.New.Change.DPSPct {
					continue
				}
				r.Differences = append(r.Differences, d)
			}
		}
	}
	slices.SortStableFunc(r.Differences, func(a, b replayDifference) int {
		if a.Promotion == b.Promotion {
			return 0
		}
		if a.Promotion {
			return -1
		}
		return 1
	})
	return r
}

func (e engine) replayWeapons(winner, opening loadout, current BuildSearch) (weaponReplay, error) {
	e.replaySelector = true
	e.screened = map[adapter.ItemSlot]map[pool.ItemKey]bool{}
	e.bestPair = opening
	if opening[adapter.OffHand].ID != 0 {
		if _, err := e.measure(opening); err != nil {
			return weaponReplay{}, err
		}
	}
	swaps, err := e.legacyWeaponRows(winner)
	if err != nil {
		return weaponReplay{}, err
	}
	// report uses winner metrics and the same item/partner folding as publication.
	old, err := e.report(current.Build, winner, nil, swaps, true)
	if err != nil {
		return weaponReplay{}, fmt.Errorf("replay Arms weapons: %w", err)
	}
	return e.compareWeaponRows(winner, old, current), nil
}
