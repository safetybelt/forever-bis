package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
)

func TestAssemblyRejectsUnmeasuredMetadata(t *testing.T) {
	for _, field := range []string{"wall_seconds", "runner_seconds", "targets", "cache_hits"} {
		t.Run(field, func(t *testing.T) {
			target := map[string]any{"wall_seconds": 0, "runner_seconds": 0, "sims_run": 0, "iterations": 0, "cache_hits": 0, "stages": map[string]any{}}
			meta := map[string]any{"run_id": "published", "timestamp": "2026-12-13T00:00:00Z", "commit": strings.Repeat("a", 40), "status": "complete", "wall_seconds": 0, "runner_seconds": 0, "targets": map[string]any{"build": target}}
			delete(meta, field)
			delete(target, field)
			file := filepath.Join(t.TempDir(), "meta.json")
			data, err := json.Marshal(meta)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, data, 0644); err != nil {
				t.Fatal(err)
			}
			err = assembleRun(nil, nil, adapter.Presets{}, file, t.TempDir(), "", nil)
			if err == nil || !strings.Contains(err.Error(), field) {
				t.Fatalf("missing %s: %v", field, err)
			}
		})
	}
}
