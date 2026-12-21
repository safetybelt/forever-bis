package search

import (
	"encoding/json"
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

// SurvivalSimulator binds the measured result to both the upstream records
// at the exact pin and the simulation code used for this class.
type SurvivalSimulator struct {
	UpstreamCommit string `json:"upstream_commit"`
	Fingerprint    string `json:"sim_fingerprint"`
}

type TankBuildResult struct {
	BuildSearch
	Simulator SurvivalSimulator `json:"simulator"`
}

// SurvivalBuildResult is the original name of the survivability target artifact.
type SurvivalBuildResult = TankBuildResult

type SurvivalWinner struct {
	Simulator SurvivalSimulator `json:"simulator"`
	Build     string            `json:"build"`
	Race      string            `json:"race"`
	Best      Set               `json:"best"`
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

// UnmarshalJSON rejects incomplete handoffs before a consumer can use them.
func (input *ThreatInput) UnmarshalJSON(data []byte) error {
	type wire ThreatInput
	var decoded wire
	// Explicit zero is valid. Missing and null numeric fields retain NaN.
	decoded.ThreatCeiling = ThreatCeiling{TMIMax: math.NaN(), TMIMarginPct: math.NaN()}
	decoded.Winner = unreadSurvivalWinner()
	if err := json.Unmarshal(data, &decoded); err != nil {
		return fmt.Errorf("%w: %w", ErrSurvivalDependency, err)
	}
	next := ThreatInput(decoded)
	if err := next.validateCeiling(); err != nil {
		return err
	}
	*input = next
	return nil
}

func (input ThreatInput) validateCeiling() error {
	tmi := input.Winner.Best.Metrics.TMI
	if tmi == nil || tmi.Samples <= 0 || !nonnegative(tmi.Mean) || !nonnegative(input.TMIMarginPct) || !nonnegative(input.TMIMax) || input.TMIMax != threatMax(tmi.Mean, input.TMIMarginPct) {
		return fmt.Errorf("%w: missing or inconsistent winner-derived TMI ceiling", ErrSurvivalDependency)
	}
	return nil
}

func threatMax(mean, margin float64) float64 { return mean * (1 + margin/100) }

// CeilingFor resolves this dependency for a threat target on any eligible race.
func (input ThreatInput) CeilingFor(spec, build, race string) (ThreatCeiling, error) {
	if spec != input.Spec || !slices.Contains(input.Builds, build) || !slices.Contains(input.Races, race) {
		return ThreatCeiling{}, fmt.Errorf("%w: unexpected threat target %s/%s/%s", ErrSurvivalDependency, spec, build, race)
	}
	if err := input.validateCeiling(); err != nil {
		return ThreatCeiling{}, err
	}
	return input.ThreatCeiling, nil
}

// ComposeThreatInput reads survivability result.json artifacts unpacked under their
// target IDs (<spec>-<build>-tank-survival), like the DPS composer.
func ComposeThreatInput(s config.Scenario, dir string, floor ThreatFloor, simulator SurvivalSimulator) (*ThreatInput, error) {
	_, input, err := ComposeTankSurvival(s, dir, floor, simulator)
	return input, err
}

// ComposeTankSurvival uses the very same winner for the published list and the
// ceiling handed to every threat build and race.
func ComposeTankSurvival(s config.Scenario, dir string, floor ThreatFloor, simulator SurvivalSimulator) (*Result, *ThreatInput, error) {
	if len(s.EligibleRaces) == 0 || s.TMIMarginPct == nil || !nonnegative(*s.TMIMarginPct) {
		return nil, nil, fmt.Errorf("%w: %s: missing races or invalid tmi_margin_pct", ErrSurvivalDependency, s.Spec)
	}
	if _, err := floor.TPSRule.Divisor(); err != nil || !nonnegative(floor.TPSMin) {
		return nil, nil, fmt.Errorf("%w: %s: invalid TPS floor", ErrSurvivalDependency, s.Spec)
	}
	list, err := composeTankBuilds(s, dir, TankSurvivalTarget, TankConstraints{TPSMin: &floor.TPSMin, TPSRule: string(floor.TPSRule)}, simulator)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrSurvivalDependency, err)
	}
	out := &ThreatInput{Spec: s.Spec, Winner: SurvivalWinner{Simulator: simulator, Build: list.Build, Race: list.Race, Best: list.Best}}
	for _, race := range s.EligibleRaces {
		out.Races = append(out.Races, race.String())
	}
	for _, b := range list.Builds {
		out.Builds = append(out.Builds, b.ID)
		if b.ID != list.Build && b.Change.Tie {
			out.TiedBuilds = append(out.TiedBuilds, b.ID)
		}
	}
	out.ThreatCeiling = ThreatCeiling{TMIMax: threatMax(list.Best.Metrics.TMI.Mean, *s.TMIMarginPct), TMIMarginPct: *s.TMIMarginPct}
	if !nonnegative(out.TMIMax) {
		return nil, nil, fmt.Errorf("%w: %s: nonfinite ceiling", ErrSurvivalDependency, s.Spec)
	}
	return list, out, nil
}

func tankEstimatesTied(a, b adapter.Estimate) bool {
	return math.Abs(a.Mean-b.Mean) <= math.Hypot(a.Error95, b.Error95)
}

func nonnegative(x float64) bool { return x >= 0 && !math.IsInf(x, 0) }

func unreadSurvivalWinner() SurvivalWinner {
	// Zero is a valid measured mean/error. Distinguish it from an absent JSON field.
	absent := adapter.Estimate{Mean: math.NaN(), Error95: math.NaN()}
	return SurvivalWinner{Best: Set{Metrics: Metrics{TMI: &absent, TPS: absent}}}
}

// validate checks the measured winner on both sides of the serialized handoff.
func (report SurvivalWinner) validate(s config.Scenario, b config.TalentBuild, simulator SurvivalSimulator) error {
	if err := validateTankIdentity(s, b, report.Build, report.Race, report.Simulator, simulator); err != nil {
		return err
	}
	best := report.Best
	c := best.Constraints
	if c == nil || !c.CritImmune || c.TPSMin == nil || !nonnegative(*c.TPSMin) || c.TPSShortfall != nil || c.TMIMax != nil || c.TMIMarginPct != nil || c.TMIExcess != nil || c.SetupSHA256 != "" {
		return fmt.Errorf("incompatible survivability constraint evidence")
	}
	if _, err := config.AggroRule(c.TPSRule).Divisor(); err != nil {
		return err
	}
	if !(best.Metrics.TPS.Mean >= *c.TPSMin) {
		return fmt.Errorf("ineligible survivability TPS")
	}
	return validateTankSet(s, b, report.Race, best)
}

func validateTankIdentity(s config.Scenario, b config.TalentBuild, build, race string, recorded, simulator SurvivalSimulator) error {
	if simulator.UpstreamCommit == "" || simulator.Fingerprint == "" || recorded != simulator {
		return fmt.Errorf("tank simulator %+v differs from frozen run %+v", recorded, simulator)
	}
	if build != b.ID || race != s.DefaultRace.String() || b.Settings.GetPlayer() == nil {
		return fmt.Errorf("mismatched build or race")
	}
	return nil
}

func validateTankSet(s config.Scenario, b config.TalentBuild, race string, best Set) error {
	m := best.Metrics
	if m.TMI == nil || m.TMI.Samples <= 0 || !nonnegative(m.TMI.Mean) || !nonnegative(m.TMI.Error95) || m.TPS.Samples <= 0 || !nonnegative(m.TPS.Error95) || !nonnegative(m.TPS.Mean) || m.ChanceOfDeath == nil || *m.ChanceOfDeath < 0 || *m.ChanceOfDeath > 1 {
		return fmt.Errorf("missing or invalid tank measurement")
	}
	if len(best.Gear) == 0 {
		return fmt.Errorf("missing winner gear")
	}
	_, err := best.VerifiedSimLinkID(s.UpstreamDirectory, b, race)
	return err
}

// loadThreatCeiling binds the composed handoff to this target's simulator and configuration.
func (task Target) loadThreatCeiling(s config.Scenario, race string) (ThreatCeiling, error) {
	input, err := readThreatInput(task.SurvivalRun, s.Spec)
	if err != nil {
		return ThreatCeiling{}, err
	}
	return input.validatedCeiling(s, task.Build, race, task.simulator)
}

func readThreatInput(dir, spec string) (ThreatInput, error) {
	var input ThreatInput
	if dir == "" {
		return input, fmt.Errorf("%w: missing SurvivalRun", ErrSurvivalDependency)
	}
	if err := readTarget(filepath.Join(dir, "specs", spec), "tank-threat-input.json", &input); err != nil {
		return input, fmt.Errorf("%w: %w", ErrSurvivalDependency, err)
	}
	return input, nil
}

func (input ThreatInput) validatedCeiling(s config.Scenario, build, race string, simulator SurvivalSimulator) (ThreatCeiling, error) {
	// Composition considers every configured build and breaks equal means in configuration order.
	if !slices.EqualFunc(input.Builds, s.Builds, func(id string, b config.TalentBuild) bool { return id == b.ID }) {
		return ThreatCeiling{}, fmt.Errorf("%w: stale survivability build list for %s", ErrSurvivalDependency, s.Spec)
	}
	ceiling, err := input.CeilingFor(s.Spec, build, race)
	if err != nil {
		return ThreatCeiling{}, err
	}
	if s.TMIMarginPct == nil || ceiling.TMIMarginPct != *s.TMIMarginPct {
		return ThreatCeiling{}, fmt.Errorf("%w: stale configured TMI margin for %s", ErrSurvivalDependency, s.Spec)
	}
	i := slices.IndexFunc(s.Builds, func(b config.TalentBuild) bool { return b.ID == input.Winner.Build })
	if i < 0 {
		return ThreatCeiling{}, fmt.Errorf("%w: unknown survivability winner build %q", ErrSurvivalDependency, input.Winner.Build)
	}
	if err := input.Winner.validate(s, s.Builds[i], simulator); err != nil {
		return ThreatCeiling{}, fmt.Errorf("%w: %s/%s: %w", ErrSurvivalDependency, s.Spec, input.Winner.Build, err)
	}
	return ceiling, nil
}
