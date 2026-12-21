package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io/fs"
	"os/exec"
	"path"
	"regexp"
	"strings"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/results"
)

var fullCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

func tankSurvivalFloor(run, configDir fs.FS, linked adapter.Presets, forLiveTarget bool) (results.ThreatFloor, error) {
	loadCatalog := func(commit, upstreamCommit string) (*config.Catalog, error) {
		if forLiveTarget && (linked.Commit == "" || upstreamCommit != linked.Commit) {
			return nil, fmt.Errorf("tank target simulator pin %q differs from DPS run upstream commit %q", linked.Commit, upstreamCommit)
		}
		files, err := floorConfig(configDir, commit)
		if err != nil {
			return nil, err
		}
		presets, err := linked.AtCommit(upstreamCommit)
		if err != nil {
			return nil, err
		}
		return config.Load(files, presets)
	}
	return results.TankSurvivalFloor(run, loadCatalog, linked.Commit)
}

// floorConfig checks the supplied JSON against the run's frozen config tree.
// Load from the snapshot so later working-tree edits cannot change the floor.
func floorConfig(supplied fs.FS, commit string) (fs.FS, error) {
	if !fullCommit.MatchString(commit) {
		return nil, fmt.Errorf("expected a full run commit, got %q", commit)
	}
	root, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return nil, fmt.Errorf("locate repository for run %s: %w", commit, err)
	}
	data, err := exec.Command("git", "-C", strings.TrimSpace(string(root)), "archive", "--format=zip", commit+":config").Output()
	if err != nil {
		return nil, fmt.Errorf("read frozen config at %s: %w", commit, err)
	}
	frozen, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	for _, file := range frozen.File {
		if path.Ext(file.Name) != ".json" {
			continue
		}
		expected, err := fs.ReadFile(frozen, file.Name)
		if err != nil {
			return nil, err
		}
		actual, err := fs.ReadFile(supplied, file.Name)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(bytes.ReplaceAll(actual, []byte("\r\n"), []byte("\n")), bytes.ReplaceAll(expected, []byte("\r\n"), []byte("\n"))) {
			return nil, fmt.Errorf("config/%s differs from run commit %s", file.Name, commit)
		}
	}
	return frozen, nil
}
