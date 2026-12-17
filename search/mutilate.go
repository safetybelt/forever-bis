package search

import (
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
)

type daggerPair struct {
	main, off *pool.Item
}

func (c *catalog) mutilateDaggers(spec string, b config.TalentBuild) *daggerPair {
	if spec != "rogue" || !slices.ContainsFunc(b.Talents.Picks, func(p config.TalentPick) bool {
		return p.Tree == "Assassination" && p.Name == "Mutilate" && p.Rank > 0
	}) {
		return nil
	}
	preset := fromProto(b.PresetGear)
	main := c.items[adapter.MainHand][preset[adapter.MainHand].ItemKey]
	off := c.items[adapter.OffHand][preset[adapter.OffHand].ItemKey]
	if main == nil || off == nil || !adapter.IsDagger(main.Gear) || !adapter.IsDagger(off.Gear) {
		return nil
	}
	return &daggerPair{main, off}
}

func (p *daggerPair) include(e *engine, parent loadout, ordinary []loadout) []loadout {
	if p == nil {
		return ordinary
	}
	const mh, oh = adapter.MainHand, adapter.OffHand
	for _, g := range ordinary {
		if g[mh].ItemKey == p.main.Key() && g[oh].ItemKey == p.off.Key() {
			// A local seed can change armor as well as weapons.
			g[mh], g[oh] = parent[mh], parent[oh]
			if g == parent {
				return ordinary
			}
		}
	}
	for _, main := range e.swaps(parent, mh, p.main) {
		ordinary = append(ordinary, e.swaps(main, oh, p.off)...)
	}
	return ordinary
}
