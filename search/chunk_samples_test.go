package search

import (
	"reflect"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"google.golang.org/protobuf/encoding/protojson"
)

// Run an actual chunked alternatives ranking through both adapter paths. Feed
// each ranking to ordinary refine and report with cheap final measurements.
func TestChunkSamplesPublish(t *testing.T) {
	var candidates []loadout
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{}}
	for _, id := range []int32{11729, 11735, 12427, 12587, 12640, 22267} {
		item := &pool.Item{Gear: &adapter.GearItem{Id: id}, Sources: []adapter.ItemSource{{Category: adapter.SourceRaid}}}
		full.BySlot[0] = append(full.BySlot[0], item)
		var g loadout
		g[0].ID = id
		candidates = append(candidates, g)
	}
	run := func(stage string) (BuildSearch, []contender, int64) {
		t.Helper()
		e := fixtureEngine(t, full, nil)
		if err := protojson.Unmarshal([]byte(`{"player":{"class":"ClassMage","race":"RaceGnome","mage":{"options":{"classOptions":{}}},"rotation":{"type":"TypeAPL","priorityList":[{"action":{"castSpell":{"spellId":{"spellId":10181}}}}]}},"encounter":{"duration":5,"targets":[{"level":63}]}}`), e.base); err != nil {
			t.Fatal(err)
		}
		e.cfg = config.Ranking{InitialIterations: 2, MaxIterations: 1000, Finalists: 2, TargetErrorPct: 10}
		e.id = "chunk-publish"
		e.sims = liveSimulations{}
		var executed int64
		session := adapter.SimulationSession{Identity: &adapter.SimIdentity{Fingerprint: "fixture"}, Directory: t.TempDir(), RunID: "fixture", Stage: stage, BulkPerIteration: time.Nanosecond, MaxCall: 4140 * time.Nanosecond, Observe: func(ev adapter.CallEvent) { executed += ev.Iterations }}
		stop, err := session.Install()
		if err != nil {
			t.Fatal(err)
		}
		finalists, err := e.rankWith(candidates, 2)
		stop()
		if err != nil || len(finalists) != 2 {
			t.Fatalf("finalists %v: %v", finalists, err)
		}
		// The other finalist wins on confirmation, and the first remains a published row.
		precise := func(g loadout) float64 {
			if g == finalists[1].gear {
				return 105
			}
			if g == finalists[0].gear {
				return 103
			}
			if g[0].ID == 0 {
				return 10
			}
			return 95
		}
		sims := &differentialSim{precise: precise}
		sims.score = precise
		e.sims = sims
		best, swaps, err := e.refine(finalists)
		if err != nil || best != finalists[1].gear {
			t.Fatalf("promotion %v: %v", best, err)
		}
		report, err := e.report("fixture", best, finalists, swaps, true)
		if err != nil || len(report.Alternatives[adapter.ItemSlot(0).String()]) == 0 {
			t.Fatalf("missing published rows: %v", err)
		}
		return report, finalists, executed
	}
	native, oldRows, oldCost := run("control")
	reused, newRows, newCost := run("alternatives")
	if !reflect.DeepEqual(oldRows, newRows) || !reflect.DeepEqual(native, reused) || newCost >= oldCost {
		t.Fatalf("chunked publication differs or no saving: %d -> %d iterations", oldCost, newCost)
	}
}
