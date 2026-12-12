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
	"github.com/safetybelt/forever-bis/search"
)

func TestAssembleFixtureRuns(t *testing.T) {
	input := fixtureAssembly()
	dps := fixtureResult("mage", false, 4)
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
	if len(warnings.UnsimulatedEffects) != 2 || warnings.UnsimulatedEffects[0].SuffixID != 4 || warnings.UnsimulatedEffects[1].ID != 22 || len(warnings.UnsimulatedEffects[1].Results) != 1 || !reflect.DeepEqual(warnings.KnownIssues, input.KnownIssues) {
		t.Fatalf("unexpected warnings: %+v", warnings)
	}

	updatedDPS := fixtureResult("mage", false, 5)
	updatedDPS.Best.Gear[0].NewItem = true
	updatedDPS.Alternatives["ItemSlotHead"] = append(updatedDPS.Alternatives["ItemSlotHead"], search.Alternative{
		Item: fixtureItem(22, 7), Metrics: updatedDPS.Best.Metrics,
	})
	updatedDir := fixtureInput(t, false, map[listKey]search.Result{{"mage", DPS}: updatedDPS})
	tank := fixtureResult("feral_bear_druid", true, 0)
	tankDir := fixtureInput(t, true, map[listKey]search.Result{
		{"feral_bear_druid", TankThreat}: tank, {"feral_bear_druid", TankSurvival}: tank,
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
	changes = readFixture[Changes](t, secondTree["changes.json"])
	if changes.FirstRun || changes.PreviousRun != "fixture-1" || len(changes.Changes) != 3 {
		t.Fatalf("second-run changes: %+v", changes)
	}
	items := changes.Changes[2].Items
	if changes.Changes[2].Spec != "mage" || len(items) != 2 || items[0].After.SuffixID != 7 || items[0].Before != nil ||
		items[1].Before.ID != items[1].After.ID || items[1].Before.SuffixID != 4 || items[1].After.SuffixID != 5 || items[1].Reason != NewItem {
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

func TestTankSchemaRequiresTankFields(t *testing.T) {
	dps := fixtureResult("mage", false, 0)
	data, err := encode(dps)
	if err != nil {
		t.Fatal(err)
	}
	data, err = versionList(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, list := range []List{TankThreat, TankSurvival} {
		if err := Validate(string(list)+".json", data); err == nil {
			t.Errorf("%s schema accepted a DPS-only result", list)
		}
	}
	tank := fixtureResult("feral_bear_druid", true, 0)
	tank.Races[0].Gear.Metrics.TMI = nil
	input := fixtureAssembly()
	input.Inputs = []string{fixtureInput(t, true, map[listKey]search.Result{{"feral_bear_druid", TankThreat}: tank})}
	input.Output = filepath.Join(t.TempDir(), "results")
	if err := Assemble(input); err == nil || !strings.Contains(err.Error(), "tmi") {
		t.Fatalf("tank schema did not reject missing TMI in a race set: %v", err)
	}
	if _, err := os.Stat(input.Output); !os.IsNotExist(err) {
		t.Fatalf("invalid fixture wrote output: %v", err)
	}
}

func fixtureAssembly() Assembly {
	commit := strings.Repeat("a", 40)
	base := config.Base{Source: config.Presets, UpstreamFiles: []string{"spec.gear.json"}, Bridge: map[string]config.BridgeValue{
		"race": {Value: json.RawMessage(`"RaceHuman"`), Path: "ui/specs/mage/dps/presets.ts", Commit: commit},
	}}
	provenance := config.FightProfileProvenance{UpstreamCommit: commit, UpstreamFiles: []string{"fight.json"}}
	catalog := &config.Catalog{CurrentPhase: 1, Scenarios: []config.Scenario{
		{Spec: "mage", Role: config.DPS, Base: base, FightProfile: "dps", FightProfileVersion: "1", FightProfileProvenance: provenance, BuffProfile: "raid", BuffProfileVersion: "1"},
		{Spec: "feral_bear_druid", Role: config.Tank, Base: config.Base{Source: config.SIML, UpstreamFiles: []string{"defaults.siml"}}, FightProfile: "tank", FightProfileVersion: "1", FightProfileProvenance: provenance, BuffProfile: "raid", BuffProfileVersion: "1"},
	}}
	work := Work{WallSeconds: 5, RunnerSeconds: 5, SimsRun: 2, Iterations: 400, CacheHits: 1}
	return Assembly{
		Metadata: Metadata{RunID: "fixture-1", Timestamp: time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC), UpstreamCommit: commit, Commit: commit, Status: Complete,
			WallSeconds: 5, RunnerSeconds: 5, Targets: map[string]Target{"mage/fire": {Work: work, Stages: map[string]Work{"alternatives": work}}}},
		Catalog: catalog, Boundaries: []config.TierBoundary{{Tier: "S", MinBehindPct: 0}, {Tier: "A", MinBehindPct: 3}},
		KnownIssues: map[string][]string{"mage": {"This spell uses the upstream default."}},
	}
}

func fixtureItem(id, suffix int32) search.Item {
	item := search.Item{Slot: "ItemSlotHead", ID: id, SuffixID: suffix, Name: "Crown", Ilvl: 50,
		Sources: []adapter.ItemSource{{Category: adapter.SourceRaid, Zone: "Vault", NPC: "Keeper"}}, Restrictions: []pool.Restriction{}}
	if suffix != 0 {
		item.SuffixName, item.Name = "of the Owl", "Crown of the Owl"
	}
	return item
}

func fixtureResult(spec string, tank bool, suffix int32) search.Result {
	item := fixtureItem(11, suffix)
	item.Restrictions = []pool.Restriction{{Kind: pool.FactionRestriction, Faction: adapter.Alliance}}
	item.UnsimulatedEffect = true
	estimate := func(mean float64) adapter.Estimate { return adapter.Estimate{Mean: mean, Error95: .5, Samples: 200} }
	metrics := search.Metrics{DPS: estimate(100), TPS: estimate(160), MetPrecision: true, ManaLeft: 100}
	change := search.Change{Tie: true, ErrorPct: .5}
	if tank {
		tmi, chance, delta := estimate(40), .002, 0.0
		metrics.TMI, metrics.ChanceOfDeath = &tmi, &chance
		change.TPSPct, change.TMIPct, change.DeathChanceDelta = &delta, &delta, &delta
	}
	best := search.Set{Gear: []search.Item{item}, Metrics: metrics}
	restricted := search.Alternative{Item: fixtureItem(22, 0), Metrics: metrics, Change: change}
	restricted.Item.UnsimulatedEffect = true
	return search.Result{Spec: spec, BuildSearch: search.BuildSearch{Build: "default", Race: "RaceHuman", Best: best,
		Alternatives: map[string][]search.Alternative{"ItemSlotHead": {}}, Restricted: []search.RestrictedOption{{Slot: item.Slot, Restriction: item.Restrictions[0], Best: &restricted}}},
		Builds: []search.BuildResult{{ID: "default", Name: "Default", Best: best, Change: change}},
		Races:  []search.RaceResult{{Race: "RaceHuman", Gear: best, Change: change}},
	}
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
