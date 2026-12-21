package results

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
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
	immunity := make(map[[32]byte]bool)
	for _, s := range input.Catalog.Scenarios {
		for _, kind := range []List{TankThreat, TankSurvival} {
			key := listKey{s.Spec, kind}
			if r, ok := lists[key]; ok {
				if err := validateNestedTankSets(kind, r, s, immunity); err != nil {
					return fmt.Errorf("%s: %w", key.path(), err)
				}
			}
		}
		list, ok := lists[listKey{s.Spec, DPS}]
		if !ok || len(s.FixedTierSeconds) == 0 {
			continue
		}
		encounter := s.Builds[0].Settings.Encounter
		expected := search.FightView{ProfileVersion: s.FightProfileVersion, Duration: int(encounter.Duration), Variation: encounter.DurationVariation}
		if list.Fight == nil || *list.Fight != expected || len(list.FixedTiers) != len(s.FixedTierSeconds) {
			return fmt.Errorf("%s: incomplete DPS duration views", s.Spec)
		}
		for _, duration := range s.FixedTierSeconds {
			if !slices.ContainsFunc(list.FixedTiers, func(t search.FixedTier) bool { return t.Duration == duration }) {
				return fmt.Errorf("%s: missing %d-second tier inputs", s.Spec, duration)
			}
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
		versioned, err := ValidatedList(data, list)
		if err != nil {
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
		best := result.Best
		switch list {
		case TankThreat:
			if tmi, maxTMI := best.Metrics.TMI.Mean, *best.Constraints.TMIMax; tmi > maxTMI {
				return 0, fmt.Errorf("%s: winner TMI %g exceeds tmi_max %g", filename, tmi, maxTMI)
			}
		case TankSurvival:
			if tps, minTPS := best.Metrics.TPS.Mean, *best.Constraints.TPSMin; tps < minTPS {
				return 0, fmt.Errorf("%s: winner TPS %g is below tps_min %g", filename, tps, minTPS)
			}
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

// ValidatedList applies the current list version and validates its publication schema.
func ValidatedList(data []byte, list List) (json.RawMessage, error) {
	versioned, err := versionList(data, list)
	if err != nil {
		return nil, err
	}
	if err := Validate(string(list)+".json", versioned); err != nil {
		return nil, err
	}
	return versioned, nil
}

func versionList(data []byte, list List) ([]byte, error) {
	// Keep the simulator's JSON fields and values, including fields unused by assembly.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, fmt.Errorf("expected a result object")
	}
	requiredVersion := schemaVersion
	if list != DPS {
		requiredVersion = tankListVersion
	}
	if v, versioned := fields["schema_version"]; versioned {
		var version int
		if err := json.Unmarshal(v, &version); err != nil || version != requiredVersion {
			return nil, fmt.Errorf("new list requires schema version %d", requiredVersion)
		}
	} else {
		version, err := json.Marshal(requiredVersion)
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
	var fight *search.FightView
	fixed := map[int][]tierlist.Score{}
	views := map[int]search.FightView{}
	for _, key := range sortedLists(results) {
		result := results[key]
		if key.List == DPS && result.Fight != nil {
			if fight != nil && *fight != *result.Fight {
				return TierList{}, fmt.Errorf("inconsistent canonical fights")
			}
			fight = result.Fight
			for _, tier := range result.FixedTiers {
				expected := *fight
				expected.Duration = tier.Duration
				if tier.FightView != expected || len(tier.Rows) != len(result.Builds) || tier.Duration == fight.Duration {
					return TierList{}, fmt.Errorf("%s: mismatched fixed tier", result.Spec)
				}
				views[tier.Duration] = tier.FightView
				for i, row := range tier.Rows {
					b := result.Builds[i]
					if b.ID != row.Build {
						return TierList{}, fmt.Errorf("%s: missing fixed tier row for %s", result.Spec, b.ID)
					}
					score := buildScore(result, b, DPS)
					score.Race, score.Estimate, score.GearSource, score.Duration, score.SampleCount = row.Race, row.DPS, &row.GearSource, tier.Duration, row.DPS.Samples
					fixed[tier.Duration] = append(fixed[tier.Duration], score)
				}
			}
		}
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
	dpsRanking.FightView = fight
	output := TierList{SchemaVersion: schemaVersion, DPS: dpsRanking, Tank: tankRanking}
	for _, duration := range slices.Sorted(maps.Keys(fixed)) {
		scores := fixed[duration]
		if len(scores) != len(dps) {
			return TierList{}, fmt.Errorf("incomplete %d-second scores", duration)
		}
		r, err := tierlist.Build("dps", scores, boundaries)
		if err != nil {
			return TierList{}, err
		}
		view := views[duration]
		r.FightView = &view
		output.Fixed = append(output.Fixed, r)
	}
	return output, nil
}

func buildScore(result search.Result, build search.BuildResult, list List) tierlist.Score {
	score, _ := rankedSet(result, build, list)
	return score
}

func rankedSet(result search.Result, build search.BuildResult, list List) (tierlist.Score, search.Set) {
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
	var selected search.Set
	selectSet := func(race string, set search.Set) {
		selected = set
		score.Race, score.Estimate = race, estimate(set)
		if list == DPS && result.Fight != nil {
			score.GearSource = &search.GearSource{Source: "searched", WowsimsLink: set.WowsimsLink}
			score.SampleCount, score.Duration = score.Samples, result.Fight.Duration
		}
	}
	selectSet(result.Race, build.Best)
	if list == TankThreat {
		rows := result.Races
		if !score.PublishedBuild {
			if build.BuildComparison == nil {
				return score, selected
			}
			rows = build.Races
		} else {
			selectSet(result.Race, result.Best)
		}
		base := score.Estimate
		for _, row := range rows {
			if row.Race == result.Race {
				continue
			}
			set := row.Gear
			if other := result.OtherRace; score.PublishedBuild && other != nil && other.Race == row.Race {
				set = other.Best
			}
			c := set.Constraints
			if c == nil || !c.CritImmune || c.TMIMax == nil || set.Metrics.TMI == nil || set.Metrics.TMI.Mean > *c.TMIMax {
				continue
			}
			m := estimate(set)
			if m.Mean > score.Mean && m.Mean-base.Mean > math.Hypot(m.Error95, base.Error95) {
				selectSet(row.Race, set)
			}
		}
		return score, selected
	}
	if score.PublishedBuild {
		selectSet(result.Race, result.Best)
		if other := result.OtherRace; other != nil {
			selectSet(other.Race, other.Best)
		}
		return score, selected
	}
	if build.BuildComparison == nil {
		return score, selected
	}
	var highest float64
	for _, row := range build.Races {
		improves := row.ImprovesDPS(build.Best.Metrics.DPS.Mean)
		candidate := estimate(row.Gear)
		if improves && candidate.Mean > highest {
			selectSet(row.Race, row.Gear)
			highest = candidate.Mean
		}
	}
	return score, selected
}
