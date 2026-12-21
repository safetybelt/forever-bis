package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/results"
	"github.com/safetybelt/forever-bis/search"
)

// The build-composition fixtures exercise target validation without running simulations.
func buildsOnly(*search.Result) error { return nil }

func TestComposeThreatInput(t *testing.T) {
	up, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	configDir := t.TempDir()
	if err := os.CopyFS(configDir, os.DirFS("../../config")); err != nil {
		t.Fatal(err)
	}
	scenario := func() config.Scenario {
		t.Helper()
		catalog, err := config.Load(os.DirFS(configDir), up)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range catalog.Scenarios {
			if s.Spec == "protection_warrior" {
				return s
			}
		}
		t.Fatal("missing warrior")
		return config.Scenario{}
	}
	s := scenario()
	var list search.Result
	data, err := os.ReadFile("../../site/fixtures/with-tanks/specs/protection_warrior/tank-survival.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	first, winner := list.Builds[0], list.Builds[1]
	first.Best.Metrics.TMI.Mean = 26
	winner.Best.Metrics.TMI.Mean = 20
	floor := search.ThreatFloor{TPSMin: *winner.Best.Constraints.TPSMin, TPSRule: config.AggroRule(winner.Best.Constraints.TPSRule)}
	expected := search.SurvivalSimulator{UpstreamCommit: up.Commit, Fingerprint: "fixture-warrior"}
	producer := expected
	write := func(b search.BuildResult) {
		t.Helper()
		b.Best.Constraints.SetupSHA256 = "" // Top-level evidence emitted by a build target.
		dir := filepath.Join(root, s.Spec+"-"+b.ID+"-"+search.TankSurvivalTarget)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(search.SurvivalBuildResult{Simulator: producer, BuildSearch: search.BuildSearch{Build: b.ID, Race: list.Race, Best: b.Best}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "result.json"), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(winner)
	reject := func() {
		t.Helper()
		out := filepath.Join(t.TempDir(), "out")
		if err := composeTankSurvival(s, root, out, floor, expected, buildsOnly); !errors.Is(err, search.ErrSurvivalDependency) {
			t.Fatalf("dependency error = %v", err)
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Fatalf("output after failure: %v", err)
		}
	}
	reject()
	write(first)
	for _, stale := range []search.SurvivalSimulator{{}, {UpstreamCommit: "previous-pin", Fingerprint: expected.Fingerprint}, {UpstreamCommit: expected.UpstreamCommit, Fingerprint: "previous-fingerprint"}} {
		producer = stale
		write(winner)
		reject()
	}
	producer = expected
	write(winner)
	compose := func(want search.BuildResult, margin, max float64, ties []string) {
		t.Helper()
		out := t.TempDir()
		if err := composeTankSurvival(s, root, out, floor, expected, buildsOnly); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(out, "specs", s.Spec, "tank-threat-input.json"))
		if err != nil {
			t.Fatal(err)
		}
		var got search.ThreatInput
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if got.Winner.Simulator != expected || got.Winner.Build != want.ID || got.Winner.Race != list.Race || !reflect.DeepEqual(got.Winner.Best, want.Best) || !slices.Equal(got.TiedBuilds, ties) {
			t.Fatalf("wrong winner or ties: %s %v", got.Winner.Build, got.TiedBuilds)
		}
		if margin == 15 {
			for _, replacement := range []string{"", `"tmi_max": null,`, `"tmi_max": 230,`} {
				corrupted := strings.Replace(string(data), `"tmi_max": 23,`, replacement, 1)
				var loaded search.ThreatInput
				if err := json.Unmarshal([]byte(corrupted), &loaded); !errors.Is(err, search.ErrSurvivalDependency) {
					t.Fatalf("replacement %q: %v", replacement, err)
				}
			}
		}
		for _, b := range s.Builds {
			for _, r := range s.EligibleRaces {
				c, err := got.CeilingFor(s.Spec, b.ID, r.String())
				if err != nil || c.TMIMax != max || c.TMIMarginPct != margin {
					t.Fatalf("%s/%s ceiling %+v, %v", b.ID, r, c, err)
				}
			}
		}
	}
	compose(winner, 15, 23, nil)
	path := filepath.Join(configDir, "settings.json")
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), "\"tmi_margin_pct\": 15", "\"tmi_margin_pct\": 25", 1)), 0644); err != nil {
		t.Fatal(err)
	}
	s = scenario()
	compose(winner, 25, 25, nil)
	first.Best.Metrics.TMI.Mean = 20.5
	write(first)
	compose(winner, 25, 25, []string{first.ID})
	first.Best.Metrics.TMI.Mean = 20
	write(first)
	compose(first, 25, 25, []string{winner.ID})
	floor.TPSMin++
	reject()
	floor.TPSMin--
	first.Best.WowsimsLink = winner.Best.WowsimsLink
	write(first)
	reject()
	write(winner)
	first.Best.WowsimsLink = list.Builds[0].Best.WowsimsLink
	first.Best.Metrics.TMI = nil
	write(first)
	reject()
}

func TestComposeTankThreat(t *testing.T) {
	up, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := config.Load(os.DirFS("../../config"), up)
	if err != nil {
		t.Fatal(err)
	}
	s := catalog.Scenarios[slices.IndexFunc(catalog.Scenarios, func(s config.Scenario) bool { return s.Spec == "protection_warrior" })]
	sim := search.SurvivalSimulator{UpstreamCommit: up.Commit, Fingerprint: "fixture-warrior"}
	root := t.TempDir()
	write := func(path string, v any) {
		t.Helper()
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	load := func(path string, v any) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, v); err != nil {
			t.Fatal(err)
		}
	}
	fixture := "../../site/fixtures/with-tanks"
	var survival, threat search.Result
	load(filepath.Join(fixture, "specs", s.Spec, "tank-survival.json"), &survival)
	load(filepath.Join(fixture, "specs", s.Spec, "tank-threat.json"), &threat)
	artifactPath := func(build, kind string) string { return filepath.Join(root, s.Spec+"-"+build+"-"+kind, "result.json") }
	for _, b := range survival.Builds {
		b.Best.Constraints.SetupSHA256 = ""
		write(artifactPath(b.ID, search.TankSurvivalTarget), search.TankBuildResult{BuildSearch: search.BuildSearch{Build: b.ID, Race: survival.Race, Best: b.Best}, Simulator: sim})
	}
	c := survival.Best.Constraints
	if err := composeTankSurvival(s, root, root, search.ThreatFloor{TPSMin: *c.TPSMin, TPSRule: config.AggroRule(c.TPSRule)}, sim, buildsOnly); err != nil {
		t.Fatal(err)
	}
	var reports []search.TankBuildResult
	for i, b := range threat.Builds {
		best := b.Best
		best.Constraints.SetupSHA256 = ""
		best.Metrics.TMI.Mean = float64(39 + i)
		best.Metrics.TPS.Mean = float64(195 + 5*i)
		tie := best
		tie.Gear = slices.Clone(best.Gear)
		tie.Gear[0].ID++
		settings, err := adapter.ReadSimLink(s.UpstreamDirectory, best.WowsimsLink)
		if err != nil {
			t.Fatal(err)
		}
		settings.Player.Equipment.Items[0].Id = tie.Gear[0].ID
		tie.WowsimsLink, err = adapter.SimLink(s.UpstreamDirectory, settings)
		if err != nil {
			t.Fatal(err)
		}
		tie.Metrics.TPS.Mean -= .1
		evidence := *best.Constraints
		evidence.SetupSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(tie.WowsimsLink)))
		tie.Constraints = &evidence
		reports = append(reports, search.TankBuildResult{Simulator: sim, BuildSearch: search.BuildSearch{Build: b.ID, Race: threat.Race, Best: best, Ties: []search.Set{tie}}})
	}
	first, second := &reports[0], &reports[1]
	save := func(report search.TankBuildResult) {
		write(artifactPath(report.Build, search.TankThreatTarget), report)
	}
	reject := func() {
		t.Helper()
		out := filepath.Join(t.TempDir(), "out")
		if err := composeTankThreat(s, root, root, out, sim, buildsOnly); err == nil {
			t.Fatal("accepted invalid input")
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Fatalf("unexpected output: %v", err)
		}
	}
	save(*first)
	reject()
	for _, mutate := range []func(*search.TankBuildResult){
		func(r *search.TankBuildResult) { r.Simulator.Fingerprint = "stale" },
		func(r *search.TankBuildResult) { r.Simulator.UpstreamCommit = "stale" },
		func(r *search.TankBuildResult) { r.Build = first.Build },
		func(r *search.TankBuildResult) { r.Best.WowsimsLink = first.Best.WowsimsLink },
		func(r *search.TankBuildResult) {
			v := 47.
			r.Best.Constraints.TMIMax = &v
			r.Ties[0].Constraints.TMIMax = &v
		},
		func(r *search.TankBuildResult) { r.Ties[0].Constraints.CritImmune = false },
		func(r *search.TankBuildResult) { r.Ties[0].Metrics.TMI.Mean = 47 },
		func(r *search.TankBuildResult) { r.Ties[0].Metrics.TPS.Mean = 150 },
	} {
		var bad search.TankBuildResult
		save(*second)
		path := artifactPath(second.Build, search.TankThreatTarget)
		load(path, &bad)
		mutate(&bad)
		write(path, bad)
		reject()
	}
	save(*second)
	path := artifactPath(second.Build, search.TankThreatTarget)
	var raw map[string]any
	load(path, &raw)
	for _, set := range []any{raw["best"], raw["ties"].([]any)[0]} {
		metrics := set.(map[string]any)["metrics"].(map[string]any)
		for _, key := range []string{"mana_left", "mana_left_samples", "seconds_oom", "met_precision", "chance_of_death", "tmi", "tps", "dps"} {
			original := metrics[key]
			delete(metrics, key)
			write(path, raw)
			reject()
			metrics[key] = nil
			write(path, raw)
			reject()
			metrics[key] = original
		}
	}
	save(*second)
	check := func(winner int, tied bool) {
		t.Helper()
		out := t.TempDir()
		if err := composeTankThreat(s, root, root, out, sim, buildsOnly); err != nil {
			t.Fatal(err)
		}
		var metadata results.Metadata
		load(filepath.Join(fixture, "run.json"), &metadata)
		published := t.TempDir()
		bounds, err := config.LoadTierBoundaries(os.DirFS("../../config"))
		if err != nil {
			t.Fatal(err)
		}
		if err := results.Assemble(results.Assembly{Catalog: catalog, Metadata: metadata, Inputs: []string{out}, Output: published, Boundaries: bounds}); err != nil {
			t.Fatal(err)
		}
		var got search.Result
		load(filepath.Join(published, "specs", s.Spec, "tank-threat.json"), &got)
		want := reports[winner]
		if got.Build != want.Build || !reflect.DeepEqual(got.Best, want.Best) || !reflect.DeepEqual(got.Ties, want.Ties) || len(got.Builds) != len(reports) {
			t.Fatal("published winner or ties differ from target")
		}
		for i, row := range got.Builds {
			expected := reports[i].Best
			evidence := *expected.Constraints
			evidence.SetupSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(expected.WowsimsLink)))
			expected.Constraints = &evidence
			if want.Best.Metrics.DPS.Mean == 0 && row.Change.DPSPct != 0 {
				t.Fatalf("%s DPS change with zero baseline: %g", row.ID, row.Change.DPSPct)
			}
			if row.Change.ErrorPct != 100*math.Hypot(expected.Metrics.TPS.Error95, want.Best.Metrics.TPS.Error95)/want.Best.Metrics.TPS.Mean || row.ID != reports[i].Build || !reflect.DeepEqual(row.Best, expected) || row.Change.Tie != (i == winner || tied) {
				t.Fatalf("wrong build evidence or TPS tie on %s", row.ID)
			}
			if i != winner && (row.BuildComparison == nil || !reflect.DeepEqual(row.Ties, reports[i].Ties)) {
				t.Fatalf("wrong ties on %s", row.ID)
			}
		}
	}
	check(1, false)
	second.Best.Metrics.DPS.Mean = 0
	second.Best.Metrics.MetPrecision = false
	save(*second)
	check(1, false)
	first.Best.Metrics.TPS.Mean = 199.5
	first.Ties[0].Metrics.TPS.Mean = 199.4
	save(*first)
	check(1, true)
	first.Best.Metrics.TPS.Mean = 200
	first.Ties[0].Metrics.TPS.Mean = 199.9
	save(*first)
	check(0, true)
}

func TestFrozenRunTime(t *testing.T) {
	for _, invalid := range []string{"", "yesterday"} {
		if _, err := frozenRunTime(invalid); err == nil {
			t.Fatalf("accepted run time %q", invalid)
		}
	}
	when, err := frozenRunTime("2026-12-21T10:00:00-05:00")
	if err != nil || when.UTC().Format(time.RFC3339) != "2026-12-21T15:00:00Z" {
		t.Fatalf("run time %v: %v", when, err)
	}
}
