package rank

import (
	"errors"
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

func TestSuccessiveHalvingFindsConstrainedOptimum(t *testing.T) {
	candidates := syntheticGear(12)
	minTPS, maxTMI := 90.0, 50.0
	cfg := config.Ranking{InitialIterations: 20, MaxIterations: 200, TargetErrorPct: 0.1, Finalists: 2}
	constraints := Constraints{
		MinTPS: &minTPS, MaxTMI: &maxTMI,
		Eligible: func(gear *adapter.EquipmentSpec) (bool, error) { return gear != candidates[11], nil },
	}
	for _, tc := range []struct {
		name   string
		metric Metric
		want   []int
	}{
		{"maximize DPS", DPS, []int{8, 7}},
		{"maximize TPS", TPS, []int{6, 8}},
		{"minimize TMI", TMI, []int{7, 8}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := map[int32]int{}
			results, err := halve(candidates, tc.metric, constraints, cfg, func(gear *adapter.EquipmentSpec, budget int32, precision float64) (adapter.RankMetrics, error) {
				calls[budget]++
				if (budget == cfg.MaxIterations) != (precision == cfg.TargetErrorPct) {
					t.Fatalf("unexpected precision %g at %d iterations", precision, budget)
				}
				i := slices.Index(candidates, gear)
				tps, tmi := 100.0+float64(i), 40.0
				switch i {
				case 6:
					tps = 200
				case 7:
					tmi = 10
				case 8:
					tmi = 20
				case 9:
					tps, tmi = 80, 5 // Fails the threat floor.
				case 10:
					tps, tmi = 300, 60 // Fails the survivability ceiling.
				case 11:
					t.Fatal("a hard-excluded candidate reached the simulator")
				}
				return adapter.RankMetrics{
					DPS: sample(float64(i), budget), TPS: sample(tps, budget), TMI: sample(tmi, budget),
					ChanceOfDeath: 1 - float64(i)/12,
				}, nil
			})
			if err != nil || !slices.Equal(indices(results), tc.want) {
				t.Fatalf("got %v, %v, want %v", results, err, tc.want)
			}
			if len(calls) != 4 || calls[20] != 11 || calls[40] != 5 || calls[80] != 3 || calls[200] != 2 {
				t.Fatalf("unexpected stage sizes by iteration budget: %v", calls)
			}
		})
	}
}

func TestSuccessiveHalvingReportsFinalObjectivePrecision(t *testing.T) {
	gear := syntheticGear(3)
	cfg := config.Ranking{InitialIterations: 20, MaxIterations: 200, TargetErrorPct: 0.1, Finalists: 2}
	rows, err := halve(gear, TMI, Constraints{}, cfg, func(item *adapter.EquipmentSpec, budget int32, target float64) (adapter.RankMetrics, error) {
		i := slices.Index(gear, item)
		metrics := adapter.RankMetrics{DPS: sample(100, budget), TMI: sample(float64(i+1)*1000, budget)}
		if target > 0 {
			// Both finals reach the cap. The first misses the target and the second meets it exactly.
			metrics.TMI.Error95 = 2
		}
		return metrics, nil
	})
	if err != nil || !slices.Equal(indices(rows), []int{0, 1}) {
		t.Fatalf("got finalists %v, %v, want [0 1]", indices(rows), err)
	}
	if rows[0].MetPrecision || !rows[1].MetPrecision {
		t.Fatalf("MetPrecision = [%t %t], want [false true]", rows[0].MetPrecision, rows[1].MetPrecision)
	}
}

func TestSuccessiveHalvingRechecksConstraintsAtFinalPrecision(t *testing.T) {
	candidates := syntheticGear(4)
	minTPS := 100.0
	cfg := config.Ranking{InitialIterations: 20, MaxIterations: 200, TargetErrorPct: 0.1, Finalists: 2}
	results, err := halve(candidates, DPS, Constraints{MinTPS: &minTPS}, cfg, func(gear *adapter.EquipmentSpec, budget int32, precision float64) (adapter.RankMetrics, error) {
		i := slices.Index(candidates, gear)
		metrics := adapter.RankMetrics{DPS: sample(10-float64(i), budget), TPS: sample(99, budget)}
		metrics.TPS.Error95 = 2 // The low-precision estimates overlap the floor.
		if precision > 0 && i == 1 {
			metrics.TPS = sample(minTPS, budget)
		}
		return metrics, nil
	})
	if err != nil || !slices.Equal(indices(results), []int{1}) || results[0].Metrics.TPS.Mean != minTPS {
		t.Fatalf("got %v, %v, want only candidate 1 at the floor", results, err)
	}
}

func TestSuccessiveHalvingKeepsTMIIntervalsThatReachTheCeiling(t *testing.T) {
	candidates := syntheticGear(3)
	ceiling := 100.0
	cfg := config.Ranking{InitialIterations: 20, MaxIterations: 40, TargetErrorPct: 0.1, Finalists: 1}
	results, err := halve(candidates, DPS, Constraints{MaxTMI: &ceiling}, cfg, func(gear *adapter.EquipmentSpec, budget int32, precision float64) (adapter.RankMetrics, error) {
		i := slices.Index(candidates, gear)
		dps := []float64{20, 10, 30}[i]
		tmi := []float64{102, 90, 103}[i]
		if precision > 0 {
			if i != 0 {
				t.Fatalf("candidate %d reached final precision, want only candidate 0", i)
			}
			tmi = ceiling
		}
		return adapter.RankMetrics{
			DPS: sample(dps, budget),
			TMI: adapter.Estimate{Mean: tmi, Error95: 2, Samples: budget},
		}, nil
	})
	if err != nil || !slices.Equal(indices(results), []int{0}) {
		t.Fatalf("got finalists %v, %v, want [0]", indices(results), err)
	}
}

func TestSuccessiveHalvingBreaksTiesByIndexAndCapsFinalists(t *testing.T) {
	// The single early round leaves three candidates for two finalist spots.
	cfg := config.Ranking{InitialIterations: 20, MaxIterations: 40, TargetErrorPct: 0.1, Finalists: 2}
	results, err := halve(syntheticGear(6), DPS, Constraints{}, cfg, func(_ *adapter.EquipmentSpec, budget int32, _ float64) (adapter.RankMetrics, error) {
		return adapter.RankMetrics{DPS: sample(100, budget)}, nil
	})
	if err != nil || !slices.Equal(indices(results), []int{0, 1}) {
		t.Fatalf("got finalists %v, %v, want [0 1]", indices(results), err)
	}
}

func TestSuccessiveHalvingRejectsMissingMetrics(t *testing.T) {
	minTPS, maxTMI := 90.0, 100.0
	cfg := config.Ranking{InitialIterations: 20, MaxIterations: 40, TargetErrorPct: 0.1, Finalists: 1}
	for _, tc := range []struct {
		name        string
		metric      Metric
		constraints Constraints
		metrics     adapter.RankMetrics
	}{
		{"missing objective", TMI, Constraints{}, adapter.RankMetrics{DPS: sample(100, 40)}},
		{"missing constrained TPS", DPS, Constraints{MinTPS: &minTPS}, adapter.RankMetrics{DPS: sample(100, 40)}},
		{"missing constrained TMI", DPS, Constraints{MaxTMI: &maxTMI}, adapter.RankMetrics{DPS: sample(100, 40)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			results, err := halve(syntheticGear(1), tc.metric, tc.constraints, cfg, func(*adapter.EquipmentSpec, int32, float64) (adapter.RankMetrics, error) {
				return tc.metrics, nil
			})
			if err == nil || err.Error() != "candidate 0: missing metric for objective or constraints" || len(results) != 0 {
				t.Fatalf("got finalists %v, %v, want a missing-metric error and no results", indices(results), err)
			}
		})
	}
}

func TestSuccessiveHalvingReturnsSimErrors(t *testing.T) {
	want := errors.New("sim failed")
	cfg := config.Ranking{InitialIterations: 20, MaxIterations: 200, TargetErrorPct: 0.1, Finalists: 1}
	results, err := halve(syntheticGear(1), DPS, Constraints{}, cfg, func(*adapter.EquipmentSpec, int32, float64) (adapter.RankMetrics, error) {
		return adapter.RankMetrics{}, want
	})
	if !errors.Is(err, want) || len(results) != 0 {
		t.Fatalf("got %v, %v, want the sim error and no results", results, err)
	}
	if errors.Is(err, ErrNoFeasibleCandidates) {
		t.Fatalf("simulator failure reported as infeasible: %v", err)
	}
}

func TestSuccessiveHalvingBackfillsAtFinalPrecision(t *testing.T) {
	limit := 100.0
	for _, tc := range []struct {
		name        string
		metric      Metric
		constraints Constraints
		finalists   int32
		want        []int
	}{
		{"TPS floor", DPS, Constraints{MinTPS: &limit}, 1, []int{2}},
		{"TMI ceiling", TPS, Constraints{MaxTMI: &limit}, 1, []int{2}},
		{"two replacements", DPS, Constraints{MinTPS: &limit}, 2, []int{3, 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gear := syntheticGear(4)
			cfg := config.Ranking{InitialIterations: 20, MaxIterations: 200, TargetErrorPct: 0.1, Finalists: tc.finalists}
			rows, err := halve(gear, tc.metric, tc.constraints, cfg, func(item *adapter.EquipmentSpec, budget int32, precision float64) (adapter.RankMetrics, error) {
				i := slices.Index(gear, item)
				score := float64(10 - i)
				if i == 3 && precision > 0 {
					score = 20 // Re-sort replacements by their final measurements.
				}
				tps, tmi := 150.0, 90.0
				if i < 2 {
					tps, tmi = 99, 101
				}
				if tc.metric == TPS {
					tps = score
				}
				return adapter.RankMetrics{
					DPS: sample(score, budget),
					TPS: adapter.Estimate{Mean: tps, Error95: 2, Samples: budget},
					TMI: adapter.Estimate{Mean: tmi, Error95: 2, Samples: budget},
				}, nil
			})
			if err != nil || !slices.Equal(indices(rows), tc.want) {
				t.Fatalf("got %v, %v, want %v", indices(rows), err, tc.want)
			}
		})
	}
}

func TestSuccessiveHalvingBackfillsFromLatestThenEarlierReserve(t *testing.T) {
	candidates := syntheticGear(8)
	floor := 100.0
	cfg := config.Ranking{InitialIterations: 20, MaxIterations: 80, TargetErrorPct: 0.1, Finalists: 3}
	// The early rounds cut 8 to 4 to 3. Two finalists miss the TPS floor,
	// so the ranker needs candidate 3 from the later round and 4 from the first.
	var finalCalls []int
	results, err := halve(candidates, DPS, Constraints{MinTPS: &floor}, cfg, func(gear *adapter.EquipmentSpec, budget int32, precision float64) (adapter.RankMetrics, error) {
		i := slices.Index(candidates, gear)
		dps, tps := float64(10-i), floor
		if precision > 0 {
			finalCalls = append(finalCalls, i)
			switch i {
			case 1, 2:
				tps--
			case 3, 4:
				dps = float64(30 - i)
			}
		}
		return adapter.RankMetrics{DPS: sample(dps, budget), TPS: sample(tps, budget)}, nil
	})
	if err != nil || !slices.Equal(indices(results), []int{3, 4, 0}) {
		t.Fatalf("got finalists %v, %v, want [3 4 0] sorted by final DPS", indices(results), err)
	}
	if !slices.Equal(finalCalls, []int{0, 1, 2, 3, 4}) {
		t.Fatalf("final sims ran in order %v, want [0 1 2 3 4]", finalCalls)
	}
}

func TestSuccessiveHalvingErrorsWhenNoFinalistPasses(t *testing.T) {
	minTPS := 100.0
	cfg := config.Ranking{InitialIterations: 20, MaxIterations: 200, TargetErrorPct: 0.1, Finalists: 1}
	rows, err := halve(syntheticGear(4), TPS, Constraints{MinTPS: &minTPS}, cfg, func(_ *adapter.EquipmentSpec, budget int32, _ float64) (adapter.RankMetrics, error) {
		return adapter.RankMetrics{TPS: adapter.Estimate{Mean: 99, Error95: 2, Samples: budget}}, nil
	})
	if !errors.Is(err, ErrNoFeasibleCandidates) || len(rows) != 0 {
		t.Fatalf("all candidates missed the floor: got %v, %v", rows, err)
	}
}

func syntheticGear(n int) []*adapter.EquipmentSpec {
	gear := make([]*adapter.EquipmentSpec, n)
	for i := range gear {
		gear[i] = &adapter.EquipmentSpec{Items: []*adapter.ItemSpec{{Id: int32(i + 1)}}}
	}
	return gear
}

func sample(mean float64, n int32) adapter.Estimate {
	return adapter.Estimate{Mean: mean, Samples: n}
}

func indices(results []Result) []int {
	var indices []int
	for _, result := range results {
		indices = append(indices, result.Index)
	}
	return indices
}

func TestTMIFinalPrecision(t *testing.T) {
	cfg := config.Ranking{InitialIterations: 20, MaxIterations: 100, Finalists: 1, TargetErrorPct: .2, TMITargetErrorPct: .25}
	for _, target := range []float64{.25, .37} {
		cfg.TMITargetErrorPct = target
		rows, err := halve([]*adapter.EquipmentSpec{{}}, TMI, Constraints{}, cfg, func(_ *adapter.EquipmentSpec, _ int32, precision float64) (adapter.RankMetrics, error) {
			if precision != target {
				t.Fatalf("TMI precision %g, want %g", precision, target)
			}
			return adapter.RankMetrics{TMI: adapter.Estimate{Mean: 100, Error95: .24, Samples: 100}}, nil
		})
		if err != nil || len(rows) != 1 || !rows[0].MetPrecision {
			t.Fatalf("TMI final: %v, %v", rows, err)
		}
	}
}
