package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type RunMetadata struct {
	CurrentPhase         int               `json:"current_phase"`
	FightProfileVersions map[string]string `json:"fight_profile_versions"`
	BuffProfileVersions  map[string]string `json:"buff_profile_versions"`
	SupersededBridges    []string          `json:"superseded_bridges,omitempty"`
}

func (c *Catalog) RunMetadata() RunMetadata {
	metadata := RunMetadata{
		CurrentPhase: c.CurrentPhase, FightProfileVersions: make(map[string]string), BuffProfileVersions: make(map[string]string),
	}
	for _, scenario := range c.Scenarios {
		metadata.FightProfileVersions[scenario.FightProfile] = scenario.FightProfileVersion
		metadata.BuffProfileVersions[scenario.BuffProfile] = scenario.BuffProfileVersion
		if scenario.SupersededBridge {
			metadata.SupersededBridges = append(metadata.SupersededBridges, scenario.Spec)
		}
	}
	return metadata
}

// WriteMetadata exports the configuration portion of a run and each scenario's base.
func (c *Catalog) WriteMetadata(dir string) error {
	for _, scenario := range c.Scenarios {
		if err := writeJSON(filepath.Join(dir, "specs", scenario.Spec, "base.json"), scenario.Base); err != nil {
			return err
		}
	}
	return writeJSON(filepath.Join(dir, "run.json"), c.RunMetadata())
}

func writeJSON(name string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
		return err
	}
	return os.WriteFile(name, append(data, '\n'), 0644)
}
