package search

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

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
	if err := os.WriteFile(filepath.Join(dir, "resumed-from.json"), []byte(`{"workflow_run":"legacy"}`), 0600); err != nil {
		t.Fatal(err)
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
	if first.Completed != 117 || first.Planned != 557 || first.Budget != 1600 || first.Cohort != gearDigest(cohort) || first.Parents[0].Ordinal != 1 {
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
	other.round(1600, 0, 557)
	other.round(1600, 118, 557)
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
	continued.winner()
	stamp := continued.Winner
	persist(continued)
	final := restore()
	if final.Winner != stamp || stamp == "" {
		t.Fatal("lost first winner")
	}
	run(final, -1, nil)
	final.winner()
	if final.Winner != stamp || final.Current.Phase != "first_winner_selected" {
		t.Fatal("redelivered winner changed its timestamp")
	}
}
