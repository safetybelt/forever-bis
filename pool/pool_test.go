package pool

import (
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"google.golang.org/protobuf/encoding/protojson"
	pb "google.golang.org/protobuf/proto"
)

func TestBuildFixture(t *testing.T) {
	db := fromJSON(t, &adapter.ItemDatabase{}, `{
		"items": [
			{"id": 2, "type": "ItemTypeFinger", "phase": 1},
			{"id": 1, "type": "ItemTypeFinger", "phase": 1, "unique": true},
			{"id": 3, "type": "ItemTypeFinger", "phase": 1, "limitCategory": 8},
			{"id": 4, "type": "ItemTypeTrinket", "phase": 1, "limitCategory": 8},
			{"id": 5, "type": "ItemTypeHead", "phase": 2},
			{"id": 6, "type": "ItemTypeHead", "phase": 2, "setId": 80},
			{"id": 7, "type": "ItemTypeHead", "phase": 1},
			{"id": 8, "type": "ItemTypeHead", "phase": 1, "classAllowlist": ["ClassMage"]},
			{"id": 9, "type": "ItemTypeChest", "phase": 1, "armorType": "ArmorTypeLeather"},
			{"id": 10, "type": "ItemTypeChest", "phase": 1, "armorType": "ArmorTypePlate"},
			{"id": 11, "type": "ItemTypeWeapon", "phase": 1, "weaponType": "WeaponTypeSword", "handType": "HandTypeOneHand"},
			{"id": 12, "type": "ItemTypeWeapon", "phase": 1, "weaponType": "WeaponTypeDagger", "handType": "HandTypeOffHand"},
			{"id": 13, "type": "ItemTypeWeapon", "phase": 1, "weaponType": "WeaponTypeOffHand", "handType": "HandTypeOffHand"},
			{"id": 14, "type": "ItemTypeWeapon", "phase": 1, "weaponType": "WeaponTypeStaff", "handType": "HandTypeTwoHand"},
			{"id": 15, "type": "ItemTypeRanged", "phase": 1, "rangedWeaponType": "RangedWeaponTypeWand"},
			{"id": 16, "type": "ItemTypeRanged", "phase": 1, "rangedWeaponType": "RangedWeaponTypeGun"},
			{"id": 17, "type": "ItemTypeUnknown", "phase": 1},
			{"id": 18, "type": "ItemTypeWeapon", "phase": 1, "weaponType": "WeaponTypeSword", "handType": "HandTypeTwoHand"},
			{"id": 19, "type": "ItemTypeWeapon", "phase": 1, "weaponType": "WeaponTypeAxe", "handType": "HandTypeMainHand"},
			{"id": 20, "type": "ItemTypeHead"}
		]
	}`)
	catalog := &config.Catalog{
		CurrentPhase: 1,
		ItemOverrides: []config.ItemOverride{
			{ItemID: 6, Action: "include"}, {ItemID: 7, Action: "exclude"}, {ItemID: 8, Action: "include"},
		},
		Scenarios: []config.Scenario{
			{Spec: "rogue", Builds: []config.TalentBuild{{Settings: fromJSON(t, &adapter.Settings{}, `{"player":{"class":"ClassRogue"}}`)}}},
			{Spec: "mage", Builds: []config.TalentBuild{{Settings: fromJSON(t, &adapter.Settings{}, `{"player":{"class":"ClassMage"}}`)}}},
		},
	}
	asOf := time.Unix(1_700_604_800, 0)
	pools, err := build(catalog, adapter.Presets{FS: fixtureFiles()}, db, asOf)
	if err != nil {
		t.Fatal(err)
	}
	for spec, want := range map[string]map[string][]int32{
		"mage": {
			"Head": {6, 8}, "Finger1": {1, 2, 3}, "Finger2": {1, 2, 3}, "Trinket1": {4}, "Trinket2": {4},
			"MainHand": {11, 14}, "OffHand": {13}, "Ranged": {15},
		},
		"rogue": {
			"Head": {6}, "Chest": {9}, "Finger1": {1, 2, 3}, "Finger2": {1, 2, 3}, "Trinket1": {4}, "Trinket2": {4},
			"MainHand": {11}, "OffHand": {11, 12, 13}, "Ranged": {16},
		},
	} {
		got := make(map[string][]int32)
		for slot, items := range pools[spec].BySlot {
			for _, item := range items {
				name := strings.TrimPrefix(slot.String(), "ItemSlot")
				got[name] = append(got[name], item.Gear.GetId())
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s pool = %v, want %v", spec, got, want)
		}
	}
	items := make(map[int32]*Item)
	for _, candidates := range pools["rogue"].BySlot {
		for _, item := range candidates {
			items[item.Gear.GetId()] = item
		}
	}
	for _, tc := range []struct {
		id           int32
		missing, new bool
	}{
		{1, true, true},    // The missing list and exactly one week old.
		{2, true, false},   // A manual proc and one second too old.
		{3, false, false},  // A future first-seen date.
		{4, false, true},   // First seen at the run timestamp.
		{6, true, false},   // A manual set bonus and no first-seen date.
		{9, false, false},  // No notices. Both false flags must still be written.
		{11, false, false}, // The same ID in the enchant list is irrelevant.
	} {
		item := items[tc.id]
		if item == nil || item.UnsimulatedEffect != tc.missing || item.NewItem != tc.new {
			t.Errorf("item %d = %+v, want missing=%t new=%t", tc.id, item, tc.missing, tc.new)
		}
	}
	encoded, err := json.Marshal(items[9])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"unsimulated_effect":false`) || !strings.Contains(string(encoded), `"new_item":false`) {
		t.Errorf("false flags missing in %s", encoded)
	}
	testLoadouts(t, pools["rogue"], pools["mage"])
}

func testLoadouts(t *testing.T, rogue, mage Pool) {
	t.Helper()
	slots := make(map[string]adapter.ItemSlot)
	for slot := range rogue.BySlot {
		slots[strings.TrimPrefix(slot.String(), "ItemSlot")] = slot
	}
	for _, tc := range []struct {
		name  string
		pool  Pool
		items map[adapter.ItemSlot]int32
		err   string
	}{
		{"repeat unique ring", rogue, map[adapter.ItemSlot]int32{slots["Finger1"]: 1, slots["Finger2"]: 1}, "unique-equipped"},
		{"repeat ordinary ring", rogue, map[adapter.ItemSlot]int32{slots["Finger1"]: 2, slots["Finger2"]: 2}, ""},
		{"cross-slot category", rogue, map[adapter.ItemSlot]int32{slots["Finger1"]: 3, slots["Trinket1"]: 4}, "unique category"},
		{"different unique items", rogue, map[adapter.ItemSlot]int32{slots["Finger1"]: 1, slots["Finger2"]: 3}, ""},
		{"wrong slot", rogue, map[adapter.ItemSlot]int32{slots["Trinket2"]: 1}, "not available"},
		{"two-hander with off-hand", mage, map[adapter.ItemSlot]int32{adapter.MainHand: 14, adapter.OffHand: 13}, "two-handed"},
		{"two-hander with empty slot", mage, map[adapter.ItemSlot]int32{adapter.MainHand: 14, adapter.OffHand: 0}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.pool.ValidateLoadout(tc.items)
			if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Errorf("ValidateLoadout() = %v, want %q", err, tc.err)
			}
		})
	}
}

func TestPinnedPools(t *testing.T) {
	upstream, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := config.Load(os.DirFS("../config"), upstream)
	if err != nil {
		t.Fatal(err)
	}
	pools, err := Build(catalog, upstream, time.Unix(1_796_592_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(pools) != len(catalog.Scenarios) {
		t.Fatalf("got %d pools for %d specs", len(pools), len(catalog.Scenarios))
	}
	for _, spec := range slices.Sorted(maps.Keys(pools)) {
		p := pools[spec]
		if len(p.BySlot) == 0 {
			t.Errorf("%s has an empty pool", spec)
		}
		for slot, items := range p.BySlot {
			var lastID int32
			for _, item := range items {
				if item.Gear.GetId() <= lastID {
					t.Fatalf("%s %s: unordered or duplicate item %d", spec, slot, item.Gear.GetId())
				}
				lastID = item.Gear.GetId()
				if len(item.Sources) == 0 || slices.ContainsFunc(item.Sources, func(s adapter.ItemSource) bool { return s.Category == "" }) {
					t.Fatalf("%s item %d has no source category", spec, lastID)
				}
			}
		}
	}
}

func fromJSON[T pb.Message](t *testing.T, message T, data string) T {
	t.Helper()
	if err := protojson.Unmarshal([]byte(data), message); err != nil {
		t.Fatal(err)
	}
	return message
}

func fixtureFiles() fstest.MapFS {
	return fstest.MapFS{
		"assets/database/item_first_seen.json": {Data: []byte(`[
			{"id":1,"firstSeen":1700000000},
			{"id":2,"firstSeen":1699999999},
			{"id":3,"firstSeen":1700604801},
			{"id":4,"firstSeen":1700604800}
		]`)},
		"ui/sim/constants/missing_effects_auto_gen.ts": {Data: []byte(`export const MISSING_ITEM_EFFECTS = new Map<number, string[]>([
	[
		1, // Unique ring
		["Item effect"],
	],
])
export const MISSING_ENCHANT_EFFECTS = new Map<number, string[]>([
	[
		11, // Unrelated enchant
		["Enchant effect"],
	],
])
export const MISSING_SET_BONUSES = new Map<number, Map<number, string[]>>([
])
`)},
		"sim/common/forever/stat_bonus_procs_auto_gen.go": {Data: []byte(`package forever
func register() {
	// TODO: Manual implementation required
	// {ItemID: 2, ItemName: "Ordinary ring"},

	// {ItemID: 9, ItemName: "Ordinary chest"},
}
`)},
		"sim/common/forever/item_sets_auto_gen.go": {Data: []byte(`package forever
func registerSets() {
	shared.NewParsedItemSet(80, "Fixture set", nil, map[int][]int{
		// TODO: Manual implementation required
		// 2: {100},
	})
}
`)},
		"ui/sim/player/classes/capabilities_auto_gen.ts": {Data: []byte(`export const CLASS_ARMOR_TYPES: Record<number, ArmorType[]> = {
	[Class.ClassMage]: [ArmorType.ArmorTypeCloth],
	[Class.ClassRogue]: [ArmorType.ArmorTypeLeather, ArmorType.ArmorTypeCloth],
};
export const CLASS_WEAPON_TYPES: Record<number, EligibleWeaponType[]> = {
	[Class.ClassMage]: [{ weaponType: WeaponType.WeaponTypeSword, canUseTwoHand: false }, { weaponType: WeaponType.WeaponTypeStaff, canUseTwoHand: true }, { weaponType: WeaponType.WeaponTypeOffHand, canUseTwoHand: false }],
	[Class.ClassRogue]: [{ weaponType: WeaponType.WeaponTypeSword, canUseTwoHand: false }, { weaponType: WeaponType.WeaponTypeDagger, canUseTwoHand: false }, { weaponType: WeaponType.WeaponTypeOffHand, canUseTwoHand: false }],
};
export const CLASS_RANGED_WEAPON_TYPES: Record<number, RangedWeaponType[]> = {
	[Class.ClassMage]: [RangedWeaponType.RangedWeaponTypeWand],
	[Class.ClassRogue]: [RangedWeaponType.RangedWeaponTypeGun],
};
export const SPEC_CAN_DUAL_WIELD = new Set<Spec>([
	Spec.SpecRogue,
]);
`)},
	}
}
