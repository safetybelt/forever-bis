package config

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/safetybelt/forever-bis/adapter"
)

type talentTrees []struct {
	Talents []struct {
		MaxPoints int `json:"maxPoints"`
	} `json:"talents"`
}

func loadTalentTrees(upstream adapter.Presets, def specDefinition) (talentTrees, error) {
	name := path.Join("ui/sim/talents/trees", strings.ToLower(strings.TrimPrefix(def.class, "Class"))+".json")
	data, err := fs.ReadFile(upstream, name)
	if err != nil {
		return nil, err
	}
	var trees talentTrees
	if err := json.Unmarshal(data, &trees); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return trees, nil
}

func (trees talentTrees) validate(talents string) (string, error) {
	parts := strings.Split(talents, "-")
	if len(parts) > len(trees) {
		return "", fmt.Errorf("invalid talent string %q: too many trees", talents)
	}
	normalized := make([]string, len(trees))
	points := 0
	for tree, ranks := range parts {
		normalized[tree] = strings.TrimRight(ranks, "0")
		if len(ranks) > len(trees[tree].Talents) {
			return "", fmt.Errorf("invalid talent string %q: tree %d is too long", talents, tree+1)
		}
		for index, digit := range []byte(ranks) {
			if digit < '0' || int(digit-'0') > trees[tree].Talents[index].MaxPoints {
				return "", fmt.Errorf("invalid talent string %q: invalid rank at tree %d position %d", talents, tree+1, index+1)
			}
			points += int(digit - '0')
		}
	}
	if points == 0 || points > 51 {
		return "", fmt.Errorf("invalid talent string %q: expected 1 to 51 points, got %d", talents, points)
	}
	return strings.Join(normalized, "-"), nil
}
