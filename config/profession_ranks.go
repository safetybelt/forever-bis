package config

import (
	"fmt"
	"io/fs"
)

// ProfessionSkillRanks supplies display ranks absent from the pinned simulator
// data. A nil rank is unknown, while a rank of zero means no numeric minimum.
type ProfessionSkillRanks struct {
	Items map[int32]*int32
	Sets  map[int32]*int32
}

func loadProfessionSkillRanks(files fs.FS) (ProfessionSkillRanks, error) {
	const name = "profession_skill_ranks.json"
	type rankTable struct {
		Source string           `json:"source"`
		Ranks  map[int32]*int32 `json:"ranks"`
	}
	var cfg struct {
		ClientBuild string    `json:"client_build"`
		Items       rankTable `json:"items"`
		Sets        rankTable `json:"sets"`
	}
	if err := readJSON(files, name, &cfg); err != nil {
		return ProfessionSkillRanks{}, err
	}
	if cfg.ClientBuild == "" || cfg.Items.Source == "" || cfg.Sets.Source == "" {
		return ProfessionSkillRanks{}, fmt.Errorf("%s: expected a client build and sources for both rank tables", name)
	}
	for kind, table := range map[string]rankTable{"items": cfg.Items, "sets": cfg.Sets} {
		for id, rank := range table.Ranks {
			if id <= 0 || rank == nil || *rank < 0 {
				return ProfessionSkillRanks{}, fmt.Errorf("%s: invalid %s rank for id %d", name, kind, id)
			}
		}
	}
	return ProfessionSkillRanks{Items: cfg.Items.Ranks, Sets: cfg.Sets.Ranks}, nil
}
