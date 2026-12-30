package search

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	pb "google.golang.org/protobuf/proto"
)

func TestArmsPrecisionContinuation(t *testing.T) {
	h := absentWeaponBuilds(t)[1]
	f := h.Entries[0]
	original := h.Snapshot.AuditSamples[f.CandidateRequest]
	for _, mode := range []string{"fresh", "cache", "replay", "insufficient", "conflict", "interrupted", "imprecise comparator"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			calls := 0
			n := len(original.Values)
			target := h.Ranking.TargetErrorPct * math.Sqrt(float64(n-1)/float64(n))
			var request string
			sim := fixedFixtureSim{load: func(id string, settings *adapter.Settings, cfg config.Ranking) (adapter.DPSMeasurement, error) {
				if cfg.TargetErrorPct == h.Ranking.TargetErrorPct {
					// Supply the published pairing at ordinary precision for all four comparisons.
					values := []float64{920, 920}
					if mode == "imprecise comparator" {
						values = []float64{100, 1700}
					}
					est, _, _, _ := precisionErrors(values)
					return adapter.DPSMeasurement{Iterations: values, Origin: original.Origin, RankMetrics: adapter.RankMetrics{DPS: est}}, nil
				}
				calls++
				if cfg.TargetErrorPct != target || cfg.MaxIterations != 40000 {
					t.Fatal(cfg)
				}
				files, err := os.ReadDir(filepath.Join(dir, "challenger-precision"))
				if err != nil || len(files) != 1 {
					t.Fatal(files, err)
				}
				var saved precisionCheckpoint
				if err := readTarget(filepath.Join(dir, "challenger-precision"), files[0].Name(), &saved); err != nil {
					t.Fatal(err)
				}
				exact := adapter.FinalRequest(id, settings, adapter.RankDPS, cfg.MaxIterations, cfg.TargetErrorPct, true)
				var recorded adapter.RaidSimRequest
				if err := pb.Unmarshal(saved.ExactRequest, &recorded); err != nil || !pb.Equal(&recorded, exact) || saved.Status != "pending" || saved.Original.Samples != 3000 || saved.Original.Request != f.CandidateRequest {
					t.Fatal("invalid dispatch record", err)
				}
				request = saved.Request
				if mode == "interrupted" {
					panic(segmentBoundary("fixture interruption after reservation"))
				}
				values := slices.Clone(original.Values)
				if mode != "replay" {
					for i := range 100 {
						v := original.DPS.Mean
						if mode == "insufficient" {
							v += float64(2*(i%2)-1) * 2 * original.DPS.Error95 * math.Sqrt(float64(n-1)) / 1.96
						}
						values = append(values, v)
					}
				}
				if mode == "conflict" {
					values[0]++
				}
				est, _, _, _ := precisionErrors(values)
				work := adapter.CallEvent{Iterations: int64(len(values)), Seconds: 1.5, Key: "fixture cache key", ExecutionID: "fixture execution"}
				if mode == "cache" {
					work.Hit = true
					work.Iterations = 0
				}
				return adapter.DPSMeasurement{Iterations: values, Origin: original.Origin, Work: work, RankMetrics: adapter.RankMetrics{DPS: est}}, nil
			}}
			if mode == "interrupted" {
				func() {
					defer func() {
						if _, ok := recover().(segmentBoundary); !ok {
							t.Fatal("missing interruption")
						}
					}()
					auditSavedPlacesAt(t, h, sim, dir)
				}()
			}
			for range 2 {
				out := auditSavedPlacesAt(t, h, sim, dir)
				if len(out) != 1 || len(out[0].Groups) != 4 || calls != 1 {
					t.Fatal("duplicate intake", len(out), calls)
				}
				a := out[0].Precision
				if a == nil || request == "" || a.Request != request || a.Original.Request == a.Request || math.Abs(a.Original.Simulator-.199997343) > 1e-9 || math.Abs(a.Original.Auditor-.200030684) > 1e-9 {
					t.Fatal(a)
				}
				accepted := mode == "fresh" || mode == "cache" || mode == "imprecise comparator"
				if (a.Status == "accepted") != accepted {
					t.Fatal(a.Status, a.Reason)
				}
				for group, d := range out[0].Groups {
					if accepted && mode != "imprecise comparator" {
						if d.Comparator != "published_pairing" || d.Status != "resolved" || d.Gain == nil {
							t.Fatal(group, d)
						}
					} else if d.Status != "outstanding" || d.Reason == "" {
						t.Fatal(group, d)
					}
				}
				wantAdded := 0
				if accepted || mode == "insufficient" {
					wantAdded = 100
				}
				wantWork := int64(3100)
				switch mode {
				case "cache", "interrupted":
					wantWork = 0
				case "replay":
					wantWork = 3000
				}
				if mode == "interrupted" {
					if a.Work != nil || a.Additional != 0 {
						t.Fatal("uncertain execution", a)
					}
					continue
				}
				if a.Additional != wantAdded || a.Work == nil || a.Work.Iterations != wantWork || mode == "cache" && a.Work.Seconds != 0 {
					t.Fatal("accounting", a)
				}
				audit := 0.0
				if a.Returned != nil {
					audit = a.Returned.Auditor
				}
				t.Logf("target %.12f%%, status %s, returned audit %.12f%%, executed %d, added %d, groups %d", a.Tighter, a.Status, audit, a.Work.Iterations, a.Additional, len(out[0].Groups))
			}
		})
	}
}

func TestPrecisionTrigger(t *testing.T) {
	sample := auditSample{Values: []float64{99, 101}, DPS: adapter.Estimate{Mean: 100, Samples: 2, Error95: 1.96}}
	_, sim, audit, _ := precisionErrors(sample.Values)
	for _, tc := range []struct {
		name   string
		target float64
		cap    int32
		want   bool
	}{
		{"simulator equality", sim, 40000, true}, {"auditor equality", audit, 40000, false}, {"both fail", math.Nextafter(sim, 0), 40000, false}, {"precise", 2 * audit, 40000, false}, {"cap", sim, 2, false}, {"nonfinite target", math.NaN(), 40000, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sample.followUpEligible(config.Ranking{TargetErrorPct: tc.target, MaxIterations: tc.cap}); got != tc.want {
				t.Fatal(got)
			}
		})
	}
	for _, values := range [][]float64{nil, {100}, {-99, -101}, {math.Inf(1), 100}, {math.NaN(), 100}} {
		sample.Values = values
		if sample.followUpEligible(config.Ranking{TargetErrorPct: sim, MaxIterations: 40000}) {
			t.Fatal(values)
		}
	}
}
