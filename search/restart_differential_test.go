package search

import (
	"math/rand/v2"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
)

// Two individually profitable swaps can interact negatively. Restarting from
// the earlier slot then puts the exhaustive winner two single-slot moves away.
func TestCrossSlotRestartAgainstExhaustive(t *testing.T) {
	head := &pool.Item{Gear: &adapter.GearItem{Id: 12640}}
	neck := &pool.Item{Gear: &adapter.GearItem{Id: 15411}}
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{0: {head}, 1: {neck}}}
	var start, first, later, both loadout
	first[0].ItemKey, later[1].ItemKey = head.Key(), neck.Key()
	both[0], both[1] = first[0], later[1]
	screen := map[loadout]float64{start: 100, first: 99, later: 98, both: 95}
	for seed := uint64(0); seed < 200; seed++ {
		rng := rand.New(rand.NewPCG(seed, 325))
		firstScore := 101 + rng.Float64()
		means := map[loadout]float64{start: 100, first: firstScore, later: firstScore + 1 + rng.Float64(), both: 95}
		run := func(initial loadout, fast bool) loadout {
			e := fixtureEngine(t, full, func(g loadout) float64 { return screen[g] })
			if fast {
				e.policy = &config.SearchPolicy{Search: config.Search{RefineRounds: 2}}
			}
			for g, mean := range means {
				e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: mean, Error95: 0.2}}}
			}
			winner, _, err := e.refine([]contender{{initial, means[initial]}})
			if err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
			return winner
		}
		exhaustive := run(start, false)
		if exhaustive != later || run(start, true) != exhaustive {
			t.Fatalf("seed %d: search from original incumbent missed neck", seed)
		}
		// Confirm the counterexample by running the real remaining refine
		// and alternatives work from the proposed first-slot promotion.
		if run(first, true) != first {
			t.Fatalf("seed %d: first-slot restart escaped the planted local optimum", seed)
		}
	}
}
