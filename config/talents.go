package config

import (
	"fmt"
	"strings"

	"github.com/safetybelt/forever-bis/adapter"
)

type Talents struct {
	String string       `json:"string"`
	Trees  []TalentTree `json:"trees"`
	Picks  []TalentPick `json:"picks"`
}

type TalentTree struct {
	Name   string `json:"name"`
	Points int    `json:"points"`
}

type TalentPick struct {
	Tree    string `json:"tree"`
	Name    string `json:"name"`
	SpellID int32  `json:"spell_id"`
	Rank    int    `json:"rank"`
	MaxRank int    `json:"max_rank"`
}

type Rotation struct {
	UpstreamFile string `json:"upstream_file"`
}

type BuildDetails struct {
	Talents  Talents  `json:"talents"`
	Rotation Rotation `json:"rotation"`
}

// SIML may include several APL fragments. The first APL is the entry point.
// A build or defaults file can also contain its entire rotation inline.
func rotationFile(files []string) string {
	for _, file := range files {
		if strings.Contains(file, "/apls/") {
			return file
		}
	}
	return files[0]
}

func describeTalents(trees adapter.TalentTrees, talents string) (Talents, string, error) {
	parts := strings.Split(talents, "-")
	if len(parts) > len(trees) {
		return Talents{}, "", fmt.Errorf("invalid talent string %q: too many trees", talents)
	}
	normalized := make([]string, len(trees))
	result := Talents{String: talents}
	for _, tree := range trees {
		result.Trees = append(result.Trees, TalentTree{Name: tree.Name})
	}
	points := 0
	for tree, ranks := range parts {
		normalized[tree] = strings.TrimRight(ranks, "0")
		if len(ranks) > len(trees[tree].Talents) {
			return Talents{}, "", fmt.Errorf("invalid talent string %q: tree %d is too long", talents, tree+1)
		}
		for index, digit := range []byte(ranks) {
			if digit < '0' || int(digit-'0') > trees[tree].Talents[index].MaxPoints {
				return Talents{}, "", fmt.Errorf("invalid talent string %q: invalid rank at tree %d position %d", talents, tree+1, index+1)
			}
			rank := int(digit - '0')
			if rank > 0 {
				talent := trees[tree].Talents[index]
				result.Picks = append(result.Picks, TalentPick{trees[tree].Name, talent.Name, talent.SpellID, rank, talent.MaxPoints})
				result.Trees[tree].Points += rank
				points += rank
			}
		}
	}
	if points == 0 || points > 51 {
		return Talents{}, "", fmt.Errorf("invalid talent string %q: expected 1 to 51 points, got %d", talents, points)
	}
	return result, strings.Join(normalized, "-"), nil
}
