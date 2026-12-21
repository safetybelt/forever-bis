package results

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/search"
	"github.com/safetybelt/forever-bis/tierlist"
)

// ThreatFloor supplies the common dependency for all tank survivability targets.
type ThreatFloor struct {
	TPSRule config.AggroRule `json:"tps_rule"`
	TPSMin  float64          `json:"tps_min"`
}

// RunCatalog loads the run's frozen configuration against its recorded upstream presets.
type RunCatalog func(commit, upstreamCommit string) (*config.Catalog, error)

func TankSurvivalFloor(run fs.FS, loadCatalog RunCatalog, simulatorPin string) (ThreatFloor, error) {
	return tankSurvivalFloor(run, loadCatalog, simulatorPin, adapter.SimulateLoadout)
}

type measureThreat func(string, *adapter.Settings, *adapter.EquipmentSpec, adapter.RankMetric, int32, float64) (adapter.RankMetrics, error)

func tankSurvivalFloor(run fs.FS, loadCatalog RunCatalog, simulatorPin string, measure measureThreat) (ThreatFloor, error) {
	var metadata Metadata
	if err := readFloorInput(run, "run.json", &metadata); err != nil {
		return ThreatFloor{}, err
	}
	catalog, err := loadCatalog(metadata.Commit, metadata.UpstreamCommit)
	if err != nil {
		return ThreatFloor{}, fmt.Errorf("load run configuration: %w", err)
	}
	var tiers TierList
	if err := readFloorInput(run, "tierlist.json", &tiers); err != nil {
		return ThreatFloor{}, err
	}
	ranking := tiers.DPS
	if ranking.Status != "complete" || ranking.Metric != "dps" || ranking.FightView == nil || len(ranking.Entries) == 0 {
		return ThreatFloor{}, fmt.Errorf("missing canonical DPS ranking")
	}
	if err := checkDPSCoverage(catalog, ranking.Entries); err != nil {
		return ThreatFloor{}, err
	}
	leader := ranking.Entries[0]
	si := slices.IndexFunc(catalog.Scenarios, func(s config.Scenario) bool { return s.Spec == leader.Spec && s.Role == config.DPS })
	if si < 0 {
		return ThreatFloor{}, fmt.Errorf("unknown DPS leader scenario %q", leader.Spec)
	}
	scenario := catalog.Scenarios[si]
	bi := slices.IndexFunc(scenario.Builds, func(b config.TalentBuild) bool { return b.ID == leader.Build })
	if bi < 0 {
		return ThreatFloor{}, fmt.Errorf("%s: unknown leader build %q", scenario.Spec, leader.Build)
	}
	build := scenario.Builds[bi]
	divisor, err := build.TPSRule.Divisor()
	if err != nil {
		return ThreatFloor{}, err
	}
	race, ok := adapter.ParseRace(leader.Race)
	encounter := build.Settings.GetEncounter()
	expected := search.FightView{ProfileVersion: scenario.FightProfileVersion, Duration: int(encounter.GetDuration()), Variation: encounter.GetDurationVariation()}
	if leader.Rank != 1 || !ok || !slices.Contains(scenario.EligibleRaces, race) || *ranking.FightView != expected || leader.Duration != expected.Duration {
		return ThreatFloor{}, fmt.Errorf("invalid canonical DPS leader race or fight")
	}
	var result search.Result
	if err := readFloorInput(run, (listKey{scenario.Spec, DPS}).path(), &result); err != nil {
		return ThreatFloor{}, err
	}
	i := slices.IndexFunc(result.Builds, func(b search.BuildResult) bool { return b.ID == build.ID })
	if i < 0 || result.Spec != scenario.Spec || result.Race != scenario.DefaultRace.String() || result.Fight == nil || *result.Fight != expected {
		return ThreatFloor{}, fmt.Errorf("missing canonical result for %s/%s", scenario.Spec, build.ID)
	}
	score, set := rankedSet(result, result.Builds[i], DPS)
	if score.Race != leader.Race || leader.GearSource == nil || leader.Source != "searched" || set.WowsimsLink == "" || leader.WowsimsLink != set.WowsimsLink || score.Mean != leader.Value || score.Samples != leader.SampleCount || score.Error95 != leader.Error95 {
		return ThreatFloor{}, fmt.Errorf("canonical leader differs from result for %s/%s/%s", scenario.Spec, build.ID, race)
	}
	settings, err := search.DPSLeaderSettings(scenario.UpstreamDirectory, build, race, set)
	if err != nil {
		return ThreatFloor{}, err
	}
	tps := set.Metrics.TPS
	if tps.Samples == 0 {
		if simulatorPin == "" || metadata.UpstreamCommit != simulatorPin {
			return ThreatFloor{}, fmt.Errorf("cannot remeasure TPS: run upstream commit %q differs from simulator pin %q", metadata.UpstreamCommit, simulatorPin)
		}
		// At the matching simulator pin we can reconstruct the full final
		// request, including gear-dependent weapon imbues, from the frozen build.
		if _, err := set.VerifiedSimLinkID(scenario.UpstreamDirectory, build, leader.Race); err != nil {
			return ThreatFloor{}, fmt.Errorf("verify canonical DPS leader before TPS measurement: %w", err)
		}
		m, err := measure(scenario.Spec+"/"+build.ID, settings, settings.Player.Equipment, adapter.RankTPS, catalog.Ranking.MaxIterations, catalog.Ranking.TargetErrorPct)
		if err != nil {
			return ThreatFloor{}, fmt.Errorf("measure canonical DPS leader threat: %w", err)
		}
		tps = m.TPS
	}
	if tps.Samples <= 0 || !(tps.Mean >= 0) || math.IsInf(tps.Mean, 0) {
		return ThreatFloor{}, fmt.Errorf("missing or invalid canonical DPS leader TPS")
	}
	return ThreatFloor{TPSRule: build.TPSRule, TPSMin: tps.Mean / divisor}, nil
}

// A tier ranking is marked complete as soon as it has one score. A run-wide
// floor requires exactly one canonical row for each configured DPS build.
func checkDPSCoverage(catalog *config.Catalog, rows []tierlist.Entry) error {
	type key struct{ spec, build string }
	seen := make(map[key]bool, len(rows))
	for _, row := range rows {
		k := key{row.Spec, row.Build}
		if seen[k] {
			return fmt.Errorf("duplicate canonical DPS row for %s/%s", row.Spec, row.Build)
		}
		seen[k] = true
	}
	for _, s := range catalog.Scenarios {
		if s.Role != config.DPS {
			continue
		}
		for _, b := range s.Builds {
			k := key{s.Spec, b.ID}
			if !seen[k] {
				return fmt.Errorf("missing canonical DPS row for %s/%s", s.Spec, b.ID)
			}
			delete(seen, k)
		}
	}
	if len(seen) > 0 {
		return fmt.Errorf("canonical DPS ranking contains unconfigured builds")
	}
	return nil
}

func readFloorInput(run fs.FS, path string, out any) error {
	data, err := fs.ReadFile(run, path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
