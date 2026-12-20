//go:build nightly

package search

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
)

// Run individual specs with -run '^TestDPSAcceptance$/^mage$'.
func TestDPSAcceptance(t *testing.T) {
	upstream, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(os.DirFS("../config"), upstream)
	if err != nil {
		t.Fatal(err)
	}
	c.Pruning.DisableRelevanceFilters = os.Getenv("RELEVANCE_FILTERS") == "false"
	if task := os.Getenv("DPS_ACCEPTANCE_TASK"); task != "" {
		var target Target
		if err := json.Unmarshal([]byte(task), &target); err != nil {
			t.Fatal(err)
		}
		dir := os.Getenv("DPS_ACCEPTANCE_DIR")
		if err := runTarget(c, upstream, target, dir, time.Unix(0, 0), os.Getenv("SEARCH_MODE") == "exhaustive", writeGap); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(dir, "incomplete")); os.IsNotExist(err) && (target.Kind == "build" || target.Kind == "race") {
			var checks []Check
			if err := readTarget(dir, "output/checks.json", &checks); err != nil {
				t.Fatal(err)
			}
			assertChecks(t, checks)
		}
		return
	}
	pools, err := pool.Build(c, upstream, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range c.Scenarios {
		if s.Role != config.DPS {
			continue
		}
		t.Run(s.Spec, func(t *testing.T) {
			r, err := DPS(s, pools[s.Spec], c.Pruning, c.Ranking)
			if err != nil {
				t.Fatal(err)
			}
			for i, b := range s.Builds {
				all := indexPool(pools[s.Spec])
				_, pair, ok := all.eligiblePreset(b)
				if !ok {
					if reason := all.longCooldownReason(fromProto(b.PresetGear)); reason != "" {
						t.Logf("%s beat the preset skipped: %s", b.ID, reason)
					}
					continue
				}
				check, err := presetCheck(s, b, pair, s.DefaultRace, r.Builds[i].Best.Metrics, c.Ranking, liveSimulations{})
				if err != nil {
					t.Fatal(err)
				}
				assertChecks(t, []Check{check})
			}
			checkSwaps(t, r.BuildSearch)
			if r.OtherRace != nil {
				assertChecks(t, r.OtherRace.checks)
			}
		})
	}
}
