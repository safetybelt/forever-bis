package adapter

import (
	"fmt"
	"math"
	"slices"

	"github.com/wowsims/forever/sim/core/proto"
	pb "google.golang.org/protobuf/proto"
)

type GearWeights struct {
	Stats, PseudoStats []float64
}

type MetricWeights struct {
	DPS, TPS, TMI                GearWeights
	DPSStdev, TPSStdev, TMIStdev GearWeights
	StatsToWeigh                 []proto.Stat
	PseudoStatsToWeigh           []proto.PseudoStat
	convertedDodge               bool
}

// WeightedPseudoStats includes the flat dodge weight derived from dodge rating
// when gear supplies it, in addition to the pseudo-stats upstream weighed directly.
func (w MetricWeights) WeightedPseudoStats() []proto.PseudoStat {
	if w.convertedDodge {
		return append(slices.Clip(w.PseudoStatsToWeigh), proto.PseudoStat_PseudoStatDodgePercent)
	}
	return w.PseudoStatsToWeigh
}

// MeasureGearWeights scores the supplied stat space at the player's current
// equipment. The raw weights preserve the direction of each metric.
func MeasureGearWeights(scenarioID string, settings *Settings, iterations int32, gear []GearStats) (MetricWeights, error) {
	if settings.GetPlayer() == nil || settings.GetEncounter() == nil {
		return MetricWeights{}, fmt.Errorf("stat weights require a player and encounter")
	}
	raid := SoloRaidRequest(settings, iterations)
	req := &StatWeightsRequest{
		Player: settings.GetPlayer(), Raid: raid.Raid, Tanks: raid.Raid.GetTanks(),
		Encounter: raid.Encounter, SimOptions: raid.SimOptions,
	}
	dodge, err := selectGearStats(req, gear)
	if err != nil {
		return MetricWeights{}, err
	}
	result := StatWeights(scenarioID, req)
	if failure := result.GetError(); failure != nil {
		return MetricWeights{}, fmt.Errorf("stat weights: %s", failure.GetMessage())
	}
	var dodgePerRating float64
	if dodge {
		dodgePerRating, err = measureDodgeConversion(raid)
		if err != nil {
			return MetricWeights{}, err
		}
	}
	weights := MetricWeights{StatsToWeigh: req.StatsToWeigh, PseudoStatsToWeigh: req.PseudoStatsToWeigh, convertedDodge: dodge}
	for _, metric := range []struct {
		target *GearWeights
		values *proto.UnitStats
	}{
		{&weights.DPS, result.GetDps().GetWeights()},
		{&weights.DPSStdev, result.GetDps().GetWeightsStdev()},
		{&weights.TPS, result.GetTps().GetWeights()},
		{&weights.TPSStdev, result.GetTps().GetWeightsStdev()},
		{&weights.TMI, result.GetTmi().GetWeights()},
		{&weights.TMIStdev, result.GetTmi().GetWeightsStdev()},
	} {
		if len(metric.values.GetStats()) != len(proto.Stat_name) || len(metric.values.GetPseudoStats()) != len(proto.PseudoStat_name) {
			return MetricWeights{}, fmt.Errorf("stat weights: incomplete result")
		}
		*metric.target = GearWeights{Stats: metric.values.GetStats(), PseudoStats: metric.values.GetPseudoStats()}
		if dodge {
			index := proto.PseudoStat_PseudoStatDodgePercent
			metric.target.PseudoStats[index] = metric.target.Stats[proto.Stat_StatDodgeRating] / dodgePerRating
		}
		for _, value := range slices.Concat(metric.target.Stats, metric.target.PseudoStats) {
			if math.IsNaN(value) || math.IsInf(value, 0) {
				return MetricWeights{}, fmt.Errorf("stat weights: non-finite result")
			}
		}
	}
	return weights, nil
}

func selectGearStats(req *StatWeightsRequest, gear []GearStats) (bool, error) {
	stats := make([]bool, len(proto.Stat_name))
	pseudo := make([]bool, len(proto.PseudoStat_name))
	for _, candidate := range gear {
		for index, value := range candidate.Stats {
			if value != 0 {
				if index >= len(stats) {
					return false, fmt.Errorf("unknown gear stat %d", index)
				}
				stats[index] = true
			}
		}
		for index, value := range candidate.PseudoStats {
			if value != 0 {
				if index >= len(pseudo) {
					return false, fmt.Errorf("unknown gear pseudo stat %d", index)
				}
				pseudo[index] = true
			}
		}
	}
	// Weapon DPS comes from the candidate's damage and speed, outside its stat vectors.
	for _, stat := range []proto.PseudoStat{proto.PseudoStat_PseudoStatMainHandDps, proto.PseudoStat_PseudoStatOffHandDps, proto.PseudoStat_PseudoStatRangedDps} {
		pseudo[stat] = true
	}
	dodge := pseudo[proto.PseudoStat_PseudoStatDodgePercent]
	if dodge {
		stats[proto.Stat_StatDodgeRating] = true
	}
	for index, present := range stats {
		if present {
			req.StatsToWeigh = append(req.StatsToWeigh, proto.Stat(index))
		}
	}
	for index, present := range pseudo {
		stat := proto.PseudoStat(index)
		if !present || stat == proto.PseudoStat_PseudoStatDodgePercent {
			continue
		}
		switch stat {
		case proto.PseudoStat_PseudoStatMainHandDps, proto.PseudoStat_PseudoStatOffHandDps, proto.PseudoStat_PseudoStatRangedDps,
			proto.PseudoStat_PseudoStatMeleeHitPercent, proto.PseudoStat_PseudoStatRangedHitPercent, proto.PseudoStat_PseudoStatSpellHitPercent,
			proto.PseudoStat_PseudoStatSchoolHitPercentArcane, proto.PseudoStat_PseudoStatSchoolHitPercentFire,
			proto.PseudoStat_PseudoStatSchoolHitPercentFrost, proto.PseudoStat_PseudoStatSchoolHitPercentHoly,
			proto.PseudoStat_PseudoStatSchoolHitPercentNature, proto.PseudoStat_PseudoStatSchoolHitPercentShadow,
			proto.PseudoStat_PseudoStatMeleeCritPercent, proto.PseudoStat_PseudoStatRangedCritPercent, proto.PseudoStat_PseudoStatSpellCritPercent,
			proto.PseudoStat_PseudoStatExpertisePercent, proto.PseudoStat_PseudoStatFeralCombatSkill,
			proto.PseudoStat_PseudoStatMainHandWeaponSkill, proto.PseudoStat_PseudoStatOffHandWeaponSkill:
			req.PseudoStatsToWeigh = append(req.PseudoStatsToWeigh, stat)
		default:
			return false, fmt.Errorf("stat weights do not support gear pseudo stat %s", stat)
		}
	}
	return dodge, nil
}

// The stat weights endpoint accepts dodge rating. Derive the exchange rate for
// flat dodge from the pinned simulator's sheet, in that scenario's current gear.
func measureDodgeConversion(raid *RaidSimRequest) (float64, error) {
	req := &proto.ComputeStatsRequest{Raid: pb.CloneOf(raid.Raid), Encounter: raid.Encounter, SkipRotation: true}
	getDodge := func() (float64, error) {
		result := computeStats(req)
		if reason := result.GetErrorResult(); reason != "" {
			return 0, fmt.Errorf("dodge conversion: %s", reason)
		}
		return result.GetRaidStats().GetParties()[0].GetPlayers()[0].GetFinalStats().GetPseudoStats()[proto.PseudoStat_PseudoStatDodgePercent], nil
	}
	baseline, err := getDodge()
	if err != nil {
		return 0, err
	}
	player := req.Raid.Parties[0].Players[0]
	if player.BonusStats == nil {
		player.BonusStats = &proto.UnitStats{}
	}
	rating := int(proto.Stat_StatDodgeRating)
	if n := len(proto.Stat_name) - len(player.BonusStats.Stats); n > 0 {
		player.BonusStats.Stats = append(player.BonusStats.Stats, make([]float64, n)...)
	}
	player.BonusStats.Stats[rating]++
	boosted, err := getDodge()
	if err != nil {
		return 0, err
	}
	delta := boosted - baseline
	if !(delta > 0) {
		return 0, fmt.Errorf("invalid dodge conversion %g", delta)
	}
	return delta, nil
}

func (w GearWeights) Score(slot ItemSlot, item *GearItem, gear GearStats) float64 {
	score := dot(w.Stats, gear.Stats) + dot(w.PseudoStats, gear.PseudoStats)
	if speed := item.GetWeaponSpeed(); speed > 0 {
		var stat proto.PseudoStat
		switch slot {
		case MainHand:
			stat = proto.PseudoStat_PseudoStatMainHandDps
		case OffHand:
			stat = proto.PseudoStat_PseudoStatOffHandDps
		case Ranged:
			stat = proto.PseudoStat_PseudoStatRangedDps
		default:
			return score
		}
		if int(stat) < len(w.PseudoStats) {
			score += w.PseudoStats[stat] * (gear.WeaponDamageMin + gear.WeaponDamageMax) / (2 * speed)
		}
	}
	return score
}

func dot(weights, stats []float64) float64 {
	var total float64
	for index := range min(len(weights), len(stats)) {
		total += weights[index] * stats[index]
	}
	return total
}

// Negated orders lower-is-better metrics for stat-based gear and enchant choices.
func (w GearWeights) Negated() GearWeights {
	negate := func(v []float64) []float64 {
		out := slices.Clone(v)
		for i := range out {
			out[i] = -out[i]
		}
		return out
	}
	return GearWeights{Stats: negate(w.Stats), PseudoStats: negate(w.PseudoStats)}
}
