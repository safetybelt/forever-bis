package pool

import (
	"encoding/json"
	"io/fs"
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

// Fixture databases contain only main-database items.
func build(catalog *config.Catalog, upstream adapter.Presets, db *adapter.ItemDatabase, asOf time.Time) (map[string]Pool, error) {
	cooldowns := map[int32]int32{}
	for _, i := range db.Items {
		cooldowns[i.Id] = adapter.TrinketCooldownSeconds(i)
	}
	return buildPools(catalog, upstream, db, cooldowns, asOf)
}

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
		items map[adapter.ItemSlot]ItemKey
		err   string
	}{
		{"repeat unique ring", rogue, map[adapter.ItemSlot]ItemKey{slots["Finger1"]: {ID: 1}, slots["Finger2"]: {ID: 1}}, "unique-equipped"},
		{"repeat ordinary ring", rogue, map[adapter.ItemSlot]ItemKey{slots["Finger1"]: {ID: 2}, slots["Finger2"]: {ID: 2}}, ""},
		{"cross-slot category", rogue, map[adapter.ItemSlot]ItemKey{slots["Finger1"]: {ID: 3}, slots["Trinket1"]: {ID: 4}}, "unique category"},
		{"different unique items", rogue, map[adapter.ItemSlot]ItemKey{slots["Finger1"]: {ID: 1}, slots["Finger2"]: {ID: 3}}, ""},
		{"wrong slot", rogue, map[adapter.ItemSlot]ItemKey{slots["Trinket2"]: {ID: 1}}, "not available"},
		{"two-hander with off-hand", mage, map[adapter.ItemSlot]ItemKey{adapter.MainHand: {ID: 14}, adapter.OffHand: {ID: 13}}, "two-handed"},
		{"two-hander with empty slot", mage, map[adapter.ItemSlot]ItemKey{adapter.MainHand: {ID: 14}, adapter.OffHand: {}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.pool.ValidateLoadout(tc.items)
			if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Errorf("ValidateLoadout() = %v, want %q", err, tc.err)
			}
		})
	}
}

func TestRandomSuffixPool(t *testing.T) {
	db := fromJSON(t, &adapter.ItemDatabase{}, `{
		"items": [
			{"id":1,"name":"Ring","type":"ItemTypeFinger","phase":1,"unique":true,"randomSuffixOptions":[12,11]},
			{"id":2,"name":"Band","type":"ItemTypeFinger","phase":1,"limitCategory":8,"randomSuffixOptions":[11,12]},
			{"id":3,"name":"Loop","type":"ItemTypeFinger","phase":1,"randomSuffixOptions":[11,12]},
			{"id":4,"name":"Sword","type":"ItemTypeWeapon","weaponType":"WeaponTypeSword","handType":"HandTypeOneHand",
			 "phase":1,"randomSuffixOptions":[12,11,11],"pseudoStats":[0,0,0,0,0.5],"scalingOptions":{"0":{
			 "randPropPoints":6,"stats":{"0":2},"weaponDamageMin":40,"weaponDamageMax":60,"unroundedDps":20,
			 "reducedCasterWeaponDamage":{"weaponDamageMin":30,"weaponDamageMax":45,"unroundedDps":15}}}},
			{"id":5,"name":"Future ring","type":"ItemTypeFinger","phase":2,"randomSuffixOptions":[11,12]}
		],
		"randomSuffixes": [
			{"id":11,"name":"of Power","unitStats":{"stats":[47500],"pseudoStats":[0,0,0,0,1.25]}},
			{"id":12,"name":"of Magic","unitStats":{"stats":[2500]},"reducedCasterDps":true}
		]
	}`)
	catalog := &config.Catalog{
		CurrentPhase: 1,
		Scenarios: []config.Scenario{
			{Spec: "rogue", Builds: []config.TalentBuild{{Settings: fromJSON(t, &adapter.Settings{}, `{"player":{"class":"ClassRogue"}}`)}}},
		},
	}
	upstream := adapter.Presets{FS: fixtureFiles()}
	asOf := time.Unix(1_700_604_800, 0)
	pools, err := build(catalog, upstream, db, asOf)
	if err != nil {
		t.Fatal(err)
	}
	p := pools["rogue"]
	for _, slot := range []adapter.ItemSlot{adapter.MainHand, adapter.OffHand} {
		items := p.BySlot[slot]
		if len(items) != 2 {
			t.Fatalf("%s: got %d candidates, want 2", slot, len(items))
		}
		for i, want := range []struct {
			id                     int32
			name                   string
			stat, pseudo, min, max float64
			dps                    float32
		}{
			{11, "of Power", 31, 1.75, 40, 60, 20},
			{12, "of Magic", 4, 0.5, 30, 45, 15},
		} {
			item := items[i]
			if item.Key() != (ItemKey{ID: 4, SuffixID: want.id}) || item.SuffixName != want.name || item.DisplayName != "Sword "+want.name {
				t.Errorf("%s: candidate %d = %+v", slot, i, item)
			}
			stats := item.Stats
			if stats.Stats[0] != want.stat || stats.PseudoStats[4] != want.pseudo || stats.WeaponDamageMin != want.min ||
				stats.WeaponDamageMax != want.max || stats.UnroundedDPS != want.dps {
				t.Errorf("%s: candidate %d stats = %+v, want %+v", slot, i, stats, want)
			}
		}
	}
	var rings []adapter.ItemSlot
	for _, slot := range slices.Sorted(maps.Keys(p.BySlot)) {
		if strings.HasPrefix(slot.String(), "ItemSlotFinger") {
			rings = append(rings, slot)
			var keys []ItemKey
			for _, item := range p.BySlot[slot] {
				keys = append(keys, item.Key())
			}
			if want := []ItemKey{{1, 11}, {1, 12}, {2, 11}, {2, 12}, {3, 11}, {3, 12}}; !slices.Equal(keys, want) {
				t.Errorf("%s candidates = %v, want %v", slot, keys, want)
			}
		}
	}
	if len(rings) != 2 {
		t.Fatalf("got %d ring slots, want 2", len(rings))
	}
	for _, tc := range []struct {
		name  string
		first ItemKey
		other ItemKey
		err   string
	}{
		{"unique across suffixes", ItemKey{1, 11}, ItemKey{1, 12}, "unique-equipped item 1"},
		{"shared category across suffixes", ItemKey{2, 11}, ItemKey{2, 12}, "unique category 8"},
		{"ordinary across suffixes", ItemKey{3, 11}, ItemKey{3, 12}, ""},
		{"omitted suffix", ItemKey{ID: 3}, ItemKey{}, "item 3 with suffix 0 is not available"},
		{"unlisted suffix", ItemKey{3, 13}, ItemKey{}, "item 3 with suffix 13 is not available"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := p.ValidateLoadout(map[adapter.ItemSlot]ItemKey{rings[0]: tc.first, rings[1]: tc.other})
			if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Errorf("ValidateLoadout() = %v, want %q", err, tc.err)
			}
		})
	}

	db.Items[0].RandomSuffixOptions = []int32{11, 99}
	if pools, err := build(catalog, upstream, db, asOf); pools != nil || err == nil ||
		!strings.Contains(err.Error(), "item 1 (Ring) references unknown random suffix 99") {
		t.Errorf("build with missing suffix = %v, %v", pools, err)
	}
}

func TestLoadoutCategoryAllowsTwoPieces(t *testing.T) {
	slots := []adapter.ItemSlot{adapter.Ranged, adapter.MainHand, adapter.OffHand}
	p := Pool{BySlot: map[adapter.ItemSlot][]*Item{}}
	gear := map[adapter.ItemSlot]ItemKey{}
	for i, slot := range slots {
		item := &Item{Gear: &adapter.GearItem{Id: int32(i + 1), LimitCategory: 7, LimitQuantity: 2}}
		p.BySlot[slot] = []*Item{item}
		gear[slot] = item.Key()
		err := p.ValidateLoadout(gear)
		if i < 2 && err != nil {
			t.Fatalf("%d pieces should fit: %v", i+1, err)
		}
		if i == 2 && (err == nil || !strings.Contains(err.Error(), "unique category 7 exceeds its limit of 2")) {
			t.Fatalf("third piece: got %v", err)
		}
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
	t.Run("availability at the pin", func(t *testing.T) {
		// Read the main file independently of the adapter's split and the
		// upstream loader, which merges both databases.
		data, err := fs.ReadFile(upstream.FS, "assets/database/db.bin")
		if err != nil {
			t.Fatal(err)
		}
		mainDB := &adapter.ItemDatabase{}
		if err := pb.Unmarshal(data, mainDB); err != nil {
			t.Fatal(err)
		}
		allowed := make(map[int32]bool)
		for _, item := range mainDB.Items {
			allowed[item.GetId()] = true
		}
		for _, override := range catalog.ItemOverrides {
			allowed[override.ItemID] = override.Action == "include"
		}
		enchants := make(map[int32][]*adapter.Enchant)
		for _, enchant := range mainDB.Enchants {
			id := enchant.GetEffectId()
			enchants[id] = append(enchants[id], enchant)
		}
		for _, scenario := range catalog.Scenarios {
			p := pools[scenario.Spec]
			for slot, items := range p.BySlot {
				for _, item := range items {
					if !allowed[item.Gear.GetId()] {
						t.Fatalf("%s %s: unavailable item %d", scenario.Spec, slot, item.Gear.GetId())
					}
				}
			}
			foundShared := false
			for slot, options := range p.Enchants {
				for _, option := range options {
					id := option.GetEffectId()
					if !slices.ContainsFunc(enchants[id], func(row *adapter.Enchant) bool { return pb.Equal(row, option) }) {
						t.Fatalf("%s %s: enchant %d (%s) has no matching main record", scenario.Spec, slot, id, option.GetName())
					}
					// Minor Deflect has both a main and a leftover record.
					foundShared = foundShared || id == 924
				}
			}
			if !foundShared {
				t.Errorf("%s: missing main enchant with shared effect ID 924", scenario.Spec)
			}
		}
	})
	t.Run("long cooldowns leave the search pool", func(t *testing.T) {
		for _, slot := range []adapter.ItemSlot{adapter.Trinket1, adapter.Trinket2} {
			p := pools["mage"]
			if !slices.ContainsFunc(p.LongCooldown[slot], func(i *Item) bool { return i.Gear.Id == 16022 }) || slices.ContainsFunc(p.BySlot[slot], func(i *Item) bool { return i.OnUseCooldownSeconds >= 1200 }) {
				t.Fatalf("incorrect cooldown partition in %s", slot)
			}
		}
	})
	t.Run("pinned set bonus threshold", func(t *testing.T) {
		// The pinned Embrace of the Viper table has bonuses at two and three pieces.
		const viperSetID = 162
		if got := pools["rogue"].SetBonusPieces[viperSetID]; got != 2 {
			t.Fatalf("Embrace of the Viper first bonus requires %d pieces, want 2", got)
		}
	})
	for _, spec := range slices.Sorted(maps.Keys(pools)) {
		p := pools[spec]
		if len(p.BySlot) == 0 {
			t.Errorf("%s has an empty pool", spec)
		}
		for slot, items := range p.BySlot {
			var last ItemKey
			counts := make(map[*adapter.GearItem]int)
			for _, item := range items {
				key := item.Key()
				if compareItemKeys(last, key) >= 0 {
					t.Fatalf("%s %s: unordered or duplicate item %+v", spec, slot, key)
				}
				last = key
				options := item.Gear.GetRandomSuffixOptions()
				if len(options) == 0 && key.SuffixID != 0 || len(options) > 0 && !slices.Contains(options, key.SuffixID) {
					t.Fatalf("%s %s: invalid suffix on item %+v", spec, slot, key)
				}
				counts[item.Gear]++
				if len(item.Sources) == 0 || slices.ContainsFunc(item.Sources, func(s adapter.ItemSource) bool { return s.Category == "" }) {
					t.Fatalf("%s item %+v has no source category", spec, key)
				}
			}
			for item, count := range counts {
				if want := max(1, len(item.GetRandomSuffixOptions())); count != want {
					t.Fatalf("%s %s: %d candidates for item %d, want %d", spec, slot, count, item.GetId(), want)
				}
			}
		}
	}
	t.Run("force include leftover item", func(t *testing.T) {
		forced := *catalog
		forced.ItemOverrides = append(slices.Clone(catalog.ItemOverrides), config.ItemOverride{ItemID: 35, Action: "include"})
		withOverride, err := Build(&forced, upstream, time.Unix(1_796_592_000, 0))
		if err != nil {
			t.Fatal(err)
		}
		isBentStaff := func(row *Item) bool { return row.Gear.GetId() == 35 }
		if !slices.ContainsFunc(withOverride["mage"].BySlot[adapter.MainHand], isBentStaff) {
			t.Error("force-included leftover Bent Staff missing from mage pool")
		}
	})
	t.Run("pinned profession restrictions", func(t *testing.T) {
		phaseTwo := *catalog
		phaseTwo.CurrentPhase = 2
		pools, err := Build(&phaseTwo, upstream, time.Unix(1_796_592_000, 0))
		if err != nil {
			t.Fatal(err)
		}
		items := make(map[int32]*Item)
		for _, p := range pools {
			for _, candidates := range p.BySlot {
				for _, item := range candidates {
					items[item.Gear.GetId()] = item
				}
			}
		}
		for _, want := range []struct {
			id, setID  int32
			profession string
		}{
			{14152, 0, "Tailoring"},   // Robe of the Archmage
			{14153, 0, "Tailoring"},   // Robe of the Void
			{14154, 0, "Tailoring"},   // Truefaith Vestments
			{19682, 421, "Tailoring"}, // Bloodvine Garb
			{19688, 442, "Leatherworking"},
			{19693, 444, "Blacksmithing"},
		} {
			item := items[want.id]
			flag := Restriction{Kind: ProfessionRestriction, Profession: want.profession, SetID: want.setID}
			if item == nil || !slices.Contains(item.Restrictions, flag) {
				t.Errorf("item %d = %+v, want profession %s for set %d with no skill rank", want.id, item, want.profession, want.setID)
			}
		}
	})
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
			{"id":4,"firstSeen":1700604800},
			{"effect":1,"spell":2831,"firstSeen":1700604800}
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

func TestLongCooldownThreshold(t *testing.T) {
	p := Pool{BySlot: map[adapter.ItemSlot][]*Item{}}
	for _, slot := range []adapter.ItemSlot{adapter.Trinket1, adapter.Trinket2} {
		for _, seconds := range []int32{0, 900, 1200, 1800, 14400} {
			p.BySlot[slot] = append(p.BySlot[slot], &Item{OnUseCooldownSeconds: seconds})
		}
	}
	p.separateLongCooldown(1200)
	for _, slot := range []adapter.ItemSlot{adapter.Trinket1, adapter.Trinket2} {
		kept, side := p.BySlot[slot], p.LongCooldown[slot]
		if len(kept) != 2 || kept[1].OnUseCooldownSeconds != 900 || len(side) != 3 || side[0].OnUseCooldownSeconds != 1200 {
			t.Errorf("incorrect threshold in %s: %v, %v", slot, kept, side)
		}
	}
}
