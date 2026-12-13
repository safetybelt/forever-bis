package search

import (
	"fmt"
	"maps"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	pb "google.golang.org/protobuf/proto"
)

// Check records the inputs to a quality gate, including on failure.
type Check struct {
	Name    string             `json:"name"`
	Subject string             `json:"subject"`
	Passed  bool               `json:"passed"`
	Numbers map[string]float64 `json:"numbers"`
}

func presetCheck(s config.Scenario, b config.TalentBuild, race adapter.Race, best Metrics, cfg config.Ranking, sims simulations) (Check, error) {
	settings := pb.CloneOf(b.Settings)
	settings.Player.Race = race
	settings.Player.Equipment = b.PresetGear
	id := s.Spec + "/" + b.ID
	preset, err := sims.loadout(id, settings, cfg)
	if err != nil {
		return Check{}, err
	}
	if preset.DPS.Samples == 0 {
		return Check{}, fmt.Errorf("%s preset has no samples", id)
	}
	change := difference(best, Metrics{DPS: preset.DPS, scenario: id, iterations: preset.Iterations})
	return Check{"beat the preset", b.ID, change.DPSPct >= -change.ErrorPct, map[string]float64{"winner_dps": best.DPS.Mean, "preset_dps": preset.DPS.Mean, "change_pct": change.DPSPct, "margin_pct": change.ErrorPct}}, nil
}

func swapChecks(r BuildSearch) []Check {
	var checks []Check
	for _, slot := range slices.Sorted(maps.Keys(r.Alternatives)) {
		for _, a := range r.Alternatives[slot] {
			checks = append(checks, Check{"local optimum", slot + " " + a.Item.Name, a.Change.DPSPct <= a.Change.ErrorPct, map[string]float64{"winner_dps": r.Best.Metrics.DPS.Mean, "alternative_dps": a.Metrics.DPS.Mean, "change_pct": a.Change.DPSPct, "margin_pct": a.Change.ErrorPct}})
		}
	}
	return checks
}

// Independently count every wearable item/suffix in the retained pool.
func coverageChecks(run *buildRun) []Check {
	var checks []Check
	for _, slot := range slices.Sorted(maps.Keys(run.selected.BySlot)) {
		seen := map[pool.ItemKey]int{}
		for _, row := range run.report.Alternatives[slot.String()] {
			key := pool.ItemKey{ID: row.Item.ID, SuffixID: row.Item.SuffixID}
			seen[key]++
			if seen[key] > 1 || run.policy != nil && key == run.best[slot].ItemKey {
				checks = append(checks, Check{"swap coverage", fmt.Sprintf("%s %+v", slot, key), false, map[string]float64{"occurrences": float64(seen[key])}})
			}
		}
		required, measured := 0, 0
		for _, item := range run.selected.BySlot[slot] {
			if item.Key() == run.best[slot].ItemKey {
				continue
			}
			g := run.all.swapItem(run.best, slot, item)
			g[slot].enchant = 0
			if _, wearable := run.pair(g); wearable && run.all.legal(g, bonusLimit{}) {
				required++
				if seen[item.Key()] > 0 {
					measured++
				}
			}
		}
		checks = append(checks, Check{"swap coverage", slot.String(), required == measured, map[string]float64{"required": float64(required), "measured": float64(measured)}})
	}
	return checks
}
