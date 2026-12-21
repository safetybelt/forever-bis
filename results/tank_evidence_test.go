package results

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/safetybelt/forever-bis/search"
)

func nestedTankFixture(t *testing.T, list List) search.Result {
	t.Helper()
	r := fixtureResult(t, "feral_bear_druid", list, 0)
	scenario := fixtureScenario(t, r.Spec)
	r.Race = scenario.DefaultRace.String()
	other := "RaceNightElf"
	if other == r.Race {
		other = "RaceTauren"
	}
	r.Races[0].Race = other
	r.Ties = []search.Set{r.Best}
	b := r.Builds[0]
	b.ID = scenario.Builds[1].ID
	race := r.Races[0]
	race.ChangeFromBiS = &b.Change
	b.BuildComparison = &search.BuildComparison{AlternativeSlots: r.AlternativeSlots, Ties: []search.Set{b.Best}, Races: []search.RaceResult{race}}
	r.Builds = append(r.Builds, b)
	r.OtherRace = &search.Challenger{Build: r.Build, Race: other, Best: r.Best, Ties: []search.Set{r.Best}}
	applyFixtureBuilds(t, &r, scenario)
	return r
}

func assembleTankFixture(t *testing.T, list List, r search.Result, wantError string) string {
	t.Helper()
	input := fixtureAssembly(t)
	key := listKey{r.Spec, list}
	input.Inputs = []string{fixtureInput(t, true, map[listKey]search.Result{key: r})}
	input.Output = filepath.Join(t.TempDir(), "results")
	err := Assemble(input)
	if wantError == "" {
		if err != nil {
			t.Fatal(err)
		}
	} else {
		if err == nil || !strings.Contains(err.Error(), wantError) {
			t.Fatalf("want %q, got %v", wantError, err)
		}
		if _, err := os.Stat(input.Output); !os.IsNotExist(err) {
			t.Fatalf("invalid fixture wrote output: %v", err)
		}
	}
	return input.Output
}

func TestTankNestedRecommendations(t *testing.T) {
	for _, list := range []List{TankThreat, TankSurvival} {
		t.Run(string(list)+"/equality", func(t *testing.T) {
			assembleTankFixture(t, list, nestedTankFixture(t, list), "")
		})
		for _, tc := range []struct {
			path string
			set  func(*search.Result) *search.Set
		}{
			{"ties[0]", func(r *search.Result) *search.Set { return &r.Ties[0] }},
			{"talent_comparison[0].best", func(r *search.Result) *search.Set { return &r.Builds[0].Best }},
			{"talent_comparison[1].best", func(r *search.Result) *search.Set { return &r.Builds[1].Best }},
			{"talent_comparison[1].ties[0]", func(r *search.Result) *search.Set { return &r.Builds[1].Ties[0] }},
			{"other_race_bis.best", func(r *search.Result) *search.Set { return &r.OtherRace.Best }},
			{"other_race_bis.ties[0]", func(r *search.Result) *search.Set { return &r.OtherRace.Ties[0] }},
		} {
			t.Run(string(list)+"/"+tc.path, func(t *testing.T) {
				r := nestedTankFixture(t, list)
				set := tc.set(&r)
				if list == TankSurvival {
					set.Metrics.TPS.Mean -= 0.01
				} else {
					tmi := *set.Metrics.TMI
					tmi.Mean += 0.01
					set.Metrics.TMI = &tmi
				}
				assembleTankFixture(t, list, r, tc.path)
			})
		}
	}
}

func TestTankRaceEvidence(t *testing.T) {
	r := nestedTankFixture(t, TankSurvival)
	set := &r.Builds[1].Races[0].Gear
	set.Metrics.TPS.Mean = 159.2
	shortfall := 0.8
	set.Constraints.TPSShortfall = &shortfall
	set.Constraints.CritImmune = false
	output := assembleTankFixture(t, TankSurvival, r, "")
	key := listKey{r.Spec, TankSurvival}
	_, _, lists, err := readSnapshot(output)
	if err != nil {
		t.Fatal(err)
	}
	got := lists[key].Builds[1].Races[0].Gear
	if got.Constraints.CritImmune || got.Metrics.TPS.Mean != 159.2 || *got.Constraints.TPSMin != 160 || *got.Constraints.TPSShortfall != 0.8 {
		t.Fatalf("lost race evidence: %+v", got)
	}
	shortfall = 0.7
	assembleTankFixture(t, TankSurvival, r, "expected tps_shortfall")
}

func TestTankEvidenceErrors(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		edit       func(*search.Result)
	}{
		{"absent", "constraints", func(r *search.Result) { r.OtherRace.Best.Constraints = nil }},
		{"vulnerable", "crit_immune", func(r *search.Result) { r.Builds[1].Best.Constraints.CritImmune = false }},
		{"wrong limit", "mismatched", func(r *search.Result) { floor := 159.; r.Builds[1].Ties[0].Constraints.TPSMin = &floor }},
		{"wrong setup", "different setup", func(r *search.Result) { r.OtherRace.Best.Constraints = r.Builds[0].Best.Constraints }},
		{"inconsistent immunity", "conflicting crit immunity", func(r *search.Result) { r.Races[0].Gear.Constraints.CritImmune = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := nestedTankFixture(t, TankSurvival)
			tc.edit(&r)
			assembleTankFixture(t, TankSurvival, r, tc.want)
		})
	}
}

func TestHistoricalTankEvidenceUnknown(t *testing.T) {
	r := fixtureResult(t, "feral_bear_druid", TankThreat, 0)
	out := assembleTankFixture(t, TankThreat, r, "")
	key := listKey{r.Spec, TankThreat}
	// Recreate the original v8 shape in the previous run's archived snapshot.
	r.Builds[0].Best.Constraints = nil
	r.Races[0].Gear.Constraints = nil
	b, err := encode(r)
	if err != nil {
		t.Fatal(err)
	}
	doc := readFixture[map[string]any](t, b)
	doc["schema_version"] = 8
	b, err = encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err = writeFile(filepath.Join(out, "runs", "fixture-1"), key.path(), b); err != nil {
		t.Fatal(err)
	}
	_, _, lists, err := previousSnapshot(out)
	if err != nil {
		t.Fatal(err)
	}
	old := lists[key]
	if old.Builds[0].Best.Constraints != nil || old.Races[0].Gear.Constraints != nil {
		t.Fatal("historical evidence was inferred")
	}
	assembleTankFixture(t, TankThreat, r, "constraints")
}

func TestTankLinkMustDescribeRow(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*search.Result)
	}{
		{"another race link and digest", func(r *search.Result) {
			r.OtherRace.Best.WowsimsLink = r.Best.WowsimsLink
			r.OtherRace.Best.Constraints = r.Builds[0].Best.Constraints
		}},
		{"build", func(r *search.Result) { r.OtherRace.Build = r.Builds[1].ID }},
		{"item", func(r *search.Result) { r.OtherRace.Best.Gear[0].ID++ }},
		{"suffix", func(r *search.Result) {
			r.OtherRace.Best.Gear[0].SuffixID++
			r.OtherRace.Best.Gear[0].SuffixName = "of the Owl"
		}},
		{"enchant", func(r *search.Result) {
			r.OtherRace.Best.Gear[0].Enchant++
			r.OtherRace.Best.Gear[0].EnchantName = "Stamina"
		}},
		{"profession", func(r *search.Result) { r.OtherRace.Best.Professions = []string{"Engineering"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := nestedTankFixture(t, TankSurvival)
			r.OtherRace.Best.Gear = slices.Clone(r.OtherRace.Best.Gear)
			tc.edit(&r)
			assembleTankFixture(t, TankSurvival, r, "other_race_bis.best: linked setup differs")
		})
	}
}

func TestTankImmunityAcrossInputs(t *testing.T) {
	input := fixtureAssembly(t)
	for _, list := range []List{TankThreat, TankSurvival} {
		r := nestedTankFixture(t, list)
		// This second build/race combination occurs only once in each list.
		r.Builds[1].Races[0].Gear.Constraints.CritImmune = list == TankThreat
		input.Inputs = append(input.Inputs, fixtureInput(t, false, map[listKey]search.Result{{r.Spec, list}: r}))
	}
	input.Output = filepath.Join(t.TempDir(), "results")
	err := Assemble(input)
	if err == nil || !strings.Contains(err.Error(), "conflicting crit immunity") {
		t.Fatalf("expected cross-list conflict, got %v", err)
	}
	if _, err := os.Stat(input.Output); !os.IsNotExist(err) {
		t.Fatalf("conflict wrote output: %v", err)
	}
}

func TestTankShortfallPrecision(t *testing.T) {
	for _, list := range []List{TankSurvival, TankThreat} {
		t.Run(string(list), func(t *testing.T) {
			r := nestedTankFixture(t, list)
			set := &r.Builds[1].Races[0].Gear
			reported := 0.001
			if list == TankSurvival {
				set.Metrics.TPS.Mean = 159.999
				set.Constraints.TPSShortfall = &reported
			} else {
				tmi := *set.Metrics.TMI
				tmi.Mean = 40.001
				set.Metrics.TMI = &tmi
				set.Constraints.TMIExcess = &reported
			}
			assembleTankFixture(t, list, r, "")
			reported = 0.0010001
			assembleTankFixture(t, list, r, "expected ")
			recommendation := &r.Builds[1].Ties[0]
			recommendation.Metrics = set.Metrics
			reported = 0.001
			assembleTankFixture(t, list, r, "talent_comparison[1].ties[0]")
		})
	}
}

func TestFixedGearRaceItems(t *testing.T) {
	for _, nested := range []bool{false, true} {
		for _, mutation := range []string{"changed item", "changed suffix", "missing item", "extra item", "swapped slots", "reordered and re-enchanted"} {
			path := "race_comparison[0].set"
			if nested {
				path = "talent_comparison[1]." + path
			}
			t.Run(path+"/"+mutation, func(t *testing.T) {
				r := nestedTankFixture(t, TankSurvival)
				parent, row := &r.Best, &r.Races[0].Gear
				if nested {
					parent, row = &r.Builds[1].Best, &r.Builds[1].Races[0].Gear
				}
				neck := fixtureItem(31, 0)
				neck.Slot = "ItemSlotNeck"
				parent.Gear = append(slices.Clone(parent.Gear), neck)
				row.Gear = slices.Clone(parent.Gear)
				want := path + ": items differ from the build winner"
				switch mutation {
				case "changed item":
					row.Gear[0].ID++
				case "changed suffix":
					row.Gear[0].SuffixID = 4
					row.Gear[0].SuffixName = "of the Owl"
				case "missing item":
					row.Gear = row.Gear[:1]
				case "extra item":
					extra := fixtureItem(35, 0)
					extra.Slot = "ItemSlotChest"
					row.Gear = append(row.Gear, extra)
				case "swapped slots":
					row.Gear[0].Slot, row.Gear[1].Slot = row.Gear[1].Slot, row.Gear[0].Slot
				case "reordered and re-enchanted":
					slices.Reverse(row.Gear)
					row.Gear[0].Enchant, row.Gear[0].EnchantName = 2504, "Spell Power"
					want = ""
				}
				applyFixtureBuilds(t, &r, fixtureScenario(t, r.Spec))
				assembleTankFixture(t, TankSurvival, r, want)
			})
		}
	}
}
