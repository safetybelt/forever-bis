package adapter

import (
	"cmp"
	"slices"

	"github.com/wowsims/forever/sim/core"
	"github.com/wowsims/forever/sim/core/proto"
)

type Enchant = proto.UIEnchant
type UnitStats = proto.UnitStats

func StatsForEnchant(enchant *Enchant) GearStats {
	stats := enchant.GetUnitStats()
	return GearStats{
		Stats: stats.GetStats(), PseudoStats: stats.GetPseudoStats(),
		WeaponDamageMin: enchant.GetWeaponDamage(), WeaponDamageMax: enchant.GetWeaponDamage(),
	}
}

func HasEnchantEffect(id int32) bool { return core.HasEnchantEffect(id) }

// AvailableEnchants returns the pinned enchant rows available to the class in
// this phase. The rows carry their required profession for loadout validation.
func (r EquipRules) AvailableEnchants(db *ItemDatabase, phase int) []*Enchant {
	var result []*Enchant
	for _, enchant := range db.GetEnchants() {
		if enchant.GetPhase() <= 0 || int(enchant.GetPhase()) > phase || enchant.GetEffectId() <= 0 {
			continue
		}
		if classes := enchant.GetClassAllowlist(); len(classes) != 0 && !slices.Contains(classes, r.class) {
			continue
		}
		result = append(result, enchant)
	}
	slices.SortStableFunc(result, func(a, b *Enchant) int {
		return cmp.Or(cmp.Compare(a.GetEffectId(), b.GetEffectId()), cmp.Compare(a.GetType(), b.GetType()),
			cmp.Compare(a.GetItemId(), b.GetItemId()), cmp.Compare(a.GetSpellId(), b.GetSpellId()))
	})
	return result
}

// EnchantApplies checks the base and extra item types and weapon restrictions.
func EnchantApplies(enchant *Enchant, item *GearItem) bool {
	if item.GetType() != enchant.GetType() && !slices.Contains(enchant.GetExtraTypes(), item.GetType()) {
		return false
	}
	switch item.GetWeaponType() {
	case proto.WeaponType_WeaponTypeShield:
		return enchant.GetEnchantType() == proto.EnchantType_EnchantTypeShield
	case proto.WeaponType_WeaponTypeOffHand:
		return enchant.GetEnchantType() == proto.EnchantType_EnchantTypeOffHand
	}
	switch enchant.GetEnchantType() {
	case proto.EnchantType_EnchantTypeShield, proto.EnchantType_EnchantTypeOffHand:
		return false
	case proto.EnchantType_EnchantTypeTwoHand:
		return IsTwoHanded(item)
	case proto.EnchantType_EnchantTypeStaff:
		return item.GetWeaponType() == proto.WeaponType_WeaponTypeStaff
	}
	if item.GetType() == proto.ItemType_ItemTypeRanged {
		switch item.GetRangedWeaponType() {
		case proto.RangedWeaponType_RangedWeaponTypeBow, proto.RangedWeaponType_RangedWeaponTypeCrossbow,
			proto.RangedWeaponType_RangedWeaponTypeGun:
			return enchant.GetType() == proto.ItemType_ItemTypeRanged
		case proto.RangedWeaponType_RangedWeaponTypeWand:
			return enchant.GetType() != proto.ItemType_ItemTypeRanged
		default:
			return false
		}
	}
	return true
}
