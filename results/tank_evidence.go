package results

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"math"

	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/search"
)

// Schema validation has already checked the list-specific required fields.
func validateNestedTankSets(list List, r search.Result, scenario config.Scenario, immunity map[[32]byte]bool) error {
	limit := r.Best.Constraints
	builds := make(map[string]config.TalentBuild, len(scenario.Builds))
	for _, build := range scenario.Builds {
		builds[build.ID] = build
	}
	observe := func(path string, set search.Set, buildID, race string) error {
		build, ok := builds[buildID]
		if !ok || build.Settings.GetPlayer() == nil {
			return fmt.Errorf("%s: missing configuration for build %q", path, buildID)
		}
		setupID, err := set.VerifiedSimLinkID(scenario.UpstreamDirectory, build, race)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if prior, ok := immunity[setupID]; ok && prior != set.Constraints.CritImmune {
			return fmt.Errorf("%s: conflicting crit immunity for the same setup", path)
		}
		immunity[setupID] = set.Constraints.CritImmune
		return nil
	}
	check := func(path string, set search.Set, buildID, race string, comparison bool) error {
		c := set.Constraints
		if c.SetupSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(set.WowsimsLink))) {
			return fmt.Errorf("%s: constraint evidence belongs to a different setup", path)
		}
		if err := observe(path, set, buildID, race); err != nil {
			return err
		}
		var measured, threshold float64
		var miss float64
		var recorded *float64
		var reason string
		switch list {
		case TankThreat:
			if *c.TMIMax != *limit.TMIMax || *c.TMIMarginPct != *limit.TMIMarginPct {
				return fmt.Errorf("%s: mismatched tmi_max or tmi_margin_pct", path)
			}
			measured, threshold = set.Metrics.TMI.Mean, *limit.TMIMax
			miss, recorded, reason = measured-threshold, c.TMIExcess, "tmi_excess"
		case TankSurvival:
			if *c.TPSMin != *limit.TPSMin || c.TPSRule != limit.TPSRule {
				return fmt.Errorf("%s: mismatched tps_min or tps_rule", path)
			}
			measured, threshold = set.Metrics.TPS.Mean, *limit.TPSMin
			miss, recorded, reason = threshold-measured, c.TPSShortfall, "tps_shortfall"
		}
		if miss > 0 {
			if !comparison {
				return fmt.Errorf("%s: %s %g", path, reason, miss)
			}
			// Only the reported difference may be rounded by floating-point subtraction.
			scale := max(math.Abs(measured), math.Abs(threshold), math.Abs(miss))
			ulp := scale - math.Nextafter(scale, 0)
			if recorded == nil || math.Abs(*recorded-miss) > 2*ulp {
				return fmt.Errorf("%s: expected %s %g", path, reason, miss)
			}
		} else if recorded != nil {
			return fmt.Errorf("%s: unexpected %s on a passing measurement", path, reason)
		}
		return nil
	}
	ties := func(path string, sets []search.Set, buildID, race string) error {
		for i, set := range sets {
			if err := check(fmt.Sprintf("%sties[%d]", path, i), set, buildID, race, false); err != nil {
				return err
			}
		}
		return nil
	}
	races := func(path string, rows []search.RaceResult, buildID string, winner search.Set) error {
		items := raceItemsBySlot(winner)
		for i, row := range rows {
			rowPath := fmt.Sprintf("%srace_comparison[%d].set", path, i)
			if !maps.Equal(items, raceItemsBySlot(row.Gear)) {
				return fmt.Errorf("%s: items differ from the build winner", rowPath)
			}
			if err := check(rowPath, row.Gear, buildID, row.Race, true); err != nil {
				return err
			}
		}
		return nil
	}
	if configured := builds[r.Build]; r.Talents.String != configured.Talents.String || r.Rotation != configured.Rotation {
		return fmt.Errorf("published build details differ from configured build %q", r.Build)
	}
	if err := observe("best", r.Best, r.Build, r.Race); err != nil {
		return err
	}
	if err := ties("", r.Ties, r.Build, r.Race); err != nil {
		return err
	}
	if err := races("", r.Races, r.Build, r.Best); err != nil {
		return err
	}
	for i, build := range r.Builds {
		path := fmt.Sprintf("talent_comparison[%d].", i)
		if configured := builds[build.ID]; build.Talents.String != configured.Talents.String || build.Rotation != configured.Rotation {
			return fmt.Errorf("%sbuild details differ from configured build %q", path, build.ID)
		}
		if err := check(path+"best", build.Best, build.ID, r.Race, false); err != nil {
			return err
		}
		if build.BuildComparison != nil {
			if err := ties(path, build.Ties, build.ID, r.Race); err != nil {
				return err
			}
			if err := races(path, build.Races, build.ID, build.Best); err != nil {
				return err
			}
		}
	}
	if other := r.OtherRace; other != nil {
		if err := check("other_race_bis.best", other.Best, other.Build, other.Race, false); err != nil {
			return err
		}
		return ties("other_race_bis.", other.Ties, other.Build, other.Race)
	}
	return nil
}

// Fixed-gear race measurements may re-enchant each slot on the parent's items.
func raceItemsBySlot(set search.Set) map[string]pool.ItemKey {
	items := make(map[string]pool.ItemKey, len(set.Gear))
	for _, item := range set.Gear {
		items[item.Slot] = itemKey(item)
	}
	return items
}

// ValidatedTankList reloads the versioned output and verifies its links and constraint evidence.
func ValidatedTankList(data []byte, list List, s config.Scenario) (json.RawMessage, error) {
	versioned, err := ValidatedList(data, list)
	if err != nil {
		return nil, err
	}
	var r search.Result
	if err := json.Unmarshal(versioned, &r); err != nil {
		return nil, err
	}
	if err := validateNestedTankSets(list, r, s, map[[32]byte]bool{}); err != nil {
		return nil, err
	}
	return versioned, nil
}
