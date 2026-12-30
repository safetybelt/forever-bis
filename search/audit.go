package search

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	pb "google.golang.org/protobuf/proto"
)

type auditCutoff struct {
	Count     int     `json:"count"`
	Threshold float64 `json:"threshold"`
	Floor     bool    `json:"floor,omitempty"`
}
type auditEntry struct {
	Precision        *precisionAttempt `json:"precision_follow_up,omitempty"`
	Admitted         bool              `json:"admitted,omitempty"`
	legacyGroups     bool
	focal            adapter.ItemSlot
	missed           []loadout
	Origins          []string                    `json:"origins,omitempty"`
	Objective        string                      `json:"objective,omitempty"`
	Run              string                      `json:"run,omitempty"`
	Pin              string                      `json:"pin,omitempty"`
	Winner           *adapter.EquipmentSpec      `json:"winner,omitempty"`
	Groups           map[string]groupDisposition `json:"groups,omitempty"`
	Unresolved       bool                        `json:"unresolved,omitempty"`
	Shared           bool                        `json:"shared_sample,omitempty"`
	CandidateOrigin  *adapter.SampleOrigin       `json:"candidate_origin,omitempty"`
	CandidateRequest string                      `json:"candidate_request,omitempty"`
	Cutoffs          map[string]auditCutoff      `json:"intersection_cutoffs,omitempty"`
	Build            string                      `json:"build"`
	Slot             string                      `json:"slot"`
	Item             *Item                       `json:"item,omitempty"`
	Partner          *Item                       `json:"partner,omitempty"`
	Original         *Metrics                    `json:"original,omitempty"`
	Optimized        *Metrics                    `json:"optimized,omitempty"`
	Miss             bool                        `json:"miss"`
	LeftPool         bool                        `json:"left_pool,omitempty"`
	Skipped          string                      `json:"skipped,omitempty"`
}

type auditReport struct {
	FindingPolicy int          `json:"finding_policy,omitempty"`
	Spec          string       `json:"spec"`
	Entries       []auditEntry `json:"entries"`
}

func auditPiece(it *Item) piece {
	if it == nil {
		return piece{}
	}
	return piece{pool.ItemKey{ID: it.ID, SuffixID: it.SuffixID}, it.Enchant}
}

func (e *engine) unavailable(g loadout) string {
	if reason := e.all.longCooldownReason(g); reason != "" {
		return reason
	}
	for i, p := range g {
		if p.ID == 0 {
			continue
		}
		if e.all.items[i][p.ItemKey] == nil {
			return fmt.Sprintf("unavailable item %d/%d", p.ID, p.SuffixID)
		}
		if p.enchant != 0 && !slices.ContainsFunc(e.all.enchants[i][p.ID], func(en *adapter.Enchant) bool { return en.EffectId == p.enchant }) {
			return fmt.Sprintf("unavailable enchant %d", p.enchant)
		}
	}
	if _, ok := e.pair(g); !ok || !e.all.legal(g, e.limit) {
		return "unavailable combination"
	}
	return ""
}

func (e *engine) auditGroups(winner, g loadout, slot adapter.ItemSlot) map[string]int {
	it := e.all.items[slot][g[slot].ItemKey]
	groups := map[string]int{"all": e.selection.Top}
	rs := it.Restrictions
	weapon := slot == adapter.MainHand || slot == adapter.OffHand
	if weapon {
		if other := e.all.items[otherHand(slot)][g[otherHand(slot)].ItemKey]; other != nil {
			rs = slices.Concat(rs, other.Restrictions)
		}
	}
	for _, source := range it.Sources {
		groups["source/"+string(source.Category)] = e.selection.PerSource
	}
	for _, side := range []adapter.Faction{adapter.Alliance, adapter.Horde} {
		if slices.ContainsFunc(rs, func(r pool.Restriction) bool { return r.Faction != "" && r.Faction != side }) {
			continue
		}
		groups["faction/"+string(side)] = e.selection.Top
		for _, source := range it.Sources {
			if !weapon || source.Side == "" || source.Side == side {
				groups["intersection/"+string(source.Category)+"/"+string(side)] = e.selection.PerSource
			}
		}
	}
	if equipped := e.all.items[slot][winner[slot].ItemKey]; equipped != nil {
		for _, r := range equipped.Restrictions {
			if r.Kind == pool.ProfessionRestriction && usableWithout(rs, r) {
				groups["without/"+r.Profession] = 1
			}
		}
	}
	return groups
}

// Keep the published row identity when expanding folded members: a group
// counts that row once, using a member that independently qualifies for it.
type cutoffMember struct {
	gear loadout
	row  int
}
type measuredCutoff struct {
	cutoffMember
	metrics Metrics
}

func qualifyingRows(members []measuredCutoff, slot adapter.ItemSlot) []measuredCutoff {
	slices.SortStableFunc(members, func(a, b measuredCutoff) int { return cmp.Compare(b.metrics.DPS.Mean, a.metrics.DPS.Mean) })
	seen := map[pool.ItemKey]bool{}
	counted := map[int]bool{}
	aliases := map[int][]pool.ItemKey{}
	for _, member := range members {
		aliases[member.row] = append(aliases[member.row], member.gear[slot].ItemKey)
	}
	qualified := members[:0]
	for _, member := range members {
		id := member.gear[slot].ItemKey
		if seen[id] || counted[member.row] {
			continue
		}
		counted[member.row] = true
		for _, id := range aliases[member.row] {
			seen[id] = true
		}
		qualified = append(qualified, member)
	}
	return qualified
}

func (e *engine) auditThresholds(rows []Alternative, slot adapter.ItemSlot, winner loadout) map[string][]cutoffMember {
	thresholds := map[string][]cutoffMember{}
	for i, row := range rows {
		for _, g := range auditAliases(e.auditRowGear(winner, slot, row), slot, row.Item) {
			if e.unavailable(g) != "" {
				continue
			}
			for group := range e.auditGroups(winner, g, slot) {
				thresholds[group] = append(thresholds[group], cutoffMember{g, i})
			}
		}
	}
	return thresholds
}

func (e *engine) auditRowGear(winner loadout, slot adapter.ItemSlot, row Alternative) loadout {
	g := winner
	g[slot] = auditPiece(&row.Item)
	if slot == adapter.MainHand || slot == adapter.OffHand {
		if row.PairedWith != nil || row.EmptyPartner || row.ReplacesOffHand || row.Item.HandType == "HandTypeTwoHand" {
			g[otherHand(slot)] = auditPiece(row.PairedWith)
		} else if it := e.all.items[slot][g[slot].ItemKey]; slot == adapter.MainHand && it != nil && adapter.IsTwoHanded(it.Gear) {
			g[adapter.OffHand] = piece{}
		}
	}
	return g
}

// Canonical alternative rows describe both hands. Only legacy rows may
// inherit an unspecified partner from the winner.
func (e *engine) canonicalRowGear(winner loadout, slot adapter.ItemSlot, row Alternative) (loadout, bool) {
	g := exactSetup(winner, slot, row.Item, row.PairedWith)
	if slot != adapter.MainHand && slot != adapter.OffHand {
		return g, true
	}
	item := e.all.items[slot][g[slot].ItemKey]
	twoHand := slot == adapter.MainHand && item != nil && adapter.IsTwoHanded(item.Gear)
	if row.PairedWith != nil {
		return g, row.PairedWith.ID != 0 && !row.EmptyPartner && !twoHand && !row.ReplacesOffHand
	}
	return g, twoHand || (row.EmptyPartner && !row.ReplacesOffHand)
}

// Equipped rows take their other hand from the complete published best set.
func equippedAuditRow(item Item, slot adapter.ItemSlot, best Set) Alternative {
	row := Alternative{Item: item, Metrics: best.Metrics}
	if slot == adapter.MainHand || slot == adapter.OffHand {
		row.PairedWith = historicalPartner(slot.String(), row, best.Gear)
		row.EmptyPartner = row.PairedWith == nil
	}
	return row
}

func auditAliases(g loadout, slot adapter.ItemSlot, it Item) []loadout {
	out := []loadout{g}
	for _, m := range it.Identical {
		alias := g
		alias[slot].ItemKey = pool.ItemKey{ID: m.ID, SuffixID: m.SuffixID}
		out = append(out, alias)
	}
	return out
}

func (e *engine) auditBuild(build string, old, current BuildSearch, winner loadout) ([]auditEntry, error) {
	bis := auditEntry{Build: build, Slot: "BiS"}
	g, err := publishedGear(old.Best.Gear)
	if err != nil {
		return nil, err
	}
	bis.Skipped = e.unavailable(g)
	if bis.Skipped == "" {
		m, err := e.objectiveMetrics(g)
		if err != nil {
			return nil, err
		}
		bis.Original = &m
		bis.Miss = promotes(m, e.measured[winner].metrics)
	}
	entries := []auditEntry{bis}
	// The ordinary previous-row audit can encounter the same exact weapons as
	// carry-forward. Use the same disposition and current evidence for both.
	weaponAudit := *e
	weaponAudit.currentEvidence, weaponAudit.floors = true, nil
	if weaponAudit.auditCache == nil {
		weaponAudit.auditCache = map[loadout]Metrics{}
	}

	comparisons := map[loadout]Metrics{}
	measurementFor := func(g loadout) (Metrics, error) {
		if m, ok := comparisons[g]; ok {
			return m, nil
		}
		m, err := e.objectiveMetrics(g)
		if err == nil {
			comparisons[g] = m
		}
		return m, err
	}
	beats := func(m Metrics, reference loadout) (bool, error) {
		base, err := measurementFor(reference)
		return err == nil && promotes(m, base), err
	}
	for i := range winner {
		slot := adapter.ItemSlot(i)
		name := slot.String()
		rows := current.Alternatives[name]
		canonicalWeapon := current.AlternativesPolicy > 0 && (slot == adapter.MainHand || slot == adapter.OffHand)
		var thresholds map[string][]cutoffMember
		if !canonicalWeapon {
			thresholds = e.auditThresholds(rows, slot, winner)
		}
		// The BiS item's identical members can also account for a previous row.
		published := slices.Clone(rows)
		for _, it := range current.Best.Gear {
			if it.Slot == name {
				published = append(published, equippedAuditRow(it, slot, current.Best))
			}
		}
		// Only complete current setups can suppress an exact historical probe.
		represented := map[loadout]bool{}
		// Published rows are ordered by mean. Keep the best measured variant
		// for each item/suffix in the same setup, including its partner.
		occupants := map[loadout]loadout{}
		record := func(alias, measured loadout) {
			represented[alias] = true
			alias[slot].enchant = 0
			if _, ok := occupants[alias]; !ok {
				occupants[alias] = measured
			}
		}
		record(winner, winner)
		for _, r := range published {
			var gear loadout
			if canonicalWeapon {
				var known bool
				gear, known = e.canonicalRowGear(winner, slot, r)
				if !known {
					continue
				}
			} else {
				gear = e.auditRowGear(winner, slot, r)
			}
			for _, alias := range auditAliases(gear, slot, r.Item) {
				record(alias, gear)
			}
		}
		qualified := map[string][]measuredCutoff{}
		var floor *Metrics
		for _, row := range old.Alternatives[name] {
			if slot == adapter.MainHand || slot == adapter.OffHand {
				row.PairedWith = historicalPartner(name, row, old.Best.Gear)
				row.EmptyPartner = row.PairedWith == nil
			}
			if represented[e.auditRowGear(winner, slot, row)] {
				continue
			}
			p := auditPiece(&row.Item)
			entry := auditEntry{focal: slot, Build: build, Slot: name, Item: &row.Item, Partner: row.PairedWith}
			entry.LeftPool = !slices.ContainsFunc(e.selected.BySlot[slot], func(it *pool.Item) bool { return it.Key() == p.ItemKey })
			it := e.all.items[slot][p.ItemKey]
			if it == nil {
				entry.Skipped = "unavailable item"
				entries = append(entries, entry)
				continue
			}
			g := e.auditRowGear(winner, slot, row)
			optimized := e.withPartner(e.all.swapItem(e.alternativeBase(winner, slot, it), slot, it), slot)
			if e.unavailable(optimized) == "" {
				optimized, err = e.optimizedGear(optimized, []adapter.ItemSlot{slot})
				if err != nil {
					return nil, err
				}
			}
			if canonicalWeapon {
				for _, probe := range slices.Compact([]loadout{g, optimized}) {
					if probe != g && represented[probe] {
						continue
					}
					finding := entry
					if why := e.unavailable(probe); why != "" {
						finding.Skipped = why
						entries = append(entries, finding)
						continue
					}
					item := e.all.entry(slot, probe[slot])
					finding.Item, finding.Partner = &item, nil
					other := otherHand(slot)
					if probe[other].ID != 0 {
						partner := e.all.entry(other, probe[other])
						finding.Partner = &partner
					}
					finding.Groups = map[string]groupDisposition{}
					finding.Objective = "dps"
					assessed, err := weaponAudit.currentWeaponFinding(finding, current, winner)
					if err != nil {
						return nil, err
					}
					if assessed.Unresolved {
						assessed.Origins = []string{e.auditRun}
					}
					entries = append(entries, assessed)
				}
				continue
			}
			for variant, gear := range []loadout{g, optimized} {
				if why := e.unavailable(gear); why != "" {
					entry.Skipped = why
					continue
				}
				var m Metrics
				if variant == 1 && gear == g && entry.Original != nil {
					m = *entry.Original
				} else {
					m, err = measurementFor(gear)
					if err != nil {
						return nil, err
					}
				}
				if variant == 0 {
					entry.Original = &m
				} else {
					entry.Optimized = &m
				}
				if represented[gear] {
					continue
				}
				key := gear
				key[slot].enchant = 0
				if occupant, ok := occupants[key]; ok {
					miss, err := beats(m, occupant)
					if err != nil {
						return nil, err
					}
					if miss && !slices.Contains(entry.missed, gear) {
						entry.missed = append(entry.missed, gear)
					}
					entry.Miss = entry.Miss || miss
					continue
				}
				variantMiss := false
				for group, size := range e.auditGroups(winner, gear, slot) {
					if floor == nil {
						base := winner
						if slot == adapter.OffHand && e.bestPair[slot].ID != 0 {
							base = e.bestPair
						}
						f, err := e.slotFloor(base, slot)
						if err != nil {
							return nil, err
						}
						floor = &f
					}
					last, ok := qualified[group]
					if !ok {
						for _, member := range thresholds[group] {
							measured, err := measurementFor(member.gear)
							if err != nil {
								return nil, err
							}
							if aboveFloor(measured, *floor) {
								last = append(last, measuredCutoff{member, measured})
							}
						}
						last = qualifyingRows(last, slot)
						qualified[group] = last
					}
					if strings.HasPrefix(group, "intersection/") {
						if entry.Cutoffs == nil {
							entry.Cutoffs = map[string]auditCutoff{}
						}
						cutoff := auditCutoff{Count: len(last), Threshold: floor.DPS.Mean, Floor: len(last) < size}
						if !cutoff.Floor {
							cutoff.Threshold = last[size-1].metrics.DPS.Mean
						}
						entry.Cutoffs[group] = cutoff
					}
					if len(last) >= size {
						miss := promotes(m, last[size-1].metrics)
						variantMiss = variantMiss || miss
						continue
					}
					variantMiss = variantMiss || aboveFloor(m, *floor)
				}
				if variantMiss && !slices.Contains(entry.missed, gear) {
					entry.Miss = true
					entry.missed = append(entry.missed, gear)
				}
			}
			entries = append(entries, entry)
		}
	}
	return entries, nil
}

func runSearchAudit(s config.Scenario, all *catalog, cfg config.Ranking, dir string, sims simulations) error {
	journal := adapter.PolicyJournal()
	if journal == nil {
		return searchAuditBranch(s, all, cfg, dir, sims, false)
	}
	journal(map[string]any{"policy_version": 2, "spec": s.Spec})
	if err := searchAuditBranch(s, all, cfg, dir, sims, false); err != nil {
		return err
	}
	journal(map[string]any{"branch": "off"})
	err := adapter.ReplayCached(func() error { return searchAuditBranch(s, all, cfg, dir, sims, true) })
	outcome := map[string]any{"branch": "off", "complete": err == nil, "dependencies_changed": false}
	if err != nil {
		outcome["missing"] = err.Error()
	}
	journal(outcome)
	return nil
}

func searchAuditBranch(s config.Scenario, all *catalog, cfg config.Ranking, dir string, sims simulations, replay bool) error {
	var previous Result
	if err := readTarget(filepath.Join(dir, "input"), "previous.json", &previous); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	sidecar, err := readProvisional(filepath.Join(dir, "input"))
	if err != nil {
		return err
	}
	input := filepath.Join(dir, "input")
	var runs struct{ Previous, Current string }
	if err := readTarget(input, "audit-runs.json", &runs); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	archive, err := readAudit(input, s.Spec)
	if err != nil {
		return err
	}
	if replay {
		archive = nil
	}
	report := auditReport{FindingPolicy: 1, Spec: s.Spec, Entries: []auditEntry{}}
	for _, b := range s.Builds {
		adapter.SimulationStage("search audit")
		index := slices.IndexFunc(previous.Builds, func(p BuildResult) bool { return p.ID == b.ID })
		findings := outstanding(archive, b.ID, runs.Previous)
		if index < 0 && len(findings) == 0 {
			continue
		}
		path := filepath.Join(dir, "input", s.Spec+"-"+b.ID+"-build")
		var snap targetSnapshot
		var current BuildSearch
		if err := readTarget(path, "snapshot.json", &snap); err != nil {
			if errors.Is(err, fs.ErrNotExist) && len(findings) > 0 {
				for _, f := range findings {
					report.Entries = append(report.Entries, pendingFinding(f, "build skipped", runs.Current, s.FightProfileProvenance.UpstreamCommit))
				}
				continue
			}
			return err
		}
		if err := readTarget(path, "result.json", &current); err != nil {
			return err
		}
		if replay {
			var off replayedBuild
			if err := readTarget(path, "policy-off.json", &off); err != nil {
				return fmt.Errorf("audit replay for %s: %w", b.ID, err)
			}
			current = off.BuildSearch
			snap.BestPair = off.BestPair
			gear, err := publishedGear(current.Best.Gear)
			if err != nil || gear != fromProto(snap.Gear) {
				return fmt.Errorf("audit replay requires changed winner snapshot for %s", b.ID)
			}
		}
		base := pb.CloneOf(b.Settings)
		base.Player.Race = snap.Race
		e := engine{upstreamPin: s.FightProfileProvenance.UpstreamCommit, directory: s.UpstreamDirectory, base: base, id: s.Spec + "/" + b.ID, all: all, cfg: cfg, policy: s.Policy, weights: snap.Weights, sims: sims, selection: s.Alternatives, measured: map[loadout]measurement{}}
		e.selected = all.Pool
		e.selected.BySlot = map[adapter.ItemSlot][]*pool.Item{}
		for slot, keys := range snap.Candidates {
			for _, key := range keys {
				it := all.items[slot][key]
				if it == nil {
					return fmt.Errorf("missing kept item %v", key)
				}
				e.selected.BySlot[slot] = append(e.selected.BySlot[slot], it)
			}
		}
		winner := fromProto(snap.Gear)
		e.bestPair = fromProto(snap.BestPair)
		snap.Metrics.scenario, snap.Metrics.iterations = e.id, snap.Iterations
		e.measured[winner] = measurement{metrics: snap.Metrics}
		if len(findings) > 0 || current.AlternativesPolicy > 0 {
			published, parseErr := publishedGear(current.Best.Gear)
			if parseErr != nil || published != winner {
				return fmt.Errorf("audit winner differs from published gear for %s", b.ID)
			}
			if snap.Build != b.ID || snap.Spec != s.Spec || snap.Gear == nil {
				return fmt.Errorf("unexpected audit snapshot for %s", b.ID)
			}
		}
		e.auditRun, e.profile = runs.Current, s.FightProfileVersion
		if snap.AuditRun == runs.Current {
			e.auditSamples = snap.AuditSamples
		}
		if len(findings) > 0 {
			e.auditCache = map[loadout]Metrics{}
		}
		old := previous.BuildSearch
		if index >= 0 && previous.Build != b.ID {
			p := previous.Builds[index]
			if p.BuildComparison == nil {
				return fmt.Errorf("missing historical rows for %s", b.ID)
			}
			old.Best, old.Alternatives = p.Best, p.Alternatives
		}
		for name, opts := range sidecar[s.Spec+"/"+b.ID] {
			if old.Alternatives == nil {
				old.Alternatives = map[string][]Alternative{}
			}
			for _, opt := range opts {
				old.Alternatives[name] = append(old.Alternatives[name], Alternative{Item: opt.Item, PairedWith: opt.Partner, EmptyPartner: opt.Partner == nil})
			}
		}
		var rows []auditEntry
		if index >= 0 {
			rows, err = e.auditBuild(b.ID, old, current, winner)
		}
		if err != nil {
			return err
		}
		for _, row := range rows {
			report.Entries = append(report.Entries, e.exactMisses(row, winner, runs.Current)...)
		}
		if len(findings) > 0 {
			e.precisionDir = filepath.Join(dir, "challenger-precision")
			settled, err := e.settleFindings(findings, current, winner, runs.Current)
			if err != nil {
				return err
			}
			report.Entries = append(report.Entries, settled...)
		}
	}
	if replay {
		return nil
	}
	seen := map[string]bool{}
	for _, entry := range archive {
		if seen[entry.Build] || slices.ContainsFunc(s.Builds, func(b config.TalentBuild) bool { return b.ID == entry.Build }) {
			continue
		}
		seen[entry.Build] = true
		for _, f := range outstanding(archive, entry.Build, runs.Previous) {
			report.Entries = append(report.Entries, pendingFinding(f, "build skipped", runs.Current, s.FightProfileProvenance.UpstreamCommit))
		}
	}
	return saveTarget(dir, "audit.json", report)
}

// Legacy reports combined two probes into a single miss. New misses identify
// each exact probe so a later run can recover its partner and enchant.
func (e *engine) exactMisses(row auditEntry, winner loadout, run string) []auditEntry {
	if len(row.missed) == 0 {
		return []auditEntry{row}
	}
	var entries []auditEntry
	slot := row.focal
	for _, g := range row.missed {
		exact := row
		if exactSetup(winner, slot, *row.Item, row.Partner) != g {
			exact.Original = row.Optimized
			exact.Optimized = nil
		}
		it := e.all.entry(slot, g[slot])
		exact.Item, exact.Partner = &it, nil
		if slot == adapter.MainHand || slot == adapter.OffHand {
			other := otherHand(slot)
			if g[other].ID != 0 {
				p := e.all.entry(other, g[other])
				exact.Partner = &p
			}
		}
		exact.Origins = []string{run}
		exact.Run, exact.Pin, exact.Objective = run, e.upstreamPin, "dps"
		exact.Winner = winner.equipment()
		exact.Groups = map[string]groupDisposition{}
		for group := range e.auditGroups(winner, g, slot) {
			exact.Groups[group] = groupDisposition{Status: "outstanding", Reason: "new audit miss"}
		}
		exact.Cutoffs = maps.Clone(row.Cutoffs)
		for group := range exact.Cutoffs {
			if _, ok := exact.Groups[group]; !ok {
				delete(exact.Cutoffs, group)
			}
		}
		exact.Unresolved = true
		entries = append(entries, exact)
	}
	return entries
}

func (e *engine) currentWeaponFinding(f auditEntry, current BuildSearch, winner loadout) (auditEntry, error) {
	defer adapter.RequireCurrentSamples()()
	return e.disposition(f, current, winner, e.auditRun)
}

func (e *engine) settleFindings(findings []auditEntry, current BuildSearch, winner loadout, run string) ([]auditEntry, error) {
	defer adapter.StageScope("outstanding findings " + e.id)()
	defer adapter.RequireCurrentSamples()()
	// The ordinary historical audit permits warm-cache floor probes.
	e.floors = nil
	e.currentEvidence = true
	var rows []auditEntry
	for _, f := range findings {
		settled, err := e.disposition(f, current, winner, run)
		if err != nil {
			return nil, err
		}
		rows = append(rows, settled)
	}
	return rows, nil
}
