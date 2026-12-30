package search

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/rank"
	pb "google.golang.org/protobuf/proto"
)

// ThreatFixture composes the two survival build artifacts and runs a threat
// target for the build that lost the survival comparison.
func ThreatFixture(t *testing.T, variant string) (BuildSearch, error) {
	t.Helper()
	cfg, s, all, simulator := tankFixture(t)
	artifacts := t.TempDir()
	floor := ThreatFloor{TPSMin: 150, TPSRule: "melee_110"}
	for _, b := range s.Builds {
		result, err := survivalFixtureBuild(t, cfg, s, b, all, simulator, 150, 149, true)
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
	case "added configured build":
		extra := s.Builds[0]
		extra.ID = "third-build"
		s.Builds = append(s.Builds, extra)
	case "reordered handoff":
		input.Builds[0], input.Builds[1] = input.Builds[1], input.Builds[0]
	case "removed winner build":
		input.Winner.Build = "removed-build"
	case "missing winner link":
		input.Winner.Best.WowsimsLink = ""
	case "missing winner evidence":
		input.Winner.Best.Constraints = nil
	case "vulnerable survival winner":
		input.Winner.Best.Constraints.CritImmune = false
	case "below survival TPS floor":
		input.Winner.Best.Metrics.TPS.Mean = floor.TPSMin - .01
	case "stale encounter":
		s.Builds[0].Settings = pb.CloneOf(s.Builds[0].Settings)
		s.Builds[0].Settings.Encounter.Duration++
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
	if variant == "weapon screen" || strings.HasPrefix(variant, "proc ") {
		session := adapter.SimulationSession{Directory: t.TempDir(), Identity: &adapter.SimIdentity{}}
		closeSession, err := session.Install()
		if err != nil {
			t.Fatal(err)
		}
		defer closeSession()
		checkThreatWeaponScreen(t, &s, &b, &all, &sim, cfg.Ranking, &session)
	}
	if strings.HasPrefix(variant, "proc ") {
		addThreatProc(t, variant, &all, &sim, cfg.Ranking)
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
	var artifact TankBuildResult
	if err := readTarget(filepath.Join(run, "output"), "result.json", &artifact); err != nil {
		t.Fatal(err)
	}
	if artifact.Simulator != simulator {
		t.Fatal("threat artifact lost simulator identity")
	}
	result := artifact.BuildSearch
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
		{"weapon screen", nil, 205, 0},
		{"eligible refinement", nil, 210, 1503}, {"vulnerable refinement", nil, 200, 0},
		{"no feasible finalist", rank.ErrNoFeasibleCandidates, 0, 0},
		{"added configured build", ErrSurvivalDependency, 0, 0},
		{"reordered handoff", ErrSurvivalDependency, 0, 0},
		{"removed winner build", ErrSurvivalDependency, 0, 0},
		{"missing winner link", ErrSurvivalDependency, 0, 0},
		{"missing winner evidence", ErrSurvivalDependency, 0, 0},
		{"vulnerable survival winner", ErrSurvivalDependency, 0, 0},
		{"below survival TPS floor", ErrSurvivalDependency, 0, 0},
		{"stale encounter", ErrSurvivalDependency, 0, 0},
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

// The screen tries both weapons on the empty seed. Only its winner may be
// expanded with the finalist helms and measured at finalist precision.
func checkThreatWeaponScreen(t *testing.T, s *config.Scenario, b *config.TalentBuild, all *catalog, sim *tankFixtureSim, ranking config.Ranking, session *adapter.SimulationSession) {
	t.Helper()
	policy := *s.Policy
	policy.Search.WeaponsPerHand = 1
	s.Policy = &policy
	b.Settings = pb.CloneOf(b.Settings)
	b.Settings.Player.Equipment = &adapter.EquipmentSpec{}
	const kept, dropped = 871, 22384
	all.BySlot[adapter.MainHand] = []*pool.Item{fixtureWeapon(t, kept, "MainHand", "Dagger"), fixtureWeapon(t, dropped, "MainHand", "Dagger")}
	all.indexSlot(adapter.MainHand)
	measure := sim.ops.measure
	screened := map[int32]bool{}
	expanded := false
	final := false
	sim.ops.measure = func(id string, settings *adapter.Settings, gear *adapter.EquipmentSpec, metric adapter.RankMetric, budget int32, precision float64) (adapter.RankMetrics, error) {
		m, err := measure(id, settings, gear, metric, budget, precision)
		g := fromProto(gear)
		weapon := g[adapter.MainHand].ID
		if weapon == 0 {
			return m, err
		}
		if g[0].ID == 0 {
			// Halving can discard a weapon in the first fixed-budget round.
			if precision == 0 || precision == policy.Search.ScreenErrorPct {
				screened[weapon] = true
			}
		} else {
			if weapon == dropped && session.Stage != "tank local optimum" {
				t.Fatal("discarded weapon expanded with a finalist helm")
			}
			expanded = expanded || precision == policy.Search.ScreenErrorPct
			final = final || precision == ranking.TargetErrorPct
		}
		if weapon == kept {
			m.TPS.Mean += 5
		}
		return m, err
	}
	t.Cleanup(func() {
		if !screened[kept] || !screened[dropped] || !expanded || !final {
			t.Errorf("screened %v, expanded %t, measured finalist %t", screened, expanded, final)
		}
	})
}

func addThreatProc(t *testing.T, variant string, all *catalog, sim *tankFixtureSim, ranking config.Ranking) {
	t.Helper()
	const slot = adapter.MainHand
	all.enchants[slot][871] = []*adapter.Enchant{{EffectId: 1900, Name: "Crusader"}}
	checked := false
	descent := strings.HasPrefix(variant, "proc descent")
	var confirmedHelms []int32
	immune := sim.ops.immune
	sim.ops.immune = func(settings *adapter.Settings) (bool, error) {
		if fromProto(settings.Player.Equipment)[slot].enchant == 1900 && variant == "proc vulnerable" {
			checked = true
			return false, nil
		}
		return immune(settings)
	}
	measure := sim.ops.measure
	sim.ops.measure = func(id string, settings *adapter.Settings, gear *adapter.EquipmentSpec, metric adapter.RankMetric, budget int32, precision float64) (adapter.RankMetrics, error) {
		m, err := measure(id, settings, gear, metric, budget, precision)
		g := fromProto(gear)
		if g[slot].enchant != 1900 {
			return m, err
		}
		m.TPS.Mean += 20
		if descent {
			switch g[0].ID {
			case 11729:
				m.TPS.Mean, m.TMI.Mean = 240, 23.001
			case 12587:
				m.TPS.Mean = 230
				if variant == "proc descent all rejected" {
					m.TMI.Mean = 23.001
				}
			}
			if precision == ranking.TargetErrorPct && g[0].ID != 12427 {
				confirmedHelms = append(confirmedHelms, g[0].ID)
			}
		}
		if precision != ranking.TargetErrorPct {
			switch variant {
			case "proc borderline", "proc borderline misses":
				m.TMI.Mean = 23.001
			case "proc outside interval":
				m.TMI.Mean = 23.02
			}
		}
		if precision == ranking.TargetErrorPct {
			checked = true
			if g != fromProto(settings.Player.Equipment) {
				t.Fatal("confirmed proc on a different setup")
			}
			switch variant {
			case "proc over ceiling", "proc borderline misses":
				m.TMI.Mean = 23.001
			case "proc within error":
				m.TPS.Mean = 205.05
			}
		}
		return m, err
	}
	t.Cleanup(func() {
		// The independent audit repeats confirmation from the final winner.
		want := []int32{11729, 12587, 11729}
		if variant == "proc descent all rejected" {
			want = append(want, 12587)
		}
		if descent && !slices.Equal(confirmedHelms, want) {
			t.Errorf("descent and audit confirmed %v, want %v", confirmedHelms, want)
		}
		if checked != (variant != "proc outside interval") {
			t.Errorf("%s: checked proc at confirmation = %t", variant, checked)
		}
	})
}

func TestThreatWinnerProcEnchant(t *testing.T) {
	for _, tc := range []struct {
		name          string
		helm, enchant int32
		tps, tmi      float64
	}{
		{"proc eligible", 12427, 1900, 225, 23},
		{"proc borderline", 12427, 1900, 225, 23},
		{"proc borderline misses", 12427, 0, 205, 23},
		{"proc outside interval", 12427, 0, 205, 23},
		{"proc over ceiling", 12427, 0, 205, 23},
		{"proc vulnerable", 12427, 0, 205, 23},
		{"proc within error", 12427, 0, 205, 23},
		{"proc descent", 12587, 1900, 230, 22},
		{"proc descent all rejected", 12427, 1900, 225, 23},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := ThreatFixture(t, tc.name)
			if err != nil {
				t.Fatal(err)
			}
			g, err := loadoutFromSet(r.Best)
			if err != nil {
				t.Fatal(err)
			}
			if g[0].ID != tc.helm || g[adapter.MainHand].ID != 871 || g[adapter.MainHand].enchant != tc.enchant || r.Best.Metrics.TPS.Mean != tc.tps || r.Best.Metrics.TMI.Mean != tc.tmi || !r.Best.Constraints.CritImmune || *r.Best.Constraints.TMIMax != 23 {
				t.Fatalf("unexpected final setup %+v", r.Best)
			}
			procTies := 0
			seen := map[loadout]bool{g: true}
			for _, tie := range r.Ties {
				gear, err := loadoutFromSet(tie)
				if err != nil {
					t.Fatal(err)
				}
				if seen[gear] || math.Abs(tie.Metrics.TPS.Mean-r.Best.Metrics.TPS.Mean) > math.Hypot(tie.Metrics.TPS.Error95, r.Best.Metrics.TPS.Error95) {
					t.Fatalf("duplicate or out-of-margin tie %+v", tie)
				}
				seen[gear] = true
				if gear[adapter.MainHand].enchant != 1900 {
					continue
				}
				procTies++
				if tc.name != "proc within error" || gear[0].ID != 12427 || gear[adapter.MainHand].ID != 871 || tie.Metrics.TPS.Mean != 205.05 || tie.Metrics.TMI.Mean != 23 || !tie.Constraints.CritImmune || *tie.Constraints.TMIMax != 23 || *tie.Metrics.ChanceOfDeath != .04 || tie.Constraints.SetupSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(tie.WowsimsLink))) {
					t.Fatalf("unexpected proc tie %+v", tie)
				}
			}
			if tc.name == "proc within error" && procTies != 1 {
				t.Fatalf("want exactly one confirmed Crusader tie, got %d", procTies)
			}
		})
	}
}

func TestThreatAuditSingleWeaponWithFinalPartner(t *testing.T) {
	const mh, oh = adapter.MainHand, adapter.OffHand
	main := fixtureWeapon(t, 871, "OneHand", "Axe")
	omitted := fixtureWeapon(t, 22384, "OneHand", "Mace")
	shield := fixtureWeapon(t, 15805, "OffHand", "Shield")
	staff := fixtureWeapon(t, 647, "TwoHand", "Staff")
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{mh: {staff, main, omitted}, oh: {shield}}}, nil)
	e.id = "protection_warrior/weapon-audit"
	e.hands = map[adapter.ItemSlot][]*pool.Item{mh: {main, staff}, oh: {shield}}
	e.cfg = config.Ranking{Finalists: 2, InitialIterations: 2, MaxIterations: 8, TargetErrorPct: .2, TMITargetErrorPct: .25}
	ceiling := 20.
	e.tank = &tankSearch{evidence: TankConstraints{TMIMax: &ceiling}}
	e.tank.immune = func(*adapter.Settings) (bool, error) { return true, nil }
	e.tank.measure = func(_ string, _ *adapter.Settings, gear *adapter.EquipmentSpec, _ adapter.RankMetric, _ int32, _ float64) (adapter.RankMetrics, error) {
		g := fromProto(gear)
		tps := 100.
		if g[mh].ID == omitted.Gear.Id && g[oh].ID == shield.Gear.Id {
			tps = 120
		}
		return adapter.RankMetrics{TPS: adapter.Estimate{Mean: tps, Samples: 8}, TMI: adapter.Estimate{Mean: 10, Samples: 8}}, nil
	}
	var winner loadout
	winner[mh].ItemKey = main.Key()
	winner[oh].ItemKey = shield.Key()
	check := func(wantPass bool) {
		t.Helper()
		if ok, err := e.tank.measureFinal(e, winner); !ok || err != nil {
			t.Fatalf("invalid fixture winner: %v", err)
		}
		c, err := e.tank.auditLocalWinner(e, winner)
		if err != nil || c.Passed != wantPass {
			t.Fatalf("audit %+v, %v", c, err)
		}
	}
	check(false)
	winner[mh].ItemKey = staff.Key()
	winner[oh] = piece{}
	check(true) // The omitted one-hander is outside the coupled-pair shortlist.
}
