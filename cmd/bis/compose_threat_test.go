package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/search"
)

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
		if err := composeThreatInput(s, root, out, floor, expected); !errors.Is(err, search.ErrSurvivalDependency) {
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
		if err := composeThreatInput(s, root, out, floor, expected); err != nil {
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
