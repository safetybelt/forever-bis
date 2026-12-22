package search_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/results"
	"github.com/safetybelt/forever-bis/search"
)

func TestWeaponCaptureBudget(t *testing.T) {
	search.WeaponCaptureFixture(t, func(t *testing.T, cfg *config.Catalog, s config.Scenario, kind string, r *search.Result) {
		t.Helper()
		if kind == "build" {
			kind = "dps"
		}
		input, out := t.TempDir(), t.TempDir()
		started := time.Now()
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		name := kind + ".json"
		if err := os.WriteFile(filepath.Join(input, name), data, 0644); err != nil {
			t.Fatal(err)
		}
		t.Logf("list serialization and write %s", time.Since(started))
		catalog := *cfg
		catalog.Scenarios = []config.Scenario{s}
		pin := r.WeaponPartners.UpstreamCommit
		meta := results.Metadata{RunID: "capture-fixture", Timestamp: time.Unix(1, 0).UTC(), Commit: pin, UpstreamCommit: pin, Status: results.Complete}
		started = time.Now()
		if err := results.Assemble(results.Assembly{Catalog: &catalog, Metadata: meta, Inputs: []string{input}, Output: out, Boundaries: []config.TierBoundary{{Tier: "S"}}}); err != nil {
			t.Fatal(err)
		}
		t.Logf("fixture assembly %s", time.Since(started))
		for _, tree := range []string{out, filepath.Join(out, "runs", meta.RunID)} {
			data, err = os.ReadFile(filepath.Join(tree, "specs", s.Spec, name))
			if err != nil {
				t.Fatal(err)
			}
			var published search.Result
			if err = json.Unmarshal(data, &published); err != nil {
				t.Fatal(err)
			}
			want, err := json.Marshal(r.WeaponPartners)
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(published.WeaponPartners)
			if err != nil || !bytes.Equal(want, got) {
				t.Fatal("published collection differs", err)
			}
		}
	})
}
