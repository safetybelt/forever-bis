// Command bis validates scenario configuration and can export run metadata.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/results"
	"github.com/safetybelt/forever-bis/search"
)

func main() {
	configDir := flag.String("config", "config", "configuration directory")
	outputDir := flag.String("output", "", "directory for run.json and specs/<spec>/base.json")
	dps := flag.String("dps", "", "search one configured DPS spec")
	asOf := flag.String("as-of", "", "RFC3339 run time for reproducible new-item flags (required for targets and tank composition)")
	fingerprint := flag.String("sim-fingerprint", "", "print the simulation cache fingerprint for a spec")
	donor := flag.String("validate-dps-donor", "", "validate staged answers using a producer call journal on stdin")
	assemble := flag.String("assemble", "", "assemble results using the given run metadata JSON and positional per-spec result directories")
	previous := flag.String("previous", "", "previous published run directory for -assemble or -compose")
	floor := flag.String("tank-survival-floor", "", "read the assembled DPS run directory and print the tank target threat floor as JSON")
	target := flag.String("target", "", "run a search target described by JSON")
	dir := flag.String("dir", "", "target checkpoint directory")
	compose := flag.String("compose", "", "compose a canonical list or tank threat dependency from finished target artifacts")
	dpsRun := flag.String("dps-run", "", "frozen assembled DPS run for tank composition")
	survivalRun := flag.String("survival-run", "", "composed tank survivability run for the canonical threat list")
	targets := flag.String("targets", "", "directory containing target artifacts by ID")
	flag.Parse()
	log.SetFlags(0)
	modes := 0
	for _, mode := range []string{*target, *compose, *dps, *assemble, *fingerprint, *floor, *donor} {
		if mode != "" {
			modes++
		}
	}
	if ((*dpsRun != "" || *survivalRun != "") && *compose == "") || modes > 1 || (*target != "" && *dir == "") || (*dir != "" && *target == "" && *compose == "") || (*compose != "") != (*targets != "") || (*compose != "" && *outputDir == "") || (*target != "" && *asOf == "") {
		flag.Usage()
		os.Exit(2)
	}
	if (*assemble == "" && (flag.NArg() != 0 || (*compose == "" && *previous != ""))) || (*assemble != "" && (*dps != "" || *fingerprint != "" || *asOf != "" || *outputDir == "")) {
		flag.Usage()
		os.Exit(2)
	}
	if *donor != "" {
		if err := adapter.ValidateDPSDonor(*donor, os.Stdin); err != nil {
			log.Fatal(err)
		}
		return
	}
	upstream, err := adapter.PinnedPresets()
	if err != nil {
		log.Fatal(err)
	}
	if *floor != "" {
		f, err := tankSurvivalFloor(os.DirFS(*floor), os.DirFS(*configDir), upstream, false)
		if err != nil {
			log.Fatal(err)
		}
		if err := json.NewEncoder(os.Stdout).Encode(f); err != nil {
			log.Fatal(err)
		}
		return
	}
	catalog, err := config.Load(os.DirFS(*configDir), upstream)
	if err != nil {
		log.Fatal(err)
	}
	if *target != "" {
		var job search.Target
		if err := json.Unmarshal([]byte(*target), &job); err != nil {
			log.Fatal(err)
		}
		if job.Kind == search.TankSurvivalTarget {
			if job.DPSRun == "" {
				log.Fatal("tank-survival target requires DPSRun")
			}
			dependency, err := tankSurvivalFloor(os.DirFS(job.DPSRun), os.DirFS(*configDir), upstream, true)
			if err != nil {
				log.Fatal(err)
			}
			job.SurvivalFloor = &dependency
		}
		when, err := frozenRunTime(*asOf)
		if err != nil {
			log.Fatal(err)
		}
		if err := search.RunTarget(catalog, upstream, job, *dir, when); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *compose != "" {
		for _, s := range catalog.Scenarios {
			if s.Spec != *compose {
				continue
			}
			if s.Role == config.Tank {
				if (*dpsRun == "") == (*survivalRun == "") || *previous != "" {
					log.Fatal("tank composition requires exactly one of -dps-run or -survival-run and cannot compare a previous DPS list")
				}
				when, err := frozenRunTime(*asOf)
				if err != nil {
					log.Fatal(err)
				}
				identity, err := adapter.FingerprintSim(upstream, adapter.LoadItemDatabase(), s.Builds[0].Settings.Player.Class.String(), catalog.ClassDirectories)
				if err != nil {
					log.Fatal(err)
				}
				simulator := search.SurvivalSimulator{UpstreamCommit: upstream.Commit, Fingerprint: identity.Fingerprint}
				one := *catalog
				one.Scenarios = []config.Scenario{s}
				pools, err := pool.Build(&one, upstream, when)
				if err != nil {
					log.Fatal(err)
				}
				compare := func(r *search.Result) error { return search.CompareTankRaces(catalog, s, pools[s.Spec], r) }
				kind := search.TankSurvivalTarget
				if *survivalRun != "" {
					kind = search.TankThreatTarget
				}
				composeList := func() error {
					if *survivalRun != "" {
						return composeTankThreat(s, *targets, *survivalRun, *outputDir, simulator, compare)
					}
					floor, err := tankSurvivalFloor(os.DirFS(*dpsRun), os.DirFS(*configDir), upstream, true)
					if err != nil {
						return err
					}
					return composeTankSurvival(s, *targets, *outputDir, floor, simulator, compare)
				}
				if *dir != "" {
					err = search.WithTankRaceSegment(catalog, upstream, s, *dir, kind+"-races", composeList)
				} else {
					err = composeList()
				}
				if err != nil {
					log.Fatal(err)
				}
				return
			}
			if *dir != "" || *dpsRun != "" || *survivalRun != "" {
				log.Fatal("-dps-run and -survival-run are only used for tank composition")
			}
			if s.Role == config.DPS {
				result, err := search.Compose(s, *targets)
				if err != nil {
					log.Fatal(err)
				}
				if err := writeList(*outputDir, result); err != nil {
					log.Fatal(err)
				}
				if *previous != "" {
					started := time.Now()
					comparisons, err := search.PreviousBiS(catalog, upstream, s, result, *previous, "search/testdata/relevance-49516683886.json")
					if err != nil {
						log.Fatal(err)
					}
					measurement := struct {
						RunnerSeconds float64                     `json:"runner_seconds"`
						Comparisons   []search.PreviousComparison `json:"comparisons"`
					}{time.Since(started).Seconds(), comparisons}
					if err := writeSpecJSON(*outputDir, s.Spec, "previous.json", measurement); err != nil {
						log.Fatal(err)
					}
				}
				return
			}
		}
		log.Fatalf("unknown spec %q", *compose)
	}
	if *assemble != "" {
		if err := assembleRun(os.DirFS(*configDir), catalog, upstream, *assemble, *outputDir, *previous, flag.Args()); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Assembled results in", *outputDir)
		return
	}
	if *fingerprint != "" {
		for _, s := range catalog.Scenarios {
			if s.Spec == *fingerprint {
				identity, err := adapter.FingerprintSim(upstream, adapter.LoadItemDatabase(), s.Builds[0].Settings.Player.Class.String(), catalog.ClassDirectories)
				if err != nil {
					log.Fatal(err)
				}
				fmt.Println(identity.Fingerprint)
				return
			}
		}
		log.Fatalf("unknown spec %s", *fingerprint)
	}
	for _, scenario := range catalog.Scenarios {
		for _, warning := range scenario.Warnings {
			log.Printf("warning: scenarios/%s.json: %s", scenario.Spec, warning)
		}
	}
	if *dps != "" {
		if err := writeDPS(catalog, upstream, *dps, *outputDir, *asOf); err != nil {
			log.Fatal(err)
		}
	}
	if *outputDir != "" {
		if err := catalog.WriteMetadata(*outputDir); err != nil {
			log.Fatal(err)
		}
	}
	if bridges := catalog.RunMetadata().SupersededBridges; len(bridges) != 0 {
		log.Printf("Review newly available defaults.siml and remove unused bridge values for %s", strings.Join(bridges, ", "))
	}
	fmt.Printf("Validated %d scenarios.\n", len(catalog.Scenarios))
}

func writeDPS(c *config.Catalog, upstream adapter.Presets, spec, dir, timestamp string) error {
	if dir == "" {
		return fmt.Errorf("-dps requires an output directory")
	}
	now := time.Now()
	if timestamp != "" {
		t, err := time.Parse(time.RFC3339, timestamp)
		if err != nil {
			return fmt.Errorf("-as-of: %w", err)
		}
		now = t
	}
	for _, scenario := range c.Scenarios {
		if scenario.Spec != spec || scenario.Role != config.DPS {
			continue
		}
		one := *c
		one.Scenarios = []config.Scenario{scenario}
		pools, err := pool.Build(&one, upstream, now)
		if err != nil {
			return err
		}
		result, err := search.DPSFromPublication(scenario, pools[spec], c.Pruning, c.Ranking, "results")
		if err != nil {
			return err
		}
		return writeList(dir, result)
	}
	return fmt.Errorf("unknown DPS spec %q", spec)
}

func writeList(dir string, result *search.Result) error {
	return writeSpecJSON(dir, result.Spec, "dps.json", result)
}

func composeTankThreat(s config.Scenario, targets, survivalRun, output string, simulator search.SurvivalSimulator, compare func(*search.Result) error) error {
	result, err := search.ComposeTankThreat(s, targets, survivalRun, simulator)
	if err != nil {
		return err
	}
	return writeTankList(s, output, result, results.TankThreat, compare)
}

func writeTankList(s config.Scenario, output string, result *search.Result, list results.List, compare func(*search.Result) error) error {
	if err := compare(result); err != nil {
		return err
	}
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	validated, err := results.ValidatedTankList(data, list, s)
	if err != nil {
		return err
	}
	return writeSpecJSON(output, s.Spec, string(list)+".json", validated)
}

func composeTankSurvival(s config.Scenario, targets, output string, floor search.ThreatFloor, simulator search.SurvivalSimulator, compare func(*search.Result) error) error {
	result, dependency, err := search.ComposeTankSurvival(s, targets, floor, simulator)
	if err != nil {
		return err
	}
	if err := writeTankList(s, output, result, results.TankSurvival, compare); err != nil {
		return err
	}
	return writeSpecJSON(output, s.Spec, "tank-threat-input.json", dependency)
}

func writeSpecJSON(dir, spec, name string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "specs", spec)
	if err := os.MkdirAll(path, 0755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(path, name), append(data, '\n'), 0644)
}

func frozenRunTime(timestamp string) (time.Time, error) {
	if timestamp == "" {
		return time.Time{}, fmt.Errorf("-as-of requires the frozen run timestamp")
	}
	return time.Parse(time.RFC3339, timestamp)
}
