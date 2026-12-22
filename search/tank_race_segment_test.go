package search

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
)

func TestTankRaceSegmentReplaysCompletedCalls(t *testing.T) {
	cfg, s, _, _ := tankFixture(t)
	tree, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("SIM_CACHE", t.TempDir())
	run := func(expired bool, iterations ...int32) {
		t.Helper()
		deadline := time.Now().Add(time.Minute)
		if expired {
			deadline = time.Now().Add(-time.Minute)
		}
		t.Setenv("SEGMENT_DEADLINE", deadline.Format(time.RFC3339Nano))
		err := WithTankRaceSegment(cfg, tree, s, dir, "tank-threat-races", func() error {
			adapter.SimulationStage("race comparison")
			for _, n := range iterations {
				b := s.Builds[0]
				result := adapter.RaidSim(s.Spec+"/"+b.ID, adapter.SoloRaidRequest(b.Settings, n))
				if result.GetIterationsDone() != n {
					t.Fatalf("race request: %v", result.GetError())
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = os.Stat(filepath.Join(dir, "incomplete"))
		if expired && err != nil || !expired && !os.IsNotExist(err) {
			t.Fatalf("expired %v, marker error %v", expired, err)
		}
	}
	run(false, 1)
	run(true, 1, 2)
	run(false, 1, 2)
	data, err := os.ReadFile(filepath.Join(dir, "calls.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var hits, misses int
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var event struct {
			Stage string
			Hit   *bool
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		if event.Stage == "race comparison" && event.Hit != nil {
			if *event.Hit {
				hits++
			} else {
				misses++
			}
		}
	}
	if hits != 2 || misses != 2 {
		t.Fatalf("race calls had %d hits and %d misses", hits, misses)
	}
}
