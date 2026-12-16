package results

import (
	"reflect"
	"testing"

	"github.com/safetybelt/forever-bis/search"
)

func TestWarningsFromNonWinningBuild(t *testing.T) {
	item := func(id int32, name string) search.Item {
		return search.Item{ID: id, Name: name, UnsimulatedEffect: true}
	}
	alternative := item(1, "Alternative only")
	alternative.Identical = []search.IdenticalItem{{ID: 2, Name: "Identical only", UnsimulatedEffect: true}}
	paired := item(3, "Paired only")
	comparison := &search.BuildComparison{
		Alternatives: map[string][]search.Alternative{"ItemSlotMainHand": {{Item: alternative, PairedWith: &paired}}},
		Restricted:   []search.RestrictedOption{{Best: &search.Alternative{Item: item(4, "Restricted only")}}},
		Ties:         []search.Set{{Gear: []search.Item{item(5, "Tie only")}}},
		Races:        []search.RaceResult{{Gear: search.Set{Gear: []search.Item{item(6, "Race only")}}}},
	}
	key := listKey{"mage", DPS}
	lists := map[listKey]search.Result{key: {
		BuildSearch: search.BuildSearch{Build: "fire"},
		Builds:      []search.BuildResult{{ID: "fire"}, {ID: "arcane", BuildComparison: comparison}},
	}}
	got := buildWarnings(lists, nil).UnsimulatedEffects
	var names []string
	for _, warning := range got {
		names = append(names, warning.Name)
		if !reflect.DeepEqual(warning.Results, []Use{Use(key)}) {
			t.Errorf("%s: unexpected uses %v", warning.Name, warning.Results)
		}
	}
	want := []string{"Alternative only", "Identical only", "Paired only", "Restricted only", "Tie only", "Race only"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("non-winning build warnings: got %v, want %v", names, want)
	}
}
