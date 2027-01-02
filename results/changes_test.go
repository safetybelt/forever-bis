package results

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/search"
)

func TestPublishedChallengerChanges(t *testing.T) {
	fixture := filepath.Join("..", "site", "fixtures", "dps-only")
	key := listKey{"mage", DPS}
	run, _, original, err := readSnapshot(fixture)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := func(edit func(map[string]any)) map[listKey]search.Result {
		t.Helper()
		dir := t.TempDir()
		if err := os.CopyFS(dir, os.DirFS(fixture)); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, key.path()))
		if err != nil {
			t.Fatal(err)
		}
		doc := readFixture[map[string]any](t, data)
		edit(doc)
		data, err = encode(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeFile(dir, key.path(), data); err != nil {
			t.Fatal(err)
		}
		_, _, lists, err := readSnapshot(dir)
		if err != nil {
			t.Fatal(err)
		}
		return lists
	}
	helm := func(doc map[string]any) map[string]any {
		other := doc["other_race_bis"].(map[string]any)
		return other["best"].(map[string]any)["gear"].([]any)[0].(map[string]any)
	}
	check := func(before, after map[listKey]search.Result, want ...ItemChange) {
		t.Helper()
		current := run
		current.RunID = "next"
		report := buildChanges(current, run, after, before)
		if err := (tree{}).add("changes.json", report); err != nil {
			t.Fatal(err)
		}
		if len(want) == 0 && len(report.Changes) == 0 {
			return
		}
		if len(report.Changes) != 1 || report.Changes[0].Spec != key.Spec || report.Changes[0].List != key.List {
			t.Fatalf("unexpected list changes: %+v", report)
		}
		if diff := cmp.Diff(want, report.Changes[0].Items); diff != "" {
			t.Fatalf("item changes (-want +got):\n%s", diff)
		}
	}
	ref := itemRef(original[key].OtherRace.Best.Gear[0])
	change := ItemChange{Race: "RaceTroll", Slot: "ItemSlotHead", Kind: "bis", Reason: ResultChange, Before: ref}
	replacement := *ref
	replacement.ID = 99
	change.After = &replacement
	check(original, snapshot(func(doc map[string]any) { helm(doc)["id"] = 99 }), change)
	enchanted := *ref
	enchanted.Enchant, enchanted.EnchantName = 1503, "Lesser Arcanum of Constitution"
	change.After = &enchanted
	check(original, snapshot(func(doc map[string]any) {
		helm(doc)["enchant"], helm(doc)["enchant_name"] = enchanted.Enchant, enchanted.EnchantName
	}), change)

	absent := snapshot(func(doc map[string]any) { delete(doc, "other_race_bis") })
	removed := change
	removed.After = nil
	added := change
	added.Before, added.After = nil, ref
	check(original, absent, removed)
	check(absent, original, added)
	added.Race = "RaceUndead"
	check(original, snapshot(func(doc map[string]any) {
		doc["other_race_bis"].(map[string]any)["race"] = added.Race
	}), removed, added)

	// Version 1 published independent challenger alternatives. Later lists can
	// preserve the very same item as a folded member of the challenger helm.
	legacy := snapshot(func(doc map[string]any) {
		doc["schema_version"] = 1
		delete(doc, "alternative_slots")
		row := doc["alternatives"].(map[string]any)[change.Slot].([]any)[1]
		doc["other_race_bis"].(map[string]any)["alternatives"] = map[string]any{change.Slot: []any{row}}
	})
	member := legacy[key].OtherRace.Alternatives[change.Slot][0].Item
	folded := snapshot(func(doc map[string]any) {
		helm(doc)["identical"] = []search.IdenticalItem{{ID: member.ID, Name: member.Name,
			ItemAppearance: member.ItemAppearance, Sources: member.Sources, Restrictions: member.Restrictions, Stats: member.Stats}}
	})
	check(legacy, folded)
	removed.Kind, removed.Before = "alternative", itemRef(member)
	check(folded, original, removed)
}

func TestCompareItemsFoldedPlacements(t *testing.T) {
	result := func(bis search.Item, alternatives ...search.Item) search.Result {
		var r search.Result
		bis.Slot = "waist"
		r.Best.Gear = []search.Item{bis}
		r.Alternatives = map[string][]search.Alternative{}
		for _, item := range alternatives {
			r.Alternatives["waist"] = append(r.Alternatives["waist"], search.Alternative{Item: item})
		}
		return r
	}
	check := func(t *testing.T, before, after search.Result, want ...ItemChange) {
		t.Helper()
		got := compareItems(before, after, ResultChange)
		if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
			t.Fatalf("item changes (-want +got):\n%s", diff)
		}
	}
	bis := search.Item{ID: 1, Enchant: 7}
	a := search.Item{ID: 2, Enchant: 7}
	b := search.Item{ID: 3, Enchant: 7}
	folded := bis
	folded.Identical = []search.IdenticalItem{{ID: 2}, {ID: 3}}
	t.Run("separate alternatives fold into BiS", func(t *testing.T) {
		check(t, result(bis, a, b), result(folded))
	})
	t.Run("alternative representative swaps", func(t *testing.T) {
		a.Identical = []search.IdenticalItem{{ID: b.ID}}
		b.Identical = []search.IdenticalItem{{ID: a.ID}}
		check(t, result(bis, a), result(bis, b))
	})

	member := search.IdenticalItem{ID: 4, SuffixID: 11, Name: "Belt of Agility",
		ItemAppearance: adapter.ItemAppearance{Quality: "rare", Icon: "belt"}, NewItem: true}
	ref := ItemRef{ID: member.ID, SuffixID: member.SuffixID, Name: member.Name,
		ItemAppearance: member.ItemAppearance, Enchant: 7, EnchantName: "Protection"}
	for _, parentKind := range []string{"bis", "alternative", "long cooldown alternative"} {
		t.Run(parentKind+" membership and enchant", func(t *testing.T) {
			group := func(enchant int32, enchantName string, members ...search.IdenticalItem) search.Result {
				parent := search.Item{ID: 2, Enchant: enchant, EnchantName: enchantName, Identical: members}
				if parentKind == "bis" {
					return result(parent)
				}
				r := result(bis, parent)
				if parentKind == "long cooldown alternative" {
					r.LongCooldownAlternatives, r.Alternatives = r.Alternatives, nil
				}
				return r
			}
			otherSuffix := member
			otherSuffix.SuffixID++
			before := group(7, "Protection", otherSuffix)
			after := group(7, "Protection", otherSuffix, member)
			check(t, before, after, ItemChange{"", "waist", "alternative", NewItem, nil, &ref})
			check(t, after, before, ItemChange{"", "waist", "alternative", ResultChange, &ref, nil})

			old := group(7, "Protection", member)
			cur := group(8, "Strength", member)
			changed := ref
			changed.Enchant, changed.EnchantName = 8, "Strength"
			parentBefore := &ItemRef{ID: 2, Enchant: 7, EnchantName: "Protection"}
			parentAfter := &ItemRef{ID: 2, Enchant: 8, EnchantName: "Strength"}
			memberChange := ItemChange{"", "waist", "alternative", ResultChange, &ref, &changed}
			if parentKind == "bis" {
				check(t, old, cur, memberChange, ItemChange{"", "waist", "bis", ResultChange, parentBefore, parentAfter})
			} else {
				check(t, old, cur, ItemChange{"", "waist", "alternative", ResultChange, parentBefore, parentAfter}, memberChange)
			}
		})
	}
}
