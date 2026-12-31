package adapter

import (
	"encoding/binary"
	"fmt"
	"math"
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

const maxSampleBlocks = (64 << 20) / (5 * 8 * bulk.BulkRankingBlockIterations)

type blockScorer func(*RaidSimRequest, *EquipmentSpec, int32) (*proto.BulkRankingBlock, *proto.ErrorOutcome)
type rankingSamples struct {
	blocks map[sampleKey]*proto.BulkRankingBlock
	score  blockScorer
}

func newRankingSamples(score blockScorer) *rankingSamples {
	return &rankingSamples{blocks: make(map[sampleKey]*proto.BulkRankingBlock), score: score}
}
func (c *rankingSamples) release() { c.blocks = nil }

// setSampleRange selects a contiguous sequence of iterations from a seeded
// single-raid request. Only the caller knows the base seed and range offset.
func setSampleRange(req *RaidSimRequest, baseSeed, start int64, count int32) {
	opt := req.SimOptions
	opt.Iterations = count
	opt.RandomSeed = baseSeed + start
	opt.Precision = nil
	opt.SaveAllValues = true
}

func simulateRankingBlock(base *RaidSimRequest, gear *EquipmentSpec, round int32) (*proto.BulkRankingBlock, *proto.ErrorOutcome) {
	req := pb.CloneOf(base)
	player := req.Raid.Parties[0].Players[0]
	player.Equipment = pb.CloneOf(gear)
	if con := player.GetConsumables(); con != nil {
		con.MhImbueId = fitStone(gear, MainHand, con.MhImbueId)
		con.OhImbueId = fitStone(gear, OffHand, con.OhImbueId)
	}
	setSampleRange(req, req.SimOptions.RandomSeed, int64(round)*bulk.BulkRankingBlockIterations, bulk.BulkRankingBlockIterations)
	req.SimOptions.Debug, req.SimOptions.DebugFirstIteration = false, false
	result := core.RunRaidSim(req)
	if err := result.GetError(); err != nil {
		return nil, err
	}
	raid := result.GetRaidMetrics()
	unit := raid.Parties[0].Players[0]
	block := &proto.BulkRankingBlock{Values: raid.GetDps().GetAllValues()}
	// BulkRankingBlock.other_values uses PrecisionMetric order, excluding ranked DPS.
	block.OtherValues = make([]byte, 0, len(block.Values)*4*8)
	for _, metric := range []*proto.DistributionMetrics{unit.GetHps(), unit.GetThreat(), unit.GetDtps(), unit.GetTmi()} {
		for _, value := range metric.GetAllValues() {
			block.OtherValues = binary.LittleEndian.AppendUint64(block.OtherValues, math.Float64bits(value))
		}
	}
	return block, nil
}

func (c *rankingSamples) run(req *BulkSimRequest) (*BulkSimResult, int64) {
	return c.runWithDecider(req, bulk.BulkRankingDecide)
}

func (c *rankingSamples) runWithDecider(req *BulkSimRequest, decide func(*proto.BulkRankingDecideRequest) *proto.BulkRankingDecideResult) (result *BulkSimResult, iterations int64) {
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

	// A single coordinator owns the cache and delivers rounds in lane order.
	// Workers can finish in any order. Drain every issued block on exit,
	// including speculative work no longer needed by the final decision.
	work := make(chan laneRound)
	done := make(chan scoredBlock, workers)
	var pool sync.WaitGroup
	for range workers {
		pool.Go(func() {
			for pos := range work {
				block, err := c.score(req.BaseRequest, gear[pos.lane], pos.round)
				done <- scoredBlock{pos, &proto.BulkRankingBlock{Lane: pos.lane, Values: block.GetValues(), OtherValues: block.GetOtherValues(), Error: err}}
			}
		})
	}
	active := 0
	defer func() {
		close(work)
		for range active {
			iterations += int64(len((<-done).block.Values))
		}
		pool.Wait()
	}()

	// A nil entry denotes an issued future block whose result has not arrived.
	ahead := map[laneRound]*proto.BulkRankingBlock{}
	floor := int32(bulk.BulkRankingResultFloorIterations)
	if req.BaseRequest.SimOptions.Precision == nil {
		floor = max(floor, req.BaseRequest.SimOptions.Iterations)
	}
	for round := int32(0); ; round++ {
		blocks := make([]*proto.BulkRankingBlock, len(live))
		waiting := make(map[int32]int)
		var demand []int32
		for i, lane := range live {
			pos := laneRound{lane, round}
			if block, issued := ahead[pos]; issued {
				delete(ahead, pos)
				blocks[i] = block
			} else if cached := c.blocks[sampleKey{keys[lane], round}]; cached != nil {
				blocks[i] = &proto.BulkRankingBlock{Lane: lane, Values: cached.Values, OtherValues: cached.OtherValues}
			} else {
				demand = append(demand, lane)
			}
			if blocks[i] == nil {
				waiting[lane] = i
			}
		}
		horizon := opened.MaxIterations
		if int64(round)*bulk.BulkRankingBlockIterations < int64(floor) {
			horizon = min(horizon, floor)
		}
		for len(waiting) > 0 {
			for active < workers {
				var pos laneRound
				if len(demand) > 0 {
					pos = laneRound{demand[0], round}
					demand = demand[1:]
				} else {
					if len(waiting)+len(ahead) >= workers {
						break
					}
					next, ok := c.nextMiss(live, waiting, ahead, keys, round, horizon, workers)
					if !ok {
						break
					}
					pos = next
					ahead[pos] = nil
				}
				work <- pos
				active++
			}
			finished := <-done
			active--
			iterations += int64(len(finished.block.Values))
			if i, needed := waiting[finished.lane]; needed && finished.round == round {
				blocks[i] = finished.block
				delete(waiting, finished.lane)
			} else if _, needed := ahead[finished.laneRound]; needed {
				ahead[finished.laneRound] = finished.block
			}
		}
		// Decide consumes OtherValues. Give it separate message headers so admitted
		// blocks retain the measured bytes for replay under a new lane number.
		submitted := make([]*proto.BulkRankingBlock, len(blocks))
		for i, block := range blocks {
			submitted[i] = &proto.BulkRankingBlock{Lane: block.Lane, Values: block.Values, OtherValues: block.OtherValues, Error: block.Error}
		}
		decision := decide(&proto.BulkRankingDecideRequest{Session: id, Round: round, Blocks: submitted})
		if decision.Error != nil {
			return &BulkSimResult{Error: decision.Error}, iterations
		}
		for _, block := range blocks {
			if len(c.blocks) >= maxSampleBlocks {
				break
			}
			k := sampleKey{keys[block.Lane], round}
			if _, ok := c.blocks[k]; !ok {
				c.blocks[k] = block
			}
		}
		if decision.End {
			return decision.Result, iterations
		}
		live = slices.DeleteFunc(live, func(lane int32) bool { return slices.Contains(decision.Leave, lane) })
		for pos, block := range ahead {
			// Keep in-flight dropped lanes in the bound until they report.
			if block != nil && !slices.Contains(live, pos.lane) {
				delete(ahead, pos)
			}
		}
	}
}

type laneRound struct{ lane, round int32 }
type scoredBlock struct {
	laneRound
	block *proto.BulkRankingBlock
}

// Refill in round and lane order for still-outstanding misses. The initial
// lookahead stops at the floor or fixed count, later rounds at the hard cap.
func (c *rankingSamples) nextMiss(live []int32, waiting map[int32]int, ahead map[laneRound]*proto.BulkRankingBlock, keys []string, round, horizon int32, workers int) (laneRound, bool) {
	for next := round + 1; next-round < int32(workers) && int64(next)*bulk.BulkRankingBlockIterations < int64(horizon); next++ {
		for _, lane := range live {
			pos := laneRound{lane, next}
			_, issued := ahead[pos]
			if _, needed := waiting[lane]; needed && !issued && c.blocks[sampleKey{keys[lane], next}] == nil {
				return pos, true
			}
		}
	}
	return laneRound{}, false
}
