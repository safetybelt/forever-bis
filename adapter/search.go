package adapter

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/wowsims/forever/sim/core/proto"
	pb "google.golang.org/protobuf/proto"
)

type Profession = proto.Profession

func ParseProfession(name string) (Profession, bool) {
	id, ok := proto.Profession_value[name]
	return Profession(id), ok
}

// GearDetails reads the player's starting mana and actual active bonus names
// from the same player and encounter used for the DPS measurement.
func GearDetails(settings *Settings) (float64, []string, error) {
	player, err := gearPlayerStats(SoloRaidRequest(settings, 0))
	if err != nil {
		return 0, nil, err
	}
	stats := player.GetFinalStats().GetStats()
	if len(stats) <= int(proto.Stat_StatMana) {
		return 0, nil, fmt.Errorf("gear stats: missing mana stat")
	}
	sets := append([]string{}, player.GetSets()...)
	slices.Sort(sets)
	return stats[proto.Stat_StatMana], sets, nil
}

// RaidBossCritImmune uses the final character sheet on the measured loadout.
// The pinned simulator's getCritImmunityInfo uses 5.6% for a raid boss.
func RaidBossCritImmune(settings *Settings) (bool, error) {
	gear := settings.GetPlayer().GetEquipment()
	if gear == nil || settings.GetEncounter() == nil {
		return false, fmt.Errorf("crit immunity requires equipment and encounter")
	}
	player, err := gearPlayerStats(loadoutRequest(settings, gear, 0))
	if err != nil {
		return false, err
	}
	return raidBossCritImmune(player)
}

func raidBossCritImmune(player *proto.PlayerStats) (bool, error) {
	stats := player.GetFinalStats().GetPseudoStats()
	const index = proto.PseudoStat_PseudoStatReducedCritTakenPercent
	if len(stats) <= int(index) || math.IsNaN(stats[index]) || math.IsInf(stats[index], 0) {
		return false, fmt.Errorf("gear stats: missing reduced crit taken percent")
	}
	return stats[index] >= 5.6, nil
}

func gearPlayerStats(base *RaidSimRequest) (*proto.PlayerStats, error) {
	return statsPlayer(computeStats(gearStatsRequest(base)))
}

func gearStatsRequest(base *RaidSimRequest) *proto.ComputeStatsRequest {
	return &proto.ComputeStatsRequest{Raid: pb.CloneOf(base.Raid), Encounter: base.Encounter, SkipRotation: true}
}

func statsPlayer(result *proto.ComputeStatsResult) (*proto.PlayerStats, error) {
	if failure := result.GetErrorResult(); failure != "" {
		return nil, fmt.Errorf("gear stats: %s", failure)
	}
	parties := result.GetRaidStats().GetParties()
	if len(parties) == 0 || len(parties[0].GetPlayers()) == 0 || parties[0].Players[0] == nil {
		return nil, fmt.Errorf("gear stats: missing solo player")
	}
	return parties[0].Players[0], nil
}

var manaBalance = regexp.MustCompile(` --> (-?[0-9]+(?:\.[0-9]+)?)\) of `)

// EndMana reads the ending balance of one reproducible fight. The pin's
// aggregate resources omit changes to current mana from prepull stat buffs.
func EndMana(scenario string, settings *Settings, startingMana float64) (float64, error) {
	if startingMana == 0 {
		return 0, nil
	}
	req := SoloRaidRequest(settings, 1)
	req.SimOptions.Debug = true
	player := pb.CloneOf(settings.Player)
	if c := player.GetConsumables(); c != nil {
		c.MhImbueId = fitStone(player.Equipment, MainHand, c.MhImbueId)
		c.OhImbueId = fitStone(player.Equipment, OffHand, c.OhImbueId)
	}
	req.Raid.Parties[0].Players[0] = player
	result := RaidSim(scenario, req)
	if f := result.GetError(); f != nil {
		return 0, fmt.Errorf("mana sample: %s", f.GetMessage())
	}
	parties := result.GetRaidMetrics().GetParties()
	if len(parties) == 0 || len(parties[0].GetPlayers()) == 0 {
		return 0, fmt.Errorf("mana sample: missing player")
	}
	unit := parties[0].Players[0]
	marker := "] [" + unit.GetName() + " (#1)] "
	last := ""
	for line := range strings.SplitSeq(result.GetLogs(), "\n") {
		_, entry, ok := strings.Cut(line, marker)
		if ok && (strings.HasPrefix(entry, "Gained ") || strings.HasPrefix(entry, "Spent ")) && strings.Contains(entry, " mana from ") {
			last = entry
		}
	}
	if last == "" {
		for _, r := range unit.GetResources() {
			if r.GetType() == proto.ResourceType_ResourceTypeMana && r.GetEvents() > 0 {
				return 0, fmt.Errorf("mana sample: missing balance for %q", unit.GetName())
			}
		}
		return startingMana, nil
	}
	match := manaBalance.FindStringSubmatch(last)
	if match == nil {
		return 0, fmt.Errorf("mana sample: unrecognized balance %q", last)
	}
	return strconv.ParseFloat(match[1], 64)
}

type SlotEnchants = proto.BulkEnchantSlotOptions

// OptimizeGear uses upstream's enchant optimizer and returns the full gear,
// including the searched item and suffix IDs.
func OptimizeGear(settings *Settings, weights GearWeights, options []*SlotEnchants) (*EquipmentSpec, error) {
	cfg := pb.CloneOf(settings.GetReforgeSettings())
	if cfg == nil {
		cfg = &proto.ReforgeSettings{}
	}
	cfg.FreezeItemSlots = false
	result := OptimizeReforge(&ReforgeRequest{
		Raid: SoloRaidRequest(settings, 0).Raid, Settings: cfg, EnchantOptions: options,
		PreCapEpWeights: &proto.UnitStats{Stats: weights.Stats, PseudoStats: weights.PseudoStats},
	})
	if failure := result.GetError(); failure != nil {
		return nil, fmt.Errorf("optimize gear: %s", failure.GetMessage())
	}
	if result.GetOptimizedGear() == nil {
		return nil, fmt.Errorf("optimize gear: empty result")
	}
	return result.OptimizedGear, nil
}
