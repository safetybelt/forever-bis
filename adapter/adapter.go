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
	if request == nil {
		return &RaidSimResult{Error: &proto.ErrorOutcome{Message: "missing raid sim request"}}
	}
	req := pb.CloneOf(request)
	req.SimOptions = seededOptions(scenario, req.SimOptions)
	if req.SimOptions.GetPrecision() != nil {
		return core.RunRaidSimConcurrent(req)
	}
	return core.RunRaidSim(req)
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
	return core.StatWeights(req)
}

var bulkRequestID atomic.Uint64

func BulkSim(scenario string, request *BulkSimRequest) *BulkSimResult {
	if request.GetBaseRequest() == nil {
		return &BulkSimResult{Error: &proto.ErrorOutcome{Message: "missing bulk base request"}}
	}
	req := pb.CloneOf(request)
	req.BaseRequest.SimOptions = seededOptions(scenario, req.BaseRequest.SimOptions)
	// The upstream cancellation registry requires a unique ID for in-flight calls,
	// including simultaneous rankings of the same scenario.
	id := fmt.Sprintf("forever-bis-%d", bulkRequestID.Add(1))
	progress := make(chan *proto.ProgressMetrics, 1)
	bulk.BulkSimAsync(req, progress, id)
	for update := range progress {
		if result := update.GetFinalBulkSimResult(); result != nil {
			return result
		}
	}
	return &BulkSimResult{Error: &proto.ErrorOutcome{Message: "bulk sim ended without a result"}}
}

// OptimizeReforge is a deterministic solver; its protobuf has no RNG options.
func OptimizeReforge(request *ReforgeRequest) *ReforgeResult {
	if request == nil {
		return &ReforgeResult{Error: &proto.ErrorOutcome{Message: "missing reforge request"}}
	}
	return reforge.OptimizeAsync(request, simsignals.CreateSignals())
}
