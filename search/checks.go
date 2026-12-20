package search

import (
	"fmt"
	"maps"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
)

// Check records the inputs to a quality gate, including on failure.
type Check struct {
	Skipped string             `json:"skipped,omitempty"`
	Name    string             `json:"name"`
	Subject string             `json:"subject"`
	Passed  bool               `json:"passed"`
	Numbers map[string]float64 `json:"numbers"`
}

func presetCheck(s config.Scenario, b config.TalentBuild, pair professions, race adapter.Race, best Metrics, cfg config.Ranking, sims simulations) (Check, error) {
	settings := withGear(b.Settings, fromProto(b.PresetGear), pair)
	settings.Player.Race = race
	id := s.Spec + "/" + b.ID
	preset, err := sims.loadout(id, settings, cfg)
	if err != nil {
		return Check{}, err
	}
	if preset.DPS.Samples == 0 {
		return Check{}, fmt.Errorf("%s preset has no samples", id)
	}
	change := difference(best, Metrics{DPS: preset.DPS, scenario: id, iterations: preset.Iterations})
	return Check{"", "beat the preset", b.ID, change.DPSPct >= -change.ErrorPct, map[string]float64{"winner_dps": best.DPS.Mean, "preset_dps": preset.DPS.Mean, "change_pct": change.DPSPct, "margin_pct": change.ErrorPct}}, nil
}

func swapCheck(item Item, change Change, winner, alternative float64) Check {
	return Check{"", "local optimum", item.Slot + " " + item.Name, change.DPSPct <= change.ErrorPct, map[string]float64{"winner_dps": winner, "alternative_dps": alternative, "change_pct": change.DPSPct, "margin_pct": change.ErrorPct}}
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
				checks = append(checks, Check{"", "swap coverage", fmt.Sprintf("%s %+v", slot, key), false, map[string]float64{"occurrences": float64(seen[key])}})
			}
		}
		required, screened := run.slotCoverage(run.best, slot)
		checks = append(checks, Check{"", "swap coverage", slot.String(), required == screened, map[string]float64{"required": float64(required), "screened": float64(screened)}})
	}
	return checks
}

func (e *engine) slotCoverage(winner loadout, slot adapter.ItemSlot) (required, screened int) {
	for _, item := range e.selected.BySlot[slot] {
		if item.Key() == winner[slot].ItemKey {
			continue
		}
		base := e.alternativeBase(winner, slot, item)
		g := e.withPartner(e.all.swapItem(base, slot, item), slot)
		g[slot].enchant = 0
		if _, wearable := e.pair(g); wearable && e.all.legal(g, bonusLimit{}) {
			required++
			if e.screened[slot][item.Key()] {
				screened++
			}
		}
	}

	return required, screened
}
