package search

import (
	"math"

	"github.com/safetybelt/forever-bis/adapter"
)

// Keep the precise alternatives in discovery order, including enchant variants
// and finalists whose hand table is replaced by a later pass. report deduplicates
// exact loadouts and compares them with the final winner.
type challengerSearch struct {
	finalists                 []contender
	checkingHands, incomplete bool
	decision                  *partnerScreen
}

func (e *engine) eligibleForPartnerScreen(winner loadout) bool {
	return e.challenger != nil && e.policy != nil && e.policy.Search.ScreenErrorPct == 1 && e.twoHand(winner)
}

func (c *challengerSearch) retain(row contender) {
	if c != nil {
		c.finalists = append(c.finalists, row)
	}
}

// A short bulk answer can leave a cutoff unresolved even when the other
// enchant partitions or profession groups supply enough rows to fill it.
func (c *challengerSearch) shortRanking() {
	if c != nil && c.checkingHands {
		c.incomplete = true
	}
}

func (e *engine) handCoverageComplete(winner loadout) bool {
	for _, slot := range []adapter.ItemSlot{adapter.MainHand, adapter.OffHand} {
		required, screened := e.slotCoverage(winner, slot)
		if required != screened {
			return false
		}
	}
	return true
}

type partnerScreen struct {
	upper, buffer float64
	complete      bool
}

func (s partnerScreen) stop() bool {
	return s.complete && s.upper < -s.buffer
}

// The paired interval uses the shared seed prefix. The buffer uses the
// separately measured whole-run means, which can have different lengths.
func (e *engine) partnerScreen(winner, opening loadout, finalists []contender) partnerScreen {
	base := e.measured[winner].metrics
	start := e.measured[opening].metrics
	if e.id == "" || base.scenario != e.id || start.scenario != e.id ||
		!(base.DPS.Mean > 0 && start.DPS.Mean > 0) || len(base.iterations) < 2 {
		return partnerScreen{}
	}
	upper, highest := math.Inf(-1), math.Inf(-1)
	seen := map[loadout]bool{}
	for _, finalist := range finalists {
		g := finalist.gear
		if g[adapter.OffHand].ID == 0 || seen[g] {
			continue
		}
		seen[g] = true
		m := e.measured[g].metrics
		if m.scenario != base.scenario || len(m.iterations) < 2 || !(m.DPS.Mean > 0) {
			return partnerScreen{}
		}
		change, halfWidth := pairedDifference(m.iterations, base.iterations)
		if !(halfWidth >= 0 && halfWidth <= 1) || math.IsInf(change, 0) || math.IsNaN(change) {
			return partnerScreen{}
		}
		upper = max(upper, change+halfWidth)
		highest = max(highest, m.DPS.Mean)
	}
	buffer := 2 + 200*(highest-start.DPS.Mean)/base.DPS.Mean
	return partnerScreen{upper, buffer, len(seen) > 0 && !math.IsInf(buffer, 0) && !math.IsInf(base.DPS.Mean, 0)}
}
