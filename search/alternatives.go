package search

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/pool"
)

type swapResult struct {
	slot adapter.ItemSlot
	contender
}

// Swap each legal item/suffix into the winner, retaining its slot's searched
// enchant when compatible. Offer only the changed slot to the optimizer.
func (e *engine) alternatives(winner loadout) ([]swapResult, error) {
	var results []swapResult
	for i := range winner {
		slot := adapter.ItemSlot(i)
		for _, item := range e.selected.BySlot[slot] {
			g := e.all.swapItem(winner, slot, item)
			if !e.all.legal(g, e.limit) {
				continue
			}
			if _, ok := e.pair(g); !ok {
				g[slot].enchant = 0
				if _, ok = e.pair(g); !ok {
					continue
				}
			}
			if e.policy != nil {
				opt, err := e.optimizedGear(g, &slot)
				if err != nil {
					return nil, err
				}
				if opt != winner {
					m, err := e.measure(opt)
					if err != nil {
						return nil, err
					}
					results = append(results, swapResult{slot, contender{opt, m.metrics.DPS.Mean}})
				}
				continue
			}
			best, err := e.optimize(g, &slot)
			if err != nil {
				return nil, err
			}
			// A proc can outperform the optimizer's static choice on this item.
			for _, enchant := range e.all.enchants[slot][item.Key().ID] {
				if enchant.GetProcKind() == 0 && enchant.GetProcRate() == nil {
					continue
				}
				variant := g
				variant[slot].enchant = enchant.GetEffectId()
				if _, ok := e.pair(variant); !ok {
					continue
				}
				m, err := e.measure(variant)
				if err != nil {
					return nil, err
				}
				if m.metrics.DPS.Mean > best.score {
					best = contender{variant, m.metrics.DPS.Mean}
				}
			}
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
	winner := finalists[0].gear
	if e.policy != nil {
		for {
			var err error
			winner, err = e.fastRefine(winner)
			if err != nil {
				return loadout{}, nil, err
			}
			adapter.SimulationStage("alternatives")
			swaps, err := e.alternatives(winner)
			if err != nil {
				return loadout{}, nil, err
			}
			best := winner
			for _, row := range swaps {
				if row.score > e.measured[best].metrics.DPS.Mean && e.beats(row.gear, winner) {
					best = row.gear
				}
			}
			if best == winner {
				return winner, swaps, nil
			}
			winner = best
		}
	}
	for {
		swaps, err := e.alternatives(winner)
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

func (e *engine) report(build string, winner loadout, finalists []contender, swaps []swapResult) BuildSearch {
	best := e.set(winner)
	r := BuildSearch{Build: build, Race: e.base.Player.Race.String(), Best: best, Alternatives: map[string][]Alternative{}}
	seen := map[loadout]bool{winner: true}
	for _, row := range finalists {
		if seen[row.gear] {
			continue
		}
		seen[row.gear] = true
		s := e.set(row.gear)
		if difference(s.Metrics, best.Metrics).Tie {
			r.Ties = append(r.Ties, s)
		}
	}
	for _, swap := range swaps {
		m := e.measured[swap.gear]
		item := e.all.entry(swap.slot, swap.gear[swap.slot])
		a := Alternative{item, m.metrics, difference(m.metrics, best.Metrics), lost(best.Bonuses, m.sets)}
		r.Alternatives[item.Slot] = append(r.Alternatives[item.Slot], a)
	}
	for _, item := range best.Gear {
		options := r.Alternatives[item.Slot]
		slices.SortStableFunc(options, func(a, b Alternative) int { return cmp.Compare(b.Metrics.DPS.Mean, a.Metrics.DPS.Mean) })
		for _, restriction := range item.Restrictions {
			r.Restricted = append(r.Restricted, restrictionOption(item.Slot, restriction, options))
		}
	}
	return r
}

func restrictionOption(slot string, restriction pool.Restriction, options []Alternative) RestrictedOption {
	r := RestrictedOption{Slot: slot, Restriction: restriction}
	for i := range options {
		if usableWithout(options[i].Item, restriction) {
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
		rows, err = constrained.localSearch(start, constrained.selected)
	} else {
		rows, err = constrained.search(winner)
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
	best := constrained.set(g)
	if slices.Contains(best.Bonuses, name) {
		return WithoutBonus{}, fmt.Errorf("best set without %s still activates bonus", name)
	}
	return WithoutBonus{name, best, difference(best.Metrics, baseline)}, nil
}
