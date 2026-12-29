package search

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/pool"
)

// Track published row indices separately from their distinct place. Member
// eligibility is checked on the actual loadout before it enters the ranking.
type auditFolds struct {
	rows     []Alternative
	class    []int
	observed []measuredCutoff
}

func newAuditFolds(rows []Alternative) *auditFolds {
	f := &auditFolds{rows: rows, class: make([]int, len(rows))}
	for i := range rows {
		f.class[i] = i
	}
	return f
}

func rowMemberKeys(row Alternative) []pool.ItemKey {
	keys := []pool.ItemKey{auditPiece(&row.Item).ItemKey}
	for _, it := range row.Item.Identical {
		keys = append(keys, pool.ItemKey{ID: it.ID, SuffixID: it.SuffixID})
	}
	return keys
}

func (f *auditFolds) join(a, b int) {
	old, next := f.class[a], f.class[b]
	if old == next {
		return
	}
	for i, id := range f.class {
		if id == old {
			f.class[i] = next
		}
	}
}

// Compare independent exact blocks in the same slot, final reference and
// seed context. Only the focal item's identity may differ across a split.
func (f *auditFolds) observe(slot adapter.ItemSlot, m measuredCutoff) error {
	context := m.gear
	context[slot].ItemKey = pool.ItemKey{}
	key := identicalKey(f.rows[m.row])
	for _, prior := range f.observed {
		if f.class[m.row] == f.class[prior.row] || m.gear[slot].ItemKey == prior.gear[slot].ItemKey {
			continue
		}
		other := prior.gear
		other[slot].ItemKey = pool.ItemKey{}
		if context != other || m.metrics.scenario != prior.metrics.scenario {
			continue
		}
		a, b := m.metrics.iterations, prior.metrics.iterations
		n := min(len(a), len(b))
		shared := slices.EqualFunc(a[:n], b[:n], func(x, y float64) bool { return math.Float64bits(x) == math.Float64bits(y) })
		sameDPS := bits(m.metrics.DPS) == bits(prior.metrics.DPS)
		if !shared && !sameDPS {
			continue
		}
		ref := identicalKey(f.rows[prior.row])
		if key.dps != bits(m.metrics.DPS) || ref.dps != bits(prior.metrics.DPS) || (shared && len(a) != len(b)) {
			return fmt.Errorf("cannot verify distinct weapon places for rows %d and %d", prior.row, m.row)
		}
		// The audit block verifies DPS. The exact published row also carries
		// the secondary estimates needed by the ordinary identical-item rule.
		if sameDPS && (key.tps.samples <= 0 || ref.tps.samples <= 0 || key.manaSamples <= 0 || ref.manaSamples <= 0) {
			return fmt.Errorf("missing secondary measurement evidence for rows %d and %d", prior.row, m.row)
		}
		if key != ref {
			continue
		}
		if !shared {
			return fmt.Errorf("conflicting paired samples for equivalent published rows %d and %d", prior.row, m.row)
		}
		f.join(m.row, prior.row)
	}
	f.observed = append(f.observed, m)
	return nil
}

func (f *auditFolds) members(row int) []pool.ItemKey {
	keys := rowMemberKeys(f.rows[row])
	for i, r := range f.rows {
		if i != row && f.class[i] == f.class[row] {
			for _, key := range rowMemberKeys(r) {
				if !slices.Contains(keys, key) {
					keys = append(keys, key)
				}
			}
		}
	}
	return keys
}

// Choose the best independently eligible setup per place for a cutoff. The
// proof instead preserves published order among the decisive comparisons.
func (f *auditFolds) distinct(members []measuredCutoff) []measuredCutoff {
	seen := map[pool.ItemKey]bool{}
	var result []measuredCutoff
	for _, m := range members {
		keys := f.members(m.row)
		if slices.ContainsFunc(keys, func(k pool.ItemKey) bool { return seen[k] }) {
			continue
		}
		for _, key := range keys {
			seen[key] = true
		}
		result = append(result, m)
	}
	return result
}

func (f *auditFolds) cutoff(members []measuredCutoff) []measuredCutoff {
	slices.SortStableFunc(members, func(a, b measuredCutoff) int { return cmp.Compare(b.metrics.DPS.Mean, a.metrics.DPS.Mean) })
	return f.distinct(members)
}
