package search

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

// ErrSurvivalDependency identifies an incomplete or incompatible set of build winners.
var ErrSurvivalDependency = errors.New("invalid tank survivability dependency")

type ThreatCeiling struct {
	TMIMax       float64 `json:"tmi_max"`
	TMIMarginPct float64 `json:"tmi_margin_pct"`
}

type SurvivalWinner struct {
	Build string `json:"build"`
	Race  string `json:"race"`
	Best  Set    `json:"best"`
}

// ThreatInput is the common dependency for one spec. Every listed build and
// race consumes the same ceiling, including builds outside the winner's tie margin.
type ThreatInput struct {
	Spec       string         `json:"spec"`
	Winner     SurvivalWinner `json:"survivability_winner"`
	TiedBuilds []string       `json:"tied_builds,omitempty"`
	Builds     []string       `json:"builds"`
	Races      []string       `json:"races"`
	ThreatCeiling
}

// CeilingFor resolves this dependency for a threat target on any eligible race.
func (input ThreatInput) CeilingFor(spec, build, race string) (ThreatCeiling, error) {
	if spec != input.Spec || !slices.Contains(input.Builds, build) || !slices.Contains(input.Races, race) {
		return ThreatCeiling{}, fmt.Errorf("%w: unexpected threat target %s/%s/%s", ErrSurvivalDependency, spec, build, race)
	}
	return input.ThreatCeiling, nil
}

// ComposeThreatInput reads survivability result.json artifacts unpacked under their
// target IDs (<spec>-<build>-tank-survival), like the DPS composer.
func ComposeThreatInput(s config.Scenario, dir string, floor ThreatFloor) (*ThreatInput, error) {
	if s.Role != config.Tank || len(s.Builds) == 0 || len(s.EligibleRaces) == 0 || s.TMIMarginPct == nil || !nonnegative(*s.TMIMarginPct) {
		return nil, fmt.Errorf("%w: %s: missing tank configuration or invalid tmi_margin_pct", ErrSurvivalDependency, s.Spec)
	}
	if _, err := floor.TPSRule.Divisor(); err != nil || !nonnegative(floor.TPSMin) {
		return nil, fmt.Errorf("%w: %s: invalid TPS floor", ErrSurvivalDependency, s.Spec)
	}
	out := &ThreatInput{Spec: s.Spec}
	for _, race := range s.EligibleRaces {
		out.Races = append(out.Races, race.String())
	}
	var estimates []adapter.Estimate
	for _, b := range s.Builds {
		id := s.Spec + "-" + b.ID + "-" + TankSurvivalTarget
		report, err := readSurvivalWinner(s, b, filepath.Join(dir, id), floor)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrSurvivalDependency, id, err)
		}
		tmi := *report.Best.Metrics.TMI
		estimates = append(estimates, tmi)
		out.Builds = append(out.Builds, b.ID)
		// Strict comparison preserves configuration order on exactly equal means.
		if out.Winner.Build == "" || tmi.Mean < out.Winner.Best.Metrics.TMI.Mean {
			out.Winner = report
		}
	}
	best := out.Winner.Best.Metrics.TMI
	for i, m := range estimates {
		if out.Builds[i] != out.Winner.Build && m.Mean-best.Mean <= math.Hypot(m.Error95, best.Error95) {
			out.TiedBuilds = append(out.TiedBuilds, out.Builds[i])
		}
	}
	out.ThreatCeiling = ThreatCeiling{TMIMax: best.Mean * (1 + *s.TMIMarginPct/100), TMIMarginPct: *s.TMIMarginPct}
	if !nonnegative(out.TMIMax) {
		return nil, fmt.Errorf("%w: %s: nonfinite ceiling", ErrSurvivalDependency, s.Spec)
	}
	return out, nil
}

func nonnegative(x float64) bool { return x >= 0 && !math.IsInf(x, 0) }

func readSurvivalWinner(s config.Scenario, b config.TalentBuild, dir string, floor ThreatFloor) (SurvivalWinner, error) {
	// Zero is a valid measured mean/error. Distinguish it from an absent JSON field.
	absent := adapter.Estimate{Mean: math.NaN(), Error95: math.NaN()}
	report := SurvivalWinner{Best: Set{Metrics: Metrics{TMI: &absent, TPS: absent}}}
	if err := readTarget(dir, "result.json", &report); err != nil {
		return report, err
	}
	if report.Build != b.ID || report.Race != s.DefaultRace.String() || b.Settings.GetPlayer() == nil {
		return report, fmt.Errorf("mismatched build or race")
	}
	best := report.Best
	c := best.Constraints
	if c == nil || !c.CritImmune || c.TPSMin == nil || *c.TPSMin != floor.TPSMin || c.TPSRule != string(floor.TPSRule) || c.TPSShortfall != nil || c.TMIMax != nil || c.TMIMarginPct != nil || c.TMIExcess != nil || c.SetupSHA256 != "" {
		return report, fmt.Errorf("incompatible survivability constraint evidence")
	}
	m := best.Metrics
	if m.TMI == nil || m.TMI.Samples <= 0 || !nonnegative(m.TMI.Mean) || !nonnegative(m.TMI.Error95) || m.TPS.Samples <= 0 || !nonnegative(m.TPS.Error95) || !(m.TPS.Mean >= floor.TPSMin) || m.ChanceOfDeath == nil || *m.ChanceOfDeath < 0 || *m.ChanceOfDeath > 1 {
		return report, fmt.Errorf("missing or ineligible survivability measurement")
	}
	if len(best.Gear) == 0 {
		return report, fmt.Errorf("missing winner gear")
	}
	_, err := best.VerifiedSimLinkID(s.UpstreamDirectory, b, report.Race)
	return report, err
}
