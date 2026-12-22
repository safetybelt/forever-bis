package adapter

import (
	"fmt"
	"slices"
	"sync"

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

const maxSampleBlocks = (64 << 20) / (8 * bulk.BulkRankingBlockIterations)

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
	// Blocks are admitted in seed order. A full cache with no matching first
	// block has neither evidence to replay nor space to capture any.
	if len(c.blocks) == maxSampleBlocks && !slices.ContainsFunc(keys, func(key string) bool { return c.blocks[sampleKey{key, 0}] != nil }) {
		return nativeBulk(req)
	}

	id := fmt.Sprintf("forever-bis-ranking-%d", requestID.Add(1))
	workers := core.SimWorkers(req.BaseRequest.SimOptions)
	opened := bulk.BulkRankingOpen(&proto.BulkRankingOpenRequest{Session: id, Request: req, Workers: int32(workers)})
	if opened.Error != nil {
		return &BulkSimResult{Error: opened.Error}, 0
	}
	defer bulk.BulkRankingClose(&proto.BulkRankingCloseRequest{Session: id})

	// Keep at most a worker wave of future blocks for lanes that actually
	// missed. A future result (including an error) is consumed only if the
	// ranker requests that lane and round. Charge every executed sample.
	ahead := map[laneRound]*proto.BulkRankingBlock{}
	var executed int64
	floor := int32(bulk.BulkRankingResultFloorIterations)
	if req.BaseRequest.SimOptions.Precision == nil {
		floor = max(floor, req.BaseRequest.SimOptions.Iterations)
	}
	for round := int32(0); ; round++ {
		blocks := make([]*proto.BulkRankingBlock, len(live))
		var jobs []blockTask
		for i, lane := range live {
			pos := laneRound{lane, round}
			block := ahead[pos]
			if block != nil {
				delete(ahead, pos)
			} else {
				block = &proto.BulkRankingBlock{Lane: lane, Values: c.blocks[sampleKey{keys[lane], round}]}
				if block.Values == nil {
					jobs = append(jobs, blockTask{pos, block})
				}
			}
			blocks[i] = block
		}
		jobs = c.fillIdleWorkers(jobs, ahead, keys, workers, round, floor, opened.MaxIterations)
		c.scoreBlocks(req.BaseRequest, gear, jobs, workers)
		for _, job := range jobs {
			executed += int64(len(job.block.Values))
			if job.round > round {
				ahead[job.laneRound] = job.block
			}
		}
		decision := decide(&proto.BulkRankingDecideRequest{Session: id, Round: round, Blocks: blocks})
		if decision.Error != nil {
			return &BulkSimResult{Error: decision.Error}, executed
		}
		for _, block := range blocks {
			if len(c.blocks) >= maxSampleBlocks {
				break
			}
			k := sampleKey{keys[block.Lane], round}
			if _, ok := c.blocks[k]; !ok {
				values := make([]float64, len(block.Values))
				copy(values, block.Values)
				c.blocks[k] = values
			}
		}
		if decision.End {
			return decision.Result, executed
		}
		for pos := range ahead {
			if slices.Contains(decision.Leave, pos.lane) {
				delete(ahead, pos)
			}
		}
		live = slices.DeleteFunc(live, func(lane int32) bool { return slices.Contains(decision.Leave, lane) })
	}
}

type laneRound struct{ lane, round int32 }
type blockTask struct {
	laneRound
	block *proto.BulkRankingBlock
}

func (c *rankingSamples) fillIdleWorkers(jobs []blockTask, ahead map[laneRound]*proto.BulkRankingBlock, keys []string, workers int, round, floor, capIterations int32) []blockTask {
	const size = bulk.BulkRankingBlockIterations
	// Fill idle slots with subsequent seed blocks for the same slow lanes.
	// Stop the initial lookahead at the result floor or fixed count. Later waves obey the upstream cap.
	demand := jobs
	horizon := capIterations
	if int64(round)*size < int64(floor) {
		horizon = min(floor, horizon)
	}
	if len(demand) == 0 || len(jobs)+len(ahead) >= workers {
		return jobs
	}
	for next := round + 1; next-round < int32(workers) && int64(next)*size < int64(horizon); next++ {
		for _, miss := range demand {
			pos := laneRound{miss.lane, next}
			if ahead[pos] != nil || c.blocks[sampleKey{keys[pos.lane], next}] != nil {
				continue
			}
			block := &proto.BulkRankingBlock{Lane: pos.lane}
			jobs = append(jobs, blockTask{pos, block})
			if len(jobs)+len(ahead) >= workers {
				return jobs
			}
		}
	}

	return jobs
}

func (c *rankingSamples) scoreBlocks(base *RaidSimRequest, gear []*EquipmentSpec, jobs []blockTask, workers int) {
	if len(jobs) == 0 {
		return
	}
	queue := make(chan blockTask)
	var wg sync.WaitGroup
	for range min(workers, len(jobs)) {
		wg.Go(func() {
			for job := range queue {
				job.block.Values, job.block.Error = c.score(base, gear[job.lane], job.round)
			}
		})
	}
	for _, job := range jobs {
		queue <- job
	}
	close(queue)
	wg.Wait()
}
