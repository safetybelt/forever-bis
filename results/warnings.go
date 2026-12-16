package results

import (
	"cmp"
	"github.com/safetybelt/forever-bis/adapter"
	"maps"
	"slices"

	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/search"
)

type Warnings struct {
	SchemaVersion      int                 `json:"schema_version"`
	UnsimulatedEffects []EffectWarning     `json:"unsimulated_effects"`
	KnownIssues        map[string][]string `json:"known_issues"`
}

type EffectWarning struct {
	adapter.ItemAppearance
	ID       int32  `json:"id"`
	SuffixID int32  `json:"random_suffix_id"`
	Name     string `json:"name"`
	Results  []Use  `json:"results"`
}

type Use struct {
	Spec string `json:"spec"`
	List List   `json:"list"`
}

func buildWarnings(lists map[listKey]search.Result, known map[string][]string) Warnings {
	warnings := Warnings{SchemaVersion: schemaVersion, UnsimulatedEffects: []EffectWarning{}, KnownIssues: make(map[string][]string)}
	maps.Copy(warnings.KnownIssues, known)
	items := make(map[pool.ItemKey]EffectWarning)
	for _, key := range sortedLists(lists) {
		visitItems(lists[key], func(item search.Item) {
			if !item.UnsimulatedEffect {
				return
			}
			id := itemKey(item)
			warning, ok := items[id]
			if !ok {
				warning = EffectWarning{ItemAppearance: item.ItemAppearance, ID: item.ID, SuffixID: item.SuffixID, Name: item.Name}
			}
			use := Use(key)
			if len(warning.Results) == 0 || warning.Results[len(warning.Results)-1] != use {
				warning.Results = append(warning.Results, use)
			}
			items[id] = warning
		})
	}
	for _, id := range slices.SortedFunc(maps.Keys(items), func(a, b pool.ItemKey) int {
		return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.SuffixID, b.SuffixID))
	}) {
		warnings.UnsimulatedEffects = append(warnings.UnsimulatedEffects, items[id])
	}
	return warnings
}

func visitItems(result search.Result, each func(search.Item)) {
	visit := func(item search.Item) {
		each(item)
		for _, member := range item.Identical {
			each(search.Item{ItemAppearance: member.ItemAppearance, ID: member.ID, SuffixID: member.SuffixID, Name: member.Name, UnsimulatedEffect: member.UnsimulatedEffect})
		}
	}
	set := func(s search.Set) {
		for _, item := range s.Gear {
			visit(item)
		}
	}
	alt := func(a search.Alternative) {
		visit(a.Item)
		if a.PairedWith != nil {
			visit(*a.PairedWith)
		}
	}
	buildSearch := func(build search.BuildSearch) {
		set(build.Best)
		for _, tie := range build.Ties {
			set(tie)
		}
		for _, slot := range slices.Sorted(maps.Keys(build.Alternatives)) {
			for _, alternative := range build.Alternatives[slot] {
				alt(alternative)
			}
		}
		for _, option := range build.Restricted {
			if option.Best != nil {
				alt(*option.Best)
			}
		}
		for _, without := range build.Without {
			set(without.Best)
		}
	}
	buildSearch(result.BuildSearch)
	for _, build := range result.Builds {
		set(build.Best)
		for _, without := range build.Without {
			set(without.Best)
		}
	}
	for _, race := range result.Races {
		set(race.Gear)
		for _, item := range race.Unavailable {
			visit(item)
		}
	}
	if result.OtherRace != nil {
		buildSearch(search.BuildSearch{Best: result.OtherRace.Best, Ties: result.OtherRace.Ties, Without: result.OtherRace.Without})
	}
}
