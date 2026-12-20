package search

import (
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
)

// PreviousComparison reports skipped references alongside the measured quality gates.
type PreviousComparison struct {
	Source  string   `json:"source"`
	Slots   []string `json:"slots"`
	Skipped string   `json:"skipped,omitempty"`
	Winner  float64  `json:"winner"`
	Check   *Check   `json:"check,omitempty"`
}

func publishedGear(items []Item) (loadout, error) {
	var gear loadout
	if len(items) == 0 {
		return gear, fmt.Errorf("empty published gear")
	}
	for _, item := range items {
		found := false
		for slot := range gear {
			if adapter.ItemSlot(slot).String() == item.Slot {
				if gear[slot].ID != 0 {
					return gear, fmt.Errorf("duplicate published slot %s", item.Slot)
				}
				gear[slot] = piece{pool.ItemKey{ID: item.ID, SuffixID: item.SuffixID}, item.Enchant}
				found = true
				break
			}
		}
		if !found {
			return gear, fmt.Errorf("unknown published slot %s", item.Slot)
		}
	}
	return gear, nil
}

// PreviousBiS compares both historical sets before assembly replaces main's published list.
func PreviousBiS(c *config.Catalog, up adapter.Presets, s config.Scenario, winner *Result, previous, reference string) ([]PreviousComparison, error) {
	var run struct {
		Pin string `json:"upstream_commit"`
		ID  string `json:"run_id"`
	}
	if err := readTarget(previous, "run.json", &run); err != nil {
		return nil, err
	}
	if run.Pin == "" {
		return nil, fmt.Errorf("published run lacks upstream pin")
	}
	if run.Pin == up.Commit {
		return nil, nil
	}
	var published BuildSearch
	if err := readTarget(filepath.Join(previous, "specs", s.Spec), "dps.json", &published); err != nil {
		return nil, err
	}
	race, ok := adapter.ParseRace(published.Race)
	if !ok {
		return nil, fmt.Errorf("invalid published race %q", published.Race)
	}
	oldGear, err := publishedGear(published.Best.Gear)
	if err != nil {
		return nil, err
	}
	var manifest struct {
		ID      string `json:"run_id"`
		Targets map[string]targetSnapshot
	}
	if err := readTarget(filepath.Dir(reference), filepath.Base(reference), &manifest); err != nil {
		return nil, err
	}
	ref, ok := manifest.Targets[s.Spec]
	if !ok || len(ref.Gear.GetItems()) == 0 || len(ref.Gear.Items) > len(oldGear) {
		return nil, fmt.Errorf("missing or invalid relevance reference for %s", s.Spec)
	}
	ours, err := publishedGear(winner.Best.Gear)
	if err != nil {
		return nil, err
	}
	one := *c
	one.Scenarios = []config.Scenario{s}
	pools, err := pool.Build(&one, up, time.Time{})
	if err != nil {
		return nil, err
	}
	all := indexPool(pools[s.Spec])
	var rows []PreviousComparison
	for _, r := range []struct {
		source string
		snap   targetSnapshot
	}{
		{"main run " + run.ID, targetSnapshot{Build: published.Build, Race: race, Gear: oldGear.equipment()}},
		{"relevance run " + manifest.ID, ref},
	} {
		row, err := comparePrevious(s, &all, ours, winner.Best.Metrics, r.snap, c.Ranking, liveSimulations{})
		if err != nil {
			return nil, err
		}
		row.Source = r.source
		rows = append(rows, row)
	}
	return rows, nil
}

func comparePrevious(s config.Scenario, all *catalog, ours loadout, winner Metrics, ref targetSnapshot, cfg config.Ranking, sims simulations) (PreviousComparison, error) {
	gear := fromProto(ref.Gear)
	row := PreviousComparison{Winner: winner.DPS.Mean, Slots: []string{}}
	for i, v := range gear {
		if v != ours[i] {
			row.Slots = append(row.Slots, adapter.ItemSlot(i).String())
		}
	}
	if row.Skipped = all.longCooldownReason(gear); row.Skipped != "" {
		return row, nil
	}
	b := slices.IndexFunc(s.Builds, func(b config.TalentBuild) bool { return b.ID == ref.Build })
	if b < 0 {
		row.Skipped = "unknown build " + ref.Build
		return row, nil
	}
	for i, v := range gear {
		if v == (piece{}) {
			continue
		}
		if all.items[i][v.ItemKey] == nil {
			row.Skipped = fmt.Sprintf("unavailable item %d (suffix %d) in %s", v.ID, v.SuffixID, adapter.ItemSlot(i))
			return row, nil
		}
		if v.enchant != 0 && !slices.ContainsFunc(all.enchants[i][v.ID], func(e *adapter.Enchant) bool { return e.GetEffectId() == v.enchant }) {
			row.Skipped = fmt.Sprintf("unavailable enchant %d on %s", v.enchant, adapter.ItemSlot(i))
			return row, nil
		}
	}
	if !all.legal(gear, bonusLimit{}) {
		return row, fmt.Errorf("illegal historical gear for %s", s.Spec)
	}
	base := s.Builds[b].Settings
	pair, ok := all.professions(gear, professions{base.Player.Profession1, base.Player.Profession2})
	if !ok {
		return row, fmt.Errorf("invalid professions for historical %s", s.Spec)
	}
	settings := withGear(base, gear, pair)
	settings.Player.Race = ref.Race
	id := s.Spec + "/" + ref.Build
	m, err := sims.loadout(id, settings, cfg)
	if err != nil {
		return row, err
	}
	if m.DPS.Samples == 0 || m.DPS.Mean <= 0 {
		return row, fmt.Errorf("%s historical set has no positive DPS measurement", id)
	}
	change := difference(winner, Metrics{DPS: m.DPS, scenario: id, iterations: m.Iterations})
	row.Check = &Check{"", "previous BiS", ref.Build + " / " + ref.Race.String(), change.DPSPct >= -change.ErrorPct, map[string]float64{"winner_dps": winner.DPS.Mean, "reference_dps": m.DPS.Mean, "change_pct": change.DPSPct, "margin_pct": change.ErrorPct}}
	return row, nil
}
