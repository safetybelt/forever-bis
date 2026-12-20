package search

import (
	"fmt"
	pb "google.golang.org/protobuf/proto"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

// FightView identifies the effective encounter, including duration overrides.
type FightView struct {
	ProfileVersion string  `json:"profile_version"`
	Duration       int     `json:"duration_seconds"`
	Variation      float64 `json:"variation_seconds"`
}

type GearSource struct {
	Source      string `json:"gear_source"`
	WowsimsLink string `json:"wowsims_link"`
	PresetPath  string `json:"preset_path,omitempty"`
	PresetPin   string `json:"preset_pin,omitempty"`
}

type FixedRow struct {
	GearSource
	Build string           `json:"build"`
	Race  string           `json:"race"`
	DPS   adapter.Estimate `json:"dps"`
}

type FixedTier struct {
	FightView
	Rows []FixedRow `json:"rows"`
}

func canonicalFight(s config.Scenario) *FightView {
	if len(s.FixedTierSeconds) == 0 {
		return nil
	}
	encounter := s.Builds[0].Settings.Encounter
	return &FightView{s.FightProfileVersion, int(encounter.Duration), encounter.DurationVariation}
}

func (c *catalog) eligiblePreset(b config.TalentBuild) (loadout, professions, bool) {
	gear, pair, reason := c.presetEligibility(b)
	return gear, pair, reason == ""
}

func (c *catalog) presetEligibility(b config.TalentBuild) (loadout, professions, string) {
	gear := fromProto(b.PresetGear)
	if gear == (loadout{}) {
		return gear, professions{}, "missing preset gear"
	}
	if len(b.PresetGear.GetItems()) > len(gear) {
		return gear, professions{}, "preset has too many slots"
	}
	if reason := c.longCooldownReason(gear); reason != "" {
		return gear, professions{}, reason
	}
	if c.seed(gear, bonusLimit{}) != gear {
		return gear, professions{}, "preset contains unavailable or illegal gear"
	}
	pair, ok := c.professions(gear, professions{b.Settings.Player.Profession1, b.Settings.Player.Profession2})
	if !ok {
		return gear, professions{}, "preset profession requirements cannot be met"
	}
	return gear, pair, ""
}

type fixedSim func(string, *adapter.Settings, config.Ranking) (adapter.DPSMeasurement, error)

type fixedCandidate struct {
	settings *adapter.Settings
	metrics  Metrics
	preset   bool
}

// canonicalRaceSet follows the gear shown on this build's canonical race page.
func canonicalRaceSet(result *Result, build BuildResult, race adapter.Race, searched adapter.Race) (Set, error) {
	if race == searched {
		return build.Best, nil
	}
	races := result.Races
	if build.ID == result.Build {
		if challenger := result.OtherRace; challenger != nil && challenger.Race == race.String() {
			return challenger.Best, nil
		}
	} else {
		if build.BuildComparison == nil {
			return Set{}, fmt.Errorf("%s: missing race comparisons", build.ID)
		}
		races = build.Races
	}
	for _, row := range races {
		if row.Race == race.String() {
			return row.Gear, nil
		}
	}
	return Set{}, fmt.Errorf("%s: missing canonical gear for %s", build.ID, race)
}

func (simulate fixedSim) candidate(id string, settings *adapter.Settings, cfg config.Ranking) (fixedCandidate, error) {
	m, err := simulate(id, settings, cfg)
	if err != nil {
		return fixedCandidate{}, err
	}
	if m.DPS.Samples <= 0 || m.DPS.Mean <= 0 {
		return fixedCandidate{}, fmt.Errorf("%s: empty fixed measurement", id)
	}
	return fixedCandidate{settings: settings, metrics: Metrics{scenario: id, iterations: m.Iterations, DPS: m.DPS}}, nil
}

func bestFixedRace(s config.Scenario, selected map[adapter.Race]fixedCandidate) fixedCandidate {
	baseline := selected[s.DefaultRace]
	winner := baseline
	var highest float64
	for _, race := range s.EligibleRaces {
		row := selected[race]
		if race != s.DefaultRace && row.metrics.DPS.Mean > highest && promotes(row.metrics, baseline.metrics) {
			winner = row
			highest = row.metrics.DPS.Mean
		}
	}
	return winner
}

func measureFixed(s config.Scenario, result *Result, duration int, all *catalog, cfg config.Ranking, simulate fixedSim) (FixedTier, error) {
	if !slices.Contains(s.FixedTierSeconds, duration) {
		return FixedTier{}, fmt.Errorf("unconfigured fixed duration %d", duration)
	}
	tier := FixedTier{FightView: *canonicalFight(s)}
	tier.Duration = duration
	if len(result.Builds) != len(s.Builds) {
		return tier, fmt.Errorf("%s: incomplete canonical builds", s.Spec)
	}
	for i, b := range s.Builds {
		build := result.Builds[i]
		if build.ID != b.ID {
			return tier, fmt.Errorf("%s: missing canonical build %s", s.Spec, b.ID)
		}
		preset, presetPair, eligible := all.eligiblePreset(b)
		selected := make(map[adapter.Race]fixedCandidate, len(s.EligibleRaces))
		for _, race := range s.EligibleRaces {
			set, err := canonicalRaceSet(result, build, race, s.DefaultRace)
			if err != nil {
				return tier, err
			}
			gear, err := loadoutFromSet(set)
			if err != nil {
				return tier, err
			}
			pair, ok := all.professions(gear, professions{b.Settings.Player.Profession1, b.Settings.Player.Profession2})
			if !ok {
				return tier, fmt.Errorf("%s: invalid canonical professions", b.ID)
			}
			base := pb.CloneOf(b.Settings)
			base.Player.Race = race
			base.Encounter.Duration = float64(duration)
			id := s.Spec + "/" + b.ID
			winner, err := simulate.candidate(id, withGear(base, gear, pair), cfg)
			if err != nil {
				return tier, err
			}
			if eligible && (preset != gear || presetPair != pair) {
				other, err := simulate.candidate(id, withGear(base, preset, presetPair), cfg)
				if err != nil {
					return tier, err
				}
				if promotes(other.metrics, winner.metrics) {
					winner = other
					winner.preset = true
				}
			}
			selected[race] = winner
		}
		winner := bestFixedRace(s, selected)
		link, err := adapter.SimLink(s.UpstreamDirectory, winner.settings)
		if err != nil {
			return tier, err
		}
		src := GearSource{Source: "searched", WowsimsLink: link}
		if winner.preset {
			src.Source = "pinned_preset"
			src.PresetPath = b.PresetPath
			src.PresetPin = s.FightProfileProvenance.UpstreamCommit
		}
		tier.Rows = append(tier.Rows, FixedRow{src, b.ID, winner.settings.Player.Race.String(), winner.metrics.DPS})
	}
	return tier, nil
}

// promotes compares a measured duration contender against its incumbent.
func promotes(candidate, incumbent Metrics) bool {
	d := difference(candidate, incumbent)
	return d.DPSPct > d.ErrorPct
}
