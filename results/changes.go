package results

import (
	"cmp"
	"maps"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/search"
)

type ChangeReason string

const (
	UpstreamChange ChangeReason = "upstream_change"
	ConfigChange   ChangeReason = "config_change"
	WeeklyFullRun  ChangeReason = "weekly_full_run"
	NewItem        ChangeReason = "new_item"
	ResultChange   ChangeReason = "result_change"
)

type Changes struct {
	SchemaVersion int          `json:"schema_version"`
	FirstRun      bool         `json:"first_run"`
	PreviousRun   string       `json:"previous_run,omitempty"`
	Changes       []ListChange `json:"changes"`
}

type ListChange struct {
	Spec         string            `json:"spec"`
	List         List              `json:"list"`
	Reason       ChangeReason      `json:"reason"`
	BeforeMetric *adapter.Estimate `json:"before_metric"`
	AfterMetric  *adapter.Estimate `json:"after_metric"`
	Items        []ItemChange      `json:"items"`
}

type ItemChange struct {
	Race   string       `json:"race,omitempty"` // Empty for the default set and historical reports.
	Slot   string       `json:"slot"`
	Kind   string       `json:"kind"`
	Reason ChangeReason `json:"reason"`
	Before *ItemRef     `json:"before"`
	After  *ItemRef     `json:"after"`
}

type ItemRef struct {
	adapter.ItemAppearance
	ID          int32  `json:"id"`
	SuffixID    int32  `json:"random_suffix_id"`
	Name        string `json:"name"`
	Enchant     int32  `json:"enchant"`
	EnchantName string `json:"enchant_name,omitempty"`
}

func itemKey(item search.Item) pool.ItemKey {
	return pool.ItemKey{ID: item.ID, SuffixID: item.SuffixID}
}

func itemRef(item search.Item) *ItemRef {
	if item.ID == 0 {
		return nil
	}
	return &ItemRef{ItemAppearance: item.ItemAppearance, ID: item.ID, SuffixID: item.SuffixID, Name: item.Name, Enchant: item.Enchant, EnchantName: item.EnchantName}
}

func changeReason(current, previous Run) ChangeReason {
	switch {
	case current.ChangeReason != "":
		return current.ChangeReason
	case current.UpstreamCommit != previous.UpstreamCommit:
		return UpstreamChange
	case current.CurrentPhase != previous.CurrentPhase ||
		!maps.Equal(current.FightProfileVersions, previous.FightProfileVersions) ||
		!maps.Equal(current.BuffProfileVersions, previous.BuffProfileVersions):
		return ConfigChange
	default:
		return ResultChange
	}
}

func buildChanges(current, previous Run, after, before map[listKey]search.Result) Changes {
	changes := Changes{SchemaVersion: schemaVersion, FirstRun: previous.RunID == "", PreviousRun: previous.RunID, Changes: []ListChange{}}
	if changes.FirstRun {
		return changes
	}
	keys := make(map[listKey]bool, len(after))
	for key := range before {
		keys[key] = true
	}
	for key := range after {
		keys[key] = true
	}
	reason := changeReason(current, previous)
	for _, key := range sortedLists(keys) {
		old, cur := before[key], after[key]
		oldMetric, curMetric := objective(key.List, old), objective(key.List, cur)
		items := compareItems(old, cur, reason)
		if len(items) == 0 && equalMetric(oldMetric, curMetric) {
			continue
		}
		changes.Changes = append(changes.Changes, ListChange{key.Spec, key.List, reason, oldMetric, curMetric, items})
	}
	return changes
}

func equalMetric(a, b *adapter.Estimate) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

type placement struct {
	race string
	slot string
	kind string
	pool.ItemKey
}

func placements(result search.Result) map[placement]search.Item {
	items := make(map[placement]search.Item)
	addPlacements(items, "", result.Best, result.Alternatives, result.LongCooldownAlternatives)
	if other := result.OtherRace; other != nil {
		addPlacements(items, other.Race, other.Best, other.Alternatives)
	}
	return items
}

func addPlacements(items map[placement]search.Item, race string, best search.Set, groups ...map[string][]search.Alternative) {
	// Folded members remain alternatives even when their parent is the BiS row.
	addMembers := func(slot string, parent search.Item) {
		for _, member := range parent.Identical {
			item := search.Item{
				ID: member.ID, SuffixID: member.SuffixID, Name: member.Name,
				ItemAppearance: member.ItemAppearance, NewItem: member.NewItem,
				Enchant: parent.Enchant, EnchantName: parent.EnchantName,
			}
			items[placement{race: race, slot: slot, kind: "alternative", ItemKey: itemKey(item)}] = item
		}
	}
	for _, item := range best.Gear {
		items[placement{race: race, slot: item.Slot, kind: "bis"}] = item
		addMembers(item.Slot, item)
	}
	for _, group := range groups {
		for slot, alternatives := range group {
			for _, candidate := range alternatives {
				items[placement{race: race, slot: slot, kind: "alternative", ItemKey: itemKey(candidate.Item)}] = candidate.Item
				addMembers(slot, candidate.Item)
			}
		}
	}
}

func compareItems(before, after search.Result, reason ChangeReason) []ItemChange {
	old, cur := placements(before), placements(after)
	keys := make(map[placement]bool, len(old)+len(cur))
	for key := range old {
		keys[key] = true
	}
	for key := range cur {
		keys[key] = true
	}
	items := []ItemChange{}
	for _, key := range slices.SortedFunc(maps.Keys(keys), comparePlacement) {
		a, b := old[key], cur[key]
		if itemKey(a) == itemKey(b) && a.Enchant == b.Enchant {
			continue
		}
		why := reason
		if b.NewItem && itemKey(a) != itemKey(b) {
			why = NewItem
		}
		items = append(items, ItemChange{key.race, key.slot, key.kind, why, itemRef(a), itemRef(b)})
	}
	return items
}

func comparePlacement(a, b placement) int {
	return cmp.Or(cmp.Compare(a.race, b.race), cmp.Compare(a.slot, b.slot), cmp.Compare(a.kind, b.kind), cmp.Compare(a.ID, b.ID), cmp.Compare(a.SuffixID, b.SuffixID))
}
