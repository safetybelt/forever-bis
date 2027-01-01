package results

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/prune"
	"github.com/safetybelt/forever-bis/search"
)

func TestRunSchemaWithEffectConfirmation(t *testing.T) {
	item := &pool.Item{Gear: &adapter.GearItem{Id: 1}, UnsimulatedEffect: true}
	conflict := &pool.Item{Gear: &adapter.GearItem{Id: 2}, UnsimulatedEffect: true}
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{adapter.Ranged: {item, conflict}}}
	cfg := config.Pruning{ItemsPerSlot: 8, SuffixesPerItem: 1, EffectItemsPerSlot: 8}
	screen := func(_ *adapter.Settings, _ pool.Pool, _ adapter.GearWeights, _ prune.Metric, _ adapter.ItemSlot, _ []*pool.Item, _ config.Pruning) ([]prune.ScreenResult, error) {
		return []prune.ScreenResult{{Key: item.Key(), Confirmation: &adapter.Estimate{Mean: 2, Error95: 1}}}, nil
	}
	_, round, err := prune.Select("mage", nil, full, nil, adapter.GearWeights{}, prune.DPS, cfg, screen)
	if err != nil {
		t.Fatal(err)
	}
	input := fixtureAssembly(t)
	target := input.Metadata.Targets["mage/fire"]
	target.Pruning = []prune.Counts{round.Counts}
	input.Metadata.Targets["mage/fire"] = target
	input.Inputs = []string{fixtureInput(t, true, map[listKey]search.Result{{"mage", DPS}: fixtureResult(t, "mage", DPS, 0)})}
	input.Output = t.TempDir()
	if err := Assemble(input); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(input.Output, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate("run.json", raw); err != nil {
		t.Fatal(err)
	}
	run := readFixture[Run](t, raw)
	effect := run.Targets["mage/fire"].Pruning[0][adapter.Ranged]["effect"]
	if effect.ConfirmationCount == nil || effect.Confirmed != 1 || effect.Passed != 1 || effect.Illegal != 1 {
		t.Fatalf("assembled effect counters: %+v", effect)
	}
}

func TestAssembleZeroBaselineRace(t *testing.T) {
	for _, tc := range []struct {
		name     string
		baseline float64
		signed   bool
	}{
		{"legacy zero mean", 0, false},
		{"paired gain despite lower full mean", 200, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := fixtureAssembly(t)
			result := fixtureResult(t, "mage", DPS, 0)
			scenario := fixtureScenario(t, result.Spec)
			other := result.Builds[0]
			other.ID = scenario.Builds[1].ID
			raceRow := func(race string, mean float64, tie bool) search.RaceResult {
				set := other.Best
				set.Metrics.DPS.Mean = mean
				if tie {
					set.Metrics.DPS.Error95 = mean
				}
				return search.RaceResult{Race: race, Gear: set, Change: search.Change{Tie: tie}, ChangeFromBiS: &search.Change{}}
			}
			other.BuildComparison = &search.BuildComparison{AlternativeSlots: map[string]search.AlternativeSlot{}, Races: []search.RaceResult{
				raceRow("RaceGnome", 100, false), raceRow("RaceUndead", 150, true), raceRow("RaceTroll", 70, false),
			}}
			result.Builds = append(result.Builds, other)
			applyFixtureBuilds(t, &result, scenario)
			addDurationFixture(t, &result, scenario)
			build := &result.Builds[1]
			build.Best.Metrics.DPS.Mean = tc.baseline
			if tc.signed {
				// Each comparison used two zero-DPS baseline iterations. A later
				// 600-DPS iteration raised the searched race's full mean to 200.
				build.Best.Metrics.DPS.Samples = 3
				for i := range build.Races {
					row := &build.Races[i]
					row.Gear.Metrics.DPS.Samples = 2
					gain := row.Gear.Metrics.DPS.Mean
					row.Change.DPSDelta = &gain
				}
			}
			input.Inputs = []string{fixtureInput(t, true, map[listKey]search.Result{{result.Spec, DPS}: result})}
			input.Output = t.TempDir()
			if err := Assemble(input); err != nil {
				t.Fatal(err)
			}
			tiers := readFixture[TierList](t, checkTree(t, input.Output)["tierlist.json"])
			for _, entry := range tiers.DPS.Entries {
				if entry.Build == other.ID {
					if entry.Race != "RaceGnome" || entry.Value != 100 || entry.SearchedRace != result.Race {
						t.Fatalf("wrong race in tier entry: %+v", entry)
					}
					return
				}
			}
			t.Fatalf("missing build %s in assembled ranking", other.ID)
		})
	}
}

func TestAssembleFixtureRuns(t *testing.T) {
	input := fixtureAssembly(t)
	dps := fixtureResult(t, "mage", DPS, 4)
	dps.Best.Gear[0].Identical = []search.IdenticalItem{{ItemAppearance: adapter.ItemAppearance{Quality: "rare", Icon: "inv_helmet_03"}, ID: 33, Name: "Another crown", Sources: dps.Best.Gear[0].Sources, Restrictions: []pool.Restriction{}, UnsimulatedEffect: true}}
	dpsDir := fixtureInput(t, true, map[listKey]search.Result{{"mage", DPS}: dps})
	input.Inputs = []string{dpsDir}
	input.Output = t.TempDir()
	if err := Assemble(input); err != nil {
		t.Fatal(err)
	}
	first := input.Output
	firstTree := checkTree(t, first)
	assertHistory(t, firstTree, input.Metadata.RunID)
	run := readFixture[Run](t, firstTree["run.json"])
	tiers := readFixture[TierList](t, firstTree["tierlist.json"])
	if run.Specs["mage"].Lists[DPS] != Complete || run.Specs["feral_bear_druid"].Status != Pending ||
		run.Specs["feral_bear_druid"].Lists[TankThreat] != Pending || run.Specs["feral_bear_druid"].Lists[TankSurvival] != Pending ||
		tiers.Tank.Status != "pending" || len(tiers.Tank.Entries) != 0 || len(tiers.DPS.Entries) != 1 {
		t.Fatalf("unexpected first run status: %+v, %+v", run.Specs, tiers)
	}
	if _, exists := firstTree[listKey{"feral_bear_druid", TankThreat}.path()]; exists {
		t.Fatal("pending tank threat list exists")
	}
	changes := readFixture[Changes](t, firstTree["changes.json"])
	if !changes.FirstRun || changes.PreviousRun != "" || len(changes.Changes) != 0 {
		t.Fatalf("first-run changes: %+v", changes)
	}
	var want, got map[string]any
	raw, err := json.Marshal(dps)
	if err != nil {
		t.Fatal(err)
	}
	want = readFixture[map[string]any](t, raw)
	got = readFixture[map[string]any](t, firstTree[listKey{"mage", DPS}.path()])
	delete(got, "schema_version")
	if !reflect.DeepEqual(got, want) {
		t.Fatal("publishing changed the DPS input payload")
	}
	warnings := readFixture[Warnings](t, firstTree["warnings.json"])
	if len(warnings.UnsimulatedEffects) != 3 || warnings.UnsimulatedEffects[2].ID != 33 || warnings.UnsimulatedEffects[0].SuffixID != 4 || warnings.UnsimulatedEffects[1].ID != 22 || len(warnings.UnsimulatedEffects[1].Results) != 1 || !reflect.DeepEqual(warnings.KnownIssues, input.KnownIssues) {
		t.Fatalf("unexpected warnings: %+v", warnings)
	}

	updatedDPS := fixtureResult(t, "mage", DPS, 5)
	updatedDPS.Best.Gear[0].NewItem = true
	updatedDPS.Alternatives["ItemSlotHead"] = append(updatedDPS.Alternatives["ItemSlotHead"], search.Alternative{
		Item: fixtureItem(22, 7), Metrics: updatedDPS.Best.Metrics,
	})
	updatedDir := fixtureInput(t, false, map[listKey]search.Result{{"mage", DPS}: updatedDPS})
	tank := fixtureResult(t, "feral_bear_druid", TankThreat, 0)
	tankDir := fixtureInput(t, true, map[listKey]search.Result{
		{"feral_bear_druid", TankThreat}: tank, {"feral_bear_druid", TankSurvival}: fixtureResult(t, tank.Spec, TankSurvival, 0),
	})
	input.Previous = first
	input.Metadata.RunID = "fixture-2"
	input.Inputs = []string{updatedDir, tankDir}
	input.Output = t.TempDir()
	if err := Assemble(input); err != nil {
		t.Fatal(err)
	}
	secondTree := checkTree(t, input.Output)
	assertHistory(t, secondTree, input.Metadata.RunID)
	for name, data := range firstTree {
		if strings.HasPrefix(name, "runs/") && !reflect.DeepEqual(secondTree[name], data) {
			t.Fatalf("history changed or missing for %s", name)
		}
	}
	tiers = readFixture[TierList](t, secondTree["tierlist.json"])
	if tiers.Tank.Status != "complete" || len(tiers.Tank.Entries) != 1 || tiers.Tank.Entries[0].Value != tank.Best.Metrics.TPS.Mean {
		t.Fatalf("tank ranking: %+v", tiers.Tank)
	}
	run = readFixture[Run](t, secondTree["run.json"])
	if got := run.Specs["feral_bear_druid"]; got.Status != Complete || got.Lists[TankThreat] != Complete || got.Lists[TankSurvival] != Complete {
		t.Fatalf("tank manifest: %+v", got)
	}
	for _, list := range []List{TankThreat, TankSurvival} {
		best := readFixture[search.Result](t, secondTree[listKey{tank.Spec, list}.path()]).Best
		if !best.Constraints.CritImmune ||
			list == TankThreat && best.Metrics.TMI.Mean > *best.Constraints.TMIMax ||
			list == TankSurvival && best.Metrics.TPS.Mean < *best.Constraints.TPSMin {
			t.Fatalf("%s winner fails its published constraints: %+v", list, best)
		}
	}
	changes = readFixture[Changes](t, secondTree["changes.json"])
	if changes.FirstRun || changes.PreviousRun != "fixture-1" || len(changes.Changes) != 3 {
		t.Fatalf("second-run changes: %+v", changes)
	}
	items := changes.Changes[2].Items
	if changes.Changes[2].Spec != "mage" || len(items) != 3 || items[0].After.SuffixID != 7 || items[0].Before != nil ||
		items[1].Kind != "alternative" || items[1].Before.ID != 33 || items[1].After != nil ||
		items[2].Before.ID != items[2].After.ID || items[2].Before.SuffixID != 4 || items[2].After.SuffixID != 5 || items[2].Reason != NewItem {
		t.Fatalf("DPS gear diff: %+v", items)
	}
	warnings = readFixture[Warnings](t, secondTree["warnings.json"])
	if len(warnings.UnsimulatedEffects) != 3 || len(warnings.UnsimulatedEffects[2].Results) != 3 {
		t.Fatalf("second-run aggregated warnings: %+v", warnings)
	}

	input.Inputs = []string{tankDir, updatedDir}
	input.Output = t.TempDir()
	if err := Assemble(input); err != nil {
		t.Fatal(err)
	}
	if repeated := checkTree(t, input.Output); !reflect.DeepEqual(secondTree, repeated) {
		t.Fatal("assembly bytes changed when input directories were reordered")
	}

	input.Previous = input.Output
	input.Metadata.RunID = "fixture-3"
	input.Metadata.Status = Incomplete
	input.Inputs = []string{updatedDir}
	if err := Assemble(input); err != nil {
		t.Fatal(err)
	}
	thirdTree := checkTree(t, input.Output)
	assertHistory(t, thirdTree, input.Metadata.RunID)
	for _, list := range []List{TankThreat, TankSurvival} {
		name := (listKey{"feral_bear_druid", list}).path()
		if _, stale := thirdTree[name]; stale {
			t.Fatalf("latest tree contains stale file %s", name)
		}
		if _, saved := thirdTree["runs/fixture-2/"+name]; !saved {
			t.Fatalf("previous snapshot is missing %s", name)
		}
	}
}

func TestEmptyAssemblyWritesNothing(t *testing.T) {
	for _, inputs := range [][]string{nil, {t.TempDir(), t.TempDir()}} {
		input := fixtureAssembly(t)
		input.Inputs = inputs
		input.Output = filepath.Join(t.TempDir(), "results")
		if err := Assemble(input); err == nil {
			t.Errorf("accepted empty assembly with %d input directories", len(inputs))
		}
		if _, err := os.Stat(input.Output); !os.IsNotExist(err) {
			t.Errorf("empty assembly created output: %v", err)
		}
	}
}

func TestContinueIncompleteSnapshot(t *testing.T) {
	input := fixtureAssembly(t)
	input.Output = t.TempDir()
	dps := listKey{"mage", DPS}
	tank := listKey{"feral_bear_druid", TankThreat}
	input.Metadata.Status = Incomplete
	input.Inputs = []string{fixtureInput(t, true, map[listKey]search.Result{
		dps: fixtureResult(t, dps.Spec, DPS, 4), tank: fixtureResult(t, tank.Spec, TankThreat, 0),
	})}
	if err := Assemble(input); err != nil {
		t.Fatal(err)
	}
	input.Inputs = []string{fixtureInput(t, true, map[listKey]search.Result{dps: fixtureResult(t, dps.Spec, DPS, 5)})}
	for _, status := range []Status{Incomplete, Complete} {
		input.Metadata.Status = status
		if err := Assemble(input); err != nil {
			t.Fatal(err)
		}
		files := checkTree(t, input.Output)
		assertHistory(t, files, input.Metadata.RunID)
		if got := readFixture[Run](t, files["run.json"]).Status; got != status {
			t.Fatalf("run status = %q, want %q", got, status)
		}
		if got := readFixture[search.Result](t, files[dps.path()]).Best.Gear[0].SuffixID; got != 5 {
			t.Fatalf("continued run has suffix %d, want 5", got)
		}
		for _, prefix := range []string{"", "runs/" + input.Metadata.RunID + "/"} {
			if _, stale := files[prefix+tank.path()]; stale {
				t.Fatalf("continued run kept %s", prefix+tank.path())
			}
		}
	}
	complete := checkTree(t, input.Output)
	input.Metadata.Status = Incomplete
	if err := Assemble(input); err == nil || !strings.Contains(err.Error(), "complete run") {
		t.Fatalf("overwriting complete snapshot: %v", err)
	}
	if !reflect.DeepEqual(complete, checkTree(t, input.Output)) {
		t.Fatal("rejected assembly changed the completed run")
	}
}

func TestPreviousSnapshotImportsSiblingHistory(t *testing.T) {
	input := fixtureAssembly(t)
	input.Output = t.TempDir()
	input.Inputs = []string{fixtureInput(t, false, map[listKey]search.Result{{"mage", DPS}: fixtureResult(t, "mage", DPS, 0)})}
	for _, id := range []string{"a", "b"} {
		input.Metadata.RunID = id
		if err := Assemble(input); err != nil {
			t.Fatal(err)
		}
		input.Previous = input.Output
	}
	history := checkTree(t, filepath.Join(input.Output, "runs"))
	input.Previous = filepath.Join(input.Output, "runs", "b")
	input.Output = t.TempDir()
	input.Metadata.RunID = "c"
	if err := Assemble(input); err != nil {
		t.Fatal(err)
	}
	files := checkTree(t, input.Output)
	assertHistory(t, files, "c")
	for name, want := range history {
		if !reflect.DeepEqual(files["runs/"+name], want) {
			t.Fatalf("missing or changed archive file %s", name)
		}
	}
	if got := readFixture[Changes](t, files["changes.json"]).PreviousRun; got != "b" {
		t.Fatalf("compared with run %q, want b", got)
	}
}

func TestAlternativeListVersions(t *testing.T) {
	data, err := os.ReadFile("../site/fixtures/dps-only/specs/mage/dps.json")
	if err != nil {
		t.Fatal(err)
	}
	doc := readFixture[map[string]any](t, data)
	validate := func(want bool) {
		t.Helper()
		data, err := encode(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err = Validate("dps.json", data); (err == nil) != want {
			t.Fatalf("valid=%t, error %v", want, err)
		}
	}
	validate(true)
	weights := doc["stat_weights"]
	doc["stat_weights"] = map[string]any{"dps": map[string]any{"StatStrength": map[string]any{"weight": 1}}}
	validate(false)
	doc["stat_weights"] = map[string]any{"tmi": map[string]any{}}
	validate(false)
	delete(doc, "stat_weights")
	validate(true) // A resumed build can lack the measurement.
	doc["stat_weights"] = weights
	notes := doc["page_notes"]
	delete(doc, "page_notes")
	validate(false)
	doc["schema_version"] = 3
	validate(true)
	doc["schema_version"] = schemaVersion
	doc["page_notes"] = []any{map[string]any{"text": "Incomplete"}}
	validate(false)
	doc["page_notes"] = notes
	off := doc["alternatives"].(map[string]any)["ItemSlotOffHand"].([]any)[0].(map[string]any)
	for _, item := range []map[string]any{off["item"].(map[string]any), doc["best"].(map[string]any)["gear"].([]any)[0].(map[string]any)} {
		saved := item["identical"]
		delete(item, "identical")
		validate(false)
		doc["schema_version"] = 4
		validate(true)
		doc["schema_version"] = schemaVersion
		item["identical"] = []any{map[string]any{"name": "Missing identity"}}
		validate(false)
		item["identical"] = saved
		validate(true)
	}
	// A policy-versioned build encodes each occupied or empty partner.
	alternatives := doc["alternatives"]
	doc["alternatives"] = map[string]any{"ItemSlotOffHand": []any{off}}
	doc["alternatives_policy"] = 1
	off["wowsims_link"] = doc["best"].(map[string]any)["wowsims_link"]
	validate(true)
	savedPartner := off["paired_with"]
	delete(off, "paired_with")
	validate(false)
	off["empty_partner"] = true
	validate(true)
	off["paired_with"] = savedPartner
	validate(false)
	delete(off, "empty_partner")
	delete(off, "wowsims_link")
	delete(doc, "alternatives_policy")
	doc["alternatives"] = alternatives
	off["replaces_off_hand"] = true
	validate(false)
	delete(off, "replaces_off_hand")
	partner := off["paired_with"].(map[string]any)
	for _, field := range []string{"quality", "icon"} {
		saved := partner[field]
		delete(partner, field)
		validate(false)
		doc["schema_version"] = 5
		validate(true)
		doc["schema_version"] = schemaVersion
		partner[field] = saved
	}
	stats := partner["stats"]
	delete(partner, "stats")
	validate(false)
	partner["stats"] = stats
	validate(true)
	row := doc["talent_comparison"].([]any)[0].(map[string]any)
	set := doc["ties"].([]any)[0].(map[string]any)
	item := set["gear"].([]any)[0].(map[string]any)
	for _, field := range []struct {
		object map[string]any
		name   string
	}{{doc, "rotation"}, {row, "talents"}, {set, "wowsims_link"}, {item, "stats"}, {item, "enchant_spell_id"}} {
		saved := field.object[field.name]
		delete(field.object, field.name)
		validate(false)
		doc["schema_version"] = 2
		validate(true)
		field.object[field.name] = saved
		doc["schema_version"] = schemaVersion
	}
	challenger := doc["other_race_bis"].(map[string]any)
	challenger["alternatives"] = map[string]any{}
	validate(false)
	delete(challenger, "alternatives")
	delete(doc, "alternative_slots")
	validate(false)
	// Archived lists must still be readable as the previous published run.
	doc["schema_version"] = 1
	challenger["alternatives"] = map[string]any{}
	validate(true)
}

func TestTankWinnerConstraints(t *testing.T) {
	for _, list := range []List{TankThreat, TankSurvival} {
		winner := fixtureResult(t, "feral_bear_druid", list, 0)
		data, err := encode(winner)
		if err != nil {
			t.Fatal(err)
		}
		doc := readFixture[map[string]any](t, data)
		doc["schema_version"] = tankListVersion
		best := doc["best"].(map[string]any)
		constraints := best["constraints"].(map[string]any)
		validate := func(list List, valid bool) {
			t.Helper()
			data, err := encode(doc)
			if err != nil {
				t.Fatal(err)
			}
			if err := Validate(string(list)+".json", data); (err == nil) != valid {
				t.Errorf("%s constraints %v: want valid=%t, got %v", list, best["constraints"], valid, err)
			}
		}
		validate(list, true)
		validate(DPS, false)
		delete(best, "constraints")
		validate(list, false)
		best["constraints"] = constraints
		for key, value := range constraints {
			delete(constraints, key)
			validate(list, false)
			constraints[key] = value
		}
		constraints["crit_immune"] = false
		validate(list, false)
		constraints["crit_immune"] = true
		if list == TankSurvival {
			constraints["tps_rule"] = "ranged_130"
			validate(list, true)
			constraints["tps_rule"] = "unknown"
			validate(list, false)
		}
	}
}

func TestAssembleTankWinnerConstraints(t *testing.T) {
	for _, tc := range []struct {
		name       string
		list       List
		limit      float64
		critImmune bool
		wantError  string
	}{
		{"TMI exceeds ceiling", TankThreat, 30, true, "TMI 40 exceeds tmi_max 30"},
		{"TPS below floor", TankSurvival, 161, true, "TPS 160 is below tps_min 161"},
		{"threat lacks crit immunity", TankThreat, 40, false, "crit_immune"},
		{"survival lacks crit immunity", TankSurvival, 160, false, "crit_immune"},
		{"TMI at ceiling", TankThreat, 40, true, ""},
		{"TPS at floor", TankSurvival, 160, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tank := fixtureResult(t, "feral_bear_druid", tc.list, 0)
			constraints := tank.Best.Constraints
			constraints.CritImmune = tc.critImmune
			if tc.list == TankThreat {
				constraints.TMIMax = &tc.limit
			} else {
				constraints.TPSMin = &tc.limit
			}
			input := fixtureAssembly(t)
			input.Inputs = []string{fixtureInput(t, true, map[listKey]search.Result{{tank.Spec, tc.list}: tank})}
			input.Output = filepath.Join(t.TempDir(), "results")
			err := Assemble(input)
			if tc.wantError == "" {
				if err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(filepath.Join(input.Output, listKey{tank.Spec, tc.list}.path())); err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("want error containing %q, got %v", tc.wantError, err)
			}
			if _, err := os.Stat(input.Output); !os.IsNotExist(err) {
				t.Fatalf("invalid winner wrote output: %v", err)
			}
		})
	}
}

func TestTankSchemaRequiresTankFields(t *testing.T) {
	dps := fixtureResult(t, "mage", DPS, 0)
	data, err := encode(dps)
	if err != nil {
		t.Fatal(err)
	}
	data, err = versionList(data, DPS)
	if err != nil {
		t.Fatal(err)
	}
	for _, list := range []List{TankThreat, TankSurvival} {
		if err := Validate(string(list)+".json", data); err == nil {
			t.Errorf("%s schema accepted a DPS-only result", list)
		}
	}
	tank := fixtureResult(t, "feral_bear_druid", TankThreat, 0)
	tank.Races[0].Gear.Metrics.TMI = nil
	input := fixtureAssembly(t)
	input.Inputs = []string{fixtureInput(t, true, map[listKey]search.Result{{"feral_bear_druid", TankThreat}: tank})}
	input.Output = filepath.Join(t.TempDir(), "results")
	if err := Assemble(input); err == nil || !strings.Contains(err.Error(), "tmi") {
		t.Fatalf("tank schema did not reject missing TMI in a race set: %v", err)
	}
	if _, err := os.Stat(input.Output); !os.IsNotExist(err) {
		t.Fatalf("invalid fixture wrote output: %v", err)
	}
}

func TestEnchantNamesInPublishedFiles(t *testing.T) {
	for _, tc := range []struct {
		id    int32
		name  string
		valid bool
	}{{0, "", true}, {0, "Precision", false}, {42, "", false}, {42, "Precision", true}} {
		r := fixtureResult(t, "mage", DPS, 0)
		item := &r.Best.Gear[0]
		item.Enchant, item.EnchantName = tc.id, tc.name
		list, err := encode(r)
		if err != nil {
			t.Fatal(err)
		}
		list, err = versionList(list, DPS)
		if err != nil {
			t.Fatal(err)
		}
		ref := itemRef(*item)
		diff, err := encode(Changes{SchemaVersion: schemaVersion, PreviousRun: "previous", Changes: []ListChange{{
			Spec: "mage", List: DPS, Reason: ResultChange, Items: []ItemChange{{Slot: item.Slot, Kind: "bis", Reason: ResultChange, Before: ref, After: ref}},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		for file, data := range map[string][]byte{"dps.json": list, "changes.json": diff} {
			if err := Validate(file, data); (err == nil) != tc.valid {
				t.Errorf("%s enchant %d %q: expected valid=%t, got %v", file, tc.id, tc.name, tc.valid, err)
			}
		}
	}
}

func fixtureAssembly(t *testing.T) Assembly {
	commit := strings.Repeat("a", 40)
	base := config.Base{Source: config.Presets, UpstreamFiles: []string{"spec.gear.json"}, Bridge: map[string]config.BridgeValue{
		"race": {Value: json.RawMessage(`"RaceHuman"`), Path: "ui/specs/mage/dps/presets.ts", Commit: commit},
	}}
	provenance := config.FightProfileProvenance{UpstreamCommit: commit, UpstreamFiles: []string{"fight.json"}}
	catalog := &config.Catalog{CurrentPhase: 1, Scenarios: []config.Scenario{
		{Spec: "mage", Role: config.DPS, Base: base, FightProfile: "dps", FightProfileVersion: "1", FightProfileProvenance: provenance, BuffProfile: "raid", BuffProfileVersion: "1"},
		{Spec: "feral_bear_druid", Role: config.Tank, Base: config.Base{Source: config.SIML, UpstreamFiles: []string{"defaults.siml"}}, FightProfile: "tank", FightProfileVersion: "1", FightProfileProvenance: provenance, BuffProfile: "raid", BuffProfileVersion: "1"},
	}}
	tank := fixtureScenario(t, "feral_bear_druid")
	catalog.Scenarios[1].Builds = tank.Builds
	catalog.Scenarios[1].UpstreamDirectory = tank.UpstreamDirectory
	work := Work{WallSeconds: 5, RunnerSeconds: 5, SimsRun: 2, Iterations: 400, CacheHits: 1}
	return Assembly{
		Metadata: Metadata{RunID: "fixture-1", Timestamp: time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC), UpstreamCommit: commit, Commit: commit, Status: Complete,
			WallSeconds: 5, RunnerSeconds: 5, Targets: map[string]Target{"mage/fire": {Work: work, Stages: map[string]Work{"alternatives": work}}}},
		Catalog: catalog, Boundaries: []config.TierBoundary{{Tier: "S", MinBehindPct: 0}, {Tier: "A", MinBehindPct: 3}},
		KnownIssues: map[string][]string{"mage": {"This spell uses the upstream default."}},
	}
}

func fixtureItem(id, suffix int32) search.Item {
	item := search.Item{ItemAppearance: adapter.ItemAppearance{Quality: "epic", Icon: "inv_helmet_41"}, Identical: []search.IdenticalItem{}, Stats: map[string]float64{"StatStamina": 12}, ArmorType: "ArmorTypeCloth", Slot: "ItemSlotHead", ID: id, SuffixID: suffix, Name: "Crown", Ilvl: 50,
		Sources: []adapter.ItemSource{{Category: adapter.SourceRaid, Zone: "Vault", NPC: "Keeper"}}, Restrictions: []pool.Restriction{}}
	if suffix != 0 {
		item.SuffixName, item.Name = "of the Owl", "Crown of the Owl"
	}
	return item
}

func fixtureResult(t *testing.T, spec string, list List, suffix int32) search.Result {
	item := fixtureItem(11, suffix)
	item.Restrictions = []pool.Restriction{{Kind: pool.FactionRestriction, Faction: adapter.Alliance}}
	item.UnsimulatedEffect = true
	estimate := func(mean float64) adapter.Estimate { return adapter.Estimate{Mean: mean, Error95: .5, Samples: 200} }
	metrics := search.Metrics{DPS: estimate(100), TPS: estimate(160), MetPrecision: true, ManaLeft: 100}
	change := search.Change{Tie: true, ErrorPct: .5}
	if list != DPS {
		tmi, chance, delta := estimate(40), .002, 0.0
		metrics.TMI, metrics.ChanceOfDeath = &tmi, &chance
		change.TPSPct, change.TMIPct, change.DeathChanceDelta = &delta, &delta, &delta
	}
	best := search.Set{Gear: []search.Item{item}, Metrics: metrics}
	restricted := search.Alternative{Item: fixtureItem(22, 0), Metrics: metrics, Change: change}
	restricted.Item.UnsimulatedEffect = true
	result := search.Result{Spec: spec, BuildSearch: search.BuildSearch{Build: "default", Race: "RaceHuman", Best: best,
		AlternativeSlots: map[string]search.AlternativeSlot{"ItemSlotHead": {Candidates: 2, FloorPct: -10}}, Alternatives: map[string][]search.Alternative{"ItemSlotHead": {}}, Restricted: []search.RestrictedOption{{Slot: item.Slot, Restriction: item.Restrictions[0], Best: &restricted}}},
		Builds: []search.BuildResult{{ID: "default", Name: "Default", Best: best, Change: change}},
		Races:  []search.RaceResult{{Race: "RaceHuman", Gear: best, Change: change}},
	}
	switch list {
	case TankThreat:
		ceiling, margin := metrics.TMI.Mean, 15.0
		result.Best.Constraints = &search.TankConstraints{CritImmune: true, TMIMax: &ceiling, TMIMarginPct: &margin}
	case TankSurvival:
		floor := metrics.TPS.Mean
		result.Best.Constraints = &search.TankConstraints{CritImmune: true, TPSMin: &floor, TPSRule: "melee_110"}
	}
	scenario := fixtureScenario(t, spec)
	if list != DPS {
		result.Build = scenario.Builds[0].ID
		result.Builds[0].ID = result.Build
	}
	applyFixtureBuilds(t, &result, scenario)
	if list == DPS {
		addDurationFixture(t, &result, scenario)
	}
	return result
}

func fixtureInput(t *testing.T, nested bool, lists map[listKey]search.Result) string {
	t.Helper()
	root := t.TempDir()
	for key, result := range lists {
		name := string(key.List) + ".json"
		if nested {
			name = key.path()
		}
		data, err := encode(result)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeFile(root, name, data); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func checkTree(t *testing.T, dir string) tree {
	t.Helper()
	files := tree{}
	err := fs.WalkDir(os.DirFS(dir), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			return err
		}
		if err := Validate(name, data); err != nil {
			return err
		}
		files[name] = data
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func assertHistory(t *testing.T, files tree, id string) {
	t.Helper()
	for name, data := range files {
		if !strings.HasPrefix(name, "runs/") && !reflect.DeepEqual(data, files["runs/"+id+"/"+name]) {
			t.Errorf("latest %s differs from its archived copy", name)
		}
	}
}

func readFixture[T any](t *testing.T, data []byte) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestAssemblyRequiresPrevious(t *testing.T) {
	input := fixtureAssembly(t)
	input.Output = t.TempDir()
	input.Inputs = []string{fixtureInput(t, false, map[listKey]search.Result{{"mage", DPS}: fixtureResult(t, "mage", DPS, 0)})}
	if err := Assemble(input); err != nil {
		t.Fatal(err)
	}
	if err := Assemble(input); err == nil || !strings.Contains(err.Error(), "-previous") {
		t.Fatalf("missing previous on complete: %v", err)
	}
	input.Previous = input.Output
	input.Metadata.RunID = "continued"
	input.Metadata.Status = Incomplete
	if err := Assemble(input); err != nil {
		t.Fatal(err)
	}
	input.Previous = ""
	input.Metadata.Status = Complete
	if err := Assemble(input); err == nil || !strings.Contains(err.Error(), "baseline") {
		t.Fatalf("lost continuation baseline: %v", err)
	}
}
