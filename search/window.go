package search

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/pool"
)

type AlternativesPassCounts struct {
	PairSteps      int    `json:"pair_steps,omitempty"`
	PairWindowSims int    `json:"pair_window_sims,omitempty"`
	Warning        string `json:"warning,omitempty"`
	CutoffVariants int    `json:"cutoff_variants"`
	ReusedFactions int    `json:"reused_factions"`
}

type variantRanking struct {
	rows      []contender
	exhausted bool
}

// A slot shares precise measurements across its groups. Coverage is always
// established from the global ranking, before filtering it for a faction.
type slotWindow struct {
	pair       loadout
	rankings   map[*selectionGroup]variantRanking
	reused     int
	floor      *Metrics
	e          *engine
	slot       adapter.ItemSlot
	winner     loadout
	base       Metrics
	twins      twinMeasurements
	candidates map[pool.ItemKey][]loadout
	pairGroup  *selectionGroup
	counts     *AlternativesPassCounts
	tieEdge    float64
}

func (w *slotWindow) foldKey(g loadout) measurementKey {
	m := w.e.measured[g].metrics
	row := Alternative{Metrics: m, Change: difference(m, w.base), Item: Item{Enchant: g[w.slot].enchant}}
	if g != w.winner && (w.slot == adapter.MainHand || w.slot == adapter.OffHand) {
		if w.e.pairedItem(w.winner, g, w.slot) != nil {
			p := g[otherHand(w.slot)]
			row.PairedWith = &Item{ID: p.ID, SuffixID: p.SuffixID, Enchant: p.enchant}
		}
		row.ReplacesOffHand = w.winner[adapter.OffHand].ID != 0 && w.e.twoHand(g)
	}
	return identicalKey(row)
}

func (w *slotWindow) selectRows(ranking variantRanking, group *selectionGroup, members map[pool.ItemKey]bool) (bool, error) {
	limit := group.size + w.e.selection.ScreenMargin
	precision := w.e.policy.Search.ScreenErrorPct / 100
	seen := map[pool.ItemKey]bool{}
	var leaders []contender
	for _, r := range ranking.rows {
		k := r.gear[w.slot].ItemKey
		if (members == nil || members[k]) && !seen[k] {
			leaders = append(leaders, r)
			seen[k] = true
		}
	}
	baseline := map[loadout]bool{}
	distinct := 0
	for i, r := range leaders {
		if i == 0 || leaders[i-1].score != r.score {
			distinct++
		}
		if distinct > limit {
			break
		}
		baseline[r.gear] = true
	}
	lowest := math.Inf(1)
	if len(ranking.rows) > 0 {
		lowest = ranking.rows[len(ranking.rows)-1].score
	}
	measured := map[pool.ItemKey]contender{}
	measuredVariants := map[loadout]bool{}
	for {
		distinctScores := map[float64]bool{}
		// A group with qualified variants left can still need a lower anchor
		// if high-precision measurement eliminates a leader at the slot floor.
		unresolved := map[pool.ItemKey]bool{}
		for _, r := range ranking.rows {
			key := r.gear[w.slot].ItemKey
			if (members == nil || members[key]) && !measuredVariants[r.gear] && r.score >= measured[key].score*(1-precision) {
				unresolved[key] = true
			}
		}
		unmeasured := !ranking.exhausted || len(unresolved) > 0
		distinctMetrics := map[measurementKey]bool{w.foldKey(w.winner): true}
		anchor := math.Inf(1)
		for _, r := range leaders {
			key := r.gear[w.slot].ItemKey
			if key == w.winner[w.slot].ItemKey || r.score == w.base.DPS.Mean || distinctScores[r.score] {
				continue
			}
			if best, ok := measured[key]; ok {
				if unmeasured {
					if w.floor == nil {
						base := w.winner
						if w.slot == adapter.OffHand && w.pair[w.slot].ID != 0 {
							base = w.pair
						}
						floor, err := w.e.slotFloor(base, w.slot)
						if err != nil {
							return false, err
						}
						w.floor = &floor
					}
					if !unresolved[key] && !aboveFloor(w.e.measured[best.gear].metrics, *w.floor) {
						continue
					}
				}
				k := w.foldKey(best.gear)
				if distinctMetrics[k] && !unresolved[key] {
					continue
				}
				distinctMetrics[k] = true
			}
			anchor = r.score
			distinctScores[r.score] = true
			if len(distinctScores) == group.size {
				break
			}
		}
		cutoff := anchor * (1 - 2*precision)
		edge := min(cutoff, w.tieEdge*(1-precision))
		pairEdge := math.Inf(1)
		if group == w.pairGroup && members == nil {
			pairEdge = w.e.measured[w.pair].metrics.DPS.Mean * (1 - precision)
		}
		if !ranking.exhausted && (len(distinctScores) < group.size || lowest >= min(edge, pairEdge) || (members == nil && (distinct < limit || len(leaders) > 0 && baseline[leaders[len(leaders)-1].gear] && leaders[len(leaders)-1].score == lowest))) {
			return false, nil
		}
		changed := false
		for _, r := range ranking.rows {
			g := r.gear
			k := g[w.slot].ItemKey
			inPairWindow := r.score >= pairEdge && g[adapter.OffHand].ID != 0 && g[adapter.MainHand].ID != 0 && !w.e.twoHand(g)
			if members != nil && !members[k] || !baseline[g] && r.score < edge && !inPairWindow {
				continue
			}
			if !slices.Contains(w.candidates[k], g) {
				if _, cached := w.e.measured[g]; inPairWindow && !cached && !baseline[g] && r.score < edge {
					w.counts.PairWindowSims++
				}
				if !baseline[g] && r.score >= cutoff {
					w.counts.CutoffVariants++
				}
				w.candidates[k] = append(w.candidates[k], g)
			}
			m, err := w.twins.measure(w.e, w.slot, w.e.all.items[w.slot][k], g)
			if err != nil {
				return false, err
			}
			if !measuredVariants[g] {
				measuredVariants[g] = true
				changed = true
			}
			if current, ok := measured[k]; !ok || m.metrics.DPS.Mean > current.score {
				measured[k] = contender{g, m.metrics.DPS.Mean}
				changed = true
			}
			if m.metrics.DPS.Error95 > m.metrics.DPS.Mean*w.e.cfg.TargetErrorPct/100 {
				d := compareDPS(m.metrics, w.base)
				edge := w.base.DPS.Mean * (1 - d.margin/100)
				if d.absolute {
					edge = w.base.DPS.Mean - d.margin
				}
				if edge < w.tieEdge {
					w.tieEdge = edge
					changed = true
				}
			}
		}
		if !changed {
			return true, nil
		}
	}
}

func (w *slotWindow) rankGroup(g *selectionGroup, eq enchantEquivalence) (variantRanking, error) {
	gear := eq.distinct(g.variants)
	n := min(len(gear), g.size+w.e.selection.ScreenMargin)
	if prior, ok := w.rankings[g]; ok {
		covered, err := w.selectRows(prior, g, nil)
		if err != nil || covered {
			return prior, err
		}
		n = min(len(gear), 2*len(prior.rows))
	}
	if len(gear) == 1 {
		only := gear[0]
		m, err := w.twins.measure(w.e, w.slot, w.e.all.items[w.slot][only[w.slot].ItemKey], only)
		if err != nil {
			return variantRanking{}, err
		}
		r := variantRanking{rows: []contender{{only, m.metrics.DPS.Mean}}, exhausted: true}
		_, err = w.selectRows(r, g, nil)
		return r, err
	}
	for ; ; n = min(len(gear), 2*n) {
		rows, err := w.e.rankAlternativeScreen(gear, int32(n))
		if err != nil {
			return variantRanking{}, err
		}
		if len(rows) < n {
			return variantRanking{}, fmt.Errorf("alternatives screen returned %d of %d requested variants", len(rows), n)
		}
		r := variantRanking{rows: rows, exhausted: n == len(gear)}
		if w.rankings != nil {
			w.rankings[g] = r
		}
		covered, err := w.selectRows(r, g, nil)
		if err != nil || covered {
			return r, err
		}
	}
}

func (w *slotWindow) screen(groups map[string]*selectionGroup, eq enchantEquivalence) error {
	allGroup := groups["all"]
	if allGroup == nil {
		return nil
	}
	if (w.slot == adapter.MainHand || w.slot == adapter.OffHand) && w.pair[adapter.OffHand].ID != 0 {
		w.pairGroup = allGroup
	}
	all, err := w.rankGroup(allGroup, eq)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(groups)-1)
	for name := range groups {
		if name != "all" {
			names = append(names, name)
		}
	}
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(cmp.Compare(groups[b].candidates, groups[a].candidates), cmp.Compare(a, b))
	})
	for _, name := range names {
		g := groups[name]
		if strings.HasPrefix(name, "faction/") {
			members := make(map[pool.ItemKey]bool, g.candidates)
			for _, v := range g.variants {
				members[v[w.slot].ItemKey] = true
			}
			covered, err := w.selectRows(all, g, members)
			if err != nil {
				return err
			}
			if covered {
				w.reused++
				w.counts.ReusedFactions++
				continue
			}
		}
		if _, err := w.rankGroup(g, eq); err != nil {
			return err
		}
	}
	return nil
}
