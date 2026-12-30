package search

import (
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/rank"
)

func toughnessRounds(t *testing.T) (*engine, []loadout, string) {
	t.Helper()
	cfg, _, _, pin := tankFixture(t)
	var settings *adapter.Settings
	for _, s := range cfg.Scenarios {
		if s.Spec == "protection_paladin" {
			for _, b := range s.Builds {
				if b.ID == "toughness" {
					settings = b.Settings
					settings.Player.Race = s.DefaultRace
				}
			}
		}
	}
	if settings == nil {
		t.Fatal("missing Toughness build")
	}
	settings.Encounter.Duration = 15
	// Defense swaps from the v1.0.164 Toughness probe.
	for _, swap := range [][2]int32{{4, 14624}, {8, 22328}, {12, 272440}, {1, 13091}, {6, 279264}, {7, 278497}, {9, 14621}, {11, 279518}, {3, 18495}} {
		item := settings.Player.Equipment.Items[swap[0]]
		item.Id = swap[1]
		item.RandomSuffix = 0
	}
	base := fromProto(settings.Player.Equipment)
	candidates := []loadout{base}
	for _, slots := range [][]int{{0}, {1}, {0, 1}, {14}} {
		g := base
		for _, slot := range slots {
			g[slot].enchant = 0
		}
		candidates = append(candidates, g)
	}
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{}}
	db := adapter.LoadItemDatabase()
	for i, p := range base {
		for _, g := range db.Items {
			if g.Id == p.ID {
				full.BySlot[adapter.ItemSlot(i)] = []*pool.Item{{Gear: g}}
				break
			}
		}
	}
	all := indexPool(full)
	floor := 0.0
	tank := tankSearch{tankOps: liveSimulations{}.tankOps(), evidence: TankConstraints{TPSMin: &floor}}
	cfg.Ranking.InitialIterations = 100
	cfg.Ranking.MaxIterations = 401
	cfg.Ranking.Finalists = 1
	return &engine{id: "protection_paladin/toughness", base: settings, all: &all, cfg: cfg.Ranking, tank: &tank}, candidates, pin.UpstreamCommit
}

func TestToughnessSurvivalRestart(t *testing.T) {
	e, gear, pin := toughnessRounds(t)
	// The isolated ranking probe equipped two trinkets in the same unique
	// category. Exercise the full search with the second trinket removed.
	for i := range gear {
		gear[i][13] = piece{}
		settings := withGear(e.base, gear[i], professions{e.base.Player.Profession1, e.base.Player.Profession2})
		immune, err := adapter.RaidBossCritImmune(settings)
		if err != nil || !immune {
			t.Fatalf("search fixture lane %d needs defense: %v", i, err)
		}
	}
	const checkpoint = "FOREVER_BIS_TEST_SURVIVAL_CHECKPOINT"
	dir, child := os.LookupEnv(checkpoint)
	if !child {
		dir = t.TempDir()
		cmd := exec.Command(os.Args[0], "-test.run=^TestToughnessSurvivalRestart$")
		cmd.Env = append(os.Environ(), checkpoint+"="+dir)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("checkpoint writer: %v\n%s", err, output)
		}
	}
	var calls []int64
	session := adapter.SimulationSession{Directory: dir, RunID: "fixture", UpstreamPin: pin, Identity: &adapter.SimIdentity{}, MaxCall: time.Minute}
	session.Observe = func(ev adapter.CallEvent) {
		if !ev.Hit && ev.Kind == "raid" {
			calls = append(calls, ev.Iterations)
			if child && len(calls) == 8 {
				session.Deadline = time.Unix(1, 0)
			}
		}
	}
	stop, err := session.Install()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := e.rank(gear)
	stop()
	if child {
		if err == nil || !strings.Contains(err.Error(), "segment deadline") || !slices.Equal(calls, []int64{100, 100, 100, 100, 100, 100, 100, 100}) {
			t.Fatalf("checkpoint at 200: %v %v", calls, err)
		}
		return
	}
	if err != nil || len(rows) != 1 || len(calls) != 3 || calls[0] != 200 || calls[1] != 200 {
		t.Fatalf("restored survival search: calls %v, rows %v, %v", calls, rows, err)
	}
	t.Logf("restored after 5x100 + 3x100; executed %v (two surviving suffixes and final precision)", calls)
	e.tank.reuseSurvivalRounds = false
	ordinary, err := e.rank(gear)
	if err != nil || !slices.Equal(ordinary, rows) {
		t.Fatalf("ordinary finalists %v, restored %v: %v", ordinary, rows, err)
	}
}

func checkpointSize(t *testing.T, dir string) int64 {
	t.Helper()
	entries, err := filepath.Glob(filepath.Join(dir, "*.sim"))
	if err != nil {
		t.Fatal(err)
	}
	var bytes int64
	for _, name := range entries {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		bytes += info.Size()
	}
	return bytes
}

func TestToughnessSurvivalEstimates(t *testing.T) {
	e, gear, pin := toughnessRounds(t)
	// Original four lanes include an exact tie with a distinct candidate index.
	cohort := []*adapter.EquipmentSpec{gear[0].equipment(), gear[0].equipment(), gear[1].equipment(), gear[2].equipment()}
	rounds := adapter.SurvivalRounds{Initial: 100}
	sampleDir, aggregateDir := t.TempDir(), t.TempDir()
	var calls []int64
	session := adapter.SimulationSession{Directory: sampleDir, RunID: "fixture", UpstreamPin: pin, Identity: &adapter.SimIdentity{}, MaxCall: time.Minute, Observe: func(ev adapter.CallEvent) {
		if !ev.Hit && ev.Kind == "raid" {
			calls = append(calls, ev.Iterations)
		}
	}}
	for _, n := range []int32{100, 200, 400} {
		var split, ordinary []adapter.RankMetrics
		for _, reuse := range []bool{true, false} {
			session.Directory = aggregateDir
			if reuse {
				session.Directory = sampleDir
			}
			stop, err := session.Install()
			if err != nil {
				t.Fatal(err)
			}
			for _, g := range cohort {
				var m adapter.RankMetrics
				if reuse {
					m, err = rounds.Measure(e.id, e.base, g, n)
					split = append(split, m)
				} else {
					m, err = adapter.SimulateLoadout(e.id, e.base, g, rank.TMI, n, 0)
					ordinary = append(ordinary, m)
				}
				if err != nil {
					stop()
					t.Fatal(err)
				}
			}
			stop()
		}
		for i, m := range split {
			if m.TMI != ordinary[i].TMI || m.TPS != ordinary[i].TPS {
				t.Fatalf("%d lane %d: split %+v, ordinary %+v", n, i, m, ordinary[i])
			}
		}
		bound := ordinary[0].TPS.Mean + ordinary[0].TPS.Error95
		for _, floor := range []float64{0, math.Nextafter(bound, math.Inf(-1)), bound, math.Nextafter(bound, math.Inf(1))} {
			// Record which original indices survive the fixed round, before precision.
			finalists := func(metrics []adapter.RankMetrics) []int {
				var indices []int
				r := rank.SuccessiveHalving{ScenarioID: e.id, Settings: e.base, Config: config.Ranking{InitialIterations: n, MaxIterations: n + 1, Finalists: 2, TargetErrorPct: 1}}
				_, err := r.RankWith(cohort, rank.TMI, rank.Constraints{MinTPS: &floor}, func(_ string, _ *adapter.Settings, g *adapter.EquipmentSpec, _ adapter.RankMetric, _ int32, precision float64) (adapter.RankMetrics, error) {
					i := slices.Index(cohort, g)
					m := metrics[i]
					if precision > 0 {
						indices = append(indices, i)
						m.TPS.Mean = floor
					}
					return m, nil
				})
				if err != nil && !errors.Is(err, rank.ErrNoFeasibleCandidates) {
					t.Fatal(err)
				}
				return indices
			}
			a, b := finalists(ordinary), finalists(split)
			if !slices.Equal(a, b) {
				t.Fatalf("budget %d floor %.17g: finalists %v/%v", n, floor, a, b)
			}
			if floor == bound && (slices.Index(a, 0) < 0 || (slices.Contains(a, 1) && slices.Index(a, 1) < slices.Index(a, 0))) {
				t.Fatalf("boundary failed to exercise tied lanes: %v", a)
			}
			if floor > bound && (slices.Contains(a, 0) || slices.Contains(a, 1)) {
				t.Fatalf("admitted lane above boundary: %v", a)
			}
		}
		t.Logf("%d iterations: baseline TMI %+v TPS %+v; checkpoint bytes for three distinct candidates: ranges %d, aggregates %d", n, split[0].TMI, split[0].TPS, checkpointSize(t, sampleDir), checkpointSize(t, aggregateDir))
	}
	// A legacy aggregate can answer its exact budget. It cannot seed a suffix.
	session.Directory = aggregateDir
	stop, err := session.Install()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	calls = nil
	legacy := adapter.SurvivalRounds{Initial: 100}
	if _, err := legacy.Measure(e.id, e.base, cohort[0], 400); err != nil || len(calls) != 0 {
		t.Fatalf("legacy replay: %v %v", calls, err)
	}
	if _, err := legacy.Measure(e.id, e.base, cohort[0], 800); err != nil || !slices.Equal(calls, []int64{100, 100, 200, 400}) {
		t.Fatalf("extended aggregate without vectors: %v %v", calls, err)
	}

	// A different pin or base seed must miss even an otherwise identical
	// in-memory prefix and on-disk range.
	session.Directory = sampleDir
	session.UpstreamPin = "other-pin"
	for _, id := range []string{e.id, e.id + "/different-seed"} {
		calls = nil
		if _, err := rounds.Measure(id, e.base, cohort[0], 100); err != nil || !slices.Equal(calls, []int64{100}) {
			t.Fatalf("reused a different simulation context: %v %v", calls, err)
		}
		session.UpstreamPin = pin
	}
}
