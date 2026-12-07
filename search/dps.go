package search

import (
	"fmt"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/prune"
	pb "google.golang.org/protobuf/proto"
)

type buildRun struct {
	engine
	best   loadout
	report BuildSearch
}

func runBuild(s config.Scenario, b config.TalentBuild, race adapter.Race, full *catalog, pc config.Pruning, rc config.Ranking) (*buildRun, error) {
	b.Settings = pb.CloneOf(b.Settings)
	b.Settings.Player.Race = race
	run := &buildRun{engine: engine{id: s.Spec + "/" + b.ID, base: b.Settings, all: full, cfg: rc, measured: map[loadout]measurement{}}}
	var finalists []contender
	_, err := prune.RunWeighted(s, b, full.Pool, pc, prune.DPS, func(current *adapter.Settings, p pool.Pool, w adapter.GearWeights) (*adapter.Settings, error) {
		run.selected, run.weights = p, w
		rows, err := run.search(fromProto(current.Player.Equipment))
		if err != nil {
			return nil, err
		}
		finalists = rows
		g := rows[0].gear
		return withGear(run.base, g, run.measured[g].pair), nil
	})
	if err != nil {
		return nil, err
	}
	g, swaps, err := run.refine(finalists)
	if err != nil {
		return nil, err
	}
	run.best = g
	run.report = run.engine.report(b.ID, g, finalists, swaps)
	return run, nil
}

// DPS runs all configured talent builds on the default race. Race comparisons
// share the winning items and talents, and the strongest significant challenger
// gets one additional full gear search.
func DPS(s config.Scenario, full pool.Pool, pc config.Pruning, rc config.Ranking) (*Result, error) {
	if s.Role != config.DPS || len(s.Builds) == 0 || !slices.Contains(s.EligibleRaces, s.DefaultRace) {
		return nil, fmt.Errorf("%s: expected a DPS scenario with builds and an eligible default race", s.Spec)
	}
	if err := rc.Validate(); err != nil {
		return nil, err
	}
	all := indexPool(full)
	result := &Result{Spec: s.Spec}
	var winner *buildRun
	var bestBuild config.TalentBuild
	for _, b := range s.Builds {
		run, err := runBuild(s, b, s.DefaultRace, &all, pc, rc)
		if err != nil {
			return nil, err
		}
		result.Builds = append(result.Builds, BuildResult{ID: b.ID, Name: b.Name, Purpose: b.Purpose, Best: run.report.Best})
		if winner == nil || run.report.Best.Metrics.DPS.Mean > winner.report.Best.Metrics.DPS.Mean {
			winner, bestBuild = run, b
		}
	}
	result.BuildSearch = winner.report
	for i := range result.Builds {
		result.Builds[i].Change = difference(result.Builds[i].Best.Metrics, result.Best.Metrics)
	}
	if err := winner.withoutBonuses(&result.BuildSearch, winner.best); err != nil {
		return nil, err
	}
	bestRace := s.DefaultRace
	var challenger loadout
	highest := result.Best.Metrics.DPS.Mean
	for _, race := range s.EligibleRaces {
		set := result.Best
		gear := winner.best
		if race != s.DefaultRace {
			e := winner.engine
			e.base = pb.CloneOf(e.base)
			e.base.Player.Race = race
			e.measured = map[loadout]measurement{}
			current := withGear(e.base, winner.best, winner.measured[winner.best].pair)
			w, err := prune.WeightsAt(e.id, current, pc.StatWeightIterations, full)
			if err != nil {
				return nil, err
			}
			e.weights = w.DPS
			row, err := e.optimize(winner.best, nil)
			if err != nil {
				return nil, err
			}
			set = e.set(row.gear)
			gear = row.gear
		}
		r := RaceResult{Race: race.String(), Gear: set, Change: difference(set.Metrics, result.Best.Metrics)}
		for i, p := range winner.best {
			item := all.items[i][p.ItemKey]
			if item != nil && slices.Contains(item.FactionExcludedRaces(s), race) {
				r.Unavailable = append(r.Unavailable, all.entry(adapter.ItemSlot(i), p))
			}
		}
		result.Races = append(result.Races, r)
		if !r.Change.Tie && set.Metrics.DPS.Mean > highest {
			bestRace, highest = race, set.Metrics.DPS.Mean
			challenger = gear
		}
	}
	if bestRace != s.DefaultRace {
		bestBuild.Settings = pb.CloneOf(bestBuild.Settings)
		bestBuild.Settings.Player.Equipment = challenger.equipment()
		another, err := runBuild(s, bestBuild, bestRace, &all, pc, rc)
		if err != nil {
			return nil, err
		}
		result.OtherRace = &another.report
		if err := another.withoutBonuses(result.OtherRace, another.best); err != nil {
			return nil, err
		}
	}
	return result, nil
}
