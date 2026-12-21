package search

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/rank"
)

// ThreatFixture composes the two survival build artifacts and runs a threat
// target for the build that lost the survival comparison.
func ThreatFixture(t *testing.T, variant string) (BuildSearch, error) {
	t.Helper()
	cfg, s, all, simulator := tankFixture(t)
	artifacts := t.TempDir()
	floor := ThreatFloor{TPSMin: 150, TPSRule: "melee_110"}
	for _, b := range s.Builds {
		result, err := survivalFixtureBuild(t, cfg, s, b, all, simulator, 150, 149)
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(artifacts, s.Spec+"-"+b.ID+"-"+TankSurvivalTarget)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		writeThreatFixture(t, filepath.Join(dir, "result.json"), SurvivalBuildResult{result, simulator})
	}
	input, err := ComposeThreatInput(s, artifacts, floor, simulator)
	if err != nil {
		t.Fatal(err)
	}
	if input.TMIMax != 23 {
		t.Fatalf("ceiling %g", input.TMIMax)
	}
	switch variant {
	case "altered ceiling":
		input.TMIMax = 230
	case "stale simulator":
		input.Winner.Simulator.Fingerprint = "previous"
	case "stale margin":
		input.TMIMarginPct = 25
		input.TMIMax = 25
	}
	root := t.TempDir()
	dir := filepath.Join(root, "specs", s.Spec)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	writeThreatFixture(t, filepath.Join(dir, "tank-threat-input.json"), input)

	b := s.Builds[1]
	task := Target{Kind: TankThreatTarget, Spec: s.Spec, Build: b.ID, SurvivalRun: root, simulator: simulator}
	cfg.Ranking.Finalists = 5
	sim := tankFixtureSim{}
	checkedRefinement := false
	sim.ops.immune = func(settings *adapter.Settings) (bool, error) {
		if settings.Player.Race != s.DefaultRace || settings.Player.TalentsString != b.Settings.Player.TalentsString {
			t.Fatal("wrong settings for immunity")
		}
		head := fromProto(settings.Player.Equipment)[0]
		if head.enchant == 1503 {
			checkedRefinement = true
			if variant == "vulnerable refinement" {
				return false, nil
			}
		}
		return head.ID != 11735 && head.ID != 0, nil
	}
	sim.ops.measure = func(_ string, settings *adapter.Settings, gear *adapter.EquipmentSpec, metric adapter.RankMetric, _ int32, _ float64) (adapter.RankMetrics, error) {
		if metric != rank.TPS {
			t.Fatal("expected TPS objective")
		}
		head := fromProto(gear)[0]
		tps, tmi := 100., 22.
		switch head.ID {
		case 11729:
			tps, tmi = 200.05, 23.001
		case 11735:
			tps = 200.1
		case 12427:
			tps, tmi = 200, 23
		case 12587:
			tps = 199.9
		}
		if head.enchant == 1503 {
			if fromProto(settings.Player.Equipment)[0] != head {
				t.Fatal("wrong final enchant")
			}
			tps, tmi = 210, 24
			if variant == "eligible refinement" || variant == "vulnerable refinement" {
				tmi = 21
			}
		}
		if variant == "no feasible finalist" {
			tmi = 24
		}
		return adapter.RankMetrics{DPS: adapter.Estimate{Mean: 100, Samples: 2}, TPS: adapter.Estimate{Mean: tps, Error95: .1, Samples: 2}, TMI: adapter.Estimate{Mean: tmi, Error95: .01, Samples: 2}, ChanceOfDeath: .04}, nil
	}
	sim.ops.refine = func(_ *engine, g loadout, _ []adapter.ItemSlot) (loadout, error) {
		if g[0].ID == 12427 {
			g[0].enchant = 1503
		}
		return g, nil
	}
	run := t.TempDir()
	err = executeTarget(cfg, s, b, task, run, &all, &sim, s.Policy, nil)
	if err != nil {
		if _, statErr := os.Stat(filepath.Join(run, "output")); !os.IsNotExist(statErr) {
			t.Fatal("failure wrote output")
		}
		return BuildSearch{}, err
	}
	if !checkedRefinement {
		t.Fatal("refinement escaped immunity check")
	}
	var result BuildSearch
	if err := readTarget(filepath.Join(run, "output"), "result.json", &result); err != nil {
		t.Fatal(err)
	}
	for _, set := range append([]Set{result.Best}, result.Ties...) {
		if _, err := set.VerifiedSimLinkID(s.UpstreamDirectory, b, result.Race); err != nil {
			t.Fatal(err)
		}
	}
	return result, nil
}

func writeThreatFixture(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
}

func TestTankThreatRefinementAndFailure(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failure error
		tps     float64
		enchant int32
	}{
		{"eligible refinement", nil, 210, 1503}, {"vulnerable refinement", nil, 200, 0},
		{"no feasible finalist", rank.ErrNoFeasibleCandidates, 0, 0},
		{"altered ceiling", ErrSurvivalDependency, 0, 0}, {"stale simulator", ErrSurvivalDependency, 0, 0}, {"stale margin", ErrSurvivalDependency, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := ThreatFixture(t, tc.name)
			if !errors.Is(err, tc.failure) {
				t.Fatalf("expected %v, got %v", tc.failure, err)
			}
			if err == nil && (result.Best.Gear[0].Enchant != tc.enchant || result.Best.Metrics.TPS.Mean != tc.tps) {
				t.Fatalf("wrong winner %+v", result.Best)
			}
		})
	}
}
