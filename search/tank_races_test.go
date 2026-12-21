package search

import (
	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/rank"
	"math"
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
		if e.base.Player.Race == human || variant == "published baseline" && e.base.Player.Race == s.DefaultRace {
			g[0].enchant = 1503
		}
		return g, nil
	}
	sim.ops.measure = func(_ string, settings *adapter.Settings, gear *adapter.EquipmentSpec, objective adapter.RankMetric, _ int32, _ float64) (adapter.RankMetrics, error) {
		head := fromProto(gear)[0]
		tps, tmi, margin := 100., 60., 1.
		switch settings.Player.Race {
		case s.DefaultRace:
			tps, tmi = 165, 39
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
			if variant == "published baseline" && head.ID == 7540 {
				tps, tmi = 164, 40
			}
		case dwarf:
			tps, tmi, margin = 165, 39, 2
			if variant == "exact margin" || variant == "published baseline" {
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
	weights := func(id string, settings *adapter.Settings, _ int32, _ pool.Pool) (adapter.MetricWeights, error) {
		w := adapter.MetricWeights{}
		w.StatsToWeigh = append(w.StatsToWeigh, 0) // Strength
		value := float64(settings.Player.Race)
		if id == s.Spec+"/"+s.Builds[1].ID {
			value += 10
		}
		w.TPS.Stats = []float64{value}
		w.TMI.Stats = []float64{-value}
		w.TPSStdev.Stats = []float64{.1}
		w.TMIStdev.Stats = []float64{.2}
		return w, nil
	}
	if err := compareTankRaces(cfg, s, &all, out, sim, weights); err != nil {
		t.Fatal(err)
	}
	return s, out
}

func TestTankChallengerPublishedBaseline(t *testing.T) {
	_, r := TankRaceFixture(t, TankThreatTarget, "published baseline")
	if r.Best.Metrics.TPS.Mean != 160 || r.Races[0].Gear.Metrics.TPS.Mean != 165 || r.Races[1].Gear.Metrics.TPS.Mean != 164 || r.OtherRace == nil || r.OtherRace.Race != "RaceHuman" {
		t.Fatal("164 TPS must trigger the Human search against the published 160 TPS winner")
	}
	human := r.Races[1].Change
	if human.TPSPct == nil {
		t.Fatal("Human row omitted TPS change")
	}
	if math.Abs(*human.TPSPct-2.5) > 1e-12 {
		t.Fatalf("Human TPS change = %g%%, want +2.50%%", *human.TPSPct)
	}
	wantMargin := 100 * math.Hypot(1, .5) / 160
	if human.ErrorPct != wantMargin || human.Tie {
		t.Fatalf("Human margin = %g%%, tie = %t; want %g%% and a significant gain", human.ErrorPct, human.Tie, wantMargin)
	}
}

func TestTankChallengerRefinesRescuedSeed(t *testing.T) {
	cfg, s, all, _ := tankFixture(t)
	const neck = 15411
	for _, item := range adapter.LoadItemDatabase().Items {
		if item.Id == neck {
			all.BySlot[1] = []*pool.Item{{Gear: item}}
			break
		}
	}
	all.indexSlot(1)
	ceiling := 46.
	target := tankSearch{evidence: TankConstraints{CritImmune: true, TMIMax: &ceiling}}
	target.immune = func(*adapter.Settings) (bool, error) { return true, nil }
	target.refine = func(_ *engine, g loadout, _ []adapter.ItemSlot) (loadout, error) { g[0].enchant = 1503; return g, nil }
	target.measure = func(_ string, _ *adapter.Settings, gear *adapter.EquipmentSpec, _ adapter.RankMetric, _ int32, _ float64) (adapter.RankMetrics, error) {
		g := fromProto(gear)
		tps, tmi := 160., 48.
		if g[0].enchant == 1503 {
			tmi = 45
			if g[1].ID == neck {
				tps = 170
			}
		}
		return adapter.RankMetrics{TPS: adapter.Estimate{Mean: tps, Samples: 2}, TMI: adapter.Estimate{Mean: tmi, Samples: 2}}, nil
	}
	e := engine{id: s.Spec, base: s.Builds[0].Settings, directory: s.UpstreamDirectory, all: &all, selected: all.Pool, cfg: cfg.Ranking, policy: s.Policy, tank: &target, measured: map[loadout]measurement{}}
	var seed loadout
	seed[0] = piece{ItemKey: all.BySlot[0][0].Key()}
	for _, policy := range []*config.SearchPolicy{s.Policy, nil} {
		e.policy = policy
		r, g, err := target.finish(&e, s.Builds[0].ID, []contender{{gear: seed}}, challengerGearSearch)
		if err != nil {
			t.Fatal(err)
		}
		if g[0].enchant != 1503 || g[1].ID != neck || r.Best.Metrics.TPS.Mean != 170 || r.Best.Metrics.TMI.Mean != 45 {
			t.Fatal("missed qualifying neck swap from the newly enchanted winner")
		}
	}
}
