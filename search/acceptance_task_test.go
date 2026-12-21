//go:build nightly

package search

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
)

func writeGap(dir string, task Target, e *engine, c *config.Catalog, policy *config.SearchPolicy, current loadout, screened bool) error {
	path := os.Getenv("GAP_REFERENCE")
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var other loadout
	if task.Kind == "bonus" {
		var row WithoutBonus
		if err = json.Unmarshal(data, &row); err != nil || row.Bonus != task.Bonus {
			return fmt.Errorf("invalid reference bonus %q: %v", row.Bonus, err)
		}
		other, err = loadoutFromSet(row.Best)
		if err != nil {
			return err
		}
	} else {
		var ref targetSnapshot
		if err = json.Unmarshal(data, &ref); err != nil {
			return err
		}
		if ref.Spec != task.Spec || ref.Build != task.Build || ref.Race != e.base.Player.Race || ref.Gear == nil {
			return fmt.Errorf("gap reference target mismatch")
		}
		other = fromProto(ref.Gear)
	}
	adapter.SimulationStage("gap comparison")
	rc := c.Ranking
	rc.TargetErrorPct = policy.Exhaustive.TargetErrorPct
	compare := func(g loadout) (adapter.DPSMeasurement, error) {
		pair, ok := e.pair(g)
		if !ok || !e.all.legal(g, e.limit) {
			return adapter.DPSMeasurement{}, fmt.Errorf("invalid comparison gear")
		}
		return e.sims.loadout(e.id, withGear(e.base, g, pair), rc)
	}
	fastGear, refGear := current, other
	if os.Getenv("SEARCH_MODE") == "exhaustive" {
		fastGear, refGear = other, current
	}
	fast, err := compare(fastGear)
	if err != nil {
		return err
	}
	reference, err := compare(refGear)
	if err != nil {
		return err
	}
	comparison := pairedDifference(fast.Iterations, reference.Iterations)
	if comparison.absolute {
		return fmt.Errorf("exhaustive percentage gap is undefined on a zero-DPS reference prefix (gain %g +/- %g DPS)", comparison.gap, comparison.margin)
	}
	n := min(len(fast.Iterations), len(reference.Iterations))
	mean := func(v []float64) float64 {
		var sum float64
		for _, x := range v[:n] {
			sum += x
		}
		return sum / float64(n)
	}
	return saveTarget(dir, "gap.json", map[string]any{"spec": task.Spec, "build": task.Build, "race": e.base.Player.Race.String(), "kind": task.Kind, "bonus": task.Bonus, "seed_scenario": e.id, "precision_pct": rc.TargetErrorPct, "samples": n, "fast_dps": mean(fast.Iterations), "reference_dps": mean(reference.Iterations), "gap_pct": comparison.gap, "margin_pct": comparison.margin, "screened": screened, "policy": policy, "pruning": c.Pruning, "ranking": c.Ranking})
}

func TestExhaustiveGapDirection(t *testing.T) {
	item := &pool.Item{Gear: &adapter.GearItem{Id: 22384}}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{adapter.MainHand: {item}}}, nil)
	e.sims = raceEnchantSim{}
	e.id = "warrior/fury"
	fast := loadout{}
	fast[adapter.MainHand].ItemKey = item.Key()
	exhaustive := fast
	exhaustive[adapter.MainHand].enchant = 2563
	dir := t.TempDir()
	task := Target{Spec: "warrior", Build: "fury", Kind: "build"}
	cfg := config.Catalog{Ranking: config.Ranking{TargetErrorPct: .2}}
	policy := config.SearchPolicy{}
	policy.Exhaustive.TargetErrorPct = .1
	for _, mode := range []string{"fast", "exhaustive"} {
		current, other := fast, exhaustive
		if mode == "exhaustive" {
			current, other = exhaustive, fast
		}
		snap := targetSnapshot{Spec: task.Spec, Build: task.Build, Race: e.base.Player.Race, Gear: other.equipment()}
		if err := saveTarget(dir, "reference.json", snap); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GAP_REFERENCE", filepath.Join(dir, "output", "reference.json"))
		t.Setenv("SEARCH_MODE", mode)
		if err := writeGap(dir, task, e, &cfg, &policy, current, false); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, "output", "gap.json"))
		if err != nil {
			t.Fatal(err)
		}
		var row struct {
			Gap       float64 `json:"gap_pct"`
			Fast      float64 `json:"fast_dps"`
			Reference float64 `json:"reference_dps"`
		}
		if err = json.Unmarshal(data, &row); err != nil || row.Fast != 100 || row.Reference != 110 || row.Gap >= -9 || row.Gap <= -10 {
			t.Fatalf("%s gap: %+v, %v", mode, row, err)
		}
	}
}
