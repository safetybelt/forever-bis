package search

import (
	"cmp"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	pb "google.golang.org/protobuf/proto"
)

type buildScreen struct {
	order    []int
	screened []bool
}

func classifyBuilds(scores []float64, pct float64) buildScreen {
	r := buildScreen{screened: make([]bool, len(scores))}
	for i := range scores {
		r.order = append(r.order, i)
	}
	slices.SortStableFunc(r.order, func(i, j int) int { return cmp.Compare(scores[j], scores[i]) })
	best := scores[r.order[0]]
	for i, score := range scores {
		r.screened[i] = score < best*(1-pct/100)
	}
	return r
}

func screenBuilds(s config.Scenario, all *catalog, rc config.Ranking, sims simulations) (buildScreen, error) {
	scores := make([]float64, len(s.Builds))
	if s.Policy == nil {
		return classifyBuilds(scores, 0), nil
	}
	adapter.SimulationStage("talent build screen")
	for i, b := range s.Builds {
		settings := pb.CloneOf(b.Settings)
		settings.Player.Equipment = s.Builds[0].PresetGear
		gear := fromProto(settings.Player.Equipment)
		if all.longCooldownReason(gear) != "" {
			settings.Player.Equipment = all.seed(gear, bonusLimit{}).equipment()
		}
		settings.Player.Race = s.DefaultRace
		m, err := sims.loadout(s.Spec+"/"+b.ID, settings, rc)
		if err != nil {
			return buildScreen{}, err
		}
		scores[i] = m.DPS.Mean
	}
	return classifyBuilds(scores, s.Policy.Search.BuildScreenPct), nil
}

func promotes(local, full Metrics) bool {
	d := difference(local, full)
	return d.DPSPct > d.ErrorPct
}
