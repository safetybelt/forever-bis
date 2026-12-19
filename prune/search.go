package prune

import (
	"fmt"
	"maps"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	pb "google.golang.org/protobuf/proto"
)

// Search receives the current player settings and the pruned pool. It returns
// the winning settings with the equipment, enchants and professions
// used to simulate the winner. In the second round the incumbent is its baseline.
type Search func(current *adapter.Settings, candidates pool.Pool) (*adapter.Settings, error)

// Run prunes and searches at the build's preset gear, then reweighs the full
// pool at the first winner. It searches again only if a candidate was added or
// removed. A tank runs this stage per objective, with the corresponding metric.
func Run(scenario config.Scenario, build config.TalentBuild, full pool.Pool, cfg config.Pruning, metric Metric, search Search, screens Screens) (*adapter.Settings, error) {
	return run(scenario, build, full, cfg, metric, search, adapter.MeasureGearWeights, screens)
}

type measureWeights func(string, *adapter.Settings, int32, []adapter.GearStats) (adapter.MetricWeights, error)

func run(scenario config.Scenario, build config.TalentBuild, full pool.Pool, cfg config.Pruning, metric Metric, search Search, measure measureWeights, screens Screens) (*adapter.Settings, error) {
	if search == nil {
		return nil, fmt.Errorf("pruning requires a search")
	}
	return weightedRun(scenario, build, full, cfg, metric, func(s *adapter.Settings, p pool.Pool, _ adapter.GearWeights) (*adapter.Settings, error) {
		return search(s, p)
	}, measure, screens)
}

type WeightedSearch func(*adapter.Settings, pool.Pool, adapter.GearWeights) (*adapter.Settings, error)

type Screens struct {
	Weights measureWeights
	Rank    Screen
	Record  func(Round, adapter.GearWeights)
}

// RunWeighted shares the pruning measurement with the finalist gear optimizer.
func RunWeighted(scenario config.Scenario, build config.TalentBuild, full pool.Pool, cfg config.Pruning, metric Metric, search WeightedSearch, screens Screens) (*adapter.Settings, error) {
	measure := screens.Weights
	if measure == nil {
		measure = adapter.MeasureGearWeights
	}
	return weightedRun(scenario, build, full, cfg, metric, search, measure, screens)
}

// Exhaustive selects the pre-filter pool at the supplied weights.
func Exhaustive(spec string, full pool.Pool, sets map[int32]bool, weights adapter.GearWeights, metric Metric, cfg config.Pruning) pool.Pool {
	required := maps.Clone(sets)
	for _, f := range cfg.ForceKeep {
		if f.Spec == "*" || f.Spec == spec {
			required[f.ItemID] = true
		}
	}
	return candidates(full, required, weights, metric, cfg)
}

func weightedRun(scenario config.Scenario, build config.TalentBuild, full pool.Pool, cfg config.Pruning, metric Metric, search WeightedSearch, measure measureWeights, screens Screens) (*adapter.Settings, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if search == nil || build.Settings.GetPlayer() == nil {
		return nil, fmt.Errorf("%s/%s: pruning requires a player and search", scenario.Spec, build.ID)
	}
	validMetric := scenario.Role == config.DPS && metric == DPS || scenario.Role == config.Tank && (metric == TPS || metric == TMI)
	if !validMetric {
		return nil, fmt.Errorf("%s: invalid pruning metric %q for role %q", scenario.Spec, metric, scenario.Role)
	}
	sets := full.PossibleSetItems()
	stats := gearStats(full)
	current := pb.CloneOf(build.Settings)
	var previous pool.Pool
	rounds := 2
	if scenario.Policy != nil {
		rounds += scenario.Policy.Local.PruningRetries
	}
	for round := 1; round <= rounds; round++ {
		weights, err := measure(scenario.Spec, current, cfg.StatWeightIterations, stats)
		if err != nil {
			return nil, fmt.Errorf("%s/%s pruning round %d: %w", scenario.Spec, build.ID, round, err)
		}
		selected := weights.DPS
		switch metric {
		case TPS:
			selected = weights.TPS
		case TMI:
			selected = weights.TMI
		}
		var next pool.Pool
		if scenario.Policy == nil || cfg.DisableRelevanceFilters {
			next = Exhaustive(scenario.Spec, full, sets, selected, metric, cfg)
			if screens.Record != nil {
				counts := Counts{}
				for sl, items := range full.BySlot {
					n := len(next.BySlot[sl])
					counts[sl] = map[string]StepCount{"exhaustive": {Kept: n, Dropped: len(items) - n}}
				}
				screens.Record(Round{Counts: counts}, selected)
			}
		} else {
			var report Round
			next, report, err = Select(scenario.Spec, current, full, sets, selected, metric, cfg, screens.Rank)
			if err != nil {
				return nil, err
			}
			if screens.Record != nil {
				screens.Record(report, selected)
			}
		}
		if round > 1 && sameCandidates(previous, next) {
			break
		}
		winner, err := search(current, next, selected)
		if err != nil {
			return nil, fmt.Errorf("%s/%s search round %d: %w", scenario.Spec, build.ID, round, err)
		}
		if winner.GetPlayer().GetEquipment() == nil {
			return nil, fmt.Errorf("%s/%s search round %d: winner has no equipment", scenario.Spec, build.ID, round)
		}
		previous, current = next, winner
	}
	return current, nil
}

func gearStats(full pool.Pool) []adapter.GearStats {
	seen := make(map[pool.ItemKey]bool)
	var stats []adapter.GearStats
	for _, items := range full.BySlot {
		for _, item := range items {
			key := item.Key()
			if !seen[key] {
				seen[key] = true
				stats = append(stats, item.Stats)
			}
		}
	}
	return stats
}

// WeightsAt measures the same candidate stats as pruning for a different
// player setup, such as the winning gear on another race.
func WeightsAt(id string, settings *adapter.Settings, iterations int32, full pool.Pool) (adapter.MetricWeights, error) {
	return adapter.MeasureGearWeights(id, settings, iterations, gearStats(full))
}

func sameCandidates(a, b pool.Pool) bool {
	for slot, items := range a.BySlot {
		if !maps.Equal(a.EffectPass[slot], b.EffectPass[slot]) || !slices.EqualFunc(items, b.BySlot[slot], func(a, b *pool.Item) bool { return a.Key() == b.Key() }) {
			return false
		}
	}
	return len(a.BySlot) == len(b.BySlot)
}
