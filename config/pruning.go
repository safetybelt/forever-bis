package config

import (
	"fmt"
	"math"
	"strings"
)

type ForcedItem struct {
	ItemID int32  `json:"item_id"`
	Spec   string `json:"spec"`
	Reason string `json:"reason"`
}

// Pruning configures candidate budgets and the sim precision used to score gear.
type Pruning struct {
	DisableRelevanceFilters         bool         `json:"disable_relevance_filters,omitempty"`
	ItemsPerSlot                    int          `json:"items_per_slot"`
	ItemsPerRingOrTrinketSlot       int          `json:"items_per_ring_or_trinket_slot"`
	SuffixesPerItem                 int          `json:"suffixes_per_item"`
	StatWeightIterations            int32        `json:"stat_weight_iterations"`
	WeaponsPerGroup                 int          `json:"weapons_per_group"`
	EffectItemsPerSlot              int          `json:"effect_items_per_slot"`
	EffectItemsPerRingOrTrinketSlot int          `json:"effect_items_per_ring_or_trinket_slot"`
	EffectScreenErrorPct            float64      `json:"effect_screen_error_pct"`
	EffectConfirmIterations         int32        `json:"effect_confirm_iterations"`
	ForceKeep                       []ForcedItem `json:"force_keep"`
}

func (p Pruning) Validate() error {
	if p.ItemsPerSlot <= 0 || p.ItemsPerRingOrTrinketSlot <= 0 || p.SuffixesPerItem <= 0 || p.StatWeightIterations < 2 {
		return fmt.Errorf("pruning requires positive item and suffix limits and at least two stat weight iterations")
	}
	if min(p.WeaponsPerGroup, p.EffectItemsPerSlot, p.EffectItemsPerRingOrTrinketSlot) < 1 || !(p.EffectScreenErrorPct > 0) || math.IsInf(p.EffectScreenErrorPct, 0) {
		return fmt.Errorf("pruning requires positive weapon and effect limits and finite positive effect screen precision")
	}
	if p.EffectConfirmIterations <= 1 {
		return fmt.Errorf("pruning.effect_confirm_iterations must be greater than one")
	}
	for _, f := range p.ForceKeep {
		if f.ItemID < 1 || (f.Spec != "*" && !knownSpec(f.Spec)) || strings.TrimSpace(f.Reason) == "" {
			return fmt.Errorf("invalid pruning.force_keep entry %+v", f)
		}
	}
	return nil
}
