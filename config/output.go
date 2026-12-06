package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type RunMetadata struct {
	CurrentPhase           int                               `json:"current_phase"`
	FightProfileVersions   map[string]string                 `json:"fight_profile_versions"`
	FightProfileProvenance map[string]FightProfileProvenance `json:"fight_profile_provenance"`
	BuffProfileVersions    map[string]string                 `json:"buff_profile_versions"`
	SupersededBridges      []string                          `json:"superseded_bridges,omitempty"`
}

type FightProfileProvenance struct {
	UpstreamCommit string   `json:"upstream_commit"`
	UpstreamFiles  []string `json:"upstream_files"`
}

type baseMetadata struct {
	Base
	// BuildUpstreamFiles lists additional upstream reads by build ID.
	BuildUpstreamFiles map[string][]string `json:"build_upstream_files"`
}

func (c *Catalog) RunMetadata() RunMetadata {
	metadata := RunMetadata{
		CurrentPhase:           c.CurrentPhase,
		FightProfileVersions:   make(map[string]string),
		FightProfileProvenance: make(map[string]FightProfileProvenance),
		BuffProfileVersions:    make(map[string]string),
	}
	for _, scenario := range c.Scenarios {
		metadata.FightProfileVersions[scenario.FightProfile] = scenario.FightProfileVersion
		metadata.FightProfileProvenance[scenario.FightProfile] = scenario.FightProfileProvenance
		metadata.BuffProfileVersions[scenario.BuffProfile] = scenario.BuffProfileVersion
		if scenario.SupersededBridge {
			metadata.SupersededBridges = append(metadata.SupersededBridges, scenario.Spec)
		}
	}
	return metadata
}

// WriteMetadata exports run configuration and each scenario's upstream provenance.
func (c *Catalog) WriteMetadata(dir string) error {
	for _, scenario := range c.Scenarios {
		base := baseMetadata{Base: scenario.Base, BuildUpstreamFiles: make(map[string][]string, len(scenario.Builds))}
		for _, build := range scenario.Builds {
			base.BuildUpstreamFiles[build.ID] = build.UpstreamFiles
		}
		if err := writeJSON(filepath.Join(dir, "specs", scenario.Spec, "base.json"), base); err != nil {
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
