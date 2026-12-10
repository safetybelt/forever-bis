package search

import (
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/pool"
)

// Compare each stat independently, including pseudo stats and flat weapon damage.
func dominates(a, b *adapter.Enchant) bool {
	if adapter.HasEnchantEffect(a.EffectId) || adapter.HasEnchantEffect(b.EffectId) || a.RequiredProfession != 0 && a.RequiredProfession != b.RequiredProfession || a.WeaponDamage < b.WeaponDamage {
		return false
	}
	better := a.WeaponDamage > b.WeaponDamage
	for _, pair := range [][2][]float64{{a.Stats, b.Stats}, {a.PseudoStats, b.PseudoStats}} {
		for i := range max(len(pair[0]), len(pair[1])) {
			var x, y float64
			if i < len(pair[0]) {
				x = pair[0][i]
			}
			if i < len(pair[1]) {
				y = pair[1][i]
			}
			if x < y {
				return false
			}
			better = better || x > y
		}
	}
	return better
}

func remaining(options []*adapter.Enchant) []*adapter.Enchant {
	var out []*adapter.Enchant
	for _, b := range options {
		if !slices.ContainsFunc(options, func(a *adapter.Enchant) bool { return dominates(a, b) }) {
			out = append(out, b)
		}
	}
	return out
}

func (e *engine) swaps(g loadout, slot adapter.ItemSlot, item *pool.Item) []loadout {
	if e.variants == nil {
		return e.all.swaps(g, slot, item)
	}
	g = e.all.swapItem(g, slot, item)
	if slot == adapter.OffHand && e.twoHand(g) {
		return nil
	}
	var choices []loadout
	for _, id := range e.variants[slot][item.Gear.Id] {
		g[slot].enchant = id
		choices = append(choices, g)
	}
	return choices
}

func (e *engine) twoHand(g loadout) bool {
	item := e.all.items[adapter.MainHand][g[adapter.MainHand].ItemKey]
	return item != nil && adapter.IsTwoHanded(item.Gear)
}

func (e *engine) weaponPairs(start loadout, main, off []*pool.Item) []loadout {
	choices := []loadout{start}
	mains := []loadout{start}
	for _, m := range main {
		mains = append(mains, e.swaps(start, adapter.MainHand, m)...)
	}
	for _, g := range mains {
		choices = append(choices, g)
		if e.twoHand(g) {
			continue
		}
		for _, o := range off {
			choices = append(choices, e.swaps(g, adapter.OffHand, o)...)
		}
	}
	return choices
}

func (e *engine) prepareScreens(start loadout) error {
	restoreStage := adapter.StageScope("enchant screen")
	defer restoreStage()
	if e.effects == nil {
		e.effects = map[adapter.ItemSlot][]int32{}
	}
	e.variants = map[adapter.ItemSlot]map[int32][]int32{}
	for i := range start {
		slot := adapter.ItemSlot(i)
		options := map[int32][]*adapter.Enchant{}
		var swaps []loadout
		seen := map[int32]bool{}
		for _, item := range e.selected.BySlot[slot] {
			id := item.Gear.Id
			if _, ok := options[id]; ok {
				continue
			}
			options[id] = remaining(e.all.enchants[slot][id])
			for _, en := range options[id] {
				if !adapter.HasEnchantEffect(en.EffectId) || seen[en.EffectId] {
					continue
				}
				g := start
				if !slices.ContainsFunc(e.all.enchants[slot][g[slot].ID], func(a *adapter.Enchant) bool { return a.EffectId == en.EffectId }) {
					g = e.all.swapItem(g, slot, item)
				}
				if slot == adapter.OffHand && e.twoHand(g) {
					g[adapter.MainHand] = piece{}
				}
				g[slot].enchant = en.EffectId
				swaps = append(swaps, g)
				seen[en.EffectId] = true
			}
		}
		effectLimit := e.policy.Search.EffectEnchantsPerSlot
		if slot == adapter.MainHand || slot == adapter.OffHand || slot == adapter.Ranged {
			effectLimit = e.policy.Search.WeaponEffectEnchantsPerSlot
		}
		effects, screened := e.effects[slot]
		if !screened && len(swaps) > 0 && effectLimit > 0 {
			rows, err := e.rankWith(swaps, int32(effectLimit))
			if err != nil {
				return err
			}
			for _, r := range rows {
				effects = append(effects, r.gear[slot].enchant)
			}
		}
		e.effects[slot] = effects
		e.variants[slot] = map[int32][]int32{}
		for _, item := range e.selected.BySlot[slot] {
			id := item.Gear.Id
			if _, ok := e.variants[slot][id]; ok {
				continue
			}
			var best int32
			var score float64
			var allowed []int32
			for _, en := range options[id] {
				if adapter.HasEnchantEffect(en.EffectId) {
					if slices.Contains(effects, en.EffectId) && !slices.Contains(allowed, en.EffectId) {
						allowed = append(allowed, en.EffectId)
					}
					continue
				}
				value := e.weights.Score(slot, item.Gear, adapter.GearStats{Stats: en.Stats, PseudoStats: en.PseudoStats, WeaponDamageMin: en.WeaponDamage, WeaponDamageMax: en.WeaponDamage})
				if value > score || value == score && best == 0 {
					score, best = value, en.EffectId
				}
			}
			e.variants[slot][id] = append([]int32{best}, allowed...)
		}
	}
	adapter.SimulationStage("weapon screen")
	e.hands = map[adapter.ItemSlot][]*pool.Item{}
	for _, slot := range []adapter.ItemSlot{adapter.MainHand, adapter.OffHand, adapter.Ranged} {
		items := e.selected.BySlot[slot]
		if len(items) == 0 {
			continue
		}
		seed := start
		if slot == adapter.OffHand && e.twoHand(seed) {
			seed[adapter.MainHand] = piece{}
		}
		var swaps []loadout
		for _, item := range items {
			swaps = append(swaps, e.swaps(seed, slot, item)...)
		}
		rows, err := e.rankWith(swaps, int32(e.policy.Search.WeaponsPerHand))
		if err != nil {
			return err
		}
		kept := map[pool.ItemKey]bool{}
		for _, row := range rows {
			kept[row.gear[slot].ItemKey] = true
		}
		for _, item := range items {
			if kept[item.Key()] || adapter.HasItemEffects(item.Gear) || item.Gear.GetSetId() != 0 || item.UnsimulatedEffect {
				e.hands[slot] = append(e.hands[slot], item)
			}
		}
	}
	return nil
}
