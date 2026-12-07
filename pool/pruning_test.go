package pool

import (
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

func TestEnchantCandidates(t *testing.T) {
	db := fromJSON(t, &adapter.ItemDatabase{}, `{
		"items": [
			{"id":1,"phase":1,"type":"ItemTypeHead"},
			{"id":2,"phase":1,"type":"ItemTypeChest"},
			{"id":3,"phase":1,"type":"ItemTypeWeapon","weaponType":"WeaponTypeSword","handType":"HandTypeOneHand"},
			{"id":4,"phase":1,"type":"ItemTypeWeapon","weaponType":"WeaponTypeStaff","handType":"HandTypeTwoHand"},
			{"id":5,"phase":1,"type":"ItemTypeWeapon","weaponType":"WeaponTypeOffHand","handType":"HandTypeOffHand"},
			{"id":6,"phase":1,"type":"ItemTypeRanged","rangedWeaponType":"RangedWeaponTypeWand"}
		],
		"enchants": [
			{"effectId":1,"phase":1,"type":"ItemTypeHead","extraTypes":["ItemTypeChest"]},
			{"effectId":2,"phase":2,"type":"ItemTypeHead"},
			{"effectId":3,"type":"ItemTypeHead"},
			{"effectId":4,"phase":1,"type":"ItemTypeHead","classAllowlist":["ClassRogue"]},
			{"effectId":5,"phase":1,"type":"ItemTypeWeapon"},
			{"effectId":6,"phase":1,"type":"ItemTypeWeapon","enchantType":"EnchantTypeTwoHand"},
			{"effectId":7,"phase":1,"type":"ItemTypeWeapon","enchantType":"EnchantTypeOffHand"},
			{"effectId":8,"phase":1,"type":"ItemTypeWeapon","enchantType":"EnchantTypeShield"},
			{"effectId":9,"phase":1,"type":"ItemTypeRanged"},
			{"effectId":10,"phase":1,"type":"ItemTypeHead","classAllowlist":["ClassMage"]}
		]
	}`)
	catalog := &config.Catalog{CurrentPhase: 1, Scenarios: []config.Scenario{{
		Spec: "mage", Builds: []config.TalentBuild{{Settings: fromJSON(t, &adapter.Settings{}, `{"player":{"class":"ClassMage"}}`)}},
	}}}
	pools, err := build(catalog, adapter.Presets{FS: fixtureFiles()}, db, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	p := pools["mage"]
	want := map[int32][]int32{1: {1, 10}, 2: {1}, 3: {5}, 4: {5, 6}, 5: {7}, 6: nil}
	seen := make(map[int32]bool)
	for slot, items := range p.BySlot {
		for _, item := range items {
			id := item.Key().ID
			seen[id] = true
			var effects []int32
			for _, enchant := range p.EnchantsFor(slot, item) {
				effects = append(effects, enchant.GetEffectId())
			}
			if !slices.Equal(effects, want[id]) {
				t.Errorf("enchants for %s item %d = %v, want %v", slot, id, effects, want[id])
			}
		}
	}
	if len(seen) != len(want) {
		t.Fatalf("checked %d items, want %d", len(seen), len(want))
	}
}

func TestPossibleSetItemsRequireLegalSlotAssignment(t *testing.T) {
	settings := fromJSON(t, &adapter.Settings{}, `{"player":{"class":"ClassRogue"}}`)
	rules, err := (adapter.Presets{FS: fixtureFiles()}).EquipmentRules()
	if err != nil {
		t.Fatal(err)
	}
	equip, err := rules.ForSpec("rogue", settings)
	if err != nil {
		t.Fatal(err)
	}
	db := fromJSON(t, &adapter.ItemDatabase{}, `{"items":[
		{"id":1,"setId":10,"type":"ItemTypeFinger","unique":true},
		{"id":2,"setId":11,"type":"ItemTypeFinger","limitCategory":8},
		{"id":3,"setId":11,"type":"ItemTypeTrinket","limitCategory":8},
		{"id":4,"setId":11,"type":"ItemTypeHead","limitCategory":8},
		{"id":5,"setId":12,"type":"ItemTypeFinger","unique":true},
		{"id":6,"setId":12,"type":"ItemTypeFinger","unique":true},
		{"id":7,"setId":12,"type":"ItemTypeFinger","unique":true},
		{"id":8,"setId":13,"type":"ItemTypeFinger","unique":true},
		{"id":9,"setId":13,"type":"ItemTypeTrinket","unique":true}
	]}`)
	var items []*Item
	for _, gear := range db.GetItems() {
		items = append(items, &Item{Gear: gear, SuffixID: 1}, &Item{Gear: gear, SuffixID: 2})
	}
	p := forSpec(items, equip)
	files := fixtureFiles()
	files["sim/common/forever/item_sets_auto_gen.go"].Data = []byte(`package forever
func registerSets() {
	shared.NewParsedItemSet(12, "Two-piece set", nil, map[int32][]int32{3: {120}, 2: {121}})
	shared.NewParsedItemSet(13, "Three-piece set", nil, map[int32][]int32{3: {130}})
}
`)
	tracking, err := (adapter.Presets{FS: files}).TrackItems()
	if err != nil {
		t.Fatal(err)
	}
	p.SetBonusPieces = tracking.SetBonusPieces
	if got := slices.Sorted(maps.Keys(p.PossibleSetItems())); !slices.Equal(got, []int32{5, 6, 7}) {
		t.Fatalf("possible set pieces = %v, want [5 6 7]", got)
	}
}
