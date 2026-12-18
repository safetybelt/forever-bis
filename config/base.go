package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/safetybelt/forever-bis/adapter"
	"google.golang.org/protobuf/encoding/protojson"
)

type BaseSource string

const (
	SIML    BaseSource = "siml"
	Build   BaseSource = "build"
	Presets BaseSource = "presets"
)

type BridgeValue struct {
	Value  json.RawMessage `json:"value"`
	Path   string          `json:"path"`
	Commit string          `json:"commit"`
}

type Base struct {
	Source        BaseSource             `json:"source"`
	UpstreamFiles []string               `json:"upstream_files"`
	Bridge        map[string]BridgeValue `json:"bridge,omitempty"`

	usedFallbackRotation bool
}

type baseConfig struct {
	Build  string          `json:"build,omitempty"`
	Gear   string          `json:"gear,omitempty"`
	APL    string          `json:"apl,omitempty"`
	Bridge json.RawMessage `json:"bridge,omitempty"`
}

func resolveBase(upstream adapter.Presets, def specDefinition, cfg scenarioConfig) (*adapter.Settings, Base, error) {
	metadata := Base{Source: SIML}
	settings, files, err := upstream.Read(path.Join(def.directory, "defaults.siml"))
	switch {
	case err == nil:
		metadata.UpstreamFiles = files
	case !errors.Is(err, fs.ErrNotExist):
		return nil, Base{}, err
	case cfg.Base.Build != "":
		metadata.Source = Build
		settings, metadata.UpstreamFiles, err = readSpecFile(upstream, def, cfg.Base.Build, "builds", ".build.json", ".siml")
	default:
		metadata.Source = Presets
		settings, metadata, err = resolvePresets(upstream, def, cfg)
	}
	if err != nil {
		return nil, Base{}, err
	}
	if err := adapter.CheckPlayer(settings, def.id, def.class); err != nil {
		return nil, Base{}, err
	}
	if err := adapter.SetAPL(settings, settings); err != nil {
		rotation, files, readErr := readSpecFile(upstream, def, cfg.Rotation, "apls", ".apl.json", ".apl.siml")
		if readErr != nil {
			return nil, Base{}, fmt.Errorf("base has no APL: %w", readErr)
		}
		if err := adapter.SetAPL(settings, rotation); err != nil {
			return nil, Base{}, fmt.Errorf("%s: %w", cfg.Rotation, err)
		}
		metadata.UpstreamFiles = uniqueFiles(metadata.UpstreamFiles, files)
		metadata.usedFallbackRotation = true
	}
	return settings, metadata, nil
}

func resolvePresets(upstream adapter.Presets, def specDefinition, cfg scenarioConfig) (*adapter.Settings, Base, error) {
	gear, gearFiles, err := readSpecFile(upstream, def, cfg.Base.Gear, "gear_sets", ".gear.json", ".gear.siml")
	if err != nil {
		return nil, Base{}, err
	}
	apl, aplFiles, err := readSpecFile(upstream, def, cfg.Base.APL, "apls", ".apl.json", ".apl.siml")
	if err != nil {
		return nil, Base{}, err
	}
	settings, bridge, err := decodeBridge(upstream, def, cfg.Base.Bridge)
	if err != nil {
		return nil, Base{}, err
	}
	settings.Player.Equipment = gear.GetPlayer().GetEquipment()
	if err := adapter.SetAPL(settings, apl); err != nil {
		return nil, Base{}, fmt.Errorf("%s: %w", cfg.Base.APL, err)
	}
	if entry, ok := bridge["aplBooleans"]; ok {
		var values map[string]*bool
		if err := decodeJSON(entry.Value, &values); err != nil {
			return nil, Base{}, fmt.Errorf("bridge.aplBooleans: %w", err)
		}
		for name, enabled := range values {
			if enabled == nil {
				return nil, Base{}, fmt.Errorf("bridge.aplBooleans[%q]: expected true or false, got null", name)
			}
			if err := adapter.SetAPLBoolean(settings, name, *enabled); err != nil {
				return nil, Base{}, fmt.Errorf("%s: %w", cfg.Base.APL, err)
			}
		}
	}
	return settings, Base{Source: Presets, UpstreamFiles: uniqueFiles(gearFiles, aplFiles), Bridge: bridge}, nil
}

func readSpecFile(upstream adapter.Presets, def specDefinition, name, directory string, extensions ...string) (*adapter.Settings, []string, error) {
	if !fs.ValidPath(name) || !strings.HasPrefix(name, directory+"/") || !slices.ContainsFunc(extensions, func(ext string) bool {
		return strings.HasSuffix(name, ext)
	}) {
		return nil, nil, fmt.Errorf("expected an upstream file in %s/%s, got %q", def.directory, directory, name)
	}
	return upstream.Read(path.Join(def.directory, name))
}

var commitID = regexp.MustCompile(`^[0-9a-f]{40}$`)

func decodeBridge(upstream adapter.Presets, def specDefinition, raw json.RawMessage) (*adapter.Settings, map[string]BridgeValue, error) {
	var bridge map[string]BridgeValue
	if err := decodeJSON(raw, &bridge); err != nil {
		return nil, nil, fmt.Errorf("bridge: %w", err)
	}
	required := []string{"race", "talentsString", "profession1", "profession2", "specOptions", "distanceFromTarget", "reactionTimeMs", "reactionTimeMaxMs"}
	if def.role == Tank {
		required = append(required, "tanks", "inFrontOfTarget")
	}
	for _, name := range required {
		if _, ok := bridge[name]; !ok {
			return nil, nil, fmt.Errorf("bridge.%s is required", name)
		}
	}
	player := map[string]any{"class": def.class}
	setup := map[string]any{"player": player}
	for name, entry := range bridge {
		if !commitID.MatchString(entry.Commit) || !fs.ValidPath(entry.Path) || !strings.HasPrefix(entry.Path, "ui/") || !strings.HasSuffix(entry.Path, ".ts") ||
			len(entry.Value) == 0 || string(entry.Value) == "null" {
			return nil, nil, fmt.Errorf("bridge.%s requires a value, upstream TypeScript path and full commit", name)
		}
		if _, err := fs.Stat(upstream, entry.Path); err != nil {
			return nil, nil, fmt.Errorf("bridge.%s citation: %w", name, err)
		}
		switch name {
		case "aplBooleans":
			// Applied after the preset rotation is loaded.
		case "specOptions":
			player[def.id] = map[string]any{"options": entry.Value}
		case "tanks":
			setup[name] = entry.Value
		case "race", "talentsString", "profession1", "profession2", "distanceFromTarget", "reactionTimeMs", "reactionTimeMaxMs",
			"channelClipDelayMs", "channelClipDelayMaxMs", "healingModel", "inFrontOfTarget", "itemSwap", "enableItemSwap", "consumables":
			player[name] = entry.Value
		default:
			return nil, nil, fmt.Errorf("unknown bridge setting %q", name)
		}
	}
	data, err := json.Marshal(setup)
	if err != nil {
		return nil, nil, err
	}
	settings := &adapter.Settings{}
	if err := protojson.Unmarshal(data, settings); err != nil {
		return nil, nil, fmt.Errorf("bridge: %w", err)
	}
	return settings, bridge, nil
}

func uniqueFiles(first, second []string) []string {
	for _, file := range second {
		if !slices.Contains(first, file) {
			first = append(first, file)
		}
	}
	return first
}
