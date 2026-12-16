package prune

import (
	"errors"
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestRunReweighsAtWinnerAndSearchesOnlyWhenPoolChanges(t *testing.T) {
	head := slot(t, "Head")
	preset := settings(t, `{"player":{"equipment":{"items":[{"id":1}]}}}`)
	winner := settings(t, `{"player":{"profession1":"Tailoring","equipment":{"items":[{"id":1,"randomSuffix":12,"enchant":7}]}}}`)
	final := settings(t, `{"player":{"equipment":{"items":[{"id":1,"randomSuffix":11}]}}}`)
	a, b := candidate(t, 1, 9, "{}"), candidate(t, 1, 2, "{}")
	a.SuffixID, b.SuffixID = 11, 12
	a.Stats.Stats = []float64{9, 0}
	b.Stats.Stats = []float64{0, 9}
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{head: {a, b}}}
	scenario := config.Scenario{Spec: "fixture", Role: config.DPS}
	build := config.TalentBuild{ID: "build", Settings: preset}
	cfg := config.Pruning{WeaponsPerGroup: 24, EffectItemsPerSlot: 8, EffectItemsPerRingOrTrinketSlot: 16, EffectConfirmIterations: 10, EffectScreenErrorPct: 0.5, ItemsPerSlot: 1, ItemsPerRingOrTrinketSlot: 1, SuffixesPerItem: 1, StatWeightIterations: 30}
	for _, tc := range []struct {
		name     string
		changed  bool
		searches int
		want     *adapter.Settings
	}{
		{"same candidates", false, 1, winner},
		{"only suffix changed", true, 2, final},
	} {
		t.Run(tc.name, func(t *testing.T) {
			measured, searched := 0, 0
			measure := func(id string, current *adapter.Settings, iterations int32, stats []adapter.GearStats) (adapter.MetricWeights, error) {
				measured++
				if id != scenario.Spec || iterations != cfg.StatWeightIterations || len(stats) != 2 {
					t.Fatalf("measurement inputs = %s, %d, %v", id, iterations, stats)
				}
				if measured == 2 && current != winner {
					t.Fatal("second measurement must use the entire winning setup")
				}
				if measured == 2 && tc.changed {
					return adapter.MetricWeights{DPS: adapter.GearWeights{Stats: []float64{0, 1}}}, nil
				}
				return adapter.MetricWeights{DPS: adapter.GearWeights{Stats: []float64{1, 0}}}, nil
			}
			search := func(current *adapter.Settings, candidates pool.Pool) (*adapter.Settings, error) {
				searched++
				switch searched {
				case 1:
					if current == preset || !slices.Equal(keys(candidates.BySlot[head]), []pool.ItemKey{a.Key()}) {
						t.Fatalf("first round = %v", keys(candidates.BySlot[head]))
					}
					return winner, nil
				case 2:
					if current != winner || !slices.Equal(keys(candidates.BySlot[head]), []pool.ItemKey{b.Key()}) {
						t.Fatalf("second round = %v", keys(candidates.BySlot[head]))
					}
					return final, nil
				default:
					return nil, errors.New("more than two searches")
				}
			}
			got, err := run(scenario, build, full, cfg, DPS, search, measure, Screens{})
			if err != nil || got != tc.want || measured != 2 || searched != tc.searches {
				t.Fatalf("run = %v, %v, %d measurements, %d searches", got, err, measured, searched)
			}
		})
	}
}

func settings(t *testing.T, input string) *adapter.Settings {
	t.Helper()
	result := new(adapter.Settings)
	if err := protojson.Unmarshal([]byte(input), result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestEffectScreenRunsAtWinnerEvenWithUnchangedWeights(t *testing.T) {
	head := slot(t, "Head")
	one, two := candidate(t, 30001, 10, "{}"), candidate(t, 30002, 0, "{}")
	two.UnsimulatedEffect = true
	p := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{head: {one, two}}}
	base := settings(t, `{"player":{"equipment":{"items":[{"id":30001}]}}}`)
	winner := settings(t, `{"player":{"equipment":{"items":[{"id":30002}]}}}`)
	cfg := config.Pruning{ItemsPerSlot: 1, ItemsPerRingOrTrinketSlot: 1, SuffixesPerItem: 1, WeaponsPerGroup: 1, EffectItemsPerSlot: 1, EffectItemsPerRingOrTrinketSlot: 1, StatWeightIterations: 2, EffectConfirmIterations: 10, EffectScreenErrorPct: .5}
	s := config.Scenario{Spec: "mage", Role: config.DPS, Policy: &config.SearchPolicy{}}
	calls := 0
	screen := func(current *adapter.Settings, _ pool.Pool, _ adapter.GearWeights, _ Metric, _ adapter.ItemSlot, items []*pool.Item, _ config.Pruning) ([]ScreenResult, error) {
		calls++
		if calls == 2 && current != winner {
			t.Fatal("effect screen did not use winning gear")
		}
		return []ScreenResult{{Key: items[0].Key(), Value: adapter.Estimate{Mean: float64(calls - 1)}}}, nil
	}
	measure := func(string, *adapter.Settings, int32, []adapter.GearStats) (adapter.MetricWeights, error) {
		return adapter.MetricWeights{DPS: adapter.GearWeights{Stats: []float64{1}}}, nil
	}
	searches := 0
	search := func(_ *adapter.Settings, p pool.Pool, _ adapter.GearWeights) (*adapter.Settings, error) {
		searches++
		if len(p.BySlot[head]) != searches {
			t.Fatal("unexpected kept pool", p.BySlot[head])
		}
		return winner, nil
	}
	_, err := weightedRun(s, config.TalentBuild{ID: "fixture", Settings: base}, p, cfg, DPS, search, measure, Screens{Rank: screen})
	if err != nil || calls != 2 || searches != 2 {
		t.Fatalf("screens %d searches %d: %v", calls, searches, err)
	}
}
