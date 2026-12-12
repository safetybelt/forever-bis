//go:build nightly

package search

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

type segmentBoundary string

func startSegment(t *testing.T, c *config.Catalog, tree adapter.Presets, b config.TalentBuild, dir string, task acceptanceTask) {
	t.Helper()
	identity, err := adapter.FingerprintSim(tree, adapter.LoadItemDatabase(), b.Settings.Player.Class.String(), c.ClassDirectories)
	if err != nil {
		t.Fatal(err)
	}
	if expected := os.Getenv("SIM_FINGERPRINT"); expected != "" && expected != identity.Fingerprint {
		t.Fatalf("restored fingerprint %q, loaded %q", expected, identity.Fingerprint)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	journal, err := os.OpenFile(filepath.Join(dir, "calls.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := journal.Close(); err != nil {
			t.Error(err)
		}
	})
	deadline := time.Now().Add(time.Duration(c.Resume.SegmentMinutes) * time.Minute)
	if value := os.Getenv("SEGMENT_DEADLINE"); value != "" {
		deadline, err = time.Parse(time.RFC3339, value)
		if err != nil {
			t.Fatal(err)
		}
	}
	run := os.Getenv("GITHUB_RUN_ID")
	if run == "" {
		run = "local"
	}
	session := adapter.SimulationSession{BulkPerIteration: time.Duration(c.Resume.BulkMSPerIteration * float64(time.Millisecond)), Identity: identity, Directory: filepath.Join(dir, "simulations"), RunID: run, MaxCall: time.Duration(c.Resume.MaxCallMinutes) * time.Minute, Deadline: deadline, Stage: "calibration"}
	if cache := os.Getenv("SIM_CACHE"); cache != "" {
		session.Directory = cache
	}
	session.OnBoundary = func(kind string, estimate time.Duration) {
		panic(segmentBoundary(fmt.Sprintf("segment limit before %s (estimated %s)", kind, estimate)))
	}
	enc := json.NewEncoder(journal)
	session.Observe = func(e adapter.CallEvent) {
		if err := enc.Encode(struct {
			Target acceptanceTask `json:"target"`
			adapter.CallEvent
		}{task, e}); err != nil {
			t.Fatal(err)
		}
	}
	session.OnStage = func(stage string) {
		if err := enc.Encode(map[string]any{"target": task, "stage": stage, "at": time.Now().UnixMilli()}); err != nil {
			t.Fatal(err)
		}
	}
	session.OnStage(session.Stage)
	t.Cleanup(func() { session.OnStage("") })
	closeSession, err := session.Install()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeSession)
	if err := session.Calibrate(task.Spec+"/"+task.Build, b.Settings); err != nil {
		t.Fatal(err)
	}
}
