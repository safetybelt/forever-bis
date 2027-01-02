package search

import (
	"cmp"
	"slices"

	"github.com/safetybelt/forever-bis/rank"
)

// Only the outer multi-parent weapon step calls this merge. Preflight appends
// feasible rows in group/traversal order, without changing the fallback input.
func (e *engine) mergeWeaponFinalists(gear []loadout) ([]contender, error) {
	s := e.tank
	if s == nil || s.metric() != rank.TMI || s.cachedFinal == nil || e.policy != nil || s.evidence.TPSMin == nil {
		return e.rank(gear)
	}
	groups, order := e.groupLoadouts(gear)
	var eligible []contender
	target := s.finalPrecision(e.cfg)
	if target == 0 {
		target = e.cfg.TargetErrorPct
	}
	for _, pair := range order {
		for _, g := range groups[pair] {
			m, immune, ok := s.cachedFinal(e.id, withGear(e.base, g, pair), e.cfg.MaxIterations, target)
			if !ok || !rank.MeetsPrecision(m.TMI, target) {
				return s.screen(e, groups, order, e.cfg)
			}
			if immune && m.TPS.Mean >= *s.evidence.TPSMin {
				eligible = append(eligible, contender{g, -m.TMI.Mean})
			}
		}
	}
	if len(eligible) < int(e.cfg.Finalists) {
		return s.screen(e, groups, order, e.cfg)
	}
	slices.SortStableFunc(eligible, func(a, b contender) int { return cmp.Compare(b.score, a.score) })
	return eligible[:e.cfg.Finalists], nil
}
