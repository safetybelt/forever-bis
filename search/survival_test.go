package search

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/rank"
)

type tankFixtureSim struct {
	archivedScorer
	ops tankOps
}

func (f tankFixtureSim) tankOps() tankOps { return f.ops }

func tankFixture(t *testing.T) (*config.Catalog, config.Scenario, catalog, SurvivalSimulator) {
	t.Helper()
	up, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(os.DirFS("../config"), up)
	if err != nil {
		t.Fatal(err)
	}
	s := cfg.Scenarios[slices.IndexFunc(cfg.Scenarios, func(s config.Scenario) bool { return s.Spec == "protection_warrior" })]

	cfg.Pruning.DisableRelevanceFilters = true
	cfg.Ranking.Finalists = 3
	db := adapter.LoadItemDatabase()
	var items []*pool.Item
	for _, id := range []int32{11729, 11735, 12427, 12587, 12640} {
		i := slices.IndexFunc(db.Items, func(g *adapter.GearItem) bool { return g.Id == id })
		gear := db.Items[i]
		items = append(items, &pool.Item{Gear: gear, DisplayName: gear.Name, Sources: []adapter.ItemSource{{Category: adapter.SourceRaid}}, Restrictions: []pool.Restriction{}})
	}
	all := indexPool(pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{0: items}})
	return cfg, s, all, SurvivalSimulator{UpstreamCommit: up.Commit, Fingerprint: "fixture-warrior"}
}

// SurvivalFixture runs the target with real pruning, halving and result export,
// substituting deterministic measurements and an enchant refinement.
func SurvivalFixture(t *testing.T, floor float64, refinedTPS float64) (BuildSearch, error) {
	t.Helper()
	cfg, s, all, simulator := tankFixture(t)
	return survivalFixtureBuild(t, cfg, s, s.Builds[0], all, simulator, floor, refinedTPS, true)
}

func survivalFixtureBuild(t *testing.T, cfg *config.Catalog, s config.Scenario, b config.TalentBuild, all catalog, simulator SurvivalSimulator, floor, refinedTPS float64, report bool) (BuildSearch, error) {
	t.Helper()
	refinedChecked := false
	sim := tankFixtureSim{}
	sim.ops.immune = func(settings *adapter.Settings) (bool, error) {
		if settings.Player.Race != s.DefaultRace || settings.Player.TalentsString != b.Settings.Player.TalentsString || settings.Encounter.Duration != b.Settings.Encounter.Duration {
			t.Fatal("wrong final setup")
		}
		g := fromProto(settings.Player.Equipment)
		return g[0].ID != 0 && g[0].ID != 11735, nil
	}
	sim.ops.measure = func(_ string, settings *adapter.Settings, gear *adapter.EquipmentSpec, metric adapter.RankMetric, _ int32, _ float64) (adapter.RankMetrics, error) {
		if metric != rank.TMI {
			t.Fatal("wrong ranking objective")
		}
		head := fromProto(gear)[0]
		tps, tmi := 170.0, 99.0
		switch head.ID {
		case 11729:
			tps, tmi = 149.99, 19.9
		case 11735:
			tmi = 19.8
		case 12427:
			tps, tmi = 150, 20
		case 12587:
			tmi = 20.1
		case 12640:
			tmi = 30
		}
		if head.enchant != 0 {
			if fromProto(settings.Player.Equipment)[0] != head {
				t.Fatal("refinement measured on different gear")
			}
			refinedChecked = true
			tps, tmi = refinedTPS, 18
		}
		// The offensive build has a different survival optimum.
		if b.ID == "offensive" {
			tmi += 6
		}
		return adapter.RankMetrics{DPS: adapter.Estimate{Mean: 100, Samples: 2}, TPS: adapter.Estimate{Mean: tps, Samples: 2}, TMI: adapter.Estimate{Mean: tmi, Error95: .1, Samples: 2}, ChanceOfDeath: .03}, nil
	}
	sim.ops.refine = func(_ *engine, g loadout, _ []adapter.ItemSlot) (loadout, error) {
		if g[0].ID == 12427 {
			g[0].enchant = 1503
		}
		return g, nil
	}
	task := Target{simulator: simulator, Kind: TankSurvivalTarget, Spec: s.Spec, Build: b.ID, SurvivalFloor: &ThreatFloor{TPSRule: "melee_110", TPSMin: floor}}
	dir := t.TempDir()
	var err error
	if report {
		task.progress, err = restoreSurvivalProgress(dir, s.Spec+"/"+b.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	err = executeTarget(cfg, s, b, task, dir, &all, &sim, s.Policy, nil)
	if err != nil {
		if _, statErr := os.Stat(filepath.Join(dir, "output", "result.json")); !os.IsNotExist(statErr) {
			t.Fatal("failure published result")
		}
		return BuildSearch{}, err
	}
	if report && task.progress.Winner == "" {
		t.Fatal("missing first survival winner time")
	}
	if !refinedChecked {
		t.Fatal("changed gear never checked")
	}
	var artifact SurvivalBuildResult
	if err := readTarget(filepath.Join(dir, "output"), "result.json", &artifact); err != nil {
		t.Fatal(err)
	}
	if artifact.Simulator != simulator {
		t.Fatalf("saved simulator %+v, expected %+v", artifact.Simulator, simulator)
	}
	result := artifact.BuildSearch
	for _, set := range append([]Set{result.Best}, result.Ties...) {
		if _, err := set.VerifiedSimLinkID(s.UpstreamDirectory, b, result.Race); err != nil {
			t.Fatal(err)
		}
	}
	return result, nil
}

func TestTankSurvivalRefinementAndFailure(t *testing.T) {
	result, err := SurvivalFixture(t, 150, 155)
	if err != nil {
		t.Fatal(err)
	}
	if result.Best.Gear[0].Enchant != 1503 || result.Best.Metrics.TMI.Mean != 18 || result.Best.Metrics.TPS.Mean != 155 || len(result.Ties) > 0 {
		t.Fatalf("refined winner %+v", result)
	}
	cfg, scenario, all, simulator := tankFixture(t)
	ordinary, err := survivalFixtureBuild(t, cfg, scenario, scenario.Builds[0], all, simulator, 150, 155, false)
	if err != nil || !reflect.DeepEqual(result.Best, ordinary.Best) {
		t.Fatalf("reporting changed the selected winner: ordinary=%+v, err=%v", ordinary.Best, err)
	}
	_, err = SurvivalFixture(t, 200, 155)
	if !errors.Is(err, rank.ErrNoFeasibleCandidates) {
		t.Fatalf("expected identifiable failed target, got %v", err)
	}
}

func TestTankProvisionalBeam(t *testing.T) {
	for _, kind := range []string{TankSurvivalTarget, TankThreatTarget} {
		t.Run(kind, func(t *testing.T) { checkProvisionalBeam(t, kind) })
	}
}

func checkProvisionalBeam(t *testing.T, kind string) {
	t.Helper()
	// Three beam slots, one qualifying helm. The next slot rescues the
	// best provisional helm. Another profession competes for the last slot.
	helms := []*pool.Item{}
	for _, id := range []int32{11729, 11735, 12427, 12587} {
		helms = append(helms, &pool.Item{Gear: &adapter.GearItem{Id: id}})
	}
	helms[1].Restrictions = []pool.Restriction{{Kind: pool.ProfessionRestriction, Profession: "Engineering"}}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{0: helms, 1: {{Gear: &adapter.GearItem{Id: 15411}}}}}, nil)
	e.id = "protection_warrior/beam-fixture"
	e.cfg = config.Ranking{Finalists: 3, InitialIterations: 2, MaxIterations: 8, TargetErrorPct: .2, TMITargetErrorPct: .25}
	floor := 150.0
	s := tankSearch{evidence: TankConstraints{TPSMin: &floor, CritImmune: true, TPSRule: "melee_110"}}
	ceiling := 23.
	if kind == TankThreatTarget {
		s.evidence = TankConstraints{CritImmune: true, TMIMax: &ceiling}
	}
	s.immune = func(*adapter.Settings) (bool, error) { return true, nil }
	s.refine = func(_ *engine, g loadout, _ []adapter.ItemSlot) (loadout, error) { return g, nil }
	s.measure = func(_ string, _ *adapter.Settings, gear *adapter.EquipmentSpec, _ adapter.RankMetric, _ int32, _ float64) (adapter.RankMetrics, error) {
		g := fromProto(gear)
		tps, tmi := 0., 100.
		switch g[0].ID {
		case 11729:
			tps, tmi = 155, 40
		case 11735:
			tps, tmi = 149, 20
		case 12427:
			tps, tmi = 149, 30
		case 12587:
			tps, tmi = 149, 10
		}
		if g[1].ID != 0 {
			tps += 2
		}
		if kind == TankThreatTarget {
			// Map the same beam ordering onto TPS. The neck lowers TMI from 24 to 22.
			tps, tmi = 200-tmi, 173-tps
		}
		return adapter.RankMetrics{TPS: adapter.Estimate{Mean: tps, Samples: 2}, TMI: adapter.Estimate{Mean: tmi, Samples: 2}}, nil
	}
	e.tank = &s
	first, err := e.rankSlot([]contender{{}}, 0, helms)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 3 || first[0].gear[0].ID != 11729 || first[1].gear[0].ID != 12587 || first[2].gear[0].ID != 11735 {
		t.Fatalf("wrong first-slot beam %+v", first)
	}
	beam, err := e.searchBeam(loadout{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, winner, err := s.finish(e, "fixture", beam, fullGearSearch)
	if err != nil {
		t.Fatal(err)
	}
	check, err := s.auditLocalWinner(e, winner)
	if err != nil || !check.Passed {
		t.Fatalf("winning %s audit: %+v, %v", kind, check, err)
	}
	worse := winner
	worse[0] = piece{ItemKey: helms[0].Key()}
	if ok, err := s.measureFinal(e, worse); !ok || err != nil {
		t.Fatalf("ineligible audit fixture: %v", err)
	}
	check, err = s.auditLocalWinner(e, worse)
	if err != nil || check.Passed || check.Numbers["gain"] <= check.Numbers["margin"] {
		t.Fatalf("missed better %s swap: %+v, %v", kind, check, err)
	}
	wantTPS, wantTMI := 151., 10.
	if kind == TankThreatTarget {
		wantTPS, wantTMI = 190, 22
	}
	if result.Best.Gear[0].ID != 12587 || result.Best.Metrics.TPS.Mean != wantTPS || result.Best.Metrics.TMI.Mean != wantTMI {
		t.Fatalf("wrong final winner %+v", result.Best)
	}
}
