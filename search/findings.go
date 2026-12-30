package search

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"

	pb "google.golang.org/protobuf/proto"
)

type groupDisposition struct {
	Proof       *placeProof            `json:"place_proof,omitempty"`
	Comparator  string                 `json:"comparator,omitempty"`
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
		f.legacyGroups = f.legacyGroups || len(entry.Groups) == 0
		origins := entry.Origins
		if len(origins) == 0 {
			origins = []string{run}
		}
		for _, origin := range origins {
			if !slices.Contains(f.Origins, origin) {
				f.Origins = append(f.Origins, origin)
			}
		}
		groups := maps.Clone(entry.Groups)
		if groups == nil {
			groups = map[string]groupDisposition{}
		}
		for group := range entry.Cutoffs {
			if _, exists := groups[group]; !exists {
				groups[group] = groupDisposition{Status: "outstanding"}
			}
		}
		for group, d := range groups {
			// Before #424 a group could be settled against another weapon's
			// cutoff. Recheck those comparisons when the finding returns.
			if (entry.Slot == adapter.MainHand.String() || entry.Slot == adapter.OffHand.String()) && d.Comparator == "" && (d.Status == "resolved" || d.Status == "represented") {
				d = groupDisposition{Status: "outstanding", Origins: d.Origins}
			}
			if d.Status != "outstanding" && d.Status != "miss" {
				continue
			}
			previous := f.Groups[group]
			if len(d.Origins) == 0 {
				d.Origins = origins
			}
			d.Origins = slices.Concat(previous.Origins, d.Origins)
			slices.Sort(d.Origins)
			d.Origins = slices.Compact(d.Origins)
			if d.Reason == "" {
				d.Reason = previous.Reason
			}
			f.Groups[group] = d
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
		if d.Status == "inapplicable" {
			continue
		}
		if d.Reason == "" {
			d.Reason = reason
		}
		d.Status = "outstanding"
		f.Groups[group] = d
	}
	return f
}

type auditSample struct {
	Origin adapter.SampleOrigin `json:"origin"`
	DPS    adapter.Estimate     `json:"dps"`
	Values []float64            `json:"values"`
}

func (m Metrics) auditSample() auditSample {
	return auditSample{m.sampleOrigin, m.DPS, m.iterations}
}

func (e *engine) cachedAuditMetrics(g loadout) (Metrics, bool) {
	m, ok := e.auditCache[g]
	return m, ok && m.sampleOrigin.Matches(e.auditRun, e.upstreamPin) && m.auditSample().valid(e.cfg)
}

func (s auditSample) valid(cfg config.Ranking) bool {
	return len(s.Values) >= 2 && int(s.DPS.Samples) == len(s.Values) && s.DPS.Samples <= cfg.MaxIterations && (s.DPS.Samples == cfg.MaxIterations || s.DPS.Error95 <= s.DPS.Mean*cfg.TargetErrorPct/100)
}
func (e *engine) currentAuditSample(key string) (auditSample, bool) {
	sample, ok := e.auditSamples[key]
	return sample, ok && sample.valid(e.cfg) && sample.Origin.Matches(e.auditRun, e.upstreamPin)
}

func (e *engine) auditRequest(g loadout) (string, error) {
	key, _, err := e.exactAuditRequest(g, e.cfg.TargetErrorPct)
	return key, err
}

func (e *engine) exactAuditRequest(g loadout, target float64) (string, []byte, error) {
	pair, ok := e.pair(g)
	if !ok {
		return "", nil, fmt.Errorf("invalid audit professions")
	}
	req := adapter.FinalRequest(e.id, withGear(e.base, g, pair), adapter.RankDPS, e.cfg.MaxIterations, target, true)
	data, err := (pb.MarshalOptions{Deterministic: true}).Marshal(req)
	return fmt.Sprintf("%s/%s/%x", e.upstreamPin, e.profile, sha256.Sum256(data)), data, err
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
			gear, known := r.canonicalRowGear(r.best, slot, row)
			if known {
				needed = append(needed, auditAliases(gear, slot, row.Item)...)
			}
		}
		for _, row := range r.history[slot.String()] {
			if row.Origin == "finding" {
				needed = append(needed, exactSetup(r.best, slot, row.Item, row.Partner))
			}
		}
		for _, g := range needed {
			m := r.sampled[g]
			sample := m.auditSample()
			if !sample.valid(r.cfg) && !sample.followUpEligible(r.cfg) {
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
	weapon := slot == adapter.MainHand || slot == adapter.OffHand
	// Legacy audits recorded only intersection cutoffs. Modern findings
	// carry individual groups, including unresolved groups from earlier runs.
	if weapon && !f.legacyGroups && len(f.Groups) > 0 {
		for group := range groups {
			if _, recorded := f.Groups[group]; !recorded {
				delete(groups, group)
			}
		}
	}
	for group := range groups {
		if _, ok := f.Groups[group]; !ok {
			f.Groups[group] = groupDisposition{Status: "outstanding"}
		}
	}
	for group := range f.Groups {
		if _, ok := groups[group]; !ok {
			d := groupDisposition{Origins: f.Groups[group].Origins, Status: "outstanding", Reason: "group unavailable on current setup"}
			if len(d.Origins) == 0 {
				d.Origins = f.Origins
			}
			if weapon {
				if reason := e.inapplicableReason(group, g, slot); reason != "" {
					d.Status, d.Reason = "inapplicable", reason
				}
			}
			f.Groups[group] = d
		}
	}
	if len(groups) == 0 {
		f.Unresolved = false
		for _, d := range f.Groups {
			f.Unresolved = f.Unresolved || d.Status == "outstanding"
		}
		return f, nil
	}
	key, err := e.auditRequest(g)
	if err != nil {
		return f, err
	}
	f.CandidateRequest = key
	_, auditHit := e.cachedAuditMetrics(g)
	_, f.Admitted = e.currentAuditSample(key)
	f.Shared = f.Admitted || auditHit
	var candidate Metrics
	if weapon && e.precisionDir != "" {
		affected := slices.Sorted(maps.Keys(groups))
		candidate, f.Precision, err = e.challengerMetrics(g, slot, key, affected)
		if f.Precision != nil {
			f.Shared = true
			if err != nil {
				for group := range groups {
					d := f.Groups[group]
					d.Reason = err.Error()
					f.Groups[group] = d
				}
			}
			e.journalPrecision(f.Precision, affected)
		}
	} else {
		candidate, err = e.slotMetrics(g, slot)
	}
	if err != nil {
		return pendingFinding(f, err.Error(), run, e.upstreamPin), nil
	}
	f.Original = &candidate
	f.CandidateOrigin = &candidate.sampleOrigin
	f.Unresolved = false
	f.Skipped = ""
	for _, group := range slices.Sorted(maps.Keys(groups)) {
		d, err := e.findingGroup(group, groups[group], current, slot, winner, g, candidate)
		if err != nil {
			d.Status, d.Reason = "outstanding", err.Error()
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

// A missing group is conclusive only if its eligibility rule is known.
func (e *engine) inapplicableReason(group string, g loadout, slot adapter.ItemSlot) string {
	parts := strings.Split(group, "/")
	it := e.all.items[slot][g[slot].ItemKey]
	if len(parts) == 2 && parts[0] == "without" && parts[1] != "" {
		return "profession exclusion does not apply to the current setup: " + parts[1]
	}
	if len(parts) == 2 && parts[0] == "source" && len(it.Sources) > 0 {
		return "focal member has no acquisition route for " + parts[1]
	}
	side := ""
	switch {
	case len(parts) == 2 && parts[0] == "faction":
		side = parts[1]
	case len(parts) == 3 && parts[0] == "intersection" && len(it.Sources) > 0:
		side = parts[2]
	default:
		return ""
	}
	if side != "Alliance" && side != "Horde" {
		return ""
	}
	if parts[0] == "intersection" && !slices.ContainsFunc(it.Sources, func(s adapter.ItemSource) bool {
		return string(s.Category) == parts[1] && (s.Side == "" || string(s.Side) == side)
	}) {
		return fmt.Sprintf("focal member %d/%d has no %s %s acquisition route", it.Key().ID, it.Key().SuffixID, side, parts[1])
	}
	return "ordered pair restrictions exclude " + side
}

func (e *engine) findingGroup(group string, size int, current BuildSearch, slot adapter.ItemSlot, winner, g loadout, m Metrics) (groupDisposition, error) {
	name := slot.String()
	rows := current.Alternatives[name]
	if slot == adapter.MainHand || slot == adapter.OffHand {
		published := rows
		for _, item := range current.Best.Gear {
			if item.Slot == name {
				published = append(slices.Clone(rows), equippedAuditRow(item, slot, current.Best))
				break
			}
		}
		member, ok, err := e.publishedWeapon(group, published, slot, winner, g)
		if err != nil {
			return groupDisposition{}, err
		}
		if ok {
			return e.comparePublishedWeapon(slot, g, member, m)
		}
	}
	if _, ok := current.AlternativeSlots[name]; !ok {
		return groupDisposition{}, errors.New("missing slot cutoff")
	}
	base := winner
	if slot == adapter.OffHand && e.bestPair[slot].ID != 0 {
		base = e.bestPair
	}
	floor, err := e.slotFloor(base, slot)
	if err != nil {
		return groupDisposition{}, err
	}
	return e.compareGroup(group, size, rows, current.Best.Gear, slot, winner, g, base, m, floor)
}

// Multiple groups may publish different partners. Filter their union for
// this exact member and group before taking the best published row.
func (e *engine) publishedWeapon(group string, rows []Alternative, slot adapter.ItemSlot, winner, g loadout) (loadout, bool, error) {
	var reference loadout
	var bestMean float64
	found := false
	for _, row := range rows {
		gear, known := e.canonicalRowGear(winner, slot, row)
		for _, member := range auditAliases(gear, slot, row.Item) {
			if member[slot].ItemKey != g[slot].ItemKey {
				continue
			}
			if !known {
				return loadout{}, false, fmt.Errorf("published pairing for %d/%d has missing or ambiguous opposite hand", member[slot].ID, member[slot].SuffixID)
			}
			if why := e.unavailable(member); why != "" {
				return loadout{}, false, fmt.Errorf("published pairing: %s", why)
			}
			if _, eligible := e.auditGroups(winner, member, slot)[group]; !eligible {
				continue
			}
			if !found || row.Metrics.DPS.Mean > bestMean {
				reference, bestMean, found = member, row.Metrics.DPS.Mean, true
			}
		}
	}
	return reference, found, nil
}

func (e *engine) comparePublishedWeapon(slot adapter.ItemSlot, g, reference loadout, m Metrics) (groupDisposition, error) {
	d := groupDisposition{Comparator: "published_pairing", Reference: reference.equipment()}
	ref, err := e.slotMetrics(reference, slot)
	if err != nil {
		return d, fmt.Errorf("published pairing: %w", err)
	}
	if len(ref.iterations) < 2 || len(m.iterations) < 2 || m.scenario == "" || m.scenario != ref.scenario {
		return d, errors.New("insufficient compatible samples for published pairing")
	}
	diff := pairedDifference(m.iterations, ref.iterations)
	change := formatChange(m, ref, diff)
	gain := pairedGain(m.iterations, ref.iterations)
	d.Status, d.Reason = "resolved", "challenger loses to published pairing"
	d.Threshold, d.Comparison, d.Gain = &ref.DPS, &change, &gain
	switch {
	case g == reference:
		d.Status, d.Reason, d.Represented = "represented", "exact published pairing", d.Reference
	case diff.gap > diff.margin:
		d.Status, d.Reason = "miss", "challenger beats published pairing"
	case change.Tie:
		d.Reason = "within paired margin of published pairing"
	}
	return d, nil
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
	var ranked []measuredCutoff
	weapon := slot == adapter.MainHand || slot == adapter.OffHand
	var folds *auditFolds
	var decisive []measuredCutoff
	if weapon {
		folds = newAuditFolds(rows)
	}
	// A missing member blocks an exact cutoff or underfill. Other members
	// may still prove that all places are ahead of the challenger.
	var incomplete error
	for index, row := range rows {
		representative, known := e.canonicalRowGear(winner, slot, row)
		aliases := auditAliases(representative, slot, row.Item)
		for _, alias := range aliases {
			if why := e.unavailable(alias); why != "" {
				if weapon {
					incomplete = fmt.Errorf("cutoff member: %s", why)
				}
				continue
			}
			if e.auditGroups(winner, alias, slot)[group] == 0 {
				continue
			}
			if !known {
				incomplete = fmt.Errorf("cutoff pairing for %d/%d has missing or ambiguous opposite hand", alias[slot].ID, alias[slot].SuffixID)
				continue
			}
			measured, err := e.slotMetrics(alias, slot)
			if err != nil {
				if weapon {
					incomplete = err
					continue
				}
				return missing, err
			}
			if len(measured.iterations) < 2 {
				if weapon {
					incomplete = errors.New(missing.Reason)
					continue
				}
				return missing, nil
			}
			if alias == g && row.Metrics.DPS == measured.DPS && slices.Equal(measured.iterations, m.iterations) {
				ref, err := e.objectiveMetrics(representative)
				if err != nil {
					return missing, err
				}
				if slices.Equal(ref.iterations, measured.iterations) {
					represented = representative.equipment()
				}
			}
			if !aboveFloor(measured, floor) {
				continue
			}
			member := measuredCutoff{cutoffMember{alias, index}, measured}
			if weapon {
				if err := folds.observe(slot, member); err != nil {
					incomplete = err
					continue
				}
			}
			ranked = append(ranked, member)
			if !weapon || size <= 0 || measured.scenario == "" || measured.scenario != m.scenario {
				continue
			}
			diff := pairedDifference(measured.iterations, m.iterations)
			if !(diff.gap > diff.margin) {
				continue
			}
			decisive = append(decisive, member)
			if len(decisive) >= size {
				places := folds.distinct(decisive)
				if len(places) == size {
					return e.supportedOmission(slot, g, m, folds, places)
				}
			}
		}
	}
	if incomplete != nil {
		return missing, incomplete
	}
	var qualified []measuredCutoff
	if weapon {
		qualified = folds.cutoff(ranked)
	} else {
		qualified = qualifyingRows(ranked, slot)
	}
	ref := floor
	d := groupDisposition{Status: "resolved", Reason: "omission supported by floor", Comparator: "floor", Floor: true, Reference: base.equipment()}
	if size > 0 && len(qualified) >= size {
		cutoff := qualified[size-1]
		ref = cutoff.metrics
		d.Comparator, d.Reason = "cutoff", "omission supported by cutoff"
		d.Floor = false
		d.Reference = cutoff.gear.equipment()
	}
	gain := pairedGain(m.iterations, ref.iterations)
	d.Gain, d.Threshold = &gain, &ref.DPS
	if !d.Floor {
		comparison := difference(m, ref)
		d.Comparison = &comparison
	}
	if represented != nil {
		d.Status = "represented"
		d.Reason = "exact published setup"
		d.Represented = represented
	} else if (d.Floor && aboveFloor(m, ref)) || (!d.Floor && promotes(m, ref)) {
		d.Status = "miss"
		d.Reason = "omitted setup beats " + d.Comparator
	}
	return d, nil
}
