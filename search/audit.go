package search

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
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
	Cutoffs   map[string]auditCutoff `json:"intersection_cutoffs,omitempty"`
	Build     string                 `json:"build"`
	Slot      string                 `json:"slot"`
	Item      *Item                  `json:"item,omitempty"`
	Partner   *Item                  `json:"partner,omitempty"`
	Original  *Metrics               `json:"original,omitempty"`
	Optimized *Metrics               `json:"optimized,omitempty"`
	Miss      bool                   `json:"miss"`
	LeftPool  bool                   `json:"left_pool,omitempty"`
	Skipped   string                 `json:"skipped,omitempty"`
}

type auditReport struct {
	Spec    string       `json:"spec"`
	Entries []auditEntry `json:"entries"`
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
	if slot == adapter.MainHand || slot == adapter.OffHand {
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
			groups["intersection/"+string(source.Category)+"/"+string(side)] = e.selection.PerSource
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

// Read each published row once in measured order. A folded member must supply
// both its source and faction in the same legal setup.
func (e *engine) auditThresholds(rows []Alternative, slot adapter.ItemSlot, winner loadout) map[string][]loadout {
	rows = slices.Clone(rows)
	slices.SortStableFunc(rows, func(a, b Alternative) int { return cmp.Compare(b.Metrics.DPS.Mean, a.Metrics.DPS.Mean) })
	thresholds := map[string][]loadout{}
	for _, row := range rows {
		g := e.auditRowGear(winner, slot, row)
		add := func(p piece) {
			alias := g
			alias[slot] = p
			if e.unavailable(alias) != "" {
				return
			}
			for group := range e.auditGroups(winner, alias, slot) {
				if !slices.Contains(thresholds[group], g) {
					thresholds[group] = append(thresholds[group], g)
				}
			}
		}
		add(g[slot])
		for _, member := range row.Item.Identical {
			add(piece{pool.ItemKey{ID: member.ID, SuffixID: member.SuffixID}, row.Item.Enchant})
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
		thresholds := e.auditThresholds(rows, slot, winner)
		// The BiS item's identical members can also account for a previous row.
		published := slices.Clone(rows)
		for _, it := range current.Best.Gear {
			if it.Slot == name {
				published = append(published, Alternative{Item: it})
			}
		}
		// Rows without an explicit partner use the winner's other hand.
		// Compare complete measured setups, including folded item identities.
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
			gear := e.auditRowGear(winner, slot, r)
			for _, alias := range auditAliases(gear, slot, r.Item) {
				record(alias, gear)
			}
		}
		qualified := map[string][]loadout{}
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
			entry := auditEntry{Build: build, Slot: name, Item: &row.Item, Partner: row.PairedWith}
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
					entry.Miss = entry.Miss || miss
					continue
				}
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
					last := thresholds[group]
					if strings.HasPrefix(group, "intersection/") {
						if _, ok := qualified[group]; !ok {
							qualified[group] = nil
							seen := map[pool.ItemKey]bool{}
							for _, g := range last {
								if seen[g[slot].ItemKey] {
									continue
								}
								measured, err := measurementFor(g)
								if err != nil {
									return nil, err
								}
								if aboveFloor(measured, *floor) {
									qualified[group] = append(qualified[group], g)
									seen[g[slot].ItemKey] = true
								}
							}
							slices.SortStableFunc(qualified[group], func(a, b loadout) int { return cmp.Compare(comparisons[b].DPS.Mean, comparisons[a].DPS.Mean) })
						}
						last = qualified[group]
						if entry.Cutoffs == nil {
							entry.Cutoffs = map[string]auditCutoff{}
						}
						cutoff := auditCutoff{Count: len(last), Threshold: floor.DPS.Mean, Floor: len(last) < size}
						if !cutoff.Floor {
							threshold, err := measurementFor(last[size-1])
							if err != nil {
								return nil, err
							}
							cutoff.Threshold = threshold.DPS.Mean
						}
						entry.Cutoffs[group] = cutoff
					}
					if len(last) >= size {
						miss, err := beats(m, last[size-1])
						if err != nil {
							return nil, err
						}
						entry.Miss = entry.Miss || miss
						continue
					}
					entry.Miss = entry.Miss || aboveFloor(m, *floor)
				}
			}
			entries = append(entries, entry)
		}
	}
	return entries, nil
}

func runSearchAudit(s config.Scenario, all *catalog, cfg config.Ranking, dir string, sims buildSimulations) error {
	var previous Result
	if err := readTarget(filepath.Join(dir, "input"), "previous.json", &previous); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	sidecar, err := readProvisional(filepath.Join(dir, "input"))
	if err != nil {
		return err
	}
	report := auditReport{Spec: s.Spec, Entries: []auditEntry{}}
	for _, b := range s.Builds {
		index := slices.IndexFunc(previous.Builds, func(p BuildResult) bool { return p.ID == b.ID })
		if index < 0 {
			continue
		}
		path := filepath.Join(dir, "input", s.Spec+"-"+b.ID+"-build")
		var snap targetSnapshot
		var current BuildSearch
		if err := readTarget(path, "snapshot.json", &snap); err != nil {
			return err
		}
		if err := readTarget(path, "result.json", &current); err != nil {
			return err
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
		old := previous.BuildSearch
		if previous.Build != b.ID {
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
		rows, err := e.auditBuild(b.ID, old, current, winner)
		if err != nil {
			return err
		}
		report.Entries = append(report.Entries, rows...)
	}
	return saveTarget(dir, "audit.json", report)
}
