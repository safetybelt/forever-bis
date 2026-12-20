package adapter

import (
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"

	"github.com/wowsims/forever/sim/core"
	"github.com/wowsims/forever/sim/core/proto"
)

type ItemSlot = proto.ItemSlot

const (
	MainHand = proto.ItemSlot_ItemSlotMainHand
	OffHand  = proto.ItemSlot_ItemSlotOffHand
	Ranged   = proto.ItemSlot_ItemSlotRanged
	Trinket1 = proto.ItemSlot_ItemSlotTrinket1
	Trinket2 = proto.ItemSlot_ItemSlotTrinket2
)

// TrinketCooldownSeconds reads the longest own on-use cooldown. Shared
// category timers do not determine whether an item is usable each fight.
func TrinketCooldownSeconds(item *GearItem) int32 {
	if item.GetType() != proto.ItemType_ItemTypeTrinket {
		return 0
	}
	var ms int32
	for _, effect := range item.GetItemEffects() {
		ms = max(ms, effect.GetOnUse().GetCooldownMs())
	}
	return ms / 1000
}

func IsRingOrTrinketSlot(slot ItemSlot) bool {
	switch slot {
	case proto.ItemSlot_ItemSlotFinger1, proto.ItemSlot_ItemSlotFinger2,
		proto.ItemSlot_ItemSlotTrinket1, proto.ItemSlot_ItemSlotTrinket2:
		return true
	}
	return false
}

const capabilitiesFile = "ui/sim/player/classes/capabilities_auto_gen.ts"

type EquipmentRules struct {
	armor     map[string]string
	weapons   map[string]string
	ranged    map[string]string
	dualWield map[string]bool
}

// EquipmentRules reads the pinned gear picker's generated capability tables.
func (p Presets) EquipmentRules() (EquipmentRules, error) {
	data, err := fs.ReadFile(p.FS, capabilitiesFile)
	if err != nil {
		return EquipmentRules{}, err
	}
	rules, err := parseEquipmentRules(string(data))
	if err != nil {
		return EquipmentRules{}, fmt.Errorf("%s: %w", capabilitiesFile, err)
	}
	return rules, nil
}

var classRow = regexp.MustCompile(`^\[Class\.(\w+)\]:\s*\[(.*)\],$`)

func readClassTable(data, name string) (map[string]string, error) {
	body, err := generatedTSBlock(data, name, "{", "};")
	if err != nil {
		return nil, err
	}
	rows := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(body), "\n") {
		row := classRow.FindStringSubmatch(strings.TrimSpace(line))
		if row == nil || proto.Class_value[row[1]] == 0 {
			return nil, fmt.Errorf("unrecognized %s capability row %q", name, line)
		}
		if _, exists := rows[row[1]]; exists {
			return nil, fmt.Errorf("duplicate %s row for %s", name, row[1])
		}
		rows[row[1]] = row[2]
	}
	return rows, nil
}

func parseEquipmentRules(data string) (EquipmentRules, error) {
	armor, err := readClassTable(data, "CLASS_ARMOR_TYPES")
	if err != nil {
		return EquipmentRules{}, err
	}
	weapons, err := readClassTable(data, "CLASS_WEAPON_TYPES")
	if err != nil {
		return EquipmentRules{}, err
	}
	ranged, err := readClassTable(data, "CLASS_RANGED_WEAPON_TYPES")
	if err != nil {
		return EquipmentRules{}, err
	}
	body, err := generatedTSBlock(data, "SPEC_CAN_DUAL_WIELD", "([", "])")
	if err != nil {
		return EquipmentRules{}, err
	}
	dualWield := make(map[string]bool)
	for value := range strings.SplitSeq(body, ",") {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		name, ok := strings.CutPrefix(value, "Spec.")
		if !ok || proto.Spec_value[name] == 0 {
			return EquipmentRules{}, fmt.Errorf("unrecognized dual-wield spec %q", value)
		}
		dualWield[strings.ToLower(strings.TrimPrefix(name, "Spec"))] = true
	}
	return EquipmentRules{armor, weapons, ranged, dualWield}, nil
}

type EquipRules struct {
	class     proto.Class
	armor     map[proto.ArmorType]bool
	weapons   map[proto.WeaponType]bool // The value indicates two-handed proficiency.
	ranged    map[proto.RangedWeaponType]bool
	dualWield bool
}

var weaponRow = regexp.MustCompile(`\{\s*weaponType:\s*WeaponType\.(\w+),\s*canUseTwoHand:\s*(true|false)\s*\}`)

// ForSpec resolves the equip capabilities for the class of a validated scenario.
func (r EquipmentRules) ForSpec(spec string, settings *Settings) (EquipRules, error) {
	class := settings.GetPlayer().GetClass()
	name := class.String()
	armor, err := readCapabilityList[proto.ArmorType](r.armor, name, "ArmorType.", proto.ArmorType_value)
	if err != nil {
		return EquipRules{}, err
	}
	ranged, err := readCapabilityList[proto.RangedWeaponType](r.ranged, name, "RangedWeaponType.", proto.RangedWeaponType_value)
	if err != nil {
		return EquipRules{}, err
	}
	row, ok := r.weapons[name]
	if !ok || strings.Trim(weaponRow.ReplaceAllString(row, ""), " ,\t") != "" {
		return EquipRules{}, fmt.Errorf("invalid weapon capabilities for %s", name)
	}
	weapons := make(map[proto.WeaponType]bool)
	for _, match := range weaponRow.FindAllStringSubmatch(row, -1) {
		weapon := proto.WeaponType(proto.WeaponType_value[match[1]])
		if weapon == proto.WeaponType_WeaponTypeUnknown {
			return EquipRules{}, fmt.Errorf("invalid weapon type %q for %s", match[1], name)
		}
		weapons[weapon] = match[2] == "true"
	}
	return EquipRules{class, armor, weapons, ranged, r.dualWield[strings.ReplaceAll(spec, "_", "")]}, nil
}

func readCapabilityList[T ~int32](rows map[string]string, class, prefix string, values map[string]int32) (map[T]bool, error) {
	row, ok := rows[class]
	if !ok {
		return nil, fmt.Errorf("missing %s capabilities for %s", strings.TrimSuffix(prefix, "."), class)
	}
	list := make(map[T]bool)
	if row == "" {
		return list, nil
	}
	for field := range strings.SplitSeq(row, ",") {
		name, ok := strings.CutPrefix(strings.TrimSpace(field), prefix)
		if !ok || values[name] == 0 {
			return nil, fmt.Errorf("invalid %s capability %q for %s", prefix, field, class)
		}
		list[T(values[name])] = true
	}
	return list, nil
}

// Slots returns the slots in which the spec can equip this item on its own.
func (r EquipRules) Slots(item *GearItem) []ItemSlot {
	allowed := item.GetClassAllowlist()
	if len(allowed) != 0 && !slices.Contains(allowed, r.class) {
		return nil
	}
	switch item.GetType() {
	case proto.ItemType_ItemTypeWeapon:
		return r.weaponSlots(item)
	case proto.ItemType_ItemTypeFinger:
		return []ItemSlot{proto.ItemSlot_ItemSlotFinger1, proto.ItemSlot_ItemSlotFinger2}
	case proto.ItemType_ItemTypeTrinket:
		return []ItemSlot{proto.ItemSlot_ItemSlotTrinket1, proto.ItemSlot_ItemSlotTrinket2}
	case proto.ItemType_ItemTypeRanged:
		if !r.ranged[item.GetRangedWeaponType()] {
			return nil
		}
	default:
		if armor := item.GetArmorType(); armor != proto.ArmorType_ArmorTypeUnknown && !r.armor[armor] {
			return nil
		}
	}
	// Single slots use the same name in the item type and slot enums.
	if slot, ok := proto.ItemSlot_value["ItemSlot"+strings.TrimPrefix(item.GetType().String(), "ItemType")]; ok {
		return []ItemSlot{ItemSlot(slot)}
	}
	return nil
}

func (r EquipRules) weaponSlots(item *GearItem) []ItemSlot {
	weapon := item.GetWeaponType()
	twoHand, ok := r.weapons[weapon]
	if !ok {
		return nil
	}
	switch item.GetHandType() {
	case proto.HandType_HandTypeMainHand:
		return []ItemSlot{MainHand}
	case proto.HandType_HandTypeTwoHand:
		if twoHand {
			return []ItemSlot{MainHand}
		}
	case proto.HandType_HandTypeOffHand:
		if r.dualWield || weapon == proto.WeaponType_WeaponTypeOffHand || weapon == proto.WeaponType_WeaponTypeShield {
			return []ItemSlot{OffHand}
		}
	case proto.HandType_HandTypeOneHand:
		if r.dualWield {
			return []ItemSlot{MainHand, OffHand}
		}
		return []ItemSlot{MainHand}
	}
	return nil
}

// MovesToEmptyMainHand mirrors EquipItem for a lone off-hand partner.
func MovesToEmptyMainHand(item *GearItem) bool {
	return item.GetHandType() == proto.HandType_HandTypeOneHand && item.GetWeaponType() != proto.WeaponType_WeaponTypeShield && item.GetWeaponType() != proto.WeaponType_WeaponTypeOffHand
}

func IsDagger(item *GearItem) bool { return item.GetWeaponType() == proto.WeaponType_WeaponTypeDagger }

func IsTwoHanded(item *GearItem) bool { return item.GetHandType() == proto.HandType_HandTypeTwoHand }

func IsWeapon(item *GearItem) bool {
	switch item.GetType() {
	case proto.ItemType_ItemTypeWeapon:
		return true
	case proto.ItemType_ItemTypeRanged:
		switch item.GetRangedWeaponType() {
		case proto.RangedWeaponType_RangedWeaponTypeBow, proto.RangedWeaponType_RangedWeaponTypeCrossbow,
			proto.RangedWeaponType_RangedWeaponTypeGun, proto.RangedWeaponType_RangedWeaponTypeThrown,
			proto.RangedWeaponType_RangedWeaponTypeWand:
			return true
		}
	}
	return false
}

// HasItemEffects protects game effects whose value is absent from the item's stat vector.
func HasItemEffects(item *GearItem) bool {
	return HasSimulatedEffect(item) ||
		len(item.GetAreaTypes()) != 0 || len(item.GetMobTypes()) != 0 || len(item.GetCreatureFamilies()) != 0
}

// HasSimulatedEffect distinguishes registered effects, procs and item effects from conditional stat tags.
func HasSimulatedEffect(item *GearItem) bool {
	return core.HasItemEffect(item.GetId()) || len(item.GetItemEffects()) != 0 || item.GetProcRate() != nil
}

type EffectTags struct {
	MobTypes         []proto.MobType
	CreatureFamilies []proto.CreatureFamily
	AreaTypes        []proto.AreaType
}

func ConditionalTags(item *GearItem) EffectTags {
	return EffectTags{item.GetMobTypes(), item.GetCreatureFamilies(), item.GetAreaTypes()}
}

func EncounterTags(encounter *proto.Encounter) EffectTags {
	tags := EffectTags{AreaTypes: encounter.GetAreaTypes()}
	for _, target := range encounter.GetTargets() {
		if t := target.GetMobType(); t != 0 {
			tags.MobTypes = append(tags.MobTypes, t)
		}
		if f := target.GetCreatureFamily(); f != 0 {
			tags.CreatureFamilies = append(tags.CreatureFamilies, f)
		}
	}
	return tags
}

func overlaps[T ~int32](a, b []T) bool {
	return slices.ContainsFunc(a, func(tag T) bool { return tag != 0 && slices.Contains(b, tag) })
}

func (tags EffectTags) Matches(encounter EffectTags) bool {
	return overlaps(tags.MobTypes, encounter.MobTypes) || overlaps(tags.CreatureFamilies, encounter.CreatureFamilies) || overlaps(tags.AreaTypes, encounter.AreaTypes)
}

// WeaponGroup distinguishes weapon skill and hand setups within an equip slot.
// A one-hand and a main-hand-only weapon compete as one-hand main hands.
type WeaponGroup struct {
	Hand   proto.HandType
	Type   proto.WeaponType
	Ranged proto.RangedWeaponType
}

func GroupWeapon(item *GearItem) WeaponGroup {
	hand := item.GetHandType()
	if hand == proto.HandType_HandTypeMainHand {
		hand = proto.HandType_HandTypeOneHand
	}
	return WeaponGroup{hand, item.GetWeaponType(), item.GetRangedWeaponType()}
}
