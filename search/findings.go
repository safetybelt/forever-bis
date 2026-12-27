package search

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	pb "google.golang.org/protobuf/proto"
)

type groupDisposition struct {
	Origins     []string               `json:"origins,omitempty"`
	Represented *adapter.EquipmentSpec `json:"represented_by,omitempty"`
	Status      string                 `json:"status"`
	Reason      string                 `json:"reason,omitempty"`
	Floor       bool                   `json:"floor,omitempty"`
	Reference   *adapter.EquipmentSpec `json:"reference,omitempty"`
	Threshold   *adapter.Estimate      `json:"threshold,omitempty"`
	Comparison  *Change                `json:"comparison,omitempty"`
	Gain        *adapter.Estimate      `json:"paired_gain,omitempty"`
}

func readAudit(dir, spec string) ([]auditEntry, error) {
	var archive []auditReport
	if err := readTarget(dir, "audit.json", &archive); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, report := range archive {
		if report.Spec == spec {
			return report.Entries, nil
		}
	}
	return nil, nil
}

// The original format flagged whole entries. Only their identities and group
// names survive intake. New entries also retain per-group outstanding reasons.
func outstanding(entries []auditEntry, build, run string) []auditEntry {
	type identity struct {
		slot           string
		focal, partner piece
	}
	seen := map[identity]int{}
	var out []auditEntry
	for _, entry := range entries {
		if entry.Build != build || entry.Item == nil || entry.Item.ID == 0 || (!entry.Miss && !entry.Unresolved) || (entry.Objective != "" && entry.Objective != "dps") {
			continue
		}
		key := identity{entry.Slot, auditPiece(entry.Item), auditPiece(entry.Partner)}
		index, ok := seen[key]
		if !ok {
			index = len(out)
			seen[key] = index
			out = append(out, auditEntry{Build: build, Objective: "dps", Slot: entry.Slot, Item: entry.Item, Partner: entry.Partner, Groups: map[string]groupDisposition{}, Unresolved: true})
		}
		f := &out[index]
		origins := entry.Origins
		if len(origins) == 0 {
			origins = []string{run}
		}
		for _, origin := range origins {
			if !slices.Contains(f.Origins, origin) {
				f.Origins = append(f.Origins, origin)
			}
		}
		for group := range entry.Cutoffs {
			if _, ok := f.Groups[group]; !ok {
				f.Groups[group] = groupDisposition{Status: "outstanding"}
			}
		}
		for group, d := range entry.Groups {
			if d.Status == "outstanding" || d.Status == "miss" {
				previous := f.Groups[group]
				d.Origins = append(slices.Clone(d.Origins), previous.Origins...)
				if d.Reason == "" {
					d.Reason = previous.Reason
				}
				f.Groups[group] = d
			}
		}
		for group, d := range f.Groups {
			_, legacy := entry.Cutoffs[group]
			current := entry.Groups[group]
			if legacy || current.Status == "outstanding" || current.Status == "miss" {
				if len(current.Origins) == 0 {
					d.Origins = append(d.Origins, origins...)
				}
				slices.Sort(d.Origins)
				d.Origins = slices.Compact(d.Origins)
				f.Groups[group] = d
			}
		}
		if entry.Skipped != "" {
			f.Skipped = entry.Skipped
		}
	}
	return out
}

func exactSetup(winner loadout, slot adapter.ItemSlot, item Item, partner *Item) loadout {
	g := winner
	g[slot] = auditPiece(&item)
	if slot == adapter.MainHand || slot == adapter.OffHand {
		g[otherHand(slot)] = auditPiece(partner)
	}
	return g
}

func pendingFinding(f auditEntry, reason, run, pin string) auditEntry {
	f.Run, f.Pin, f.Unresolved, f.Skipped = run, pin, true, reason
	for group, d := range f.Groups {
		if d.Reason == "" {
			d.Reason = reason
		}
		d.Status = "outstanding"
		f.Groups[group] = d
	}
	return f
}

type auditSample struct {
	DPS    adapter.Estimate `json:"dps"`
	Values []float64        `json:"values"`
}

func (s auditSample) valid(cfg config.Ranking) bool {
	return len(s.Values) >= 2 && int(s.DPS.Samples) == len(s.Values) && s.DPS.Samples <= cfg.MaxIterations && (s.DPS.Samples == cfg.MaxIterations || s.DPS.Error95 <= s.DPS.Mean*cfg.TargetErrorPct/100)
}
func (e *engine) auditRequest(g loadout) (string, error) {
	pair, ok := e.pair(g)
	if !ok {
		return "", fmt.Errorf("invalid audit professions")
	}
	req := adapter.FinalRequest(e.id, withGear(e.base, g, pair), adapter.RankDPS, e.cfg.MaxIterations, e.cfg.TargetErrorPct, true)
	data, err := (pb.MarshalOptions{Deterministic: true}).Marshal(req)
	return fmt.Sprintf("%s/%s/%x", e.upstreamPin, e.profile, sha256.Sum256(data)), err
}

// Only transport exact executions relevant to the final reference and affected
// slots. Twin aliases never enter sampled. Floor probes can use the retained pair.
func (r *buildRun) samplesForAudit() (map[string]auditSample, error) {
	out := map[string]auditSample{}
	for i := range r.best {
		slot := adapter.ItemSlot(i)
		if !slices.ContainsFunc(r.history[slot.String()], func(row priorAlternative) bool { return row.Origin == "finding" }) {
			continue
		}
		needed := []loadout{r.best}
		base := r.best
		if slot == adapter.OffHand && r.bestPair[slot].ID != 0 {
			base = r.bestPair
		}
		empty, bare := base, base
		empty[slot] = piece{}
		bare[slot].enchant = 0
		needed = append(needed, base, empty, bare)
		for _, row := range r.report.Alternatives[slot.String()] {
			needed = append(needed, r.auditRowGear(r.best, slot, row))
		}
		for _, row := range r.history[slot.String()] {
			if row.Origin == "finding" {
				needed = append(needed, exactSetup(r.best, slot, row.Item, row.Partner))
			}
		}
		for _, g := range needed {
			m := r.sampled[g]
			sample := auditSample{m.DPS, m.iterations}
			if !sample.valid(r.cfg) {
				continue
			}
			key, err := r.auditRequest(g)
			if err != nil {
				return nil, err
			}
			out[key] = sample
		}
	}
	return out, nil
}

func (e *engine) disposition(f auditEntry, current BuildSearch, winner loadout, run string) (auditEntry, error) {
	f.Run, f.Pin, f.Winner = run, e.upstreamPin, winner.equipment()
	var slot adapter.ItemSlot
	for ; slot <= adapter.Ranged; slot++ {
		if slot.String() == f.Slot {
			break
		}
	}
	if slot > adapter.Ranged {
		return f, fmt.Errorf("unknown finding slot %q", f.Slot)
	}
	g := exactSetup(winner, slot, *f.Item, f.Partner)
	if reason := e.unavailable(g); reason != "" {
		return pendingFinding(f, reason, run, e.upstreamPin), nil
	}
	groups := e.auditGroups(winner, g, slot)
	for group := range groups {
		if _, ok := f.Groups[group]; !ok {
			f.Groups[group] = groupDisposition{Status: "outstanding"}
		}
	}
	for group := range f.Groups {
		if _, ok := groups[group]; !ok {
			d := f.Groups[group]
			d.Status, d.Reason = "outstanding", "group unavailable on current setup"
			f.Groups[group] = d
		}
	}
	key, err := e.auditRequest(g)
	if err != nil {
		return f, err
	}
	f.CandidateRequest = key
	_, auditHit := e.auditCache[g]
	f.Admitted = e.auditSamples[key].valid(e.cfg)
	f.Shared = f.Admitted || auditHit
	candidate, err := e.objectiveMetrics(g)
	if err != nil {
		return pendingFinding(f, err.Error(), run, e.upstreamPin), nil
	}
	f.Original = &candidate
	f.Unresolved = false
	f.Skipped = ""
	rows := current.Alternatives[f.Slot]
	floors := winner
	if slot == adapter.OffHand && e.bestPair[slot].ID != 0 {
		floors = e.bestPair
	}
	if _, ok := current.AlternativeSlots[f.Slot]; !ok {
		return pendingFinding(f, "missing slot cutoff", run, e.upstreamPin), nil
	}
	floor, err := e.slotFloor(floors, slot)
	if err != nil {
		return pendingFinding(f, err.Error(), run, e.upstreamPin), nil
	}
	for _, group := range slices.Sorted(maps.Keys(groups)) {
		d, err := e.compareGroup(group, groups[group], rows, current.Best.Gear, slot, winner, g, floors, candidate, floor)
		if err != nil {
			d = groupDisposition{Status: "outstanding", Reason: err.Error()}
		}
		d.Origins = f.Groups[group].Origins
		if len(d.Origins) == 0 {
			d.Origins = f.Origins
		}
		f.Groups[group] = d
		f.Miss = f.Miss || d.Status == "miss"
	}
	for _, d := range f.Groups {
		f.Unresolved = f.Unresolved || d.Status == "outstanding" || d.Status == "miss"
	}
	return f, nil
}

func (e *engine) compareGroup(group string, size int, rows []Alternative, best []Item, slot adapter.ItemSlot, winner, g, base loadout, m, floor Metrics) (groupDisposition, error) {
	missing := groupDisposition{Status: "outstanding", Reason: "insufficient comparison evidence"}
	if len(m.iterations) < 2 || len(floor.iterations) < 2 {
		return missing, nil
	}
	var represented *adapter.EquipmentSpec
	for _, it := range best {
		if it.Slot == slot.String() && slices.Contains(auditAliases(winner, slot, it), g) {
			ref, err := e.objectiveMetrics(winner)
			if err != nil {
				return missing, err
			}
			if slices.Equal(ref.iterations, m.iterations) {
				represented = winner.equipment()
			}
		}
	}
	type measuredRow struct {
		gear        loadout
		metrics     Metrics
		members     []pool.ItemKey
		represented bool
	}
	var ranked []measuredRow
	for _, row := range rows {
		gear := e.auditRowGear(winner, slot, row)
		r := measuredRow{gear: gear}
		for _, alias := range auditAliases(gear, slot, row.Item) {
			if e.unavailable(alias) != "" || e.auditGroups(winner, alias, slot)[group] == 0 {
				continue
			}
			r.members = append(r.members, alias[slot].ItemKey)
			r.represented = r.represented || alias == g
		}
		if len(r.members) == 0 {
			continue
		}
		if e.unavailable(gear) != "" {
			return groupDisposition{Status: "outstanding", Reason: "cutoff row unavailable"}, nil
		}
		measured, err := e.objectiveMetrics(gear)
		if err != nil {
			return missing, err
		}
		if len(measured.iterations) < 2 {
			return missing, nil
		}
		if r.represented && row.Metrics.DPS == measured.DPS && slices.Equal(measured.iterations, m.iterations) {
			represented = gear.equipment()
		}
		if aboveFloor(measured, floor) {
			r.metrics = measured
			ranked = append(ranked, r)
		}
	}
	slices.SortStableFunc(ranked, func(a, b measuredRow) int { return cmp.Compare(b.metrics.DPS.Mean, a.metrics.DPS.Mean) })
	ref := floor
	d := groupDisposition{Status: "resolved", Floor: true, Reference: base.equipment()}
	seen := map[pool.ItemKey]bool{}
	count := 0
	for _, r := range ranked {
		fresh := false
		for _, id := range r.members {
			fresh = fresh || !seen[id]
			seen[id] = true
		}
		if !fresh {
			continue
		}
		count++
		if count == size {
			ref = r.metrics
			d.Floor = false
			d.Reference = r.gear.equipment()
			break
		}
	}
	gain := pairedGain(m.iterations, ref.iterations)
	d.Gain, d.Threshold = &gain, &ref.DPS
	if !d.Floor {
		comparison := difference(m, ref)
		d.Comparison = &comparison
	}
	if represented != nil {
		d.Status = "represented"
		d.Represented = represented
	} else if (d.Floor && aboveFloor(m, ref)) || (!d.Floor && promotes(m, ref)) {
		d.Status = "miss"
		d.Reason = "omitted setup beats cutoff"
	}
	return d, nil
}
