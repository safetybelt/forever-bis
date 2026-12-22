package adapter

import (
	"slices"
	"testing"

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
	req := &BulkSimRequest{BaseRequest: &RaidSimRequest{Raid: &proto.Raid{Parties: []*proto.Party{{Players: []*proto.Player{{Class: proto.Class_ClassHunter, Equipment: gear(0)}}}}}, SimOptions: &proto.SimOptions{Iterations: 1000, RandomSeed: 42}}, TopResults: 320}
	score := func(r *RaidSimRequest, g *EquipmentSpec, round int32) ([]float64, *proto.ErrorOutcome) {
		v := make([]float64, size)
		for i := range v {
			seed := r.SimOptions.RandomSeed + int64(round)*size + int64(i)
			// Groups of equal gear scores deliberately exercise deterministic ties.
			v[i] = float64(g.Items[MainHand].Id/3+g.Items[OffHand].Id+g.Items[OffHand].Enchant) + float64(seed%31)
		}
		return v, nil
	}
	cache := newRankingSamples(score)
	compare := func() (int64, int64) {
		t.Helper()
		cold := newRankingSamples(score)
		var rounds []*proto.BulkRankingDecideRequest
		var decisions []*proto.BulkRankingDecideResult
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
		return w, n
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
	if warm == 0 || warm >= cold {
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
