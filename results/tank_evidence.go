package results

import (
	"crypto/sha256"
	"fmt"
	"math"

	"github.com/safetybelt/forever-bis/search"
)

// Schema validation has already checked the list-specific required fields.
func validateNestedTankSets(list List, r search.Result) error {
	limit := r.Best.Constraints
	immunity := map[string]bool{r.Best.WowsimsLink: limit.CritImmune}
	check := func(path string, set search.Set, comparison bool) error {
		c := set.Constraints
		if c.SetupSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(set.WowsimsLink))) {
			return fmt.Errorf("%s: constraint evidence belongs to a different setup", path)
		}
		if prior, ok := immunity[set.WowsimsLink]; ok && prior != c.CritImmune {
			return fmt.Errorf("%s: conflicting crit immunity for the same setup", path)
		}
		immunity[set.WowsimsLink] = c.CritImmune
		var miss float64
		var recorded *float64
		var reason string
		switch list {
		case TankThreat:
			if *c.TMIMax != *limit.TMIMax || *c.TMIMarginPct != *limit.TMIMarginPct {
				return fmt.Errorf("%s: mismatched tmi_max or tmi_margin_pct", path)
			}
			miss, recorded, reason = set.Metrics.TMI.Mean-*limit.TMIMax, c.TMIExcess, "tmi_excess"
		case TankSurvival:
			if *c.TPSMin != *limit.TPSMin || c.TPSRule != limit.TPSRule {
				return fmt.Errorf("%s: mismatched tps_min or tps_rule", path)
			}
			miss, recorded, reason = *limit.TPSMin-set.Metrics.TPS.Mean, c.TPSShortfall, "tps_shortfall"
		}
		if miss > 0 {
			if !comparison {
				return fmt.Errorf("%s: %s %g", path, reason, miss)
			}
			// Only the reported difference may be rounded by floating-point subtraction.
			if recorded == nil || math.Abs(*recorded-miss) > 1e-12*math.Abs(miss) {
				return fmt.Errorf("%s: expected %s %g", path, reason, miss)
			}
		} else if recorded != nil {
			return fmt.Errorf("%s: unexpected %s on a passing measurement", path, reason)
		}
		return nil
	}
	ties := func(path string, sets []search.Set) error {
		for i, set := range sets {
			if err := check(fmt.Sprintf("%sties[%d]", path, i), set, false); err != nil {
				return err
			}
		}
		return nil
	}
	races := func(path string, rows []search.RaceResult) error {
		for i, row := range rows {
			if err := check(fmt.Sprintf("%srace_comparison[%d].set", path, i), row.Gear, true); err != nil {
				return err
			}
		}
		return nil
	}
	if err := ties("", r.Ties); err != nil {
		return err
	}
	if err := races("", r.Races); err != nil {
		return err
	}
	for i, build := range r.Builds {
		path := fmt.Sprintf("talent_comparison[%d].", i)
		if err := check(path+"best", build.Best, false); err != nil {
			return err
		}
		if build.BuildComparison != nil {
			if err := ties(path, build.Ties); err != nil {
				return err
			}
			if err := races(path, build.Races); err != nil {
				return err
			}
		}
	}
	if other := r.OtherRace; other != nil {
		if err := check("other_race_bis.best", other.Best, false); err != nil {
			return err
		}
		return ties("other_race_bis.", other.Ties)
	}
	return nil
}
