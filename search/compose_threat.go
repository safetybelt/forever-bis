package search

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"

	"github.com/safetybelt/forever-bis/config"
)

// Each recommendation is decoded with the same missing-measurement sentinels
// as the survival composer, including ties nested in the artifact.
type measuredTankSet struct{ Set }

func (m *measuredTankSet) UnmarshalJSON(data []byte) error {
	// A measured zero or false is valid. A missing or null field is not a measurement.
	var wire struct{ Metrics map[string]*json.RawMessage }
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	for _, field := range []string{"dps", "tps", "tmi", "chance_of_death", "mana_left", "mana_left_samples", "seconds_oom", "met_precision"} {
		if wire.Metrics[field] == nil {
			return fmt.Errorf("missing tank measurement metrics.%s", field)
		}
	}
	m.Set = unreadSurvivalWinner().Best
	m.Metrics.DPS = m.Metrics.TPS
	if err := json.Unmarshal(data, &m.Set); err != nil {
		return err
	}
	dps := m.Metrics.DPS
	if dps.Samples <= 0 || !nonnegative(dps.Mean) || !nonnegative(dps.Error95) {
		return fmt.Errorf("missing or invalid tank DPS measurement")
	}
	return nil
}

// ComposeTankThreat reads one canonical target per configured build and the
// frozen comparison that supplied their common eligibility constraint.
func ComposeTankThreat(s config.Scenario, targets, survivalRun string, simulator SurvivalSimulator) (*Result, error) {
	if s.Role != config.Tank || len(s.Builds) == 0 {
		return nil, fmt.Errorf("missing tank builds for %s", s.Spec)
	}
	input, err := readThreatInput(survivalRun, s.Spec)
	if err != nil {
		return nil, err
	}
	race := s.DefaultRace.String()
	ceiling, err := input.validatedCeiling(s, s.Builds[0].ID, race, simulator)
	if err != nil {
		return nil, err
	}
	reports := make([]BuildSearch, len(s.Builds))
	winner := 0
	for i, b := range s.Builds {
		id := s.Spec + "-" + b.ID + "-" + TankThreatTarget
		report, err := readThreatBuild(s, b, filepath.Join(targets, id), ceiling, simulator)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", id, err)
		}
		reports[i] = report
		if report.Best.Metrics.TPS.Mean > reports[winner].Best.Metrics.TPS.Mean {
			winner = i
		}
	}
	result := &Result{Spec: s.Spec, PageNotes: append([]config.PageNote{}, s.PageNotes...), BuildSearch: reports[winner]}
	result.AlternativeSlots = map[string]AlternativeSlot{}
	for i, b := range s.Builds {
		report := reports[i]
		result.addBuild(b, report)
		row := &result.Builds[i]
		evidence := *row.Best.Constraints
		evidence.SetupSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(row.Best.WowsimsLink)))
		row.Best.Constraints = &evidence
		tps, bestTPS := report.Best.Metrics.TPS, result.Best.Metrics.TPS
		row.Change.Tie = tankEstimatesTied(tps, bestTPS)
		if bestTPS.Mean > 0 {
			row.Change.ErrorPct = 100 * math.Hypot(tps.Error95, bestTPS.Error95) / bestTPS.Mean
		} else {
			// With nonnegative TPS, a zero winning mean means every build tied at zero.
			zero := 0.
			row.Change.TPSPct = &zero
			row.Change.ErrorPct = 0
		}
		row.Change.TMIPct = percentChange(report.Best.Metrics.TMI.Mean, result.Best.Metrics.TMI.Mean)
		delta := *report.Best.Metrics.ChanceOfDeath - *result.Best.Metrics.ChanceOfDeath
		row.Change.DeathChanceDelta = &delta
		if i != winner {
			row.BuildComparison = &BuildComparison{Ties: report.Ties, AlternativeSlots: map[string]AlternativeSlot{}, Races: []RaceResult{}}
		}
	}
	return result, nil
}

func readThreatBuild(s config.Scenario, b config.TalentBuild, dir string, ceiling ThreatCeiling, simulator SurvivalSimulator) (BuildSearch, error) {
	var artifact struct {
		Simulator SurvivalSimulator
		Build     string
		Race      string
		Best      measuredTankSet   `json:"best"`
		Ties      []measuredTankSet `json:"ties"`
	}
	var report BuildSearch
	if err := readTarget(dir, "result.json", &artifact); err != nil {
		return report, err
	}
	if err := validateTankIdentity(s, b, artifact.Build, artifact.Race, artifact.Simulator, simulator); err != nil {
		return report, err
	}
	check := func(set Set, digest string) error {
		c := set.Constraints
		if c == nil || !c.CritImmune || c.TMIMax == nil || *c.TMIMax != ceiling.TMIMax || c.TMIMarginPct == nil || *c.TMIMarginPct != ceiling.TMIMarginPct || c.TMIExcess != nil || c.TPSMin != nil || c.TPSRule != "" || c.TPSShortfall != nil || c.SetupSHA256 != digest {
			return fmt.Errorf("incompatible threat constraint evidence")
		}
		if err := validateTankSet(s, b, artifact.Race, set); err != nil {
			return err
		}
		if set.Metrics.TMI.Mean > ceiling.TMIMax {
			return fmt.Errorf("TMI exceeds shared ceiling")
		}
		return nil
	}
	report = BuildSearch{Build: b.ID, Race: artifact.Race, Best: artifact.Best.Set}
	if err := check(report.Best, ""); err != nil {
		return report, err
	}
	for i, tie := range artifact.Ties {
		if err := check(tie.Set, fmt.Sprintf("%x", sha256.Sum256([]byte(tie.WowsimsLink)))); err != nil {
			return report, fmt.Errorf("tie %d: %w", i, err)
		}
		if !tankEstimatesTied(tie.Metrics.TPS, report.Best.Metrics.TPS) {
			return report, fmt.Errorf("tie %d exceeds combined TPS error", i)
		}
		report.Ties = append(report.Ties, tie.Set)
	}
	return report, nil
}
