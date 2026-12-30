// Package adapter provides the project's boundary to the pinned Forever simulator.
package adapter

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"sync/atomic"

	"github.com/wowsims/forever/assets/database"
	"github.com/wowsims/forever/sim"
	"github.com/wowsims/forever/sim/core"
	"github.com/wowsims/forever/sim/core/bulk"
	"github.com/wowsims/forever/sim/core/proto"
	reforge "github.com/wowsims/forever/sim/core/reforge_optimizer"
	"github.com/wowsims/forever/sim/core/simsignals"
	pb "google.golang.org/protobuf/proto"
)

// These aliases let callers decode scenario inputs and consume results without
// depending on an upstream import path.
type (
	RaidSimRequest     = proto.RaidSimRequest
	RaidSimResult      = proto.RaidSimResult
	StatWeightsRequest = proto.StatWeightsRequest
	StatWeightsResult  = proto.StatWeightsResult
	BulkSimRequest     = proto.BulkSimRequest
	BulkSimResult      = proto.BulkSimResult
	ReforgeRequest     = proto.ReforgeOptimizeRequest
	ReforgeResult      = proto.ReforgeOptimizeResult
	ItemDatabase       = proto.UIDatabase
)

func init() { sim.RegisterAll() }

// LoadItemDatabase returns a fresh copy of the pinned item and enchant data.
func LoadItemDatabase() *ItemDatabase { return database.Load() }

// Zero tells upstream to use a clock seed. Keep scenario seeds positive and nonzero.
func seededOptions(scenario string, options *proto.SimOptions) *proto.SimOptions {
	if options == nil {
		options = &proto.SimOptions{}
	}
	digest := sha256.Sum256([]byte(scenario))
	seed := int64(binary.BigEndian.Uint64(digest[:8]) >> 1)
	options.RandomSeed = max(1, seed)
	return options
}

func RaidSim(scenario string, request *RaidSimRequest) *RaidSimResult {
	return raidSim(scenario, request, nil)
}
func raidSim(scenario string, request *RaidSimRequest, origin *SampleOrigin) *RaidSimResult {
	if request == nil {
		return &RaidSimResult{Error: &proto.ErrorOutcome{Message: "missing raid sim request"}}
	}
	req := pb.CloneOf(request)
	req.SimOptions = seededOptions(scenario, req.SimOptions)
	answer, err := cachedCallWithOrigin("raid", req, &RaidSimResult{}, int64(req.SimOptions.Iterations), func(req *RaidSimRequest) *RaidSimResult {
		if s := currentSession.Load(); s != nil && s.RunRaid != nil {
			return s.RunRaid(req)
		}
		if req.SimOptions.GetPrecision() != nil {
			return core.RunRaidSimConcurrent(req)
		}
		return core.RunRaidSim(req)
	}, func(r *RaidSimResult) int64 { return int64(r.IterationsDone) }, origin)
	if err != nil {
		return &RaidSimResult{Error: &proto.ErrorOutcome{Message: err.Error()}}
	}
	return answer
}

func StatWeights(scenario string, request *StatWeightsRequest) *StatWeightsResult {
	if request == nil {
		return &StatWeightsResult{Error: &proto.ErrorOutcome{Message: "missing stat weights request"}}
	}
	req := pb.CloneOf(request)
	// Older saved settings can contain a shorter bonus stat vector. Upstream
	// indexes a non-nil vector directly when perturbing a newly added stat.
	if bonus := req.GetPlayer().GetBonusStats(); bonus != nil && len(bonus.Stats) > 0 && len(bonus.Stats) < len(proto.Stat_name) {
		bonus.Stats = append(bonus.Stats, make([]float64, len(proto.Stat_name)-len(bonus.Stats))...)
	}
	req.SimOptions = seededOptions(scenario, req.SimOptions)
	n := int64(req.SimOptions.Iterations)
	planned := n * int64(len(req.StatsToWeigh)+len(req.PseudoStatsToWeigh)+4)
	var iterations int64
	answer, err := cachedCall("weights", req, &StatWeightsResult{}, planned, func(req *StatWeightsRequest) *StatWeightsResult {
		if currentSession.Load() == nil {
			return core.StatWeights(req)
		}
		progress := make(chan *proto.ProgressMetrics, 1)
		core.StatWeightsAsync(req, progress, fmt.Sprintf("forever-bis-weights-%d", requestID.Add(1)))
		for update := range progress {
			iterations = max(iterations, int64(update.GetCompletedIterations()))
			if result := update.GetFinalWeightResult(); result != nil {
				return result
			}
		}
		return &StatWeightsResult{Error: &proto.ErrorOutcome{Message: "stat weights ended without a result"}}
	}, func(*StatWeightsResult) int64 { return iterations })
	if err != nil {
		return &StatWeightsResult{Error: &proto.ErrorOutcome{Message: err.Error()}}
	}
	return answer
}

var requestID atomic.Uint64

func BulkSim(scenario string, request *BulkSimRequest) *BulkSimResult {
	return cachedBulkSim(scenario, request, nativeBulk)
}

type bulkRunner func(*BulkSimRequest) (*BulkSimResult, int64)

func cachedBulkSim(scenario string, request *BulkSimRequest, run bulkRunner) *BulkSimResult {
	if request.GetBaseRequest() == nil {
		return &BulkSimResult{Error: &proto.ErrorOutcome{Message: "missing bulk base request"}}
	}
	req := pb.CloneOf(request)
	req.BaseRequest.SimOptions = seededOptions(scenario, req.BaseRequest.SimOptions)
	var iterations int64
	answer, err := cachedCall("bulk", req, &BulkSimResult{}, plannedBulkIterations(len(req.Candidates), int(req.TopResults), bulkFinalIterations(req.BaseRequest.GetSimOptions().GetPrecision().GetTargetErrorPct())), func(req *BulkSimRequest) *BulkSimResult {
		var result *BulkSimResult
		result, iterations = run(req)
		return result
	}, func(*BulkSimResult) int64 { return iterations })
	if err != nil {
		return &BulkSimResult{Error: &proto.ErrorOutcome{Message: err.Error()}}
	}
	return answer
}

func nativeBulk(req *BulkSimRequest) (*BulkSimResult, int64) {
	var iterations int64
	// The upstream cancellation registry requires a unique ID for in-flight calls,
	// including simultaneous rankings of the same scenario.
	id := fmt.Sprintf("forever-bis-%d", requestID.Add(1))
	progress := make(chan *proto.ProgressMetrics, 1)
	bulk.BulkSimAsync(req, progress, id)
	for update := range progress {
		if update.FinalBulkSimResult == nil {
			iterations = int64(update.CompletedIterations)
		}
		if result := update.GetFinalBulkSimResult(); result != nil {
			return result, iterations
		}
	}
	return &BulkSimResult{Error: &proto.ErrorOutcome{Message: "bulk sim ended without a result"}}, iterations
}

// OptimizeReforge is a deterministic solver; its protobuf has no RNG options.
func OptimizeReforge(request *ReforgeRequest) *ReforgeResult {
	if request == nil {
		return &ReforgeResult{Error: &proto.ErrorOutcome{Message: "missing reforge request"}}
	}
	result, err := cachedCall("optimize", request, &ReforgeResult{}, 0, func(req *ReforgeRequest) *ReforgeResult {
		return reforge.OptimizeAsync(req, simsignals.CreateSignals())
	}, func(*ReforgeResult) int64 { return 0 })
	if err != nil {
		return &ReforgeResult{Error: &proto.ErrorOutcome{Message: err.Error()}}
	}
	return result
}

func computeStats(req *proto.ComputeStatsRequest) *proto.ComputeStatsResult {
	// Environment construction normalizes the supplied raid. The caller may reuse
	// it for a stat perturbation, including when the baseline is a cache hit.
	result, err := cachedCall("stats", req, &proto.ComputeStatsResult{}, 0, func(input *proto.ComputeStatsRequest) *proto.ComputeStatsResult {
		return core.ComputeStats(pb.CloneOf(input))
	}, func(*proto.ComputeStatsResult) int64 { return 0 })
	if err != nil {
		return &proto.ComputeStatsResult{ErrorResult: err.Error()}
	}
	return result
}
