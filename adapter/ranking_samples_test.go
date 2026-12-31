package adapter

import (
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wowsims/forever/sim/core/bulk"
	"github.com/wowsims/forever/sim/core/proto"
	pb "google.golang.org/protobuf/proto"
)

// Compare every published ranking field, including paired errors, tie groups,
// seed extrema, promoted lane counts and their precision at each ranking step.
func equalRanking(t *testing.T, a, b *BulkSimResult) {
	t.Helper()
	for _, r := range []*BulkSimResult{a, b} {
		if r.Error != nil {
			t.Fatal(r.Error)
		}
		r.Timings = nil
		for _, step := range r.StepMetrics {
			step.DurationSeconds = 0
		}
	}
	if !pb.Equal(a, b) {
		t.Fatalf("rankings differ: baseline equal %v, rows %d/%d, steps %v/%v", pb.Equal(a.Baseline, b.Baseline), len(a.TopResults), len(b.TopResults), a.StepMetrics, b.StepMetrics)
	}
}

func TestChunkSamplesMerge(t *testing.T) {
	const size = bulk.BulkRankingBlockIterations
	gear := func(id int32) *EquipmentSpec {
		g := &EquipmentSpec{Items: make([]*ItemSpec, OffHand+1)}
		g.Items[MainHand] = &ItemSpec{Id: id}
		g.Items[OffHand] = &ItemSpec{Id: 12, Enchant: 9}
		return g
	}
	req := &BulkSimRequest{BaseRequest: &RaidSimRequest{Raid: &proto.Raid{Parties: []*proto.Party{{Players: []*proto.Player{{Class: proto.Class_ClassHunter, Equipment: gear(0)}}}}}, SimOptions: &proto.SimOptions{Iterations: 1000, RandomSeed: 42, IsTest: true}}, TopResults: 320}
	var scored atomic.Int64
	score := func(r *RaidSimRequest, g *EquipmentSpec, round int32) (*proto.BulkRankingBlock, *proto.ErrorOutcome) {
		scored.Add(size)
		v := make([]float64, size)
		for i := range v {
			seed := r.SimOptions.RandomSeed + int64(round)*size + int64(i)
			// Groups of equal gear scores deliberately exercise deterministic ties.
			v[i] = float64(g.Items[MainHand].Id/3+g.Items[OffHand].Id+g.Items[OffHand].Enchant) + float64(seed%31)
		}
		return testRankingBlock(v), nil
	}
	cache := newRankingSamples(score)
	var independentExecuted, reuseExecuted int64
	compare := func() (int64, int64) {
		t.Helper()
		cold := newRankingSamples(score)
		var rounds []*proto.BulkRankingDecideRequest
		var decisions []*proto.BulkRankingDecideResult
		before := scored.Load()
		want, w := cold.runWithDecider(req, func(q *proto.BulkRankingDecideRequest) *proto.BulkRankingDecideResult {
			block := pb.CloneOf(q)
			block.Session = ""
			rounds = append(rounds, block)
			out := bulk.BulkRankingDecide(q)
			decision := pb.CloneOf(out)
			decision.Result = nil // Compared separately, excluding only timings.
			decisions = append(decisions, decision)
			return out
		})
		if spent := scored.Load() - before; spent != w {
			t.Fatalf("independent ranking charged %d of %d", w, spent)
		}
		independentExecuted += w
		before = scored.Load()
		priorBlocks := len(cache.blocks)
		cursor := 0
		got, n := cache.runWithDecider(req, func(q *proto.BulkRankingDecideRequest) *proto.BulkRankingDecideResult {
			block := pb.CloneOf(q)
			block.Session = ""
			if cursor >= len(rounds) || !pb.Equal(rounds[cursor], block) {
				t.Fatalf("ordered samples differ in round %d", cursor)
			}
			out := bulk.BulkRankingDecide(q)
			decision := pb.CloneOf(out)
			decision.Result = nil
			if !pb.Equal(decisions[cursor], decision) {
				t.Fatalf("paired decision differs in round %d", cursor)
			}
			cursor++
			return out
		})
		if cursor != len(rounds) {
			t.Fatal("missing rounds")
		}
		equalRanking(t, want, got)
		if spent := scored.Load() - before; spent != n {
			t.Fatalf("reused ranking charged %d of %d", n, spent)
		}
		reuseExecuted += n
		// This fixture admits every consumed miss. Run-ahead may finish for a
		// dropped lane; at most two speculative blocks can be outstanding.
		requiredCold := int64(len(cold.blocks)) * size
		requiredWarm := int64(len(cache.blocks)-priorBlocks) * size
		maxUnused := int64(cursor*2) * size
		if w < requiredCold || w > requiredCold+maxUnused || n < requiredWarm || n > requiredWarm+maxUnused {
			t.Fatalf("unexpected work: cold %d/%d warm %d/%d", w, requiredCold, n, requiredWarm)
		}
		return requiredCold, requiredWarm
	}
	for i := range int32(339) {
		req.Candidates = append(req.Candidates, &proto.BulkGearCandidate{Index: i, Gear: gear(i + 1)})
	}
	first, n := compare()
	if first != n {
		t.Fatal(first, n)
	}
	// Reorder survivors, replace competitors, change one enchant and one partner.
	req.Candidates = slices.Clone(req.Candidates[6:])
	// Fourteen incoming competitors, of which two share the main-hand
	// item but have a different enchant or off-hand partner.
	for i := 2; i < 14; i++ {
		req.Candidates[i].Gear = gear(500 + int32(i))
	}
	slices.Reverse(req.Candidates)
	for i, c := range req.Candidates {
		c.Index = int32(i)
	}
	req.Candidates[0].Gear.Items[OffHand].Enchant++
	req.Candidates[1].Gear.Items[OffHand].Id++
	cold, warm := compare()
	if first+cold != 648800 || n+warm != 338700 {
		t.Fatalf("cold plus merge: %d without reuse, %d with reuse", first+cold, n+warm)
	}
	t.Logf("two chunks including speculative work: %d with reuse, %d independent", reuseExecuted, independentExecuted)
	if reuseExecuted >= independentExecuted || warm == 0 || warm >= cold {
		t.Fatalf("second ranking executed %d of %d", warm, cold)
	}
	req.Candidates = req.Candidates[:3]
	req.TopResults = 3
	req.BaseRequest.SimOptions.Iterations = 20000
	_, extra := compare()
	if extra == 0 {
		t.Fatal("additional seed range never simulated")
	}
	t.Logf("first %d iterations, second %d cold / %d warm, longer request %d extra, %d retained blocks", first, cold, warm, extra, len(cache.blocks))
	// Reference and scenario changes are new RankBulkDPS invocations.
	cache.release()
	if cache.blocks != nil {
		t.Fatal("retained ranking cache")
	}
	req.BaseRequest.Raid.Parties[0].Players[0].Equipment = gear(17)
	for _, change := range []string{"reference", "seed"} {
		if change == "seed" {
			req.BaseRequest.SimOptions.RandomSeed++
		}
		cache = newRankingSamples(score)
		w, n := compare()
		if w != n {
			t.Fatalf("%s scope reused %d iterations", change, w-n)
		}
		cache.release()
	}
}

func testRankingBlock(values []float64) *proto.BulkRankingBlock {
	return &proto.BulkRankingBlock{Values: values, OtherValues: make([]byte, 4*8*len(values))}
}

func fillUnrelatedBlocks(c *rankingSamples) {
	block := testRankingBlock(make([]float64, bulk.BulkRankingBlockIterations))
	for i := int32(0); len(c.blocks) < maxSampleBlocks; i++ {
		c.blocks[sampleKey{"unrelated", i}] = block
	}
}

// The reference is entirely cached. Hold candidate round zero until the
// other two workers have started later seed blocks for that same candidate.
func TestSlowMissUsesIdleWorkers(t *testing.T) {
	base := &EquipmentSpec{}
	other := &EquipmentSpec{Items: []*ItemSpec{{Id: 1}}}
	player := &proto.Player{Class: proto.Class_ClassHunter, Equipment: base}
	req := &BulkSimRequest{
		BaseRequest: &RaidSimRequest{
			Raid:       &proto.Raid{Parties: []*proto.Party{{Players: []*proto.Player{player}}}},
			SimOptions: seededOptions("slow", &proto.SimOptions{Iterations: 2000, IsTest: true}),
		},
		Candidates: []*proto.BulkGearCandidate{{Gear: other}},
		TopResults: 1,
	}
	values := make([]float64, bulk.BulkRankingBlockIterations)
	for i := range values {
		values[i] = float64(i)
	}
	started := make(chan int32, 3)
	release := make(chan struct{})
	cache := newRankingSamples(func(_ *RaidSimRequest, g *EquipmentSpec, r int32) (*proto.BulkRankingBlock, *proto.ErrorOutcome) {
		if !pb.Equal(g, other) {
			t.Error("executed cached reference")
		}
		if r < 3 {
			started <- r
			<-release
		}
		return testRankingBlock(values), nil
	})
	baseKey, err := deterministic.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	for r := int32(0); r < 20; r++ {
		cache.blocks[sampleKey{string(baseKey), r}] = testRankingBlock(values)
	}
	fillUnrelatedBlocks(cache)
	done := make(chan struct{})
	var result *BulkSimResult
	var executed int64
	go func() { defer close(done); result, executed = cache.run(req) }()
	var rounds []int32
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
wait:
	for len(rounds) < 3 {
		select {
		case r := <-started:
			rounds = append(rounds, r)
		case <-timer.C:
			break wait
		}
	}
	close(release)
	<-done
	slices.Sort(rounds)
	if !slices.Equal(rounds, []int32{0, 1, 2}) || result.Error != nil || executed != 2000 || len(cache.blocks) != maxSampleBlocks {
		t.Fatalf("started %v, executed %d, error %v", rounds, executed, result.Error)
	}

	// A losing candidate can leave before its run-ahead results are needed.
	// Charge its successful extra block and ignore the unused block's error.
	t.Run("discarded lane", func(t *testing.T) {
		trial := pb.CloneOf(req)
		trial.Candidates = append(trial.Candidates, &proto.BulkGearCandidate{Gear: base, Index: 1})
		cache.score = func(_ *RaidSimRequest, _ *EquipmentSpec, r int32) (*proto.BulkRankingBlock, *proto.ErrorOutcome) {
			if r == 2 {
				return nil, &proto.ErrorOutcome{Message: "unused future block"}
			}
			return testRankingBlock(make([]float64, bulk.BulkRankingBlockIterations)), nil
		}
		got, cost := cache.run(trial)
		if got.Error != nil || len(got.TopResults) != 1 || got.TopResults[0].CandidateIndex != 1 || cost != 200 {
			t.Fatalf("dropped lane: %d iterations, %v", cost, got.Error)
		}
	})

	// Abort a requested run-ahead block. The disk cache must expose the
	// completed result only after a successful retry.
	session := &SimulationSession{Identity: &SimIdentity{}, Directory: t.TempDir(), RunID: "slow", MaxCall: time.Hour}
	stop, err := session.Install()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	cache.score = func(_ *RaidSimRequest, _ *EquipmentSpec, r int32) (*proto.BulkRankingBlock, *proto.ErrorOutcome) {
		if r == 1 {
			return nil, &proto.ErrorOutcome{Type: proto.ErrorOutcomeType_ErrorOutcomeAborted, Message: "fixture abort"}
		}
		return testRankingBlock(values), nil
	}
	aborted := cachedBulkSim("slow", req, cache.run)
	if aborted.GetError().GetType() != proto.ErrorOutcomeType_ErrorOutcomeAborted {
		t.Fatalf("abort: %v", aborted.GetError())
	}
	cache.score = func(*RaidSimRequest, *EquipmentSpec, int32) (*proto.BulkRankingBlock, *proto.ErrorOutcome) {
		return testRankingBlock(values), nil
	}
	retry := cachedBulkSim("slow", req, cache.run)
	if retry.Error != nil {
		t.Fatal(retry.Error)
	}
	hit := cachedBulkSim("slow", req, func(*BulkSimRequest) (*BulkSimResult, int64) {
		t.Fatal("whole-request hit entered scheduler")
		return nil, 0
	})
	equalRanking(t, retry, hit)
}

func TestColdMissRefillsBeforeRoundDecision(t *testing.T) {
	base := &EquipmentSpec{}
	candidate := &EquipmentSpec{Items: []*ItemSpec{{Id: 1}}}
	player := &proto.Player{Class: proto.Class_ClassHunter, Equipment: base}
	req := &BulkSimRequest{
		BaseRequest: &RaidSimRequest{
			Raid:       &proto.Raid{Parties: []*proto.Party{{Players: []*proto.Player{player}}}},
			SimOptions: &proto.SimOptions{IsTest: true, Iterations: 2000, RandomSeed: 42},
		},
		Candidates: []*proto.BulkGearCandidate{{Gear: candidate}},
		TopResults: 1,
	}
	candidateHeld := make(chan struct{})
	release := make(chan struct{})
	referenceStarted := make(chan int32, 2)
	finishReferences := make(chan struct{})
	candidateNext := make(chan struct{})
	cache := newRankingSamples(func(_ *RaidSimRequest, g *EquipmentSpec, r int32) (*proto.BulkRankingBlock, *proto.ErrorOutcome) {
		if pb.Equal(g, base) && r < 2 {
			<-candidateHeld
			referenceStarted <- r
			<-finishReferences
		}
		if pb.Equal(g, candidate) {
			switch r {
			case 0:
				close(candidateHeld)
				<-release
			case 1:
				close(candidateNext)
			}
		}
		return testRankingBlock(make([]float64, bulk.BulkRankingBlockIterations)), nil
	})
	done := make(chan struct{})
	var result *BulkSimResult
	var n int64
	go func() { defer close(done); result, n = cache.run(req) }()
	defer func() {
		close(release)
		<-done
		if result.Error != nil || n != 4000 || len(cache.blocks) != 40 {
			t.Errorf("iterations %d, error %v", n, result.Error)
		}
	}()
	finish := sync.OnceFunc(func() { close(finishReferences) })
	defer finish()
	timeout := time.NewTimer(3 * time.Second)
	defer timeout.Stop()
	for range 2 {
		select {
		case <-referenceStarted:
		case <-timeout.C:
			t.Fatal("reference blocks 0 and 1 did not start")
		}
	}
	select {
	case <-candidateNext:
		t.Fatal("candidate block 1 ran while all three workers were gated")
	default:
	}
	finish()
	select {
	case <-candidateNext:
	case <-timeout.C:
		t.Fatal("candidate block 1 waited for held block 0")
	}
}
