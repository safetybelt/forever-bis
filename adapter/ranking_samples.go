package adapter

import (
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/wowsims/forever/sim/core"
	"github.com/wowsims/forever/sim/core/bulk"
	"github.com/wowsims/forever/sim/core/proto"
	pb "google.golang.org/protobuf/proto"
)

// One instance belongs to one synchronous chunkedRanking invocation. A lane's
// ordinal is local to a chunk, so key by complete equipment and block offset.
type sampleKey struct {
	gear  string
	round int32
}
type blockScorer func(*RaidSimRequest, *EquipmentSpec, int32) ([]float64, *proto.ErrorOutcome)
type rankingSamples struct {
	blocks map[sampleKey][]float64
	score  blockScorer
}

func newRankingSamples(score blockScorer) *rankingSamples {
	return &rankingSamples{blocks: make(map[sampleKey][]float64), score: score}
}
func (c *rankingSamples) release() { c.blocks = nil }

func simulateRankingBlock(base *RaidSimRequest, gear *EquipmentSpec, round int32) ([]float64, *proto.ErrorOutcome) {
	req := pb.CloneOf(base)
	player := req.Raid.Parties[0].Players[0]
	player.Equipment = pb.CloneOf(gear)
	if con := player.GetConsumables(); con != nil {
		con.MhImbueId = fitStone(gear, MainHand, con.MhImbueId)
		con.OhImbueId = fitStone(gear, OffHand, con.OhImbueId)
	}
	opt := req.SimOptions
	opt.Iterations = bulk.BulkRankingBlockIterations
	opt.RandomSeed += int64(round) * bulk.BulkRankingBlockIterations
	opt.Precision = nil
	opt.Debug, opt.DebugFirstIteration, opt.SaveAllValues = false, false, true
	result := core.RunRaidSim(req)
	return result.GetRaidMetrics().GetDps().GetAllValues(), result.GetError()
}

func (c *rankingSamples) run(req *BulkSimRequest) (*BulkSimResult, int64) {
	return c.runWithDecider(req, bulk.BulkRankingDecide)
}

func (c *rankingSamples) runWithDecider(req *BulkSimRequest, decide func(*proto.BulkRankingDecideRequest) *proto.BulkRankingDecideResult) (*BulkSimResult, int64) {
	id := fmt.Sprintf("forever-bis-ranking-%d", requestID.Add(1))
	workers := core.SimWorkers(req.BaseRequest.SimOptions)
	opened := bulk.BulkRankingOpen(&proto.BulkRankingOpenRequest{Session: id, Request: req, Workers: int32(workers)})
	if opened.Error != nil {
		return &BulkSimResult{Error: opened.Error}, 0
	}
	defer bulk.BulkRankingClose(&proto.BulkRankingCloseRequest{Session: id})
	gear := []*EquipmentSpec{bulk.GetBulkSimBaselineGear(req)}
	for _, candidate := range req.Candidates {
		if candidate.GetGear() != nil {
			gear = append(gear, candidate.Gear)
		}
	}
	keys := make([]string, len(gear))
	live := make([]int32, len(gear))
	for lane, g := range gear {
		data, err := deterministic.Marshal(g)
		if err != nil {
			return &BulkSimResult{Error: &proto.ErrorOutcome{Message: err.Error()}}, 0
		}
		keys[lane] = string(data)
		live[lane] = int32(lane)
	}
	var executed atomic.Int64
	for round := int32(0); ; round++ {
		blocks := make([]*proto.BulkRankingBlock, len(live))
		// Read the cache concurrently, then commit misses after the workers join.
		jobs := make(chan int)
		var wg sync.WaitGroup
		for range min(workers, len(live)) {
			wg.Go(func() {
				for i := range jobs {
					lane := live[i]
					values := c.blocks[sampleKey{keys[lane], round}]
					block := &proto.BulkRankingBlock{Lane: lane, Values: values}
					if values == nil {
						block.Values, block.Error = c.score(req.BaseRequest, gear[lane], round)
						executed.Add(int64(len(block.Values)))
					}
					blocks[i] = block
				}
			})
		}
		for i := range live {
			jobs <- i
		}
		close(jobs)
		wg.Wait()
		decision := decide(&proto.BulkRankingDecideRequest{Session: id, Round: round, Blocks: blocks})
		if decision.Error != nil {
			return &BulkSimResult{Error: decision.Error}, executed.Load()
		}
		// Cap retained sample payload at 64 MiB. Beyond the cap, a miss simply
		// executes the ordinary block again, with the same seeds.
		const maxBlocks = (64 << 20) / (8 * bulk.BulkRankingBlockIterations)
		for _, block := range blocks {
			if len(c.blocks) >= maxBlocks {
				break
			}
			k := sampleKey{keys[block.Lane], round}
			if _, exists := c.blocks[k]; !exists {
				values := make([]float64, len(block.Values))
				copy(values, block.Values)
				c.blocks[k] = values
			}
		}
		if decision.End {
			return decision.Result, executed.Load()
		}
		live = slices.DeleteFunc(live, func(lane int32) bool { return slices.Contains(decision.Leave, lane) })
	}
}
