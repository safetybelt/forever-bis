package results

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/search"
)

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
			check(t, before, after, ItemChange{"waist", "alternative", NewItem, nil, &ref})
			check(t, after, before, ItemChange{"waist", "alternative", ResultChange, &ref, nil})

			old := group(7, "Protection", member)
			cur := group(8, "Strength", member)
			changed := ref
			changed.Enchant, changed.EnchantName = 8, "Strength"
			parentBefore := &ItemRef{ID: 2, Enchant: 7, EnchantName: "Protection"}
			parentAfter := &ItemRef{ID: 2, Enchant: 8, EnchantName: "Strength"}
			memberChange := ItemChange{"waist", "alternative", ResultChange, &ref, &changed}
			if parentKind == "bis" {
				check(t, old, cur, memberChange, ItemChange{"waist", "bis", ResultChange, parentBefore, parentAfter})
			} else {
				check(t, old, cur, ItemChange{"waist", "alternative", ResultChange, parentBefore, parentAfter}, memberChange)
			}
		})
	}
}
