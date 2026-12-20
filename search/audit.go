package search

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	pb "google.golang.org/protobuf/proto"
)

type auditEntry struct {
	Build     string   `json:"build"`
	Slot      string   `json:"slot"`
	Item      *Item    `json:"item,omitempty"`
	Partner   *Item    `json:"partner,omitempty"`
	Original  *Metrics `json:"original,omitempty"`
	Optimized *Metrics `json:"optimized,omitempty"`
	Miss      bool     `json:"miss"`
	LeftPool  bool     `json:"left_pool,omitempty"`
	Skipped   string   `json:"skipped,omitempty"`
}

type auditReport struct {
	Spec    string        `json:"spec"`
	Entries []auditEntry  `json:"entries"`
	Replay  *weaponReplay `json:"weapon_replay,omitempty"`
}

func auditPiece(it *Item) piece {
	if it == nil {
		return piece{}
	}
	return piece{pool.ItemKey{ID: it.ID, SuffixID: it.SuffixID}, it.Enchant}
}

func containsAuditRow(rows []Alternative, old Alternative) bool {
	return slices.ContainsFunc(rows, func(row Alternative) bool {
		if row.Item.Enchant != old.Item.Enchant || auditPiece(row.PairedWith) != auditPiece(old.PairedWith) {
			return false
		}
		return row.Item.ID == old.Item.ID && row.Item.SuffixID == old.Item.SuffixID || slices.ContainsFunc(row.Item.Identical, func(i IdenticalItem) bool { return i.ID == old.Item.ID && i.SuffixID == old.Item.SuffixID })
	})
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
	restrictions := it.Restrictions
	if partner := e.pairedItem(winner, g, slot); partner != nil {
		restrictions = slices.Concat(restrictions, partner.Restrictions)
	}
	return e.selectionGroups(it, e.all.items[slot][winner[slot].ItemKey], restrictions)
}

// A published identical group's members can confer different sources and factions.
func (e *engine) auditThresholds(rows []Alternative, slot adapter.ItemSlot, winner loadout) map[string][]loadout {
	thresholds := map[string][]loadout{}
	for _, row := range rows {
		groups := map[string]bool{}
		add := func(key pool.ItemKey, restrictions []pool.Restriction) {
			if row.PairedWith != nil {
				restrictions = slices.Concat(restrictions, row.PairedWith.Restrictions)
			}
			for name := range e.selectionGroups(e.all.items[slot][key], e.all.items[slot][winner[slot].ItemKey], restrictions) {
				groups[name] = true
			}
		}
		add(auditPiece(&row.Item).ItemKey, row.Item.Restrictions)
		for _, it := range row.Item.Identical {
			add(pool.ItemKey{ID: it.ID, SuffixID: it.SuffixID}, it.Restrictions)
		}
		gear := e.auditRowGear(winner, slot, row)
		for name := range groups {
			thresholds[name] = append(thresholds[name], gear)
		}
	}
	return thresholds
}

func (e *engine) auditRowGear(winner loadout, slot adapter.ItemSlot, row Alternative) loadout {
	p := auditPiece(&row.Item)
	g := e.all.swapItem(winner, slot, e.all.items[slot][p.ItemKey])
	g[slot] = p
	if row.PairedWith != nil {
		g[otherHand(slot)] = auditPiece(row.PairedWith)
	}
	return g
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
	beats := func(m Metrics, reference loadout) (bool, error) {
		base, ok := comparisons[reference]
		if !ok {
			var err error
			base, err = e.objectiveMetrics(reference)
			if err != nil {
				return false, err
			}
			comparisons[reference] = base
		}
		return promotes(m, base), nil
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
			record(gear, gear)
			for _, member := range r.Item.Identical {
				alias := gear
				alias[slot].ItemKey = pool.ItemKey{ID: member.ID, SuffixID: member.SuffixID}
				record(alias, gear)
			}
		}
		var floor *Metrics
		for _, row := range old.Alternatives[name] {
			if containsAuditRow(published, row) {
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
					m, err = e.objectiveMetrics(gear)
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
					if last := thresholds[group]; len(last) >= size {
						miss, err := beats(m, last[size-1])
						if err != nil {
							return nil, err
						}
						entry.Miss = entry.Miss || miss
						continue
					}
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
					entry.Miss = entry.Miss || aboveFloor(m, *floor)
				}
			}
			entries = append(entries, entry)
		}
	}
	return entries, nil
}

func runSearchAudit(s config.Scenario, all *catalog, cfg config.Ranking, dir string, sims buildSimulations, replay bool) error {
	var previous Result
	if err := readTarget(filepath.Join(dir, "input"), "previous.json", &previous); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	report := auditReport{Spec: s.Spec, Entries: []auditEntry{}}
	for _, b := range s.Builds {
		index := slices.IndexFunc(previous.Builds, func(p BuildResult) bool { return p.ID == b.ID })
		replayBuild := replay && s.Spec == "dps_warrior" && b.ID == "arms"
		if index < 0 && !replayBuild {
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
		if index >= 0 {
			old := previous.BuildSearch
			if previous.Build != b.ID {
				p := previous.Builds[index]
				if p.BuildComparison == nil {
					return fmt.Errorf("missing historical rows for %s", b.ID)
				}
				old.Best, old.Alternatives = p.Best, p.Alternatives
			}
			rows, err := e.auditBuild(b.ID, old, current, winner)
			if err != nil {
				return err
			}
			report.Entries = append(report.Entries, rows...)
		}
		if replayBuild {
			start := time.Now()
			r, err := e.replayWeapons(winner, fromProto(snap.OpeningPair), current)
			if err != nil {
				return err
			}
			r.Seconds = time.Since(start).Seconds()
			report.Replay = &r
		}
	}
	return saveTarget(dir, "audit.json", report)
}
