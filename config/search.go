package config

type Search struct {
	WeaponBeamWidth             int     `json:"weapon_beam_width"`
	WeaponEffectEnchantsPerSlot int     `json:"weapon_effect_enchants_per_slot"`
	EffectEnchantsPerSlot       int     `json:"effect_enchants_per_slot"`
	WeaponsPerHand              int     `json:"weapons_per_hand"`
	BuildScreenPct              float64 `json:"build_screen_pct"`
	ScreenErrorPct              float64 `json:"screen_error_pct"`
}
type LocalSearch struct {
	Seeds          int `json:"seeds"`
	Rounds         int `json:"rounds"`
	SetCombos      int `json:"set_combos"`
	PruningRetries int `json:"pruning_retries"`
}
type SearchPolicy struct {
	Search     Search      `json:"search"`
	Local      LocalSearch `json:"local_search"`
	Exhaustive struct {
		TargetErrorPct float64 `json:"target_error_pct"`
		AlertPct       float64 `json:"alert_pct"`
	} `json:"exhaustive"`
}
