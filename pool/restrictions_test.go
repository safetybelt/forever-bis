package pool

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

func TestRestrictionFlags(t *testing.T) {
	db := fromJSON(t, &adapter.ItemDatabase{}, `{
		"items": [
			{"id":1,"type":"ItemTypeHead","phase":1,"bindType":"BindTypeOnEquip","factionRestriction":"FACTION_RESTRICTION_ALLIANCE_ONLY",
			 "sources":[{"soldBy":{"faction":"Horde"}}]},
			{"id":2,"type":"ItemTypeHead","phase":1,"factionRestriction":"FACTION_RESTRICTION_HORDE_ONLY"},
			{"id":3,"type":"ItemTypeHead","phase":1,
			 "sources":[{"quest":{"faction":"Alliance"}},{"soldBy":{"faction":"Alliance"}},{"rep":{"factionId":"Alliance"}}]},
			{"id":4,"type":"ItemTypeHead","phase":1,"sources":[{"quest":{"faction":"Alliance"}},{"soldBy":{}}]},
			{"id":5,"type":"ItemTypeHead","phase":1,"sources":[{"quest":{"faction":"Alliance"}},{}]},
			{"id":6,"type":"ItemTypeHead","phase":1,
			 "sources":[{"quest":{"faction":"Alliance"}},{"soldBy":{"faction":"Horde"}}]},
			{"id":7,"type":"ItemTypeHead","phase":1,"requiredProfession":"Tailoring"},
			{"id":8,"type":"ItemTypeHead","phase":1,"setId":421},
			{"id":9,"type":"ItemTypeHead","phase":1,"setId":441},
			{"id":10,"type":"ItemTypeHead","phase":1,"requiredProfession":"Tailoring","setId":421,
			 "factionRestriction":"FACTION_RESTRICTION_HORDE_ONLY","randomSuffixOptions":[11,12]},
			{"id":11,"type":"ItemTypeHead","phase":1,"bindType":"BindTypeOnPickup","sources":[{"soldBy":{"faction":"Horde"}}]},
			{"id":12,"type":"ItemTypeHead","phase":1,"bindType":"BindTypeOnEquip","sources":[{"soldBy":{"faction":"Horde"}}]}
		],
		"randomSuffixes": [{"id":11,"name":"of Power"},{"id":12,"name":"of Magic"}]
	}`)
	human, _ := adapter.ParseRace("RaceHuman")
	orc, _ := adapter.ParseRace("RaceOrc")
	undead, _ := adapter.ParseRace("RaceUndead")
	scenario := config.Scenario{
		Spec: "mage", DefaultRace: human, EligibleRaces: []adapter.Race{orc, human, undead},
		RaceFactions: map[adapter.Race]adapter.Faction{human: adapter.Alliance, orc: adapter.Horde, undead: adapter.Horde},
		Builds:       []config.TalentBuild{{Settings: fromJSON(t, &adapter.Settings{}, `{"player":{"class":"ClassMage","race":"RaceHuman"}}`)}},
	}
	catalog := &config.Catalog{
		CurrentPhase: 1,
		Scenarios:    []config.Scenario{scenario},
	}
	files := fixtureFiles()
	files["sim/common/forever/item_sets_auto_gen.go"].Data = []byte(`package forever
func registerSets() {
	shared.NewParsedProfessionItemSet(421, "Bloodvine Garb", proto.Profession_Tailoring, nil, nil)
	// TODO: Manual implementation required
	// shared.NewParsedProfessionItemSet(441, "Primal Batskin", proto.Profession_Leatherworking, nil, nil)
}
`)
	pools, err := build(catalog, adapter.Presets{FS: files}, db, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(pools) != 1 || len(pools[scenario.Spec].BySlot) != 1 {
		t.Fatalf("expected one spec pool with one slot, got %v", pools)
	}
	alliance := Restriction{Kind: FactionRestriction, Faction: adapter.Alliance}
	horde := Restriction{Kind: FactionRestriction, Faction: adapter.Horde}
	tailoring := Restriction{Kind: ProfessionRestriction, Profession: "Tailoring"}
	bloodvine := Restriction{Kind: ProfessionRestriction, Profession: "Tailoring", SetID: 421}
	want := map[int32][]Restriction{
		1: {alliance}, 2: {horde}, 3: {{Kind: FactionSourceRestriction, Faction: adapter.Alliance}},
		4: {}, 5: {}, 6: {}, 7: {tailoring}, 8: {bloodvine}, 9: {}, 10: {horde, tailoring, bloodvine},
		11: {{Kind: FactionSourceRestriction, Faction: adapter.Horde}},
		12: {},
	}
	excluded := map[int32][]adapter.Race{1: {orc, undead}, 2: {human}, 3: {orc, undead}, 10: {human}, 11: {human}}
	var keys []ItemKey
	var professionFlags []Restriction
	for _, items := range pools[scenario.Spec].BySlot {
		for _, item := range items {
			key := item.Key()
			keys = append(keys, key)
			if !reflect.DeepEqual(item.Restrictions, want[key.ID]) {
				t.Errorf("item %+v restrictions = %+v, want %+v", key, item.Restrictions, want[key.ID])
			}
			if got := item.FactionExcludedRaces(scenario); !slices.Equal(got, excluded[key.ID]) {
				t.Errorf("item %+v excludes races %v, want %v", key, got, excluded[key.ID])
			}
			if key.ID == 7 || key.ID == 8 {
				professionFlags = append(professionFlags, item.Restrictions...)
			}
		}
	}
	wantKeys := []ItemKey{{ID: 1}, {ID: 2}, {ID: 3}, {ID: 4}, {ID: 5}, {ID: 6}, {ID: 7}, {ID: 8}, {ID: 9}, {10, 11}, {10, 12}, {ID: 11}, {ID: 12}}
	if !slices.Equal(keys, wantKeys) {
		t.Fatalf("pool candidate keys = %v, want %v", keys, wantKeys)
	}
	encoded, err := json.Marshal(professionFlags)
	if err != nil {
		t.Fatal(err)
	}
	const wantJSON = `[{"kind":"profession","profession":"Tailoring"},{"kind":"profession","profession":"Tailoring","set_id":421}]`
	if string(encoded) != wantJSON {
		t.Errorf("profession restriction JSON = %s, want %s", encoded, wantJSON)
	}
}
