//go:build nightly

package search

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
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
			if reason := all.longCooldownReason(start); reason != "" {
				t.Logf("relevance comparison skipped: %s", reason)
				return
			}
			pair, ok := all.professions(start, professions{current.Player.Profession1, current.Player.Profession2})
			if !ok {
				t.Fatal("invalid reference professions")
			}
			e := engine{base: current, all: &all, cfg: c.Ranking, weights: snap.Weights, id: s.Spec + "/" + snap.Build, sims: liveSimulations{}}
			current = withGear(current, start, pair)
			sets := all.PossibleSetItems()
			old := prune.Exhaustive(s.Spec, all.Pool, sets, snap.Weights, prune.DPS, c.Pruning)
			e.selected, _, err = prune.Select(s.Spec, current, all.Pool, sets, snap.Weights, prune.DPS, c.Pruning, e.effectScreen)
			if err != nil {
				t.Fatal(err)
			}
			auditReference(t, &e, start, old, snap.Alternatives)
		})
	}
}

func auditReference(t *testing.T, e *engine, start loadout, old pool.Pool, alternatives map[string][]Alternative) {
	t.Helper()
	skipped, common, replacements, missingBiS := 0, 0, 0, 0
	filtered, previous := indexPool(e.selected), indexPool(old)
	for n, equipped := range start {
		slot := adapter.ItemSlot(n)
		rows := alternatives[slot.String()]
		used := map[pool.ItemKey]bool{equipped.ItemKey: true}
		var missing []Alternative
		check := func(row Alternative, bis bool) {
			parts := []Item{row.Item}
			if row.PairedWith != nil {
				parts = append(parts, *row.PairedWith)
			}
			inOld, inFiltered := true, true
			description := ""
			for i, part := range parts {
				sl := slot
				if i == 1 {
					sl = otherHand(slot)
				}
				if part.Slot != sl.String() {
					t.Fatalf("invalid reference slot %s for %s", part.Slot, sl)
				}
				key := pool.ItemKey{ID: part.ID, SuffixID: part.SuffixID}
				item := e.all.items[sl][key]
				if item == nil {
					skipped++
					swap := start
					swap[sl] = piece{ItemKey: key}
					if reason := e.all.longCooldownReason(swap); reason != "" {
						t.Logf("reference swap skipped: %s", reason)
					} else {
						t.Logf("unavailable %s %+v", sl, key)
					}
					return
				}
				description += fmt.Sprintf(" %s (%d/%d)", item.DisplayName, key.ID, key.SuffixID)
				inOld = inOld && previous.items[sl][key] != nil
				inFiltered = inFiltered && filtered.items[sl][key] != nil
			}
			if inFiltered {
				used[pool.ItemKey{ID: row.Item.ID, SuffixID: row.Item.SuffixID}] = true
			} else if !inOld {
				common++
				t.Logf("both drop %s%s BiS=%t gap %.4f%% ±%.4f%%", slot, description, bis, row.Change.DPSPct, row.Change.ErrorPct)
			} else if bis {
				missingBiS++
				floor := start
				floor[slot] = piece{}
				base := referenceMetrics(t, e, start)
				empty := referenceMetrics(t, e, floor)
				gain := pairedGain(base.iterations, empty.iterations)
				t.Errorf("filtered BiS loss %s%s: %.4f vs empty %.4f DPS, paired gain %.4f ±%.4f DPS", slot, description, base.DPS.Mean, empty.DPS.Mean, gain.Mean, gain.Error95)
			} else {
				missing = append(missing, row)
			}
		}
		if equipped.ID != 0 {
			check(Alternative{Item: Item{Slot: slot.String(), ID: equipped.ID, SuffixID: equipped.SuffixID}}, true)
		}
		for _, row := range rows {
			check(row, false)
		}
		if len(missing) == 0 {
			continue
		}
		choices := replacementGaps(t, e, start, slot, used)
		for i, row := range missing {
			name := e.all.items[slot][pool.ItemKey{ID: row.Item.ID, SuffixID: row.Item.SuffixID}].DisplayName
			if i >= len(choices) {
				t.Logf("dropped %s %s (%d/%d) %.4f%% ±%.4f%%: no remaining legal replacement", slot, name, row.Item.ID, row.Item.SuffixID, row.Change.DPSPct, row.Change.ErrorPct)
				continue
			}
			r := choices[i]
			replacements++
			t.Logf("replacement %s %s (%d/%d) %.4f%% ±%.4f%% -> %s %.4f%% ±%.4f%%; within combined margin=%t", slot, name, row.Item.ID, row.Item.SuffixID, row.Change.DPSPct, row.Change.ErrorPct, r.name, r.gap.DPSPct, r.gap.ErrorPct, math.Abs(row.Change.DPSPct-r.gap.DPSPct) <= math.Hypot(row.Change.ErrorPct, r.gap.ErrorPct))
		}
	}
	t.Logf("reference summary: filtered BiS losses=%d, replacements=%d, both drop=%d, unavailable=%d", missingBiS, replacements, common, skipped)
}

func referenceMetrics(t *testing.T, e *engine, gear loadout) Metrics {
	t.Helper()
	m, err := e.objectiveMetrics(gear)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

type replacement struct {
	name string
	gap  Change
}

// Compare every eligible swap on the reference winner's seed stream. Each
// item/suffix gets one row, with its best compatible enchant and partner.
func replacementGaps(t *testing.T, e *engine, start loadout, slot adapter.ItemSlot, used map[pool.ItemKey]bool) []replacement {
	t.Helper()
	base := referenceMetrics(t, e, start)
	var choices []replacement
	for _, item := range e.selected.BySlot[slot] {
		if used[item.Key()] {
			continue
		}
		bases := []loadout{start}
		if (slot == adapter.MainHand && !adapter.IsTwoHanded(item.Gear) || slot == adapter.OffHand) && (e.twoHand(start) || start[otherHand(slot)].ID == 0) {
			bases = nil
			other := otherHand(slot)
			for _, partner := range e.selected.BySlot[other] {
				if !adapter.IsTwoHanded(partner.Gear) {
					bases = append(bases, e.all.swapItem(start, other, partner))
				}
			}
			if len(bases) == 0 {
				bases = []loadout{start}
			}
		}
		best := replacement{gap: Change{DPSPct: math.Inf(-1)}}
		for _, g := range bases {
			variants, _, err := e.alternativeVariants(g, slot, item, e.all.enchants[slot][item.Key().ID])
			if err != nil {
				t.Fatal(err)
			}
			for _, swap := range variants {
				gap := difference(referenceMetrics(t, e, swap), base)
				if gap.DPSPct > best.gap.DPSPct {
					best = replacement{fmt.Sprintf("%s (%d/%d)", item.DisplayName, item.Key().ID, item.Key().SuffixID), gap}
					if slot == adapter.MainHand || slot == adapter.OffHand {
						if p := e.all.items[otherHand(slot)][swap[otherHand(slot)].ItemKey]; p != nil {
							best.name += " + " + p.DisplayName
						}
					}
				}
			}
		}
		if !math.IsInf(best.gap.DPSPct, -1) {
			choices = append(choices, best)
		}
	}
	slices.SortStableFunc(choices, func(a, b replacement) int { return cmp.Compare(b.gap.DPSPct, a.gap.DPSPct) })
	return choices
}
