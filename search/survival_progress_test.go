package search

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

func TestSurvivalRoundProgressOnReplay(t *testing.T) {
	const build = "protection_paladin/toughness"
	dir := t.TempDir()
	restore := func() *survivalProgress {
		t.Helper()
		p, err := restoreSurvivalProgress(dir, build)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	persist := func(p *survivalProgress) {
		t.Helper()
		b, err := json.Marshal(map[string]any{"survival_progress": p})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "resumed-from.json"), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	fixture, _, _ := toughnessRounds(t)
	base := fixture.base
	cohort := make([]loadout, 557)
	for i := range cohort {
		cohort[i][0].ID = int32(i + 1)
	}
	pair := professions{base.Player.Profession1, base.Player.Profession2}
	beam := []contender{{gear: cohort[0]}}
	cfg := config.Ranking{InitialIterations: 1600, MaxIterations: 6400, TargetErrorPct: .25, Finalists: 5}
	type request struct {
		Gear      loadout
		Budget    int32
		Precision float64
	}
	boundary := errors.New("segment boundary")
	saved := map[request]adapter.RankMetrics{}
	run := func(p *survivalProgress, limit int, after func(int)) ([]request, []contender) {
		t.Helper()
		var calls []request
		if p != nil {
			p.branch("ItemSlotHead", beam, 1, "slot")
		}
		tank := tankSearch{}
		tank.immune = func(*adapter.Settings) (bool, error) { return true, nil }
		tank.measure = func(_ string, _ *adapter.Settings, g *adapter.EquipmentSpec, _ adapter.RankMetric, n int32, precision float64) (adapter.RankMetrics, error) {
			if after != nil {
				after(len(calls))
			}
			if len(calls) == limit {
				return adapter.RankMetrics{}, boundary
			}
			key := request{fromProto(g), n, precision}
			calls = append(calls, key)
			if m, ok := saved[key]; ok {
				return m, nil
			}
			m := adapter.RankMetrics{TMI: adapter.Estimate{Mean: float64(key.Gear[0].ID), Samples: n}}
			saved[key] = m
			return m, nil
		}
		e := engine{id: build, base: base, progress: p}
		rows, err := tank.screen(&e, map[professions][]loadout{pair: cohort}, []professions{pair}, cfg)
		if limit >= 0 && !errors.Is(err, boundary) || limit < 0 && err != nil {
			t.Fatalf("unexpected boundary: %v", err)
		}
		return calls, rows
	}
	p := restore()
	run(p, 117, nil)
	first := p.Furthest
	if first.Completed != 117 || first.Planned != 557 || first.Budget != 1600 || first.Active != gearDigest(slices.Values(cohort)) || first.Cohort != first.Active || first.Parents[0].Ordinal != 1 {
		t.Fatalf("wrong position: %+v", first)
	}
	persist(p)
	// A different cohort at the very same traversal ordinal and budget must
	// not release the saved frontier even when it measures more candidates.
	other := restore()
	other.branch("ItemSlotHead", beam, 1, "slot")
	reversed := slices.Clone(cohort)
	slices.Reverse(reversed)
	other.group(reversed, pair, true)
	complete := other.round(1600, 557, slices.Values(reversed))
	complete(118)
	if !reflect.DeepEqual(other.Furthest, first) {
		t.Fatal("unrelated cohort advanced saved frontier")
	}
	resumed := restore()
	run(resumed, 118, func(done int) {
		if done == 116 {
			example, err := json.Marshal(resumed)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("replay fixture: %s", example)
		}
		if done <= 117 && (resumed.Current.Completed != done || !reflect.DeepEqual(resumed.Furthest, first)) {
			t.Fatalf("replay %d: %+v", done, resumed)
		}
	})
	if resumed.Furthest.Completed != 118 || resumed.Furthest.Cohort != first.Cohort || len(saved) != 118 {
		t.Fatalf("next candidate: %+v", resumed)
	}
	persist(resumed)
	continued := restore()
	got, ranked := run(continued, -1, nil)
	want, ordinary := run(nil, -1, nil)
	if !slices.Equal(got, want) || !slices.Equal(ranked, ordinary) {
		t.Fatal("reporting changed requests or ranking")
	}
	continued.winner(time.Now())
	stamp := continued.Winner
	persist(continued)
	final := restore()
	if final.Winner != stamp || stamp == "" {
		t.Fatal("lost first winner")
	}
	run(final, -1, nil)
	final.winner(time.Now())
	if final.Winner != stamp || final.Current.Phase != "first_winner_selected" {
		t.Fatal("redelivered winner changed its timestamp")
	}
}

// Round-trip the Go snapshot through the segment reporter, packed checkpoint,
// and restore path. The transport fixture also checks the restored answer bytes.
func checkpointProgress(t *testing.T, root string, p *survivalProgress) {
	t.Helper()
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("testdata/checkpoint-progress.mjs")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("node", script)
	cmd.Dir = root
	cmd.Stdin = bytes.NewReader(data)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("checkpoint: %v\n%s", err, out)
	}
}

func TestSurvivalWinnerHistory(t *testing.T) {
	const build = "protection_paladin/toughness"
	first := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	for _, legacy := range []bool{true, false} {
		t.Run(map[bool]string{true: "legacy", false: "known"}[legacy], func(t *testing.T) {
			root := t.TempDir()
			restore := func() *survivalProgress {
				t.Helper()
				p, err := restoreSurvivalProgress(filepath.Join(root, ".build", "acceptance", "reports"), build)
				if err != nil {
					t.Fatal(err)
				}
				return p
			}
			p := restore()
			p.winner(first)
			p.winner(first.Add(time.Minute))
			want := first.Format(time.RFC3339Nano)
			if p.Winner != want {
				t.Fatalf("fresh first selection = %q", p.Winner)
			}
			p.phase("pruning", 2)
			if legacy {
				// This producer had cached answers but no progress instrumentation.
				checkpointProgress(t, root, nil)
				want = ""
			} else {
				checkpointProgress(t, root, p)
			}
			replay := first.Add(2 * time.Hour)
			for range 2 {
				p = restore()
				p.winner(replay)
				if p.Winner != want {
					t.Fatalf("replayed first selection = %q, want %q", p.Winner, want)
				}
				checkpointProgress(t, root, p)
				replay = replay.Add(time.Hour)
			}
		})
	}
}

func TestSurvivalRoundActiveCandidates(t *testing.T) {
	const build = "protection_paladin/toughness"
	root := t.TempDir()
	fixture, _, _ := toughnessRounds(t)
	base := fixture.base
	pair := professions{base.Player.Profession1, base.Player.Profession2}
	cohort := make([]loadout, 6)
	for i := range cohort {
		cohort[i][0].ID = int32(i + 1)
	}
	cfg := config.Ranking{InitialIterations: 1600, MaxIterations: 3200, TargetErrorPct: .25, Finalists: 3}
	run := func(swap, interrupt bool, want []int32) *survivalProgress {
		t.Helper()
		p, err := restoreSurvivalProgress(filepath.Join(root, ".build", "acceptance", "reports"), build)
		if err != nil {
			t.Fatal(err)
		}
		p.branch("ItemSlotHead", []contender{{gear: cohort[0]}}, 1, "slot")
		tank := tankSearch{}
		tank.immune = func(*adapter.Settings) (bool, error) { return true, nil }
		var order []int32
		boundary := errors.New("segment boundary")
		tank.measure = func(_ string, _ *adapter.Settings, g *adapter.EquipmentSpec, _ adapter.RankMetric, n int32, _ float64) (adapter.RankMetrics, error) {
			id := fromProto(g)[0].ID
			score := id
			if n == 1600 && swap && (id == 3 || id == 4) {
				score = 7 - id
			}
			if n == 3200 {
				order = append(order, id)
				if interrupt && len(order) == 3 {
					return adapter.RankMetrics{}, boundary
				}
			}
			return adapter.RankMetrics{TMI: adapter.Estimate{Mean: float64(score), Samples: n}}, nil
		}
		e := engine{id: build, base: base, progress: p}
		_, err = tank.screen(&e, map[professions][]loadout{pair: cohort}, []professions{pair}, cfg)
		if (interrupt && !errors.Is(err, boundary)) || (!interrupt && err != nil) || !slices.Equal(order, want) {
			t.Fatalf("second round order %v, err %v", order, err)
		}
		return p
	}
	abc := []int32{1, 2, 3}
	first := run(false, true, abc)
	saved := first.Furthest
	if saved.Completed != 2 || saved.Planned != 3 || saved.Budget != 3200 || saved.Active != gearDigest(slices.Values(cohort[:3])) {
		t.Fatalf("wrong saved round: %+v", saved)
	}
	checkpointProgress(t, root, first)
	other := run(true, false, []int32{1, 2, 4})
	if other.Current.Completed != 3 || other.Current.Active == saved.Active || !reflect.DeepEqual(other.Furthest, saved) {
		t.Fatalf("different survivors changed the saved round: %+v", other)
	}
	checkpointProgress(t, root, other)
	same := run(false, false, abc)
	saved.Completed = 3
	if !reflect.DeepEqual(same.Furthest, saved) {
		t.Fatalf("original survivors did not advance: %+v", same)
	}
}
