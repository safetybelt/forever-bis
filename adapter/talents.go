package adapter

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"strings"
)

type TalentTrees []struct {
	Name    string `json:"name"`
	Talents []struct {
		Name      string `json:"fancyName"`
		SpellID   int32  `json:"spellId"`
		MaxPoints int    `json:"maxPoints"`
	} `json:"talents"`
}

func (p Presets) TalentTrees(class string) (TalentTrees, error) {
	name := path.Join("ui/sim/talents/trees", strings.ToLower(strings.TrimPrefix(class, "Class"))+".json")
	data, err := fs.ReadFile(p, name)
	if err != nil {
		return nil, err
	}
	var trees TalentTrees
	if err := json.Unmarshal(data, &trees); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return trees, nil
}
