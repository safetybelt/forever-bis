// Package config loads and validates the checked-in scenario catalog.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	pb "google.golang.org/protobuf/proto"
)

type Role string

const (
	DPS  Role = "dps"
	Tank Role = "tank"
)

type specDefinition struct {
	id, directory, class string
	role                 Role
}

func spec(id, directory, class string, role Role) specDefinition {
	return specDefinition{id, "ui/specs/" + directory, "Class" + class, role}
}

var specs = []specDefinition{
	spec("balance_druid", "druid/balance", "Druid", DPS),
	spec("feral_cat_druid", "druid/feralcat", "Druid", DPS),
	spec("feral_bear_druid", "druid/feralbear", "Druid", Tank),
	spec("hunter", "hunter/dps", "Hunter", DPS),
	spec("mage", "mage/dps", "Mage", DPS),
	spec("protection_paladin", "paladin/protection", "Paladin", Tank),
	spec("retribution_paladin", "paladin/retribution", "Paladin", DPS),
	spec("dps_priest", "priest/dps", "Priest", DPS),
	spec("rogue", "rogue/dps", "Rogue", DPS),
	spec("elemental_shaman", "shaman/elemental", "Shaman", DPS),
	spec("enhancement_shaman", "shaman/enhancement", "Shaman", DPS),
	spec("warlock", "warlock/dps", "Warlock", DPS),
	spec("dps_warrior", "warrior/dps", "Warrior", DPS),
	spec("protection_warrior", "warrior/protection", "Warrior", Tank),
}

type PageNote struct {
	Text   string `json:"text"`
	Reason string `json:"reason"`
}

type scenarioConfig struct {
	PageNotes    []PageNote    `json:"page_notes,omitempty"`
	Spec         string        `json:"spec"`
	Role         Role          `json:"role"`
	FightProfile string        `json:"fight_profile"`
	BuffProfile  string        `json:"buff_profile"`
	Rotation     string        `json:"rotation,omitempty"`
	Base         baseConfig    `json:"base,omitempty"`
	Builds       []buildConfig `json:"builds"`
}

type buildConfig struct {
	TPSRule    AggroRule `json:"tps_rule,omitempty"`
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Purpose    string    `json:"purpose"`
	Talents    string    `json:"talents,omitempty"`
	BuildFile  string    `json:"build_file,omitempty"`
	PresetGear string    `json:"preset_gear,omitempty"`
	Rotation   string    `json:"rotation,omitempty"`
}

type Cache struct {
	MaxMBPerSpec int `json:"max_mb_per_spec"`
	KeepRuns     int `json:"keep_runs"`
}
type Resume struct {
	BulkMSPerIteration         float64 `json:"bulk_ms_per_iteration"`
	MaxCallMinutes             int     `json:"max_call_minutes"`
	SegmentMinutes             int     `json:"segment_minutes"`
	SegmentsPerRun             int     `json:"segments_per_run"`
	MaxContinuations           int     `json:"max_continuations"`
	ExhaustiveMaxContinuations int     `json:"exhaustive_max_continuations"`
}

type Catalog struct {
	LongCooldownTrinkets LongCooldownTrinkets
	Cache                Cache
	Resume               Resume
	ClassDirectories     map[string]string
	CurrentPhase         int
	ItemOverrides        []ItemOverride
	Pruning              Pruning
	Ranking              Ranking
	Scenarios            []Scenario
}

type Scenario struct {
	TMIMarginPct           *float64
	FixedTierSeconds       []int
	PageNotes              []PageNote
	UpstreamDirectory      string
	Alternatives           Alternatives
	Policy                 *SearchPolicy
	OpeningPolicy          *SearchPolicy // Weapon screen settings retained when the rest of the search is exhaustive.
	Spec                   string
	Role                   Role
	DefaultRace            adapter.Race
	EligibleRaces          []adapter.Race
	RaceFactions           map[adapter.Race]adapter.Faction // Shared across scenarios; read-only.
	FightProfile           string
	FightProfileVersion    string
	FightProfileProvenance FightProfileProvenance
	BuffProfile            string
	BuffProfileVersion     string
	Base                   Base
	SupersededBridge       bool
	Warnings               []string
	Builds                 []TalentBuild
}

type TalentBuild struct {
	TPSRule AggroRule
	BuildDetails
	ID            string
	Name          string
	Purpose       string
	Settings      *adapter.Settings
	PresetPath    string
	PresetGear    *adapter.EquipmentSpec
	UpstreamFiles []string
}

type ItemOverride struct {
	ItemID int32  `json:"item_id"`
	Action string `json:"action"`
	Reason string `json:"reason"`
	Date   string `json:"date"`
}

type projectSettings struct {
	TMIMarginPct *float64     `json:"tmi_margin_pct"`
	Alternatives Alternatives `json:"alternatives"`
	SearchPolicy
	Nightly struct {
		TargetHours int `json:"target_hours"`
	} `json:"nightly"`
	Cache            Cache               `json:"cache"`
	Resume           Resume              `json:"resume"`
	ClassDirectories map[string]string   `json:"class_directories"`
	CurrentPhase     int                 `json:"current_phase"`
	Pruning          Pruning             `json:"pruning"`
	Ranking          Ranking             `json:"ranking"`
	EligibleRaces    map[string][]string `json:"eligible_races"`
	RaceToFaction    raceFactionConfig   `json:"race_to_faction"`
	SpecIcons        specIconConfig      `json:"spec_icons"`
	TreeIcons        treeIconConfig      `json:"tree_icons"`
}

type raceFactionConfig struct {
	Path   string                     `json:"path"`
	Commit string                     `json:"commit"`
	Value  map[string]adapter.Faction `json:"value"`
}

// Load resolves every supported spec against the supplied pinned source tree.
func Load(files fs.FS, upstream adapter.Presets) (*Catalog, error) {
	var settings projectSettings
	if err := readJSON(files, "settings.json", &settings); err != nil {
		return nil, err
	}
	if settings.Nightly.TargetHours < 1 || settings.Cache.MaxMBPerSpec < 1 || settings.Cache.KeepRuns < 1 || settings.Resume.MaxCallMinutes < 1 || settings.Resume.SegmentMinutes < 1 || settings.Resume.MaxCallMinutes+settings.Resume.SegmentMinutes >= 360 || settings.Resume.SegmentsPerRun < 1 || settings.Resume.SegmentsPerRun > 256 || settings.Resume.MaxContinuations < 0 || settings.Resume.ExhaustiveMaxContinuations < settings.Resume.MaxContinuations {
		return nil, fmt.Errorf("settings.json: invalid cache budget or segment limits")
	}
	for _, def := range specs {
		dir := settings.ClassDirectories[def.class]
		if !fs.ValidPath(dir) || path.Dir(dir) != "sim" {
			return nil, fmt.Errorf("invalid simulation directory for %s", def.class)
		}
		info, err := fs.Stat(upstream, dir)
		if err != nil || !info.IsDir() {
			return nil, fmt.Errorf("missing simulation directory %s for %s", dir, def.class)
		}
	}
	if err := settings.Alternatives.Validate(); err != nil {
		return nil, fmt.Errorf("settings.json: %w", err)
	}
	if err := settings.Validate(); err != nil {
		return nil, fmt.Errorf("settings.json: %w", err)
	}
	if settings.Ranking.TMITargetErrorPct <= 0 || settings.Resume.BulkMSPerIteration <= 0 {
		return nil, fmt.Errorf("settings.json: TMI precision and bulk iteration cost must be positive")
	}
	if settings.CurrentPhase <= 0 {
		return nil, fmt.Errorf("settings.json: current_phase must be positive")
	}
	if err := settings.Pruning.Validate(); err != nil {
		return nil, fmt.Errorf("settings.json: %w", err)
	}
	if err := settings.Ranking.Validate(); err != nil {
		return nil, fmt.Errorf("settings.json: %w", err)
	}
	factions, err := settings.RaceToFaction.resolve(upstream)
	if err != nil {
		return nil, fmt.Errorf("settings.json: race_to_faction: %w", err)
	}
	if err := settings.SpecIcons.validate(upstream); err != nil {
		return nil, fmt.Errorf("settings.json: spec_icons: %w", err)
	}
	var overrides []ItemOverride
	if err := readJSON(files, "item_overrides.json", &overrides); err != nil {
		return nil, err
	}
	if err := validateOverrides(overrides); err != nil {
		return nil, fmt.Errorf("item_overrides.json: %w", err)
	}
	profiles, err := loadProfiles(files, upstream)
	if err != nil {
		return nil, err
	}
	catalog := &Catalog{LongCooldownTrinkets: settings.LongCooldownTrinkets, Cache: settings.Cache, Resume: settings.Resume, ClassDirectories: settings.ClassDirectories, CurrentPhase: settings.CurrentPhase, ItemOverrides: overrides, Pruning: settings.Pruning, Ranking: settings.Ranking}
	entries, err := fs.ReadDir(files, "scenarios")
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !slices.ContainsFunc(specs, func(def specDefinition) bool { return entry.Name() == def.id+".json" }) {
			return nil, fmt.Errorf("unknown scenario file scenarios/%s", entry.Name())
		}
	}
	for _, def := range specs {
		name := path.Join("scenarios", def.id+".json")
		var cfg scenarioConfig
		if err := readJSON(files, name, &cfg); err != nil {
			return nil, err
		}
		scenario, err := loadScenario(upstream, def, cfg, profiles, settings.EligibleRaces[def.class], factions)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if scenario.Role == Tank {
			scenario.TMIMarginPct = settings.TMIMarginPct
		}
		scenario.Policy = &settings.SearchPolicy
		scenario.Alternatives = settings.Alternatives
		catalog.Scenarios = append(catalog.Scenarios, scenario)
	}
	if err := settings.TreeIcons.validate(upstream, catalog.Scenarios); err != nil {
		return nil, fmt.Errorf("settings.json: tree_icons: %w", err)
	}
	return catalog, nil
}

// specIconConfig cites upstream's per-spec getIcon names. The icons are display
// only (the site reads them from settings.json), so they stay out of every fingerprint.
type specIconConfig struct {
	Path   string            `json:"path"`
	Commit string            `json:"commit"`
	Value  map[string]string `json:"value"`
}

var iconName = regexp.MustCompile(`^[a-z0-9_-]+$`)

func (cfg specIconConfig) validate(upstream adapter.Presets) error {
	if cfg.Path != "ui/sim/player/specs/" || !commitID.MatchString(cfg.Commit) {
		return fmt.Errorf("expected the upstream getIcon path and full commit")
	}
	for name := range cfg.Value {
		if !slices.ContainsFunc(specs, func(def specDefinition) bool { return def.id == name }) {
			return fmt.Errorf("unknown scenario %q", name)
		}
	}
	for _, def := range specs {
		icon, ok := cfg.Value[def.id]
		if !ok {
			return fmt.Errorf("scenario %s has no icon", def.id)
		}
		if !iconName.MatchString(icon) {
			return fmt.Errorf("invalid icon name %q for %s", icon, def.id)
		}
		file := path.Join(cfg.Path, strings.ToLower(strings.TrimPrefix(def.class, "Class"))+".ts")
		source, err := fs.ReadFile(upstream, file)
		if err != nil {
			return fmt.Errorf("upstream citation: %w", err)
		}
		if !bytes.Contains(source, []byte("wowheadIconUrl('"+icon+"'")) {
			return fmt.Errorf("%s does not contain wowheadIconUrl('%s'", file, icon)
		}
	}
	return nil
}

// treeIconConfig maps each talent tree a build of a merged-DPS scenario can have
// as its main tree to an icon. Upstream has no per-tree icon, so this table is
// hand-kept (cited in Source); only the tree names are checked against upstream.
// Display only: like spec_icons it stays out of the Catalog and every fingerprint.
type treeIconConfig struct {
	Source string                       `json:"source"`
	Value  map[string]map[string]string `json:"value"`
}

func (cfg treeIconConfig) validate(upstream adapter.Presets, scenarios []Scenario) error {
	if !strings.HasPrefix(cfg.Source, "https://") {
		return fmt.Errorf("expected an https source citation")
	}
	for id, trees := range cfg.Value {
		i := slices.IndexFunc(specs, func(def specDefinition) bool { return def.id == id })
		if i < 0 {
			return fmt.Errorf("unknown scenario %q", id)
		}
		file := path.Join("ui/sim/talents/trees", strings.ToLower(strings.TrimPrefix(specs[i].class, "Class"))+".json")
		data, err := fs.ReadFile(upstream, file)
		if err != nil {
			return fmt.Errorf("upstream tree names: %w", err)
		}
		var upstreamTrees []struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(data, &upstreamTrees); err != nil {
			return fmt.Errorf("upstream tree names: %w", err)
		}
		names := make([]string, len(upstreamTrees))
		for i, t := range upstreamTrees {
			names[i] = t.Name
		}
		for tree, icon := range trees {
			if !slices.Contains(names, tree) {
				return fmt.Errorf("%s: %q is not a talent tree in %s", id, tree, file)
			}
			if !iconName.MatchString(icon) {
				return fmt.Errorf("%s: invalid icon name %q for %s", id, icon, tree)
			}
		}
		for _, scenario := range scenarios {
			if scenario.Spec != id {
				continue
			}
			for _, build := range scenario.Builds {
				tree, err := MainTree(build.Talents.Trees)
				if err != nil {
					return fmt.Errorf("%s build %s: %w", id, build.ID, err)
				}
				if _, ok := trees[tree]; !ok {
					return fmt.Errorf("%s build %s: main tree %s has no icon", id, build.ID, tree)
				}
			}
		}
	}
	return nil
}

// MainTree is the talent tree with the most points. A tie has no main tree.
func MainTree(trees []TalentTree) (string, error) {
	best := -1
	for i, tree := range trees {
		if best < 0 || tree.Points > trees[best].Points {
			best = i
		}
	}
	if best < 0 {
		return "", fmt.Errorf("no talent trees")
	}
	for i, tree := range trees {
		if i != best && tree.Points == trees[best].Points {
			return "", fmt.Errorf("tied main tree %s and %s", trees[best].Name, tree.Name)
		}
	}
	return trees[best].Name, nil
}

func (cfg raceFactionConfig) resolve(upstream adapter.Presets) (map[adapter.Race]adapter.Faction, error) {
	if cfg.Path != "ui/sim/proto/utils.ts" || !commitID.MatchString(cfg.Commit) {
		return nil, fmt.Errorf("expected the upstream raceToFaction path and full commit")
	}
	if _, err := fs.Stat(upstream, cfg.Path); err != nil {
		return nil, fmt.Errorf("upstream citation: %w", err)
	}
	factions := make(map[adapter.Race]adapter.Faction, len(cfg.Value))
	for name, faction := range cfg.Value {
		race, ok := adapter.ParseRace(name)
		if !ok || faction != adapter.Alliance && faction != adapter.Horde {
			return nil, fmt.Errorf("invalid race or faction in %q: %q", name, faction)
		}
		factions[race] = faction
	}
	return factions, nil
}

func loadScenario(upstream adapter.Presets, def specDefinition, cfg scenarioConfig, profiles profileCatalog, raceNames []string, factions map[adapter.Race]adapter.Faction) (Scenario, error) {
	if cfg.Spec != def.id || cfg.Role != def.role {
		return Scenario{}, fmt.Errorf("expected spec %q and role %q", def.id, def.role)
	}
	fight, ok := profiles.fights[cfg.FightProfile]
	if !ok {
		return Scenario{}, fmt.Errorf("unknown fight profile %q", cfg.FightProfile)
	}
	buff, ok := profiles.buffs[cfg.BuffProfile]
	if !ok {
		return Scenario{}, fmt.Errorf("unknown buff profile %q", cfg.BuffProfile)
	}
	base, provenance, err := resolveBase(upstream, def, cfg)
	if err != nil {
		return Scenario{}, err
	}
	races, err := validateRaces(raceNames, base.Player.Race, factions)
	if err != nil {
		return Scenario{}, err
	}
	if err := applyProfiles(base, cfg, fight, buff); err != nil {
		return Scenario{}, err
	}
	builds, err := resolveBuilds(upstream, def, cfg.Builds, base, rotationFile(provenance.UpstreamFiles))
	if err != nil {
		return Scenario{}, err
	}
	for i := range builds {
		if builds[i].PresetPath == "" {
			builds[i].PresetPath = gearFile(provenance.UpstreamFiles)
		}
	}
	for _, note := range cfg.PageNotes {
		if strings.TrimSpace(note.Text) == "" || strings.TrimSpace(note.Reason) == "" {
			return Scenario{}, fmt.Errorf("page note requires text and reason")
		}
	}
	return Scenario{
		PageNotes:         append([]PageNote{}, cfg.PageNotes...),
		UpstreamDirectory: def.directory, Spec: cfg.Spec, Role: cfg.Role, DefaultRace: base.Player.Race, EligibleRaces: races, RaceFactions: factions,
		FixedTierSeconds: fight.fixedTierSeconds, FightProfile: cfg.FightProfile, FightProfileVersion: fight.version, FightProfileProvenance: fight.provenance,
		BuffProfile: cfg.BuffProfile, BuffProfileVersion: buff.version,
		Base: provenance, Builds: builds,
		SupersededBridge: provenance.Source == SIML && len(cfg.Base.Bridge) != 0 && string(cfg.Base.Bridge) != "null",
		Warnings:         scenarioWarnings(cfg, provenance),
	}, nil
}

func scenarioWarnings(cfg scenarioConfig, base Base) []string {
	var warnings []string
	if _, ok := base.Bridge["healingModel"]; ok && cfg.Role == Tank {
		warnings = append(warnings, fmt.Sprintf("base.bridge.healingModel is overridden by fight profile %q", cfg.FightProfile))
	}
	if _, ok := base.Bridge["consumables"]; ok {
		warnings = append(warnings, fmt.Sprintf("base.bridge.consumables is overridden by buff profile %q", cfg.BuffProfile))
	}
	if cfg.Rotation != "" && !base.usedFallbackRotation {
		warnings = append(warnings, fmt.Sprintf("rotation %q is a fallback and the %s base already supplies an APL", cfg.Rotation, base.Source))
	}
	return warnings
}

func validateRaces(names []string, defaultRace adapter.Race, factions map[adapter.Race]adapter.Faction) ([]adapter.Race, error) {
	var races []adapter.Race
	for _, name := range names {
		race, ok := adapter.ParseRace(name)
		if !ok || slices.Contains(races, race) {
			return nil, fmt.Errorf("invalid or duplicate eligible race %q", name)
		}
		if _, ok := factions[race]; !ok {
			return nil, fmt.Errorf("eligible race %s has no faction in race_to_faction", race)
		}
		races = append(races, race)
	}
	if !slices.Contains(races, defaultRace) {
		return nil, fmt.Errorf("upstream default race %s is missing from eligible races", defaultRace)
	}
	return races, nil
}

func resolveBuilds(upstream adapter.Presets, def specDefinition, configs []buildConfig, base *adapter.Settings, baseRotation string) ([]TalentBuild, error) {
	if len(configs) < 2 || len(configs) > 4 {
		return nil, fmt.Errorf("expected 2 to 4 talent builds, got %d", len(configs))
	}
	trees, err := upstream.TalentTrees(def.class)
	if err != nil {
		return nil, err
	}
	ids, names, talentStrings := map[string]bool{}, map[string]bool{}, map[string]bool{}
	var builds []TalentBuild
	for _, cfg := range configs {
		if cfg.ID == "" || strings.TrimSpace(cfg.Name) == "" || strings.TrimSpace(cfg.Purpose) == "" || strings.ContainsAny(cfg.Purpose, "\r\n") {
			return nil, fmt.Errorf("each build needs an id, name and one-line purpose")
		}
		if def.role == DPS {
			if _, err := cfg.TPSRule.Divisor(); err != nil {
				return nil, fmt.Errorf("build %s: %w", cfg.ID, err)
			}
		}
		build, err := resolveBuild(upstream, def, cfg, base)
		if err != nil {
			return nil, fmt.Errorf("build %s: %w", cfg.ID, err)
		}
		details, talents, err := describeTalents(trees, build.Settings.Player.TalentsString)
		if err != nil {
			return nil, fmt.Errorf("build %s: %w", cfg.ID, err)
		}
		if ids[cfg.ID] || names[cfg.Name] || talentStrings[talents] {
			return nil, fmt.Errorf("build %s repeats an id, name or talent allocation", cfg.ID)
		}
		ids[cfg.ID], names[cfg.Name], talentStrings[talents] = true, true, true
		build.Talents = details
		if build.Rotation.UpstreamFile == "" {
			build.Rotation.UpstreamFile = baseRotation
		}
		builds = append(builds, build)
	}
	return builds, nil
}

func gearFile(files []string) string {
	for _, file := range files {
		if strings.Contains(file, "/gear_sets/") {
			return file
		}
	}
	return files[0]
}

func resolveBuild(upstream adapter.Presets, def specDefinition, cfg buildConfig, base *adapter.Settings) (TalentBuild, error) {
	settings := pb.CloneOf(base)
	files := []string{}
	var rotationPath, presetPath string
	preset := base.Player.Equipment
	if cfg.BuildFile != "" {
		if cfg.Talents != "" {
			return TalentBuild{}, fmt.Errorf("talents and build_file are mutually exclusive")
		}
		build, buildFiles, err := readSpecFile(upstream, def, cfg.BuildFile, "builds", ".build.json", ".siml")
		if err != nil {
			return TalentBuild{}, err
		}
		if err := adapter.ApplyBuild(settings, build, def.id); err != nil {
			return TalentBuild{}, err
		}
		if gear := build.GetPlayer().GetEquipment(); len(gear.GetItems()) > 0 {
			preset = gear
			presetPath = gearFile(buildFiles)
		}
		files = uniqueFiles(files, buildFiles)
		if cfg.Rotation == "" {
			rotationPath = rotationFile(buildFiles)
			if err := adapter.SetAPL(settings, build); err != nil {
				return TalentBuild{}, fmt.Errorf("%s: %w", cfg.BuildFile, err)
			}
		}
	} else if cfg.Talents != "" {
		settings.Player.TalentsString = cfg.Talents
	}
	if cfg.Rotation != "" {
		rotation, rotationFiles, err := readSpecFile(upstream, def, cfg.Rotation, "apls", ".apl.json", ".apl.siml")
		if err != nil {
			return TalentBuild{}, err
		}
		if err := adapter.SetAPL(settings, rotation); err != nil {
			return TalentBuild{}, fmt.Errorf("%s: %w", cfg.Rotation, err)
		}
		rotationPath = rotationFiles[0]
		files = uniqueFiles(files, rotationFiles)
	}
	if cfg.PresetGear != "" {
		gear, gearFiles, err := readSpecFile(upstream, def, cfg.PresetGear, "gear_sets", ".gear.json", ".gear.siml")
		if err != nil {
			return TalentBuild{}, err
		}
		presetPath = gearFiles[0]
		preset = gear.GetPlayer().GetEquipment()
		if len(preset.GetItems()) == 0 {
			return TalentBuild{}, fmt.Errorf("%s: empty preset gear", cfg.PresetGear)
		}
		files = uniqueFiles(files, gearFiles)
	}
	return TalentBuild{TPSRule: cfg.TPSRule, BuildDetails: BuildDetails{Rotation: Rotation{UpstreamFile: rotationPath}}, PresetGear: preset, PresetPath: presetPath, ID: cfg.ID, Name: cfg.Name, Purpose: cfg.Purpose, Settings: settings, UpstreamFiles: files}, nil
}

func validateOverrides(overrides []ItemOverride) error {
	if overrides == nil {
		return fmt.Errorf("expected a list of item overrides")
	}
	seen := map[int32]bool{}
	for _, override := range overrides {
		if override.ItemID <= 0 || seen[override.ItemID] {
			return fmt.Errorf("invalid or duplicate item id %d", override.ItemID)
		}
		seen[override.ItemID] = true
		if override.Action != "include" && override.Action != "exclude" {
			return fmt.Errorf("item %d: action must be include or exclude", override.ItemID)
		}
		if _, err := time.Parse(time.DateOnly, override.Date); err != nil || strings.TrimSpace(override.Reason) == "" {
			return fmt.Errorf("item %d: a reason and YYYY-MM-DD date are required", override.ItemID)
		}
	}
	return nil
}

func readJSON(files fs.FS, name string, dest any) error {
	data, err := fs.ReadFile(files, name)
	if err == nil {
		err = decodeJSON(data, dest)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func decodeJSON(data []byte, dest any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dest); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("unexpected content after JSON value")
	}
	return nil
}
