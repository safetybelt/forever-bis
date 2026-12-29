package search

import (
	"cmp"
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
	as, bs := adapter.StatsForEnchant(a), adapter.StatsForEnchant(b)
	for _, pair := range [][2][]float64{{as.Stats, bs.Stats}, {as.PseudoStats, bs.PseudoStats}} {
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
	ids := e.variants[slot][item.Gear.Id]
	if id, ok := e.handEnchants[slot][item.Key()]; ok {
		ids = []int32{id}
	} else if ids == nil {
		// A preset dagger can be available without having survived pruning.
		ids = e.enchantVariants(slot, item, remaining(e.all.enchants[slot][item.Gear.Id]))
	}
	for _, id := range ids {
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
		g[adapter.OffHand] = piece{}
		choices = append(choices, g)
		for _, o := range off {
			choices = append(choices, e.swaps(g, adapter.OffHand, o)...)
		}
	}
	return choices
}

func (e *engine) bestStatEnchant(slot adapter.ItemSlot, item *pool.Item, options []*adapter.Enchant) int32 {
	var best int32
	var score float64
	for _, en := range options {
		if adapter.HasEnchantEffect(en.EffectId) {
			continue
		}
		value := e.weights.Score(slot, item.Gear, adapter.StatsForEnchant(en))
		if value > score || value == score && best == 0 {
			best, score = en.EffectId, value
		}
	}
	return best
}

func (e *engine) enchantVariants(slot adapter.ItemSlot, item *pool.Item, options []*adapter.Enchant) []int32 {
	best := e.bestStatEnchant(slot, item, options)
	var allowed []int32
	for _, en := range options {
		if slices.Contains(e.effects[slot], en.EffectId) && !slices.Contains(allowed, en.EffectId) {
			allowed = append(allowed, en.EffectId)
		}
	}
	return append([]int32{best}, allowed...)
}

// Partners are ordered by pruning score, with kept-pool order breaking ties.
// A unique-equipped conflict can make the first choice unavailable.
func (e *engine) preparePartners() {
	e.partners = map[adapter.ItemSlot][]piece{}
	for _, slot := range []adapter.ItemSlot{adapter.MainHand, adapter.OffHand} {
		scores := map[pool.ItemKey]float64{}
		for _, it := range e.selected.BySlot[slot] {
			if adapter.IsTwoHanded(it.Gear) {
				continue
			}
			scores[it.Key()] = e.weights.Score(slot, it.Gear, it.Stats)
			enchant := e.bestStatEnchant(slot, it, remaining(e.all.enchants[slot][it.Gear.Id]))
			e.partners[slot] = append(e.partners[slot], piece{it.Key(), enchant})
		}
		slices.SortStableFunc(e.partners[slot], func(a, b piece) int { return cmp.Compare(scores[b.ItemKey], scores[a.ItemKey]) })
	}
}

func otherHand(slot adapter.ItemSlot) adapter.ItemSlot {
	if slot == adapter.MainHand {
		return adapter.OffHand
	}
	return adapter.MainHand
}

// Fill an incompatible or empty hand with its highest weighted wearable partner.
func (e *engine) withPartner(g loadout, slot adapter.ItemSlot) loadout {
	if slot != adapter.MainHand && slot != adapter.OffHand {
		return g
	}
	other := otherHand(slot)
	if e.twoHand(g) {
		if slot == adapter.MainHand {
			return g
		}
	} else if g[other].ID != 0 {
		return g
	}
	if e.partners == nil {
		e.preparePartners()
	}
	original := g
	for _, partner := range e.partners[other] {
		g[other] = partner
		if _, ok := e.pair(g); ok && e.all.legal(g, e.limit) {
			return g
		}
	}
	return original
}

func (e *engine) setupSwaps(start loadout, slot adapter.ItemSlot, item *pool.Item) []loadout {
	if slot == adapter.MainHand || slot == adapter.OffHand {
		start = e.withPartner(e.all.swapItem(start, slot, item), slot)
	}
	return e.swaps(start, slot, item)
}

func (e *engine) prepareScreens(start loadout) error {
	restoreStage := adapter.StageScope("enchant screen")
	defer restoreStage()
	e.preparePartners()
	e.handEnchants = nil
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
				g = e.withPartner(g, slot)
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
			e.variants[slot][id] = e.enchantVariants(slot, item, options[id])
		}
	}
	e.refinementStage("weapon screen")
	e.hands = map[adapter.ItemSlot][]*pool.Item{}
	e.handEnchants = map[adapter.ItemSlot]map[pool.ItemKey]int32{}
	for _, slot := range []adapter.ItemSlot{adapter.MainHand, adapter.OffHand, adapter.Ranged} {
		e.handEnchants[slot] = map[pool.ItemKey]int32{}
		for _, twoHand := range []bool{false, true} {
			if twoHand && slot != adapter.MainHand {
				continue
			}
			var swaps []loadout
			for _, item := range e.selected.BySlot[slot] {
				if (slot == adapter.MainHand && adapter.IsTwoHanded(item.Gear)) != twoHand {
					continue
				}
				swaps = append(swaps, e.setupSwaps(start, slot, item)...)
			}
			if e.singletons != nil {
				e.singletons.activeScreens = e.singletons.screens[slot]
			}
			rows, err := e.rankDistinct(slot, swaps, e.policy.Search.WeaponsPerHand, e.rankWith, enchantEquivalence{})
			if e.singletons != nil {
				e.singletons.activeScreens = nil
			}
			if err != nil {
				return err
			}
			for _, row := range rows {
				p := row.gear[slot]
				e.handEnchants[slot][p.ItemKey] = p.enchant
			}
		}
		for _, item := range e.selected.BySlot[slot] {
			if _, kept := e.handEnchants[slot][item.Key()]; kept || e.selected.EffectPass[slot][item.Gear.Id] || item.Gear.GetSetId() != 0 || item.Gear.GetSetName() != "" {
				e.hands[slot] = append(e.hands[slot], item)
			}
		}
	}
	return nil
}
