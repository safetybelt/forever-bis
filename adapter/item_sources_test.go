package adapter

import (
	"reflect"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
)

func TestItemSources(t *testing.T) {
	db := &ItemDatabase{}
	if err := protojson.Unmarshal([]byte(`{
		"items": [
			{"id": 1, "bindType":"BindTypeOnPickup", "sources": [
				{"drop":{"difficulty":"DifficultyRaid","zoneId":4,"npcId":20,"category":"Heroic"}},
				{"drop":{"difficulty":"DifficultyDungeon","zoneId":5,"otherName":"Chest"}},
				{"crafted":{"profession":"Blacksmithing","spellId":3}},
				{"pvp":{}}, {"pvp":{"rankGear":true,"faction":"Horde"}},
				{"rep":{"repFactionId":30,"repLevel":"RepLevelExalted","factionId":"Horde"}},
				{"drop":{"zoneId":6,"npcId":21}},
				{"quest":{"id":40,"name":"Reward","zoneId":6,"faction":"Alliance"}},
				{"soldBy":{"npcId":99,"npcName":"Merchant","zoneId":6}}
			]},
			{"id": 2},
			{"id": 3, "sources": [{"drop":{"otherName":"World Drop"}}]},
			{"id": 4, "sources": [{}]},
			{"id": 5, "bindType":"BindTypeOnEquip", "sources": [{"crafted":{"profession":"Tailoring"}}]},
			{"id": 6, "sources": [{"crafted":{"profession":"Tailoring"}}]}
		],
		"zones": [{"id":4,"name":"Raid"},{"id":5,"name":"Dungeon"},{"id":6,"name":"Outdoors"}],
		"npcs": [{"id":20,"name":"Boss"},{"id":21,"name":"Creature"}],
		"factions": [{"id":30,"name":"Faction"}]
	}`), db); err != nil {
		t.Fatal(err)
	}
	want := map[int32][]ItemSource{
		1: {
			{Category: SourceRaid, ZoneID: 4, Zone: "Raid", NPCID: 20, NPC: "Boss", Condition: "Heroic"},
			{Category: SourceDungeon, ZoneID: 5, Zone: "Dungeon", DropName: "Chest"},
			{Category: SourceCrafted, Profession: "Blacksmithing", SpellID: 3, Binding: "BoP"},
			{Category: SourcePvP},
			{Category: SourcePvP, Side: Horde},
			{Category: SourceReputation, FactionID: 30, Faction: "Faction", Standing: "Exalted", Side: "Horde"},
			{Category: SourceWorldDrop, ZoneID: 6, Zone: "Outdoors", NPCID: 21, NPC: "Creature"},
			{Category: SourceQuest, QuestID: 40, Quest: "Reward", ZoneID: 6, Zone: "Outdoors", Side: "Alliance"},
			{Category: SourceVendor, NPCID: 99, NPC: "Merchant", ZoneID: 6, Zone: "Outdoors"},
		},
		2: {{Category: SourceUnknown}},
		3: {{Category: SourceWorldDrop, DropName: "World Drop"}},
		4: {{Category: SourceUnknown}},
		5: {{Category: SourceCrafted, Profession: "Tailoring", Binding: "BoE"}},
		6: {{Category: SourceCrafted, Profession: "Tailoring"}},
	}
	if got := ItemSources(db); !reflect.DeepEqual(got, want) {
		t.Errorf("ItemSources() = %+v, want %+v", got, want)
	}
}
