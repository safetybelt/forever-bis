package results

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/search"
	"github.com/safetybelt/forever-bis/tierlist"
)

type Assembly struct {
	Metadata    Metadata
	Catalog     *config.Catalog
	Boundaries  []config.TierBoundary
	KnownIssues map[string][]string
	Inputs      []string
	Previous    string
	Output      string
}

type listKey struct {
	Spec string
	List List
}

func (key listKey) path() string {
	return "specs/" + key.Spec + "/" + string(key.List) + ".json"
}

func sortedLists[V any](lists map[listKey]V) []listKey {
	return slices.SortedFunc(maps.Keys(lists), func(a, b listKey) int {
		return cmp.Or(cmp.Compare(a.Spec, b.Spec), cmp.Compare(a.List, b.List))
	})
}

// Assemble validates the published documents before writing the latest tree
// and the snapshot under runs/<run id>.
func Assemble(input Assembly) error {
	if input.Output == "" || input.Catalog == nil || input.Metadata.Timestamp.IsZero() {
		return fmt.Errorf("assembly requires an output directory, a catalog and a run timestamp")
	}
	run := Run{SchemaVersion: schemaVersion, Metadata: input.Metadata, RunMetadata: input.Catalog.RunMetadata(), Specs: map[string]Spec{}}
	if run.Targets == nil {
		run.Targets = map[string]Target{}
	}
	files := make(tree)
	for _, scenario := range input.Catalog.Scenarios {
		lists := make(map[List]Status)
		for _, list := range listsFor(scenario.Role) {
			lists[list] = Pending
		}
		run.Specs[scenario.Spec] = Spec{Role: scenario.Role, Status: Pending, Lists: lists}
		base := struct {
			SchemaVersion int `json:"schema_version"`
			config.BaseMetadata
		}{schemaVersion, scenario.BaseMetadata()}
		if err := files.add("specs/"+scenario.Spec+"/base.json", base); err != nil {
			return err
		}
	}
	lists := make(map[listKey]search.Result)
	for _, dir := range input.Inputs {
		if err := readInput(dir, run.Specs, files, lists); err != nil {
			return err
		}
	}
	if len(lists) == 0 {
		return fmt.Errorf("no per-spec result files to assemble")
	}
	if err := files.add("run.json", run); err != nil {
		return err
	}
	rankings, err := buildTierList(lists, input.Boundaries)
	if err != nil {
		return err
	}
	if err := files.add("tierlist.json", rankings); err != nil {
		return err
	}
	if err := files.add("warnings.json", buildWarnings(lists, input.KnownIssues)); err != nil {
		return err
	}
	var previous Run
	var priorFiles tree
	var priorLists map[listKey]search.Result
	if input.Previous != "" {
		previous, priorFiles, priorLists, err = previousSnapshot(input.Previous)
		if err != nil {
			return err
		}
		if previous.Status != Complete || previous.RunID == run.RunID {
			return fmt.Errorf("previous directory must contain a distinct complete run: %s", input.Previous)
		}
	}
	changes := buildChanges(run, previous, lists, priorLists)
	if !changes.FirstRun && previous.SchemaVersion < 6 {
		pin, err := adapter.PinnedPresets()
		if err != nil {
			return err
		}
		art, err := pin.ItemAppearances()
		if err != nil {
			return err
		}
		for _, list := range changes.Changes {
			for _, change := range list.Items {
				if ref := change.Before; ref != nil && ref.Quality == "" {
					ref.ItemAppearance = art[ref.ID]
					if ref.Quality == "" {
						ref.Quality = "common"
					}
				}
			}
		}
	}
	if err := files.add("changes.json", changes); err != nil {
		return err
	}
	return publish(input.Output, input.Previous, run.RunID, previous.RunID, files, priorFiles)
}

func readInput(dir string, specs map[string]Spec, files tree, results map[listKey]search.Result) error {
	nested := filepath.Join(dir, "specs")
	entries, err := os.ReadDir(nested)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	count, err := readLists(dir, "", specs, files, results)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			read, err := readLists(filepath.Join(nested, entry.Name()), entry.Name(), specs, files, results)
			if err != nil {
				return err
			}
			count += read
		}
	}
	if count == 0 {
		return fmt.Errorf("no per-spec result files in %s", dir)
	}
	return nil
}

func readLists(dir, expectedSpec string, specs map[string]Spec, files tree, results map[listKey]search.Result) (int, error) {
	count := 0
	for _, list := range []List{DPS, TankThreat, TankSurvival} {
		filename := filepath.Join(dir, string(list)+".json")
		data, err := os.ReadFile(filename)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		versioned, err := versionList(data)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", filename, err)
		}
		if err := Validate(string(list)+".json", versioned); err != nil {
			return 0, fmt.Errorf("%s: %w", filename, err)
		}
		var result search.Result
		if err := json.Unmarshal(versioned, &result); err != nil {
			return 0, fmt.Errorf("%s: %w", filename, err)
		}
		spec, ok := specs[result.Spec]
		if !ok || spec.Lists[list] == "" || expectedSpec != "" && expectedSpec != result.Spec {
			return 0, fmt.Errorf("%s: unexpected spec %q for %s", filename, result.Spec, list)
		}
		key := listKey{result.Spec, list}
		if _, duplicate := results[key]; duplicate {
			return 0, fmt.Errorf("%s: duplicate result for %s/%s", filename, key.Spec, key.List)
		}
		spec.Status = Complete
		spec.Lists[list] = Complete
		specs[result.Spec] = spec
		results[key] = result
		files[key.path()] = versioned
		count++
	}
	return count, nil
}

func versionList(data []byte) ([]byte, error) {
	// Keep the simulator's JSON fields and values, including fields unused by assembly.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, fmt.Errorf("expected a result object")
	}
	if v, versioned := fields["schema_version"]; versioned {
		var version int
		if err := json.Unmarshal(v, &version); err != nil || version != schemaVersion {
			return nil, fmt.Errorf("new list requires schema version %d", schemaVersion)
		}
	} else {
		version, err := json.Marshal(schemaVersion)
		if err != nil {
			return nil, err
		}
		fields["schema_version"] = version
	}
	return encode(fields)
}

func objective(list List, result search.Result) *adapter.Estimate {
	if result.Spec == "" {
		return nil
	}
	metrics := result.Best.Metrics
	switch list {
	case DPS:
		return &metrics.DPS
	case TankThreat:
		return &metrics.TPS
	default:
		return metrics.TMI
	}
}

func buildTierList(results map[listKey]search.Result, boundaries []config.TierBoundary) (TierList, error) {
	var dps, tank []tierlist.Score
	for _, key := range sortedLists(results) {
		result := results[key]
		for _, build := range result.Builds {
			switch key.List {
			case DPS:
				dps = append(dps, buildScore(result, build, DPS))
			case TankThreat:
				tank = append(tank, buildScore(result, build, TankThreat))
			}
		}
	}
	dpsRanking, err := tierlist.Build("dps", dps, boundaries)
	if err != nil {
		return TierList{}, err
	}
	tankRanking, err := tierlist.Build("tps", tank, boundaries)
	if err != nil {
		return TierList{}, err
	}
	return TierList{schemaVersion, dpsRanking, tankRanking}, nil
}

func buildScore(result search.Result, build search.BuildResult, list List) tierlist.Score {
	estimate := func(set search.Set) adapter.Estimate {
		if list == TankThreat {
			return set.Metrics.TPS
		}
		return set.Metrics.DPS
	}
	score := tierlist.Score{
		BuildInfo: tierlist.BuildInfo{
			Spec: result.Spec, Build: build.ID, BuildName: build.Name, Screened: build.Screened,
			Race: result.Race, SearchedRace: result.Race, PublishedBuild: build.ID == result.Build,
		},
		Estimate: estimate(build.Best),
	}
	if score.PublishedBuild {
		score.Estimate = estimate(result.Best)
		if other := result.OtherRace; other != nil {
			score.Race, score.Estimate = other.Race, estimate(other.Best)
		}
		return score
	}
	if build.BuildComparison == nil {
		return score
	}
	var highest float64
	for _, row := range build.Races {
		gain := row.Change.DPSPct
		if list == TankThreat {
			if row.Change.TPSPct == nil {
				continue
			}
			gain = *row.Change.TPSPct
		}
		candidate := estimate(row.Gear)
		if gain > row.Change.ErrorPct && candidate.Mean > highest {
			score.Race, score.Estimate = row.Race, candidate
			highest = candidate.Mean
		}
	}
	return score
}
