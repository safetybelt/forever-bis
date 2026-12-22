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
	change := compareDPS(best, Metrics{DPS: preset.DPS, scenario: id, iterations: preset.Iterations})
	return Check{"", "beat the preset", b.ID, change.gap >= -change.margin, change.checkNumbers("preset_dps", best.DPS.Mean, preset.DPS.Mean)}, nil
}

func swapCheck(item Item, change dpsComparison, winner, alternative float64) Check {
	return Check{"", "local optimum", item.Slot + " " + item.Name, change.gap <= change.margin, change.checkNumbers("alternative_dps", winner, alternative)}
}

func (d dpsComparison) checkNumbers(other string, winner, alternative float64) map[string]float64 {
	unit := "_pct"
	if d.absolute {
		unit = "_dps"
	}
	return map[string]float64{"winner_dps": winner, other: alternative, "change" + unit: d.gap, "margin" + unit: d.margin}
}

// Independently count every wearable item/suffix in the retained pool.
func coverageChecks(run *buildRun) []Check {
	var checks []Check
	for _, slot := range slices.Sorted(maps.Keys(run.selected.BySlot)) {
		seen := map[loadout]int{}
		for _, row := range run.report.Alternatives[slot.String()] {
			key := pool.ItemKey{ID: row.Item.ID, SuffixID: row.Item.SuffixID}
			var setup loadout
			setup[slot].ItemKey = key
			same := key == run.best[slot].ItemKey
			if run.finalPolicy && (slot == adapter.MainHand || slot == adapter.OffHand) {
				setup[otherHand(slot)] = auditPiece(row.PairedWith)
				same = same && setup[otherHand(slot)] == run.best[otherHand(slot)]
			}
			seen[setup]++
			if seen[setup] > 1 || run.policy != nil && same {
				checks = append(checks, Check{"", "swap coverage", fmt.Sprintf("%s %+v", slot, key), false, map[string]float64{"occurrences": float64(seen[setup])}})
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
