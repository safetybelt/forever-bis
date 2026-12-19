package adapter

import (
	"math"

	"github.com/wowsims/forever/sim/core/proto"
)

type RandomSuffix = proto.ItemRandomSuffix

// GearStats contains the item's own stats before character modifiers.
// Stats and PseudoStats are indexed by the corresponding protobuf enums.
type GearStats struct {
	Stats           []float64 `json:"stats"`
	PseudoStats     []float64 `json:"pseudo_stats,omitempty"`
	WeaponDamageMin float64   `json:"weapon_damage_min,omitempty"`
	WeaponDamageMax float64   `json:"weapon_damage_max,omitempty"`
	UnroundedDPS    float32   `json:"unrounded_dps,omitempty"`
}

// StatsForItem resolves the item's default scaling row and applies the suffix,
// if any. Compact database rows take precedence over the standalone fields.
func StatsForItem(item *GearItem, suffix *RandomSuffix) GearStats {
	base := item.GetScalingOptions()[0]
	suffixStats := suffix.GetUnitStats()
	points := item.GetRandPropPoints()
	result := GearStats{
		Stats:           make([]float64, len(proto.Stat_name)),
		PseudoStats:     make([]float64, max(len(item.GetPseudoStats()), len(suffixStats.GetPseudoStats()))),
		WeaponDamageMin: item.GetWeaponDamageMin(),
		WeaponDamageMax: item.GetWeaponDamageMax(),
	}
	if base == nil {
		copy(result.Stats, item.GetStats())
	} else {
		points = base.GetRandPropPoints()
		for stat, value := range base.GetStats() {
			result.Stats[stat] = value
		}
		result.WeaponDamageMin = base.GetWeaponDamageMin()
		result.WeaponDamageMax = base.GetWeaponDamageMax()
		result.UnroundedDPS = base.GetUnroundedDps()
	}
	for stat, allocation := range suffixStats.GetStats() {
		// Multiply before dividing so exact half points round correctly.
		result.Stats[stat] += math.Round(allocation * float64(points) / 10_000)
	}
	copy(result.PseudoStats, item.GetPseudoStats())
	for stat, value := range suffixStats.GetPseudoStats() {
		result.PseudoStats[stat] += value
	}
	if reduced := base.GetReducedCasterWeaponDamage(); suffix.GetReducedCasterDps() && reduced != nil {
		result.WeaponDamageMin = reduced.GetWeaponDamageMin()
		result.WeaponDamageMax = reduced.GetWeaponDamageMax()
		result.UnroundedDPS = reduced.GetUnroundedDps()
	}
	return result
}

func (s GearStats) NamedStats() map[string]float64 {
	result := map[string]float64{}
	for i, v := range s.Stats {
		if v != 0 {
			result[proto.Stat(i).String()] = v
		}
	}
	for i, v := range s.PseudoStats {
		if v != 0 {
			result[proto.PseudoStat(i).String()] = v
		}
	}
	return result
}
