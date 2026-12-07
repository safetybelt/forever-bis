package config

import "fmt"

// Pruning configures candidate budgets and the sim precision used to score gear.
type Pruning struct {
	ItemsPerSlot              int   `json:"items_per_slot"`
	ItemsPerRingOrTrinketSlot int   `json:"items_per_ring_or_trinket_slot"`
	SuffixesPerItem           int   `json:"suffixes_per_item"`
	StatWeightIterations      int32 `json:"stat_weight_iterations"`
}

func (p Pruning) Validate() error {
	if p.ItemsPerSlot <= 0 || p.ItemsPerRingOrTrinketSlot <= 0 || p.SuffixesPerItem <= 0 || p.StatWeightIterations < 2 {
		return fmt.Errorf("pruning requires positive item and suffix limits and at least two stat weight iterations")
	}
	return nil
}
