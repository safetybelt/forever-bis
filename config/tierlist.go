package config

import (
	"fmt"
	"io/fs"
	"math"
)

// TierBoundary starts a tier at a percentage behind the leading spec.
type TierBoundary struct {
	Tier         string  `json:"tier"`
	MinBehindPct float64 `json:"min_behind_pct"`
}

func LoadTierBoundaries(files fs.FS) ([]TierBoundary, error) {
	var boundaries []TierBoundary
	if err := readJSON(files, "tierlist.json", &boundaries); err != nil {
		return nil, err
	}
	if err := ValidateTierBoundaries(boundaries); err != nil {
		return nil, fmt.Errorf("tierlist.json: %w", err)
	}
	return boundaries, nil
}

func ValidateTierBoundaries(boundaries []TierBoundary) error {
	if len(boundaries) == 0 || boundaries[0].MinBehindPct != 0 {
		return fmt.Errorf("the first tier must start at 0%% behind")
	}
	names := make(map[string]bool, len(boundaries))
	for i, boundary := range boundaries {
		if boundary.Tier == "" || names[boundary.Tier] {
			return fmt.Errorf("tier names must be nonempty and unique: %q", boundary.Tier)
		}
		if math.IsNaN(boundary.MinBehindPct) || boundary.MinBehindPct > 100 || i > 0 && boundary.MinBehindPct <= boundaries[i-1].MinBehindPct {
			return fmt.Errorf("tier boundaries must increase up to 100%% behind: %q", boundary.Tier)
		}
		names[boundary.Tier] = true
	}
	return nil
}
