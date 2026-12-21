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
)

// ThreatFloor supplies the common dependency for all tank survivability targets.
type ThreatFloor struct {
	TPSRule config.AggroRule `json:"tps_rule"`
	TPSMin  float64          `json:"tps_min"`
}

func TankSurvivalFloor(run fs.FS, catalog *config.Catalog) (ThreatFloor, error) {
	return tankSurvivalFloor(run, catalog, adapter.SimulateLoadout)
}

type measureThreat func(string, *adapter.Settings, *adapter.EquipmentSpec, adapter.RankMetric, int32, float64) (adapter.RankMetrics, error)

func tankSurvivalFloor(run fs.FS, catalog *config.Catalog, measure measureThreat) (ThreatFloor, error) {
	var tiers TierList
	if err := readFloorInput(run, "tierlist.json", &tiers); err != nil {
		return ThreatFloor{}, err
	}
	ranking := tiers.DPS
	if ranking.Status != "complete" || ranking.Metric != "dps" || ranking.FightView == nil || len(ranking.Entries) == 0 {
		return ThreatFloor{}, fmt.Errorf("missing canonical DPS ranking")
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
