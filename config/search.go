package config

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/safetybelt/forever-bis/adapter"
)

type Search struct {
	WeaponBeamWidth             int     `json:"weapon_beam_width"`
	WeaponEffectEnchantsPerSlot int     `json:"weapon_effect_enchants_per_slot"`
	EffectEnchantsPerSlot       int     `json:"effect_enchants_per_slot"`
	WeaponsPerHand              int     `json:"weapons_per_hand"`
	ScreenErrorPct              float64 `json:"screen_error_pct"`
	RefineRounds                int     `json:"refine_rounds"`
}
type LocalSearch struct {
	Seeds          int `json:"seeds"`
	Rounds         int `json:"rounds"`
	SetCombos      int `json:"set_combos"`
	PruningRetries int `json:"pruning_retries"`
}

const DefaultMaxPairSteps = 8

type Alternatives struct {
	MaxPairSteps int `json:"max_pair_steps"`
	Top          int `json:"top"`
	PerSource    int `json:"per_source"`
	ScreenMargin int `json:"screen_margin"`
}
type LongCooldownTrinkets struct {
	MinCooldownSeconds int32 `json:"min_cooldown_seconds"`
}

type SearchPolicy struct {
	LongCooldownTrinkets LongCooldownTrinkets `json:"long_cooldown_trinkets"`
	Search               Search               `json:"search"`
	Local                LocalSearch          `json:"local_search"`
	Exhaustive           struct {
		TargetErrorPct float64 `json:"target_error_pct"`
		AlertPct       float64 `json:"alert_pct"`
	} `json:"exhaustive"`
}

func (a Alternatives) Validate() error {
	if a.MaxPairSteps < 2 {
		return fmt.Errorf("alternatives.max_pair_steps must be at least 2")
	}
	if a.Top < 1 || a.PerSource < 1 || a.ScreenMargin < 0 {
		return fmt.Errorf("alternatives requires positive group sizes and a nonnegative screen margin")
	}
	return nil
}

func (p SearchPolicy) Validate() error {
	if p.LongCooldownTrinkets.MinCooldownSeconds <= 0 {
		return fmt.Errorf("long_cooldown_trinkets.min_cooldown_seconds must be positive")
	}
	s := p.Search
	if s.RefineRounds < 1 {
		return fmt.Errorf("search.refine_rounds must be positive")
	}
	if s.WeaponBeamWidth < 1 || s.WeaponsPerHand < 1 || s.WeaponEffectEnchantsPerSlot < 0 || s.EffectEnchantsPerSlot < 0 {
		return fmt.Errorf("invalid weapon or enchant screen limits")
	}
	if s.ScreenErrorPct <= 0 {
		return fmt.Errorf("invalid DPS screening thresholds")
	}
	if p.Local.Seeds < 1 || p.Local.Rounds < 1 || p.Local.SetCombos < 1 || p.Local.PruningRetries < 1 {
		return fmt.Errorf("local search requires positive seed, round, combination and pruning limits")
	}
	if p.Exhaustive.TargetErrorPct <= 0 || p.Exhaustive.AlertPct <= 0 {
		return fmt.Errorf("exhaustive precision and gap alert thresholds must be positive")
	}
	return nil
}

// Fingerprint identifies the search settings shared by a build and its dependent targets.
func (p SearchPolicy) Fingerprint(alternatives Alternatives, pruning Pruning, ranking Ranking, encounter adapter.EffectTags) (string, error) {
	settings := struct {
		Alternatives Alternatives `json:"alternatives"`
		SearchPolicy
		Pruning   Pruning            `json:"pruning"`
		Ranking   Ranking            `json:"ranking"`
		Encounter adapter.EffectTags `json:"encounter"`
	}{alternatives, p, pruning, ranking, encounter}
	data, err := json.Marshal(settings)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}
