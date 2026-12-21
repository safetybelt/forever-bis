package config

import "fmt"

// AggroRule is determined by the configured build's rotation.
type AggroRule string

func (rule AggroRule) Divisor() (float64, error) {
	switch rule {
	case "melee_110":
		return 1.10, nil
	case "ranged_130":
		return 1.30, nil
	default:
		return 0, fmt.Errorf("invalid tps_rule %q", rule)
	}
}
