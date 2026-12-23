package adapter

import (
	"strings"

	"github.com/wowsims/forever/sim/core/proto"
)

type GearItem = proto.UIItem

const BindOnEquip = proto.BindType_BindTypeOnEquip

type SourceCategory string

const (
	SourceUnknown    SourceCategory = "unknown"
	SourceRaid       SourceCategory = "raid"
	SourceDungeon    SourceCategory = "dungeon"
	SourceCrafted    SourceCategory = "crafted"
	SourcePvP        SourceCategory = "pvp"
	SourceReputation SourceCategory = "reputation"
	SourceWorldDrop  SourceCategory = "world_drop"
	SourceQuest      SourceCategory = "quest"
	SourceVendor     SourceCategory = "vendor"
)

// ItemSource preserves each acquisition route and the identifiers needed to
// resolve a name if it is absent from the pinned database.
type ItemSource struct {
	Category   SourceCategory `json:"category"`
	ZoneID     int32          `json:"zone_id,omitempty"`
	Zone       string         `json:"zone,omitempty"`
	NPCID      int32          `json:"npc_id,omitempty"`
	NPC        string         `json:"npc,omitempty"`
	DropName   string         `json:"drop_name,omitempty"`
	Condition  string         `json:"condition,omitempty"`
	Profession string         `json:"profession,omitempty"`
	Binding    string         `json:"binding,omitempty"`
	SpellID    int32          `json:"spell_id,omitempty"`
	QuestID    int32          `json:"quest_id,omitempty"`
	Quest      string         `json:"quest,omitempty"`
	FactionID  int32          `json:"faction_id,omitempty"`
	Faction    string         `json:"faction,omitempty"`
	Standing   string         `json:"standing,omitempty"`
	Side       Faction        `json:"side,omitempty"`
}

// ItemSources indexes the pinned source tables once for all spec pools.
func ItemSources(db *ItemDatabase) map[int32][]ItemSource {
	zones, npcs, factions := map[int32]string{}, map[int32]string{}, map[int32]string{}
	for _, zone := range db.GetZones() {
		zones[zone.GetId()] = zone.GetName()
	}
	for _, npc := range db.GetNpcs() {
		npcs[npc.GetId()] = npc.GetName()
	}
	for _, faction := range db.GetFactions() {
		factions[faction.GetId()] = faction.GetName()
	}
	sources := make(map[int32][]ItemSource, len(db.GetItems()))
	for _, item := range db.GetItems() {
		id := item.GetId()
		for _, entry := range item.GetSources() {
			source := itemSource(entry, item.GetBindType())
			source.Zone = zones[source.ZoneID]
			if source.NPC == "" {
				source.NPC = npcs[source.NPCID]
			}
			source.Faction = factions[source.FactionID]
			sources[id] = append(sources[id], source)
		}
		if len(sources[id]) == 0 {
			sources[id] = []ItemSource{{Category: SourceUnknown}}
		}
	}
	return sources
}

func itemSource(entry *proto.UIItemSource, bindType proto.BindType) ItemSource {
	switch {
	case entry.GetCrafted() != nil:
		crafted := entry.GetCrafted()
		var binding string
		switch bindType {
		case proto.BindType_BindTypeOnPickup:
			binding = "BoP"
		case BindOnEquip:
			binding = "BoE"
		}
		return ItemSource{Category: SourceCrafted, Profession: crafted.GetProfession().String(), SpellID: crafted.GetSpellId(), Binding: binding}
	case entry.GetDrop() != nil:
		drop := entry.GetDrop()
		category := SourceUnknown
		switch drop.GetDifficulty() {
		case proto.DungeonDifficulty_DifficultyRaid:
			category = SourceRaid
		case proto.DungeonDifficulty_DifficultyDungeon:
			category = SourceDungeon
		case proto.DungeonDifficulty_DifficultyUnknown:
			category = SourceWorldDrop
		}
		return ItemSource{Category: category, ZoneID: drop.GetZoneId(), NPCID: drop.GetNpcId(), DropName: drop.GetOtherName(), Condition: drop.GetCategory()}
	case entry.GetQuest() != nil:
		quest := entry.GetQuest()
		return ItemSource{Category: SourceQuest, QuestID: quest.GetId(), Quest: quest.GetName(), ZoneID: quest.GetZoneId(), Side: sourceSide(quest.GetFaction())}
	case entry.GetRep() != nil:
		rep := entry.GetRep()
		return ItemSource{Category: SourceReputation, FactionID: rep.GetRepFactionId(), Standing: strings.TrimPrefix(rep.GetRepLevel().String(), "RepLevel"), Side: sourceSide(rep.GetFactionId())}
	case entry.GetPvp() != nil:
		return ItemSource{Category: SourcePvP, Side: sourceSide(entry.GetPvp().GetFaction())}
	case entry.GetSoldBy() != nil:
		vendor := entry.GetSoldBy()
		return ItemSource{Category: SourceVendor, NPCID: vendor.GetNpcId(), NPC: vendor.GetNpcName(), ZoneID: vendor.GetZoneId(), Side: sourceSide(vendor.GetFaction())}
	default:
		return ItemSource{Category: SourceUnknown}
	}
}

func sourceSide(side proto.Faction) Faction {
	switch side {
	case proto.Faction_Alliance:
		return Alliance
	case proto.Faction_Horde:
		return Horde
	default:
		return ""
	}
}
