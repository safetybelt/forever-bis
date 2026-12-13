package results

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/safetybelt/forever-bis/search"
)

type tree map[string][]byte

func encode(value any) ([]byte, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func (t tree) add(name string, value any) error {
	data, err := encode(value)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if err := Validate(name, data); err != nil {
		return err
	}
	t[name] = data
	return nil
}

func readPublished(dir, name string) ([]byte, error) {
	filename := filepath.Join(dir, filepath.FromSlash(name))
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, err
	}
	if err := Validate(name, data); err != nil {
		return nil, fmt.Errorf("%s: %w", filename, err)
	}
	return data, nil
}

func readRun(dir string) (Run, []byte, error) {
	data, err := readPublished(dir, "run.json")
	if err != nil {
		return Run{}, nil, err
	}
	var run Run
	if err := json.Unmarshal(data, &run); err != nil {
		return Run{}, nil, fmt.Errorf("%s run.json: %w", dir, err)
	}
	return run, data, nil
}

func readSnapshot(dir string) (Run, tree, map[listKey]search.Result, error) {
	run, data, err := readRun(dir)
	if err != nil {
		return Run{}, nil, nil, err
	}
	files := tree{"run.json": data}
	results := make(map[listKey]search.Result)
	for _, name := range []string{"changes.json", "warnings.json", "tierlist.json"} {
		files[name], err = readPublished(dir, name)
		if err != nil {
			return Run{}, nil, nil, err
		}
	}
	for _, spec := range slices.Sorted(maps.Keys(run.Specs)) {
		name := "specs/" + spec + "/base.json"
		files[name], err = readPublished(dir, name)
		if err != nil {
			return Run{}, nil, nil, err
		}
		for _, list := range listsFor(run.Specs[spec].Role) {
			if run.Specs[spec].Lists[list] != Complete {
				continue
			}
			key := listKey{spec, list}
			data, err := readPublished(dir, key.path())
			if err != nil {
				return Run{}, nil, nil, err
			}
			var result search.Result
			if err := json.Unmarshal(data, &result); err != nil {
				return Run{}, nil, nil, fmt.Errorf("%s: %w", key.path(), err)
			}
			if result.Spec != spec {
				return Run{}, nil, nil, fmt.Errorf("%s: expected spec %q, got %q", key.path(), spec, result.Spec)
			}
			files[key.path()] = data
			results[key] = result
		}
	}
	return run, files, results, nil
}

func previousSnapshot(dir string) (Run, tree, map[listKey]search.Result, error) {
	run, _, err := readRun(dir)
	if err != nil {
		return Run{}, nil, nil, err
	}
	// A retry can recover the previous files even if updating the latest tree
	// stopped after replacing some of its files.
	archived := filepath.Join(dir, "runs", run.RunID)
	if _, err := os.Stat(archived); err == nil {
		return readSnapshot(archived)
	} else if !errors.Is(err, os.ErrNotExist) {
		return Run{}, nil, nil, err
	}
	return readSnapshot(dir)
}

func publish(output, previous, runID, prevID string, files, previousFiles tree) (retErr error) {
	if err := os.MkdirAll(output, 0755); err != nil {
		return err
	}
	lock := filepath.Join(output, ".assemble-lock")
	if err := os.Mkdir(lock, 0700); err != nil {
		return fmt.Errorf("lock output directory: %w", err)
	}
	defer func() { retErr = errors.Join(retErr, os.Remove(lock)) }()
	current, _, err := readRun(output)
	if err != nil {
		var missing *os.PathError
		if !errors.As(err, &missing) || !errors.Is(err, os.ErrNotExist) || missing.Path != filepath.Join(output, "run.json") {
			return err
		}
	}
	if previous == "" && current.Status == Complete {
		return fmt.Errorf("output holds complete run %q; supply -previous", current.RunID)
	}
	if current.Status == Incomplete && current.RunID == runID {
		path := filepath.Join(output, "runs", runID, "changes.json")
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var changes Changes
		if err := json.Unmarshal(data, &changes); err != nil {
			return err
		}
		if changes.PreviousRun != prevID {
			return fmt.Errorf("continuing %q requires -previous for baseline %q", runID, changes.PreviousRun)
		}
	}
	if current.RunID != "" && current.RunID != prevID && current.RunID != runID {
		return fmt.Errorf("output already contains run %q; use it as -previous", current.RunID)
	}
	history := filepath.Join(output, "runs")
	if err := os.MkdirAll(history, 0755); err != nil {
		return err
	}
	if previous != "" {
		if err := importHistory(previous, history, prevID, runID, previousFiles); err != nil {
			return err
		}
	}
	if err := archive(history, runID, files, true); err != nil {
		return err
	}
	return replaceSnapshot(output, current, files)
}

// Write the manifest last so a failed update can be retried under its old status.
func replaceSnapshot(output string, current Run, files tree) error {
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if name != "run.json" {
			if err := writeFile(output, name, files[name]); err != nil {
				return err
			}
		}
	}
	for _, name := range retiredFiles(current, files) {
		if err := os.Remove(filepath.Join(output, filepath.FromSlash(name))); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return writeFile(output, "run.json", files["run.json"])
}

func retiredFiles(current Run, files tree) []string {
	var retired []string
	for _, spec := range slices.Sorted(maps.Keys(current.Specs)) {
		base := "specs/" + spec + "/base.json"
		if _, kept := files[base]; !kept {
			retired = append(retired, base)
		}
		for _, list := range listsFor(current.Specs[spec].Role) {
			name := (listKey{spec, list}).path()
			if _, kept := files[name]; !kept {
				retired = append(retired, name)
			}
		}
	}
	return retired
}

func importHistory(previous, history, prevID, runID string, previousFiles tree) error {
	from := filepath.Join(previous, "runs")
	snapshot, err := filepath.Abs(previous)
	if err != nil {
		return err
	}
	if filepath.Base(snapshot) == prevID && filepath.Base(filepath.Dir(snapshot)) == "runs" {
		from = filepath.Dir(snapshot)
	}
	entries, err := os.ReadDir(from)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	fromInfo, fromErr := os.Stat(from)
	toInfo, toErr := os.Stat(history)
	if fromErr != nil || toErr != nil || !os.SameFile(fromInfo, toInfo) {
		for _, entry := range entries {
			if !entry.IsDir() || entry.Name()[0] == '.' {
				continue
			}
			run, files, _, err := readSnapshot(filepath.Join(from, entry.Name()))
			if err != nil {
				return err
			}
			if run.RunID != entry.Name() {
				return fmt.Errorf("history directory %s contains run %q", entry.Name(), run.RunID)
			}
			// The incoming results supersede this run's unfinished snapshot.
			if run.RunID == runID && run.Status == Incomplete {
				continue
			}
			if err := archive(history, run.RunID, files, false); err != nil {
				return err
			}
		}
	}
	return archive(history, prevID, previousFiles, false)
}

func archive(history, id string, files tree, resume bool) error {
	destination := filepath.Join(history, id)
	if _, err := os.Stat(destination); err == nil {
		if resume {
			run, _, err := readRun(destination)
			if err != nil {
				return err
			}
			if run.RunID == id && run.Status == Incomplete {
				return replaceSnapshot(destination, run, files)
			}
		}
		_, existing, _, err := readSnapshot(destination)
		if err != nil {
			return err
		}
		if !maps.EqualFunc(existing, files, bytes.Equal) {
			return fmt.Errorf("history already contains different files for run %q", id)
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	stage, err := os.MkdirTemp(history, ".assemble-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	if err := replaceSnapshot(stage, Run{}, files); err != nil {
		return err
	}
	return os.Rename(stage, destination)
}

func writeFile(dir, name string, data []byte) error {
	dest := filepath.Join(dir, filepath.FromSlash(name))
	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	file, err := os.CreateTemp(parent, ".assemble-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), dest)
}
