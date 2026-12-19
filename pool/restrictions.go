package pool

import (
	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

type RestrictionKind string

const (
	FactionRestriction       RestrictionKind = "faction"
	FactionSourceRestriction RestrictionKind = "faction_source"
	ProfessionRestriction    RestrictionKind = "profession"
)

type Restriction struct {
	Kind       RestrictionKind `json:"kind"`
	Faction    adapter.Faction `json:"faction,omitempty"`
	Profession string          `json:"profession,omitempty"`
	// SkillRank is populated once upstream's item database exports the rank (#50).
	SkillRank *int32 `json:"skill_rank,omitempty"`
	// SetID identifies a requirement for the set bonus. Zero means it gates the item itself.
	SetID int32 `json:"set_id,omitempty"`
}

func itemRestrictions(gear *adapter.GearItem, sources []adapter.ItemSource, setProfessions map[int32]string) []Restriction {
	restrictions := []Restriction{}
	if faction := adapter.ItemFaction(gear); faction != "" {
		restrictions = append(restrictions, Restriction{Kind: FactionRestriction, Faction: faction})
	} else if faction := sourceFaction(sources); faction != "" && gear.GetBindType() != adapter.BindOnEquip {
		restrictions = append(restrictions, Restriction{Kind: FactionSourceRestriction, Faction: faction})
	}
	if profession := adapter.ItemProfession(gear); profession != "" {
		restrictions = append(restrictions, Restriction{Kind: ProfessionRestriction, Profession: profession})
	}
	setID := gear.GetSetId()
	if profession := setProfessions[setID]; profession != "" {
		restrictions = append(restrictions, Restriction{Kind: ProfessionRestriction, Profession: profession, SetID: setID})
	}
	return restrictions
}

func sourceFaction(sources []adapter.ItemSource) adapter.Faction {
	if len(sources) == 0 {
		return ""
	}
	faction := sources[0].Side
	for _, source := range sources {
		if source.Side != faction || source.Category == adapter.SourceUnknown {
			return ""
		}
	}
	return faction
}

// FactionExcludedRaces lists eligible races that cannot use or obtain the item
// because of its faction or acquisition restrictions, in scenario order.
func (item *Item) FactionExcludedRaces(scenario config.Scenario) []adapter.Race {
	for _, restriction := range item.Restrictions {
		if restriction.Kind != FactionRestriction && restriction.Kind != FactionSourceRestriction {
			continue
		}
		var races []adapter.Race
		for _, race := range scenario.EligibleRaces {
			if scenario.RaceFactions[race] != restriction.Faction {
				races = append(races, race)
			}
		}
		return races
	}
	return nil
}
