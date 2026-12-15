//go:build nightly

package search

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/prune"
	pb "google.golang.org/protobuf/proto"
)

// The fixture is the winning build snapshot and first five published rows per
// slot from #136. Preserve item suffixes and each weapon row's partner.
func TestRelevanceFilter(t *testing.T) {
	var manifest struct {
		RunID   string `json:"run_id"`
		Pin     string
		Targets map[string]struct {
			targetSnapshot
			Alternatives map[string][]Alternative
		}
	}
	data, err := os.ReadFile("testdata/relevance-49516683886.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	up, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	if manifest.RunID != "49516683886" || manifest.Pin != up.Commit {
		t.Fatalf("unexpected reference %s at %s for pin %s", manifest.RunID, manifest.Pin, up.Commit)
	}
	c, err := config.Load(os.DirFS("../config"), up)
	if err != nil {
		t.Fatal(err)
	}
	pools, err := pool.Build(c, up, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range c.Scenarios {
		if s.Role != config.DPS {
			continue
		}
		t.Run(s.Spec, func(t *testing.T) {
			snap, ok := manifest.Targets[s.Spec]
			bi := slices.IndexFunc(s.Builds, func(b config.TalentBuild) bool { return b.ID == snap.Build })
			if !ok || bi < 0 || snap.Gear == nil {
				t.Fatal("missing reference build")
			}
			current := pb.CloneOf(s.Builds[bi].Settings)
			current.Player.Equipment = snap.Gear
			current.Player.Race = snap.Race
			all := indexPool(pools[s.Spec])
			start := fromProto(snap.Gear)
			pair, ok := all.professions(start, professions{current.Player.Profession1, current.Player.Profession2})
			if !ok {
				t.Fatal("invalid reference professions")
			}
			current = withGear(current, start, pair)
			e := engine{all: &all, cfg: c.Ranking, id: s.Spec + "/" + snap.Build, sims: liveSimulations{}}
			kept, _, err := prune.Select(s.Spec, current, all.Pool, all.PossibleSetItems(), snap.Weights, prune.DPS, c.Pruning, e.effectScreen)
			if err != nil {
				t.Fatal(err)
			}
			skipped := 0
			check := func(i Item, bis bool, gap, margin float64) {
				var sl adapter.ItemSlot
				for sl = 0; sl <= adapter.Ranged && sl.String() != i.Slot; sl++ {
				}
				if sl > adapter.Ranged {
					t.Fatalf("unknown slot %q", i.Slot)
				}
				key := pool.ItemKey{ID: i.ID, SuffixID: i.SuffixID}
				if all.items[sl][key] == nil {
					skipped++
					return
				}
				if !slices.ContainsFunc(kept.BySlot[adapter.ItemSlot(sl)], func(it *pool.Item) bool { return it.Key() == key }) {
					t.Errorf("dropped %s %s (%d suffix %d), BiS=%t, reference change %.4f%% ± %.4f%%", i.Slot, all.items[sl][key].DisplayName, i.ID, i.SuffixID, bis, gap, margin)
				}
			}
			for sl, p := range start {
				if p.ID != 0 {
					check(Item{Slot: adapter.ItemSlot(sl).String(), ID: p.ID, SuffixID: p.SuffixID}, true, 0, 0)
				}
			}
			for _, rows := range snap.Alternatives {
				for _, r := range rows {
					check(r.Item, false, r.Change.DPSPct, r.Change.ErrorPct)
					if r.PairedWith != nil {
						check(*r.PairedWith, false, r.Change.DPSPct, r.Change.ErrorPct)
					}
				}
			}
			t.Logf("reference rows skipped because the item left the pool: %d", skipped)
		})
	}
}
