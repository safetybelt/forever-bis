// Package search finds and compares DPS equipment for a resolved scenario.
package search

import (
	"fmt"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/pool"
	pb "google.golang.org/protobuf/proto"
)

type piece struct {
	pool.ItemKey
	enchant int32
}

// A comparable value lets us deduplicate finalists without losing suffix or enchant.
type loadout [adapter.Ranged + 1]piece

func fromProto(spec *adapter.EquipmentSpec) (g loadout) {
	for i, item := range spec.GetItems()[:min(len(spec.GetItems()), len(g))] {
		g[i] = piece{pool.ItemKey{ID: item.GetId(), SuffixID: item.GetRandomSuffix()}, item.GetEnchant()}
	}
	return g
}

func (g loadout) equipment() *adapter.EquipmentSpec {
	items := make([]*adapter.ItemSpec, len(g))
	for slot, item := range g {
		items[slot] = &adapter.ItemSpec{Id: item.ID, RandomSuffix: item.SuffixID, Enchant: item.enchant}
	}
	return &adapter.EquipmentSpec{Items: items}
}

type catalog struct {
	pool.Pool
	items    [adapter.Ranged + 1]map[pool.ItemKey]*pool.Item
	enchants [adapter.Ranged + 1]map[int32][]*adapter.Enchant
}

func indexPool(full pool.Pool) catalog {
	c := catalog{Pool: full}
	for slot := range full.BySlot {
		c.indexSlot(slot)
	}
	return c
}

func (c *catalog) indexSlot(slot adapter.ItemSlot) {
	choices := c.BySlot[slot]
	c.items[slot] = make(map[pool.ItemKey]*pool.Item, len(choices))
	c.enchants[slot] = map[int32][]*adapter.Enchant{}
	for _, item := range choices {
		key := item.Key()
		c.items[slot][key] = item
		if _, ok := c.enchants[slot][key.ID]; !ok {
			c.enchants[slot][key.ID] = c.EnchantsFor(slot, item)
		}
	}
}

func (c *catalog) longCooldownReason(g loadout) string {
	for slot, p := range g {
		for _, item := range c.LongCooldown[adapter.ItemSlot(slot)] {
			if item.Key().ID == p.ID {
				return fmt.Sprintf("long-cooldown trinket %s (%d) in %s", item.DisplayName, p.ID, adapter.ItemSlot(slot))
			}
		}
	}
	return ""
}

type professions [2]adapter.Profession

type bonusLimit struct {
	name   string
	pieces int
}

func (c *catalog) legal(g loadout, limit bonusLimit) bool {
	keys := make(map[adapter.ItemSlot]pool.ItemKey, len(g))
	pieces := 0
	for i, item := range g {
		if item.ID == 0 {
			continue
		}
		keys[adapter.ItemSlot(i)] = item.ItemKey
		if limit.pieces > 0 {
			row := c.items[i][item.ItemKey]
			if row != nil && row.Gear.GetSetName() == limit.name {
				pieces++
			}
		}
	}
	return (limit.pieces == 0 || pieces < limit.pieces) && c.ValidateLoadout(keys) == nil
}

func (c *catalog) professions(g loadout, defaults professions) (professions, bool) {
	counts := map[int32]int{}
	for i, p := range g {
		if item := c.items[i][p.ItemKey]; item != nil {
			counts[item.Gear.GetSetId()]++
		}
	}
	var required []adapter.Profession
	for i, p := range g {
		item := c.items[i][p.ItemKey]
		if item == nil {
			continue
		}
		for _, r := range item.Restrictions {
			minimum := c.SetBonusPieces[r.SetID]
			if minimum == 0 {
				minimum = 2
			}
			if r.Kind != pool.ProfessionRestriction || (r.SetID != 0 && counts[r.SetID] < minimum) {
				continue
			}
			prof, known := adapter.ParseProfession(r.Profession)
			if !known {
				return professions{}, false
			}
			if !slices.Contains(required, prof) {
				required = append(required, prof)
			}
		}
		for _, enchant := range c.enchants[i][p.ID] {
			if p.enchant != 0 && enchant.GetEffectId() == p.enchant {
				prof := enchant.GetRequiredProfession()
				if prof != 0 && !slices.Contains(required, prof) {
					required = append(required, prof)
				}
				break
			}
		}
	}
	if len(required) > 2 {
		return professions{}, false
	}
	for _, prof := range defaults {
		if prof != 0 && !slices.Contains(required, prof) {
			required = append(required, prof)
		}
	}
	// The sim treats the two profession slots symmetrically. A canonical
	// order groups loadouts regardless of which gear slot required each one.
	required = required[:min(2, len(required))]
	slices.Sort(required)
	if len(required) == 2 && required[1] == defaults[0] {
		required[0], required[1] = required[1], required[0]
	}
	var pair professions
	copy(pair[:], required)
	return pair, true
}

func withGear(base *adapter.Settings, g loadout, pair professions) *adapter.Settings {
	s := pb.CloneOf(base)
	p := s.Player
	ranks := map[adapter.Profession]int32{p.Profession1: p.Prof1Rank, p.Profession2: p.Prof2Rank}
	p.Profession1, p.Profession2 = pair[0], pair[1]
	p.Prof1Rank, p.Prof2Rank = ranks[pair[0]], ranks[pair[1]]
	p.Equipment = g.equipment()
	return s
}

func (c *catalog) seed(start loadout, limit bonusLimit) loadout {
	var g loadout
	for i, p := range start {
		item := c.items[i][p.ItemKey]
		if item == nil {
			continue
		}
		if p.enchant != 0 && !slices.ContainsFunc(c.enchants[i][p.ID], func(e *adapter.Enchant) bool { return e.GetEffectId() == p.enchant }) {
			p.enchant = 0
		}
		g[i] = p
		if !c.legal(g, limit) {
			g[i] = piece{}
		}
	}
	return g
}

func (c *catalog) swapItem(g loadout, slot adapter.ItemSlot, item *pool.Item) loadout {
	if slot == adapter.MainHand && adapter.IsTwoHanded(item.Gear) {
		g[adapter.OffHand] = piece{}
	}
	enchant := g[slot].enchant
	g[slot] = piece{ItemKey: item.Key()}
	for _, option := range c.enchants[slot][item.Key().ID] {
		if option.GetEffectId() == enchant {
			g[slot].enchant = enchant
			break
		}
	}
	return g
}

func (c *catalog) swaps(g loadout, slot adapter.ItemSlot, item *pool.Item) []loadout {
	g = c.swapItem(g, slot, item)
	if slot == adapter.OffHand {
		main := c.items[adapter.MainHand][g[adapter.MainHand].ItemKey]
		if main != nil && adapter.IsTwoHanded(main.Gear) {
			return nil
		}
	}
	g[slot].enchant = 0
	swaps := []loadout{g}
	var last int32
	for _, e := range c.enchants[slot][item.Key().ID] {
		id := e.GetEffectId()
		if id != last {
			g[slot].enchant = id
			swaps = append(swaps, g)
			last = id
		}
	}
	return swaps
}
