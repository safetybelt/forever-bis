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

func TestSuccessiveHalvingReturnsSimErrors(t *testing.T) {
	want := errors.New("sim failed")
	cfg := config.Ranking{InitialIterations: 20, MaxIterations: 200, TargetErrorPct: 0.1, Finalists: 1}
	results, err := halve(syntheticGear(1), DPS, Constraints{}, cfg, func(*adapter.EquipmentSpec, int32, float64) (adapter.RankMetrics, error) {
		return adapter.RankMetrics{}, want
	})
	if !errors.Is(err, want) || len(results) != 0 {
		t.Fatalf("got %v, %v, want the sim error and no results", results, err)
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
