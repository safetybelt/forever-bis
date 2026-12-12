package prune

import (
	"fmt"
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
func Run(scenario config.Scenario, build config.TalentBuild, full pool.Pool, cfg config.Pruning, metric Metric, search Search) (*adapter.Settings, error) {
	return run(scenario, build, full, cfg, metric, search, adapter.MeasureGearWeights)
}

type measureWeights func(string, *adapter.Settings, int32, []adapter.GearStats) (adapter.MetricWeights, error)

func run(scenario config.Scenario, build config.TalentBuild, full pool.Pool, cfg config.Pruning, metric Metric, search Search, measure measureWeights) (*adapter.Settings, error) {
	if search == nil {
		return nil, fmt.Errorf("pruning requires a search")
	}
	return weightedRun(scenario, build, full, cfg, metric, func(s *adapter.Settings, p pool.Pool, _ adapter.GearWeights) (*adapter.Settings, error) {
		return search(s, p)
	}, measure)
}

type WeightedSearch func(*adapter.Settings, pool.Pool, adapter.GearWeights) (*adapter.Settings, error)

// RunWeighted shares the pruning measurement with the finalist gear optimizer.
func RunWeighted(scenario config.Scenario, build config.TalentBuild, full pool.Pool, cfg config.Pruning, metric Metric, search WeightedSearch) (*adapter.Settings, error) {
	return weightedRun(scenario, build, full, cfg, metric, search, adapter.MeasureGearWeights)
}

func weightedRun(scenario config.Scenario, build config.TalentBuild, full pool.Pool, cfg config.Pruning, metric Metric, search WeightedSearch, measure measureWeights) (*adapter.Settings, error) {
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
		next := candidates(full, sets, selected, metric, cfg)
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
		if !slices.EqualFunc(items, b.BySlot[slot], func(a, b *pool.Item) bool { return a.Key() == b.Key() }) {
			return false
		}
	}
	return len(a.BySlot) == len(b.BySlot)
}
