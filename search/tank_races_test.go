package search

import (
	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/rank"
	"os"
	"path/filepath"
	"testing"
)

// TankRaceFixture runs the canonical composers on saved per-build targets and
// the normal race search with a tiny pool and deterministic measurements.
func TankRaceFixture(t *testing.T, kind string, variant string) (config.Scenario, *Result) {
	t.Helper()
	cfg, s, all, identity := tankFixture(t)
	human, _ := adapter.ParseRace("RaceHuman")
	dwarf, _ := adapter.ParseRace("RaceDwarf")
	s.EligibleRaces = []adapter.Race{s.DefaultRace, human, dwarf}
	helm := all.BySlot[0][0]
	for _, item := range adapter.LoadItemDatabase().Items {
		if item.Id == 7540 {
			helm.Gear = item
			helm.DisplayName = item.Name
			break
		}
	}
	helm.SuffixID = 12718
	helm.SuffixName = "of the Eagle"
	all.indexSlot(0)
	for _, item := range all.BySlot[0] {
		all.enchants[0][item.Gear.Id] = []*adapter.Enchant{{EffectId: 1503, Name: "Fixture stamina"}}
	}
	root := t.TempDir()
	floor := ThreatFloor{TPSMin: 150, TPSRule: "melee_110"}
	sim := &tankFixtureSim{}
	sim.ops.immune = func(settings *adapter.Settings) (bool, error) {
		return settings.Player.Race != human || variant != "no eligible challenger", nil
	}
	sim.ops.refine = func(e *engine, g loadout, _ []adapter.ItemSlot) (loadout, error) {
		if e.base.Player.Race == human {
			g[0].enchant = 1503
		}
		return g, nil
	}
	sim.ops.measure = func(_ string, settings *adapter.Settings, gear *adapter.EquipmentSpec, objective adapter.RankMetric, _ int32, _ float64) (adapter.RankMetrics, error) {
		head := fromProto(gear)[0]
		tps, tmi, margin := 100., 60., 1.
		switch settings.Player.Race {
		case human:
			if head.ID == 7540 {
				tps, tmi = 169, 48
				if objective == rank.TMI {
					tps, tmi = 145, 36
				}
				if head.enchant == 1503 {
					if objective == rank.TMI {
						tmi--
					} else {
						tps++
					}
				}
			}
			if head.ID == 12587 {
				tps, tmi = 154, 39
				if head.enchant == 1503 {
					tps, tmi = 155, 38
					if variant == "exact margin" {
						tps, margin = 165, 4
					}
				}
			}
		case dwarf:
			tps, tmi, margin = 165, 39, 2
			if variant == "exact margin" {
				tps = 160
			}
		}
		return adapter.RankMetrics{DPS: adapter.Estimate{Mean: 80, Samples: 2}, TPS: adapter.Estimate{Mean: tps, Error95: margin, Samples: 2}, TMI: adapter.Estimate{Mean: tmi, Error95: .1, Samples: 2}, ChanceOfDeath: .03}, nil
	}
	var input *ThreatInput
	var out *Result
	for _, list := range []string{TankSurvivalTarget, TankThreatTarget} {
		for i, b := range s.Builds {
			e := engine{base: b.Settings, all: &all, directory: s.UpstreamDirectory, measured: map[loadout]measurement{}}
			var g loadout
			g[0] = piece{ItemKey: helm.Key()}
			pair, _ := e.pair(g)
			tmi := adapter.Estimate{Mean: 40 + float64(i), Error95: .1, Samples: 2}
			death := .03
			e.measured[g] = measurement{pair: pair, metrics: Metrics{DPS: adapter.Estimate{Mean: 80, Samples: 2}, TPS: adapter.Estimate{Mean: 160 - float64(i), Error95: .5, Samples: 2}, TMI: &tmi, ChanceOfDeath: &death}}
			if variant == "exact margin" {
				m := e.measured[g]
				m.metrics.TPS.Error95 = 3
				e.measured[g] = m
			}
			best, err := e.set(g)
			if err != nil {
				t.Fatal(err)
			}
			best.Constraints = &TankConstraints{CritImmune: true, TPSMin: &floor.TPSMin, TPSRule: string(floor.TPSRule)}
			if list == TankThreatTarget {
				best.Constraints = &TankConstraints{CritImmune: true, TMIMax: &input.TMIMax, TMIMarginPct: &input.TMIMarginPct}
			}
			dir := filepath.Join(root, s.Spec+"-"+b.ID+"-"+list)
			if err := os.MkdirAll(dir, 0755); err != nil {
				t.Fatal(err)
			}
			writeThreatFixture(t, filepath.Join(dir, "result.json"), TankBuildResult{BuildSearch: BuildSearch{Race: s.DefaultRace.String(), Build: b.ID, Best: best}, Simulator: identity})
		}
		var err error
		if list == TankSurvivalTarget {
			out, input, err = ComposeTankSurvival(s, root, floor, identity)
			if err != nil {
				t.Fatal(err)
			}
			if kind == list {
				break
			}
			dir := filepath.Join(root, "specs", s.Spec)
			if err := os.MkdirAll(dir, 0755); err != nil {
				t.Fatal(err)
			}
			writeThreatFixture(t, filepath.Join(dir, "tank-threat-input.json"), input)
		} else {
			out, err = ComposeTankThreat(s, root, root, identity)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	weights := func(string, *adapter.Settings, int32, pool.Pool) (adapter.MetricWeights, error) {
		return adapter.MetricWeights{}, nil
	}
	if err := compareTankRaces(cfg, s, &all, out, sim, weights); err != nil {
		t.Fatal(err)
	}
	return s, out
}
