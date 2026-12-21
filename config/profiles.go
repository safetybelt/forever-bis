package config

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"

	"github.com/safetybelt/forever-bis/adapter"
	"google.golang.org/protobuf/encoding/protojson"
	pb "google.golang.org/protobuf/proto"
)

type fightConfig struct {
	FixedTierSeconds []int           `json:"fixed_tier_seconds,omitempty"`
	Version          string          `json:"version"`
	Duration         float64         `json:"duration_seconds"`
	Variation        float64         `json:"variation_seconds"`
	Targets          int             `json:"targets"`
	Source           string          `json:"encounter_and_healing_source"`
	BossPreset       string          `json:"boss_and_healing_preset,omitempty"`
	BossDamage       *float64        `json:"boss_min_base_damage,omitempty"`
	DamageSpread     *float64        `json:"boss_damage_spread,omitempty"`
	SwingSeconds     *float64        `json:"boss_swing_seconds,omitempty"`
	HealingModel     json.RawMessage `json:"tank_healing_model,omitempty"`
}

type fightProfile struct {
	fixedTierSeconds []int
	version          string
	provenance       FightProfileProvenance
	encounter        *adapter.Encounter
	healing          *adapter.HealingModel
}

type buffConfig struct {
	Version     string                     `json:"version"`
	RaidBuffs   json.RawMessage            `json:"raid_buffs"`
	PartyBuffs  json.RawMessage            `json:"party_buffs"`
	PlayerBuffs json.RawMessage            `json:"player_buffs"`
	Debuffs     json.RawMessage            `json:"debuffs"`
	Consumables map[string]json.RawMessage `json:"consumables"`
}

type buffProfile struct {
	version     string
	raid        *adapter.RaidBuffs
	party       *adapter.PartyBuffs
	player      *adapter.PlayerBuffs
	debuffs     *adapter.Debuffs
	consumables map[string]*adapter.Consumables
}

type profileCatalog struct {
	fights map[string]fightProfile
	buffs  map[string]buffProfile
}

func loadProfiles(files fs.FS, upstream adapter.Presets) (profileCatalog, error) {
	var fights map[string]fightConfig
	if err := readJSON(files, "fight_profiles.json", &fights); err != nil {
		return profileCatalog{}, err
	}
	var buffs map[string]buffConfig
	if err := readJSON(files, "buff_profiles.json", &buffs); err != nil {
		return profileCatalog{}, err
	}
	db, err := upstream.ProfileDatabase()
	if err != nil {
		return profileCatalog{}, err
	}
	profiles := profileCatalog{fights: make(map[string]fightProfile), buffs: make(map[string]buffProfile)}
	for id, cfg := range fights {
		if strings.TrimSpace(id) == "" {
			return profileCatalog{}, fmt.Errorf("fight_profiles.json: missing profile id")
		}
		profile, err := loadFight(upstream, db, cfg)
		if err != nil {
			return profileCatalog{}, fmt.Errorf("fight_profiles.json profile %q: %w", id, err)
		}
		profiles.fights[id] = profile
	}
	knownIDs := knownConsumableIDs(db)
	for id, cfg := range buffs {
		if strings.TrimSpace(id) == "" {
			return profileCatalog{}, fmt.Errorf("buff_profiles.json: missing profile id")
		}
		profile, err := loadBuffs(cfg, knownIDs)
		if err != nil {
			return profileCatalog{}, fmt.Errorf("buff_profiles.json profile %q: %w", id, err)
		}
		profiles.buffs[id] = profile
	}
	return profiles, nil
}

func knownConsumableIDs(db *adapter.ItemDatabase) map[int32]bool {
	knownIDs := make(map[int32]bool)
	for _, consumable := range db.GetConsumables() {
		knownIDs[consumable.GetId()] = true
	}
	return knownIDs
}

func loadFight(upstream adapter.Presets, db *adapter.ItemDatabase, cfg fightConfig) (fightProfile, error) {
	if strings.TrimSpace(cfg.Version) == "" || cfg.Duration <= 0 || cfg.Variation < 0 || cfg.Variation >= cfg.Duration || cfg.Targets < 1 {
		return fightProfile{}, fmt.Errorf("version, positive duration and target count, and variation smaller than duration are required")
	}
	seen := map[int]bool{}
	for _, duration := range cfg.FixedTierSeconds {
		if seen[duration] || float64(duration) <= cfg.Variation || float64(duration) == cfg.Duration || cfg.Duration != float64(int(cfg.Duration)) {
			return fightProfile{}, fmt.Errorf("invalid fixed tier duration %d for canonical duration %g", duration, cfg.Duration)
		}
		seen[duration] = true
	}
	template, files, err := upstream.Read(cfg.Source)
	if err != nil {
		return fightProfile{}, err
	}
	encounter, healing := template.GetEncounter(), template.GetPlayer().GetHealingModel()
	if cfg.BossPreset != "" {
		target, model, err := adapter.EncounterPreset(db, cfg.BossPreset)
		if err != nil {
			return fightProfile{}, err
		}
		if encounter == nil {
			return fightProfile{}, fmt.Errorf("%s must supply encounter settings for %s", cfg.Source, cfg.BossPreset)
		}
		encounter.Targets, healing = []*adapter.Target{target}, model
		files = append(files, "assets/database/db.bin")
	}
	if len(encounter.GetTargets()) == 0 || encounter.Targets[0].GetLevel() <= 0 {
		return fightProfile{}, fmt.Errorf("%s must supply a boss target", cfg.Source)
	}
	encounter.Duration, encounter.DurationVariation = cfg.Duration, cfg.Variation
	target := encounter.Targets[0]
	if cfg.BossDamage != nil {
		target.MinBaseDamage = *cfg.BossDamage
	}
	if cfg.DamageSpread != nil {
		target.DamageSpread = *cfg.DamageSpread
	}
	if cfg.SwingSeconds != nil {
		target.SwingSpeed = *cfg.SwingSeconds
	}
	if target.MinBaseDamage <= 0 || target.DamageSpread < 0 || target.SwingSpeed <= 0 {
		return fightProfile{}, fmt.Errorf("boss damage and swing interval must be positive, and damage spread must be nonnegative")
	}
	if len(cfg.HealingModel) != 0 {
		healing = &adapter.HealingModel{}
		if err := protojson.Unmarshal(cfg.HealingModel, healing); err != nil {
			return fightProfile{}, fmt.Errorf("tank_healing_model: %w", err)
		}
	}
	if healing.GetHps() <= 0 || healing.GetCadenceSeconds() <= 0 || healing.GetCadenceVariation() < 0 || healing.GetBurstWindow() <= 0 ||
		!fraction(healing.GetAbsorbFrac()) || !fraction(healing.GetInspirationUptime()) {
		return fightProfile{}, fmt.Errorf("tank healing requires positive healing, cadence and burst window, nonnegative cadence variation, and fractions in [0, 1]")
	}
	encounter.Targets = make([]*adapter.Target, cfg.Targets)
	for i := range encounter.Targets {
		encounter.Targets[i] = pb.CloneOf(target)
	}
	return fightProfile{
		fixedTierSeconds: cfg.FixedTierSeconds, version: cfg.Version,
		provenance: FightProfileProvenance{UpstreamCommit: upstream.Commit, UpstreamFiles: uniqueFiles(nil, files)},
		encounter:  encounter,
		healing:    healing,
	}, nil
}

func fraction(value float64) bool { return value >= 0 && value <= 1 }

func loadBuffs(cfg buffConfig, knownIDs map[int32]bool) (buffProfile, error) {
	if strings.TrimSpace(cfg.Version) == "" || len(cfg.Consumables) == 0 {
		return buffProfile{}, fmt.Errorf("version and consumables are required")
	}
	profile := buffProfile{
		version: cfg.Version, raid: &adapter.RaidBuffs{}, party: &adapter.PartyBuffs{}, player: &adapter.PlayerBuffs{}, debuffs: &adapter.Debuffs{},
		consumables: make(map[string]*adapter.Consumables),
	}
	for _, section := range []struct {
		name string
		raw  json.RawMessage
		dest pb.Message
	}{
		{"raid_buffs", cfg.RaidBuffs, profile.raid}, {"party_buffs", cfg.PartyBuffs, profile.party},
		{"player_buffs", cfg.PlayerBuffs, profile.player}, {"debuffs", cfg.Debuffs, profile.debuffs},
	} {
		// The supported buff messages contain only raid, party, individual and
		// target effects. Strict decoding rejects world buffs and unknown fields.
		if err := protojson.Unmarshal(section.raw, section.dest); err != nil {
			return buffProfile{}, fmt.Errorf("%s: %w", section.name, err)
		}
	}
	for spec, raw := range cfg.Consumables {
		if spec != "default" && !knownSpec(spec) {
			return buffProfile{}, fmt.Errorf("consumables: unknown spec %q", spec)
		}
		consumes := &adapter.Consumables{}
		if err := protojson.Unmarshal(raw, consumes); err != nil {
			return buffProfile{}, fmt.Errorf("consumables.%s: %w", spec, err)
		}
		if err := adapter.CheckConsumables(consumes, knownIDs); err != nil {
			return buffProfile{}, fmt.Errorf("consumables.%s: %w", spec, err)
		}
		profile.consumables[spec] = consumes
	}
	return profile, nil
}

func knownSpec(id string) bool {
	for _, def := range specs {
		if def.id == id {
			return true
		}
	}
	return false
}

func applyProfiles(settings *adapter.Settings, cfg scenarioConfig, fight fightProfile, buff buffProfile) error {
	consumes := buff.consumables[cfg.Spec]
	if consumes == nil {
		consumes = buff.consumables["default"]
	}
	if consumes == nil {
		return fmt.Errorf("buff profile %s has no consumables for %s", cfg.BuffProfile, cfg.Spec)
	}
	settings.Encounter = pb.CloneOf(fight.encounter)
	if cfg.Role == Tank {
		if !adapter.HasSoloTank(settings) {
			return fmt.Errorf("tank base must assign its player as the tank")
		}
		settings.Player.HealingModel = pb.CloneOf(fight.healing)
	}
	settings.RaidBuffs, settings.PartyBuffs = pb.CloneOf(buff.raid), pb.CloneOf(buff.party)
	settings.Player.Buffs, settings.Debuffs = pb.CloneOf(buff.player), pb.CloneOf(buff.debuffs)
	settings.Player.Consumables = pb.CloneOf(consumes)
	return nil
}
