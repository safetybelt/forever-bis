package adapter

import (
	"slices"

	"github.com/wowsims/forever/sim/core/proto"
	"google.golang.org/protobuf/reflect/protopath"
	"google.golang.org/protobuf/reflect/protorange"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const auditedEnchantPin = "262e1ca1ebcdb3a54d3c3b2c10f4478accab5def"

// At 262e1ca1 the generated and handwritten sim/common/{forever,classic}
// listeners register under the effect ID and/or the following spell ID.
// TestInactiveEnchantPin guards their static channels and the implementation pin.
var weaponProcSpells = map[int32]int32{
	36: 6297, 803: 13897, 912: 13907, 1894: 20005, 1898: 20004, 1900: 20007,
	43: 9784, 463: 9782, 1704: 16624, 8217: 1248806,
}

// InactiveWeaponEnchants identifies effects equivalent to no enchant in this
// solo ranking. The caller must retain a legal equivalent loadout and exclude
// a hand proc also worn on the ranged weapon (the proc mask includes both).
func InactiveWeaponEnchants(pin string, s *Settings, slot ItemSlot) map[int32]bool {
	if pin != auditedEnchantPin {
		return nil
	}
	if slot != MainHand && slot != OffHand && slot != Ranged {
		return nil
	}
	p := s.GetPlayer()
	if p.GetDatabase() != nil || p.GetEnableItemSwap() || p.GetRotation().GetType() != proto.APLRotation_TypeAPL {
		return nil
	}
	// sim/core/versus.go infers Demon from Satyr only if no mob type is set.
	targets := s.GetEncounter().GetTargets()
	noDemons := len(targets) > 0 && !slices.ContainsFunc(targets, func(t *Target) bool {
		return t == nil || t.MobType == proto.MobType_MobTypeDemon ||
			(t.MobType == proto.MobType_MobTypeUnknown && t.CreatureFamily == proto.CreatureFamily_CreatureFamilySatyr)
	})
	// These plain targets have no custom AI. With no tank, environment.go
	// assigns no victim for their swings. A zero swing speed disables autos.
	noBlocks := len(targets) > 0 && !slices.ContainsFunc(targets, func(t *Target) bool {
		return t == nil || (t.Id != 0 && t.Id != 31146) || (t.SwingSpeed > 0 && len(s.GetTanks()) != 0)
	})

	// These agents never enable player auto-attacks. sim/core/procs.go then
	// intersects each weapon manager's mask with ranged only. Pets have
	// their own managers. Elemental Shaman, for example, enables melee.
	noHandProcs := slot != Ranged && (p.GetWarlock() != nil || p.GetMage() != nil ||
		p.GetDpsPriest() != nil || p.GetBalanceDruid() != nil)
	inactive := map[int32]bool{}
	for id := range weaponProcSpells {
		var dormant bool
		switch id {
		case 8217:
			// Revelation returns before registering anything for these classes.
			dormant = p.Class == proto.Class_ClassWarrior || p.Class == proto.Class_ClassRogue
		case 43, 463, 1704:
			dormant = slot == OffHand && noBlocks
		case 912:
			dormant = noDemons || noHandProcs
		case 36, 803, 1894, 1898, 1900:
			dormant = noHandProcs
		}
		if dormant {
			inactive[id] = true
		}
	}
	// Even a permanently dormant listener, spell or debuff can be queried
	// by an APL. Crusader also registers two StatBuffAuras on construction.
	err := protorange.Range(p.Rotation.ProtoReflect(), func(path protopath.Values) error {
		m, ok := path.Index(-1).Value.Interface().(protoreflect.Message)
		if !ok {
			return nil
		}
		switch v := m.Interface().(type) {
		case *proto.APLActionCustomRotation:
			clear(inactive)
			return protorange.Terminate
		case *proto.ActionID:
			for id, spell := range weaponProcSpells {
				// RegisterPerSourceSpells tags derived spells (e.g. Vampiric
				// Embrace healing from Lifestealing) with the source spell ID.
				if id != 8217 && (v.GetSpellId() == id || v.GetSpellId() == spell || v.GetTag() == spell) {
					delete(inactive, id)
				}
			}
		case *proto.APLActionActivateAllStatBuffProcAuras, *proto.APLValueAllItemStatProcsActive,
			*proto.APLValueAnyItemStatProcsActive, *proto.APLValueAnyItemStatProcsAvailable,
			*proto.APLValueItemProcsMinRemainingTime, *proto.APLValueItemProcsMaxRemainingICD,
			*proto.APLValueNumEquippedStatProcItems:
			delete(inactive, 1900)
		}
		return nil
	})
	if err != nil {
		return nil
	}
	return inactive
}
