package search

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"google.golang.org/protobuf/encoding/protojson"
)

func precisionRaidResult(t *testing.T, values []float64) *adapter.RaidSimResult {
	t.Helper()
	est, _, _, _ := precisionErrors(values)
	raw, err := json.Marshal(map[string]any{"iterationsDone": len(values), "raidMetrics": map[string]any{
		"parties": []any{map[string]any{"players": []any{map[string]any{}}}},
		"dps":     map[string]any{"avg": est.Mean, "stdev": est.Error95 * math.Sqrt(float64(len(values)-1)) / 1.96, "allValues": values, "aggregatorData": map[string]any{"n": len(values)}}}})
	if err != nil {
		t.Fatal(err)
	}
	result := new(adapter.RaidSimResult)
	if err := protojson.Unmarshal(raw, result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestArmsPrecisionRunnerLoss(t *testing.T) {
	h := absentWeaponBuilds(t)[1]
	f := h.Entries[0]
	original := h.Snapshot.AuditSamples[f.CandidateRequest]
	values := slices.Clone(original.Values)
	for range 100 {
		values = append(values, original.DPS.Mean)
	}
	extension := precisionRaidResult(t, values)
	comparator := precisionRaidResult(t, []float64{920, 920})
	client, err := filepath.Abs("testdata/singleton-receipts.mjs")
	if err != nil {
		t.Fatal(err)
	}
	logical := h.Snapshot.AuditRun
	for _, mode := range []string{"receipt lost", "fresh cache write", "pre-existing cache", "unknown cost"} {
		t.Run(mode, func(t *testing.T) {
			artifacts, cache := t.TempDir(), t.TempDir()
			for k, v := range map[string]string{"PRECISION_RECEIPTS": client, "FIXTURE_ARTIFACTS": artifacts, "TASK": `{"kind":"audit","spec":"dps_warrior"}`, "GITHUB_REF_NAME": "main", "GITHUB_RUN_ATTEMPT": "1", "GITHUB_REPOSITORY_ID": "7", "GITHUB_RETENTION_DAYS": "90", "LOGICAL": logical} {
				t.Setenv(k, v)
			}
			dispatches := 0
			var producer adapter.CallEvent
			run := func(runID string, interrupt bool) []auditEntry {
				t.Helper()
				t.Setenv("GITHUB_RUN_ID", runID)
				session := adapter.SimulationSession{Directory: cache, LogicalRun: logical, UpstreamPin: f.Pin, RunID: runID, Identity: &adapter.SimIdentity{}, MaxCall: time.Hour}
				session.RunRaid = func(req *adapter.RaidSimRequest) *adapter.RaidSimResult {
					if req.SimOptions.GetPrecision().GetTargetErrorPct() == h.Ranking.TargetErrorPct {
						return comparator
					}
					dispatches++
					if mode == "receipt lost" && interrupt {
						panic(segmentBoundary("runner died during execution"))
					}
					return extension
				}
				closeSession, err := session.Install()
				if err != nil {
					t.Fatal(err)
				}
				defer closeSession()
				if interrupt && mode == "pre-existing cache" {
					base := new(adapter.Settings)
					if err := protojson.Unmarshal(h.Settings, base); err != nil {
						t.Fatal(err)
					}
					base.Player.Race = h.Snapshot.Race
					all := indexPool(h.Pool)
					e := engine{base: base, all: &all}
					gear := exactSetup(fromProto(h.Snapshot.Gear), adapter.OffHand, *f.Item, f.Partner)
					pair, ok := e.pair(gear)
					if !ok {
						t.Fatal("invalid fixture gear")
					}
					target := h.Ranking.TargetErrorPct * math.Sqrt(2999.0/3000)
					id := h.Spec + "/" + h.Snapshot.Build
					req := adapter.FinalRequest(id, withGear(base, gear, pair), adapter.RankDPS, h.Ranking.MaxIterations, target, true)
					if adapter.RaidSim(id, req).GetIterationsDone() != 3100 {
						t.Fatal("failed to populate pre-existing exact result")
					}
				}
				if interrupt {
					session.Observe = func(event adapter.CallEvent) {
						producer = event
						if event.Iterations != 3100 && !event.Hit {
							t.Fatal("unexpected dispatch", event)
						}
						panic(segmentBoundary("runner died after cache write or read"))
					}
				}
				return auditSavedPlacesAt(t, h, liveSimulations{}, t.TempDir())
			}
			func() {
				defer func() {
					if _, ok := recover().(segmentBoundary); !ok {
						t.Fatal("fresh run did not reach follow-up")
					}
				}()
				run(logical, true)
			}()
			if dispatches != 1 {
				t.Fatal("fresh execution count", dispatches)
			}
			files, err := filepath.Glob(filepath.Join(artifacts, "*-reserve"))
			if err != nil || len(files) != 1 {
				t.Fatal("missing reservation", files, err)
			}
			if mode == "receipt lost" {
				if err := os.RemoveAll(files[0]); err != nil {
					t.Fatal(err)
				}
				if entries, err := os.ReadDir(cache); err != nil || len(entries) != 0 {
					t.Fatal("unexpected exact result", entries, err)
				}
			}
			if mode == "unknown cost" {
				// A reservation from the previous format lacks a bound producer ID.
				records, err := filepath.Glob(filepath.Join(files[0], "*.json"))
				if err != nil || len(records) != 1 {
					t.Fatal(records, err)
				}
				var checkpoint precisionCheckpoint
				if err := readTarget(files[0], filepath.Base(records[0]), &checkpoint); err != nil {
					t.Fatal(err)
				}
				checkpoint.ReservedExecution = ""
				if err := checkpoint.write(records[0], false); err != nil {
					t.Fatal(err)
				}
			}
			var request string
			for range 2 {
				rows := run("99999999999", false)
				if len(rows) != 1 || len(rows[0].Groups) != 4 || dispatches != 1 {
					t.Fatal("replacement dispatch", len(rows), dispatches)
				}
				a := rows[0].Precision
				if a == nil || request != "" && a.Request != request {
					t.Fatal("changed attempt", a)
				}
				request = a.Request
				for group, d := range rows[0].Groups {
					if mode == "receipt lost" {
						if d.Status != "outstanding" || !strings.Contains(d.Reason, "history unknown") {
							t.Fatal(group, d)
						}
					} else if d.Status != "resolved" || d.Comparator != "published_pairing" {
						t.Fatal(group, d)
					}
				}
				if mode == "receipt lost" {
					if !rows[0].Unresolved || a.Work != nil || a.Additional != 0 {
						t.Fatal(a)
					}
					continue
				}
				if !a.Restored || a.Additional != 100 || a.Status != "accepted" {
					t.Fatal(a)
				}
				switch mode {
				case "fresh cache write":
					if a.Work == nil || a.Work.Hit || a.Work.ExecutionID != producer.ExecutionID || a.Work.Key != producer.Key || a.Work.Iterations != 3100 || a.Work.Seconds <= 0 {
						t.Fatal("lost execution provenance", a, producer)
					}
				case "pre-existing cache":
					if a.Work == nil || !a.Work.Hit || a.Work.Iterations != 0 || a.Work.Seconds != 0 || a.Work.ExecutionID != producer.ExecutionID {
						t.Fatal("charged earlier execution", a)
					}
				case "unknown cost":
					if a.Work != nil {
						t.Fatal("unverified cost", a)
					}
				}
			}
		})
	}
}
