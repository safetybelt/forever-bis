//go:build nightly

package search

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	pb "google.golang.org/protobuf/proto"
)

type acceptanceTask struct {
	Kind          string
	Spec          string
	Build         string
	Bonus         string
	Checkpoint    string
	ReferenceRace adapter.Race
	Local         bool
}

// A later job needs the exact retained suffixes and weights of the last
// pruning round. Re-pruning at the winner could select a different pool.
type acceptanceSnapshot struct {
	Screened       bool                                `json:"screened,omitempty"`
	Races          []RaceResult                        `json:"races,omitempty"`
	Iterations     []float64                           `json:"dps_iterations"`
	Breaking       map[string]*adapter.EquipmentSpec   `json:"breaking_swaps"`
	Spec           string                              `json:"spec"`
	Build          string                              `json:"build"`
	Race           adapter.Race                        `json:"race"`
	Metrics        Metrics                             `json:"metrics"`
	Bonuses        []string                            `json:"bonuses"`
	Gear           *adapter.EquipmentSpec              `json:"gear"`
	Weights        adapter.GearWeights                 `json:"weights"`
	Candidates     map[adapter.ItemSlot][]pool.ItemKey `json:"candidates"`
	ChallengerRace adapter.Race                        `json:"challenger_race,omitempty"`
	ChallengerGear *adapter.EquipmentSpec              `json:"challenger_gear,omitempty"`
}

func snapshotBuild(s config.Scenario, r *buildRun) acceptanceSnapshot {
	out := acceptanceSnapshot{Spec: s.Spec, Build: r.report.Build, Race: r.base.Player.Race, Metrics: r.report.Best.Metrics, Bonuses: r.report.Best.Bonuses,
		Gear: r.best.equipment(), Weights: r.weights, Candidates: map[adapter.ItemSlot][]pool.ItemKey{}}
	out.Iterations = out.Metrics.iterations
	out.Breaking = make(map[string]*adapter.EquipmentSpec, len(r.breaking))
	for name, row := range r.breaking {
		out.Breaking[name] = row.gear.equipment()
	}
	for slot, items := range r.selected.BySlot {
		for _, item := range items {
			out.Candidates[slot] = append(out.Candidates[slot], item.Key())
		}
	}
	return out
}

func (snap acceptanceSnapshot) simulateWithoutBonus(s config.Scenario, b config.TalentBuild, all *catalog, rc config.Ranking, bonus string, sims simulations) (WithoutBonus, error) {
	if !slices.Contains(snap.Bonuses, bonus) {
		return WithoutBonus{}, fmt.Errorf("bonus %q is absent on %s/%s", bonus, s.Spec, b.ID)
	}
	base := pb.CloneOf(b.Settings)
	base.Player.Race = snap.Race
	choices := all.Pool
	choices.BySlot = make(map[adapter.ItemSlot][]*pool.Item)
	for slot, keys := range snap.Candidates {
		if slot < 0 || slot > adapter.Ranged {
			return WithoutBonus{}, fmt.Errorf("invalid saved slot %d", slot)
		}
		for _, key := range keys {
			item := all.items[slot][key]
			if item == nil {
				return WithoutBonus{}, fmt.Errorf("saved candidate %+v missing from %s", key, slot)
			}
			choices.BySlot[slot] = append(choices.BySlot[slot], item)
		}
	}
	e := engine{policy: s.Policy, id: s.Spec + "/" + b.ID, base: base, all: all, cfg: rc, weights: snap.Weights, selected: choices, sims: sims, measured: map[loadout]measurement{}}
	winner := fromProto(snap.Gear)
	var breaking contender
	if gear := snap.Breaking[bonus]; gear != nil {
		g := fromProto(gear)
		m, err := e.measure(g)
		if err != nil {
			return WithoutBonus{}, err
		}
		breaking = contender{g, m.metrics.DPS.Mean}
	}
	baseline := snap.Metrics
	baseline.scenario, baseline.iterations = e.id, snap.Iterations
	if len(snap.Iterations) == 0 || snap.Breaking == nil {
		// Older snapshots lack paired iterations and the measured breaking swap.
		m, err := e.measure(winner)
		if err != nil {
			return WithoutBonus{}, err
		}
		baseline = m.metrics
		swaps, err := e.alternatives(winner)
		if err != nil {
			return WithoutBonus{}, err
		}
		breaking = e.bestBreakingSwaps(winner, swaps)[bonus]
	}
	return e.withoutBonus(bonus, winner, baseline, breaking)
}

func runAcceptanceTask(t *testing.T, c *config.Catalog, upstream adapter.Presets, raw, dir string) {
	t.Helper()
	var task acceptanceTask
	if err := json.Unmarshal([]byte(raw), &task); err != nil {
		t.Fatal(err)
	}
	si := slices.IndexFunc(c.Scenarios, func(s config.Scenario) bool { return s.Role == config.DPS && s.Spec == task.Spec })
	if si < 0 || dir == "" {
		t.Fatalf("missing DPS scenario or checkpoint directory for %+v", task)
	}
	s := c.Scenarios[si]
	policy := s.Policy
	if os.Getenv("SEARCH_MODE") == "exhaustive" {
		c.Ranking.TargetErrorPct = policy.Exhaustive.TargetErrorPct
		s.Policy = nil
	}
	bi := slices.IndexFunc(s.Builds, func(b config.TalentBuild) bool { return b.ID == task.Build })
	if bi < 0 {
		t.Fatalf("%s: unknown build %s", s.Spec, task.Build)
	}
	b := s.Builds[bi]
	one := *c
	one.Scenarios = []config.Scenario{s}
	pools, err := pool.Build(&one, upstream, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	all := indexPool(pools[s.Spec])
	defer func() {
		if r := recover(); r != nil {
			boundary, ok := r.(segmentBoundary)
			if !ok {
				panic(r)
			}
			if err := os.WriteFile(filepath.Join(dir, "incomplete"), []byte(boundary), 0644); err != nil {
				t.Fatal(err)
			}
			t.Log(string(boundary))
		}
	}()
	startSegment(t, c, upstream, b, dir, task)
	sims := liveSimulations{}
	var run *buildRun
	if task.Kind == "screen" {
		screen, err := screenBuilds(s, c.Ranking, sims)
		if err != nil {
			t.Fatal(err)
		}
		var full, local []string
		for _, idx := range screen.order {
			if screen.screened[idx] {
				local = append(local, s.Builds[idx].ID)
			} else {
				full = append(full, s.Builds[idx].ID)
			}
		}
		saveAcceptance(t, dir, "screen.json", map[string]any{"leader": s.Builds[screen.order[0]].ID, "full": full, "local": local})
		return
	}
	if task.Kind == "build" && !task.Local {
		run, err = runBuild(s, b, s.DefaultRace, &all, c.Pruning, c.Ranking, sims)
	} else {
		data, err := os.ReadFile(filepath.Join(dir, "input", "snapshot.json"))
		if err != nil {
			t.Fatal(err)
		}
		var snap acceptanceSnapshot
		if err := json.Unmarshal(data, &snap); err != nil {
			t.Fatal(err)
		}
		if snap.Spec != s.Spec || (snap.Build != b.ID && !task.Local) || snap.Gear == nil {
			t.Fatalf("unexpected input snapshot for %+v", task)
		}
		switch task.Kind {
		case "build":
			localBuild := b
			localBuild.Settings = pb.CloneOf(b.Settings)
			localBuild.Settings.Player.Equipment = snap.Gear
			run, err = searchBuild(s, localBuild, s.DefaultRace, &all, c.Pruning, c.Ranking, sims, true)
			if err != nil {
				t.Fatal(err)
			}
			if promotes(run.report.Best.Metrics, snap.Metrics) {
				run, err = runBuild(s, b, s.DefaultRace, &all, c.Pruning, c.Ranking, sims)
			} else {
				run.report.Screened = true
			}
			if err != nil {
				t.Fatal(err)
			}
		case "bonus":
			adapter.SimulationStage("set bonus")
			row, err := snap.simulateWithoutBonus(s, b, &all, c.Ranking, task.Bonus, sims)
			if err != nil {
				t.Fatal(err)
			}
			saveAcceptance(t, dir, "bonus.json", row)
			t.Logf("%s/%s without %s: %.3f DPS (%+.3f%%)", s.Spec, b.ID, row.Bonus, row.Best.Metrics.DPS.Mean, row.Change.DPSPct)
			return
		case "race":
			if task.ReferenceRace != 0 && task.ReferenceRace != snap.ChallengerRace {
				snap.ChallengerRace = task.ReferenceRace
				snap.ChallengerGear = snap.Gear
			}
			if snap.ChallengerGear == nil || snap.ChallengerRace == s.DefaultRace {
				t.Fatal("missing winning challenger")
			}
			result, runErr := rerunRace(s, b, snap.ChallengerRace, fromProto(snap.ChallengerGear), &all, c.Pruning, c.Ranking, sims)
			if runErr != nil {
				t.Fatal(runErr)
			}
			run = result
		default:
			t.Fatalf("unknown acceptance task %+v", task)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	checkSwaps(t, run.report)
	checkSwapCoverage(t, run)
	snap := snapshotBuild(s, run)
	if task.Kind == "build" {
		adapter.SimulationStage("preset check")
		checkPreset(t, s, b, run.report.Best.Metrics, c.Ranking)
		adapter.SimulationStage("race comparison")
		races, race, gear, err := run.compareRaces(s, c.Pruning)
		if err != nil {
			t.Fatal(err)
		}
		snap.Races = races
		if len(races) != len(s.EligibleRaces) {
			t.Fatal("race comparison incomplete")
		}
		if race != s.DefaultRace {
			snap.ChallengerRace, snap.ChallengerGear = race, gear.equipment()
		}
	}
	snap.Screened = run.report.Screened
	saveAcceptance(t, dir, "snapshot.json", snap)
	saveAcceptance(t, dir, "result.json", run.report)
	if path := os.Getenv("GAP_REFERENCE"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var ref acceptanceSnapshot
		if err = json.Unmarshal(data, &ref); err != nil {
			t.Fatal(err)
		}
		if ref.Spec != snap.Spec || ref.Build != snap.Build || ref.Race != snap.Race || ref.Gear == nil {
			t.Fatal("gap reference target mismatch")
		}
		adapter.SimulationStage("gap comparison")
		rc := c.Ranking
		rc.TargetErrorPct = policy.Exhaustive.TargetErrorPct
		compare := func(g loadout) adapter.DPSMeasurement {
			pair, ok := run.pair(g)
			if !ok {
				t.Fatal("invalid reference professions")
			}
			m, err := sims.loadout(run.id, withGear(run.base, g, pair), rc)
			if err != nil {
				t.Fatal(err)
			}
			return m
		}
		fast, reference := compare(run.best), compare(fromProto(ref.Gear))
		gap, margin := pairedDifference(fast.Iterations, reference.Iterations)
		n := min(len(fast.Iterations), len(reference.Iterations))
		mean := func(v []float64) float64 {
			var sum float64
			for _, x := range v[:n] {
				sum += x
			}
			return sum / float64(n)
		}
		saveAcceptance(t, dir, "gap.json", map[string]any{"spec": s.Spec, "build": b.ID, "race": snap.Race.String(), "kind": task.Kind, "seed_scenario": run.id, "precision_pct": rc.TargetErrorPct, "samples": n, "fast_dps": mean(fast.Iterations), "reference_dps": mean(reference.Iterations), "gap_pct": gap, "margin_pct": margin, "screened": snap.Screened, "policy": policy, "pruning": c.Pruning, "ranking": c.Ranking})
	}
}

func saveAcceptance(t *testing.T, dir, name string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "output")
	if err := os.MkdirAll(output, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(output, name), data, 0644); err != nil {
		t.Fatal(err)
	}
}

// Independently account for every wearable item/suffix in the retained pool.
// An empty alternatives table must not pass the local-optimum gate by default.
func checkSwapCoverage(t *testing.T, run *buildRun) {
	t.Helper()
	for slot, items := range run.selected.BySlot {
		seen := map[pool.ItemKey]bool{}
		for _, row := range run.report.Alternatives[slot.String()] {
			key := pool.ItemKey{ID: row.Item.ID, SuffixID: row.Item.SuffixID}
			if seen[key] {
				t.Fatalf("%s: duplicate measured alternative %+v", slot, key)
			}
			seen[key] = true
		}
		for _, item := range items {
			if item.Key() == run.best[slot].ItemKey {
				continue
			}
			g := run.all.swapItem(run.best, slot, item)
			g[slot].enchant = 0
			_, wearable := run.pair(g)
			if wearable && run.all.legal(g, bonusLimit{}) && !seen[item.Key()] {
				t.Fatalf("%s: missing measured alternative %+v", slot, item.Key())
			}
		}
	}
}
