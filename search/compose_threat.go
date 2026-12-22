package search

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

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
	limits := TankConstraints{TMIMax: &ceiling.TMIMax, TMIMarginPct: &ceiling.TMIMarginPct}
	return composeTankBuilds(s, targets, TankThreatTarget, limits, simulator)
}

func composeTankBuilds(s config.Scenario, targets, kind string, limits TankConstraints, simulator SurvivalSimulator) (*Result, error) {
	if s.Role != config.Tank || len(s.Builds) == 0 {
		return nil, fmt.Errorf("missing tank builds for %s", s.Spec)
	}
	objective := tankSearch{evidence: limits}
	reports := make([]BuildSearch, len(s.Builds))
	winner := 0
	for i, b := range s.Builds {
		id := s.Spec + "-" + b.ID + "-" + kind
		report, err := readTankBuild(s, b, filepath.Join(targets, id), objective, simulator)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", id, err)
		}
		report.WeaponPartners = report.WeaponPartners.verified(s, b, report.Best, kind)
		reports[i] = report
		if objective.estimate(report.Best).Mean > objective.estimate(reports[winner].Best).Mean {
			winner = i
		}
	}
	result := &Result{Spec: s.Spec, PageNotes: append([]config.PageNote{}, s.PageNotes...), BuildSearch: reports[winner]}
	result.AlternativeSlots = map[string]AlternativeSlot{}
	for i, b := range s.Builds {
		report := reports[i]
		result.addBuild(b, report)
		row := &result.Builds[i]
		bindEvidence(&row.Best)
		row.Change = objective.change(row.Best, result.Best)
		if i != winner {
			row.BuildComparison = &BuildComparison{WeaponPartners: report.WeaponPartners, Ties: report.Ties, AlternativeSlots: map[string]AlternativeSlot{}, Races: []RaceResult{}}
		}
	}
	return result, nil
}

func readTankBuild(s config.Scenario, b config.TalentBuild, dir string, objective tankSearch, simulator SurvivalSimulator) (BuildSearch, error) {
	var artifact struct {
		WeaponPartners *WeaponPartners `json:"weapon_partners"`
		Simulator      SurvivalSimulator
		Build          string
		Race           string
		Best           measuredTankSet   `json:"best"`
		Ties           []measuredTankSet `json:"ties"`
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
		if c == nil || !c.CritImmune || c.SetupSHA256 != digest || c.TPSShortfall != nil || c.TMIExcess != nil {
			return fmt.Errorf("incompatible tank constraint evidence")
		}
		if err := validateTankSet(s, b, artifact.Race, set); err != nil {
			return err
		}
		limit := objective.evidence
		if limit.TMIMax != nil {
			if c.TMIMax == nil || *c.TMIMax != *limit.TMIMax || c.TMIMarginPct == nil || *c.TMIMarginPct != *limit.TMIMarginPct || c.TPSMin != nil || c.TPSRule != "" || set.Metrics.TMI.Mean > *limit.TMIMax {
				return fmt.Errorf("incompatible threat constraint evidence")
			}
		} else if c.TPSMin == nil || *c.TPSMin != *limit.TPSMin || c.TPSRule != limit.TPSRule || c.TMIMax != nil || c.TMIMarginPct != nil || set.Metrics.TPS.Mean < *limit.TPSMin {
			return fmt.Errorf("incompatible survivability constraint evidence")
		}
		return nil
	}
	report = BuildSearch{Build: b.ID, Race: artifact.Race, Best: artifact.Best.Set, WeaponPartners: artifact.WeaponPartners}
	if err := check(report.Best, ""); err != nil {
		return report, err
	}
	for i, tie := range artifact.Ties {
		if err := check(tie.Set, fmt.Sprintf("%x", sha256.Sum256([]byte(tie.WowsimsLink)))); err != nil {
			return report, fmt.Errorf("tie %d: %w", i, err)
		}
		if !tankEstimatesTied(objective.estimate(tie.Set), objective.estimate(report.Best)) {
			return report, fmt.Errorf("tie %d exceeds combined objective error", i)
		}
		report.Ties = append(report.Ties, tie.Set)
	}
	return report, nil
}
