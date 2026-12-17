// Package tierlist ranks talent builds using their measured output and precision.
package tierlist

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/search"
)

type BuildInfo struct {
	*search.GearSource
	SampleCount    int32  `json:"samples,omitempty"`
	Duration       int    `json:"duration_seconds,omitempty"`
	Spec           string `json:"spec"`
	Build          string `json:"build"`
	BuildName      string `json:"build_name"`
	Race           string `json:"race"`
	SearchedRace   string `json:"searched_race"`
	Screened       bool   `json:"screened"`
	PublishedBuild bool   `json:"published_build"`
}

type Score struct {
	BuildInfo
	adapter.Estimate
}

type Entry struct {
	BuildInfo
	Value   float64 `json:"value"`
	Error95 float64 `json:"error_95"`
	Rank    int     `json:"rank"`
	Tier    string  `json:"tier"`
	Tie     bool    `json:"tie"`
}

type Ranking struct {
	*search.FightView
	Metric  string  `json:"metric"`
	Status  string  `json:"status"`
	Entries []Entry `json:"entries"`
}

// Build assigns competition ranks and puts each connected group of tied
// scores in the tier reached by its highest score. Independent estimates
// are tied when their gap fits within the combined 95% error half-width.
func Build(metric string, scores []Score, boundaries []config.TierBoundary) (Ranking, error) {
	if err := config.ValidateTierBoundaries(boundaries); err != nil {
		return Ranking{}, err
	}
	ranking := Ranking{Metric: metric, Status: "pending", Entries: make([]Entry, 0, len(scores))}
	if len(scores) == 0 {
		return ranking, nil
	}
	type key struct{ spec, build string }
	seen := make(map[key]bool, len(scores))
	for _, score := range scores {
		id := key{score.Spec, score.Build}
		if score.Spec == "" || score.Build == "" || seen[id] || !(score.Mean > 0) || math.IsInf(score.Mean, 0) || !(score.Error95 >= 0) || math.IsInf(score.Error95, 0) || score.Samples <= 0 {
			return Ranking{}, fmt.Errorf("invalid %s score for %s/%s", metric, score.Spec, score.Build)
		}
		seen[id] = true
	}
	scores = slices.Clone(scores)
	slices.SortFunc(scores, func(a, b Score) int {
		if byValue := cmp.Compare(b.Mean, a.Mean); byValue != 0 {
			return byValue
		}
		return cmp.Or(cmp.Compare(a.Spec, b.Spec), cmp.Compare(a.Build, b.Build))
	})
	ranking.Status = "complete"
	for start := 0; start < len(scores); {
		end := start + 1
		for i := start; i < end; i++ {
			for j := end; j < len(scores); j++ {
				if scores[i].Mean-scores[j].Mean <= math.Hypot(scores[i].Error95, scores[j].Error95) {
					end = j + 1
				}
			}
		}
		behind := 100 * (scores[0].Mean - scores[start].Mean) / scores[0].Mean
		boundary, exact := slices.BinarySearchFunc(boundaries, behind, func(b config.TierBoundary, pct float64) int {
			return cmp.Compare(b.MinBehindPct, pct)
		})
		if !exact {
			boundary--
		}
		for _, score := range scores[start:end] {
			ranking.Entries = append(ranking.Entries, Entry{
				BuildInfo: score.BuildInfo, Value: score.Mean, Error95: score.Error95,
				Rank: start + 1, Tier: boundaries[boundary].Tier, Tie: end-start > 1,
			})
		}
		start = end
	}
	return ranking, nil
}
