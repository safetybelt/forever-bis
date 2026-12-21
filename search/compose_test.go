package search

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
)

type composeSim struct {
	weaponRanking
	challenger adapter.Race
	fixedCalls map[int]int
}

func (sim *composeSim) loadout(id string, settings *adapter.Settings, _ config.Ranking) (adapter.DPSMeasurement, error) {
	if sim.fixedCalls != nil {
		sim.fixedCalls[int(settings.Encounter.Duration)]++
	}
	g := fromProto(settings.Player.Equipment)
	score := sim.score(g)
	if strings.HasSuffix(id, "/screened") {
		score -= 20
	}
	if strings.HasSuffix(id, "/promoted") {
		score -= 25
		if g[6].ID != 0 {
			score += 35
		}
	}
	if settings.Player.Race == sim.challenger {
		score += 15
	}
	return adapter.DPSMeasurement{RankMetrics: adapter.RankMetrics{DPS: adapter.Estimate{Mean: score, Error95: .1, Samples: 2}}, Iterations: []float64{score - 1, score + 1}}, nil
}

func TestComposeParallelDPS(t *testing.T) {
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{}, SetBonusPieces: map[int32]int{143: 2}}
	db := adapter.LoadItemDatabase()
	for slot, id := range map[adapter.ItemSlot]int32{6: 15063, 8: 15062} {
		i := slices.IndexFunc(db.Items, func(item *adapter.GearItem) bool { return item.Id == id })
		item := db.Items[i]
		full.BySlot[slot] = []*pool.Item{{Gear: item, DisplayName: item.Name}}
	}
	base := fixtureEngine(t, full, nil).base
	base.Encounter.Duration, base.Encounter.DurationVariation = 180, 15
	for _, slot := range []adapter.ItemSlot{adapter.Trinket1, adapter.Trinket2} {
		for _, id := range []int32{11815, 13968, 22321} {
			full.BySlot[slot] = append(full.BySlot[slot], &pool.Item{Gear: &adapter.GearItem{Id: id, Unique: true}, DisplayName: fmt.Sprint(id)})
		}
	}
	const longID = 16022
	trinket := &pool.Item{Gear: &adapter.GearItem{Id: longID}, DisplayName: "Arcanite Dragonling", OnUseCooldownSeconds: 3600}
	full.LongCooldown = map[adapter.ItemSlot][]*pool.Item{adapter.Trinket1: {trinket}, adapter.Trinket2: {trinket}}
	var starting loadout
	starting[adapter.Trinket1] = piece{ItemKey: trinket.Key()}
	preset := starting.equipment()
	base.Player.Equipment = preset
	troll, _ := adapter.ParseRace("RaceTroll")
	s := config.Scenario{UpstreamDirectory: "ui/specs/warrior/dps", Alternatives: config.Alternatives{Top: 5, PerSource: 3, ScreenMargin: 2}, Spec: "warrior", Role: config.DPS, DefaultRace: base.Player.Race, EligibleRaces: []adapter.Race{base.Player.Race, troll},
		Policy: &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 5, WeaponsPerHand: 2, EffectEnchantsPerSlot: 1, RefineRounds: 4}, Local: config.LocalSearch{Seeds: 1, Rounds: 1, SetCombos: 1, PruningRetries: 1}}}
	s.FightProfileVersion, s.FixedTierSeconds = "raid-v4", []int{300, 420}
	for _, id := range []string{"screened", "promoted", "leader"} {
		s.Builds = append(s.Builds, config.TalentBuild{ID: id, Name: id, Purpose: "fixture", Settings: base, PresetGear: preset})
	}
	cfg := config.Catalog{Pruning: config.Pruning{WeaponsPerGroup: 24, EffectItemsPerSlot: 8, EffectItemsPerRingOrTrinketSlot: 16, EffectConfirmIterations: 10, EffectScreenErrorPct: 0.5, ItemsPerSlot: 2, ItemsPerRingOrTrinketSlot: 2, SuffixesPerItem: 1, StatWeightIterations: 12}, Ranking: config.Ranking{InitialIterations: 10, MaxIterations: 200, TargetErrorPct: 5, Finalists: 2}}
	sim := &composeSim{challenger: troll, weaponRanking: weaponRanking{score: func(g loadout) float64 {
		score := 100.0
		for _, p := range g {
			if p.ID != 0 {
				if p.ID == 11815 {
					score += 4
				}
				if p.ID == 13968 {
					score += 2
				}
				if p.ID == longID {
					score += 100
				}
				score += 5
			}
		}
		return score
	}}}
	want, err := dps(s, full, cfg.Pruning, cfg.Ranking, sim, "")
	if err != nil {
		t.Fatal(err)
	}
	if want.Build != "promoted" || want.Builds[0].Screened || want.Builds[1].Screened || want.OtherRace == nil || len(want.OtherRace.Without) == 0 || len(want.Builds[0].Without) == 0 || len(want.Builds[1].Without) == 0 {
		t.Fatalf("fixture did not exercise independent builds, race and bonus targets: %+v", want)
	}

	screens := 0
	for _, batch := range sim.batches {
		if slices.ContainsFunc(batch, func(g loadout) bool { return g[adapter.Trinket1].ID == longID || g[adapter.Trinket2].ID == longID }) {
			screens++
		}
	}
	if screens != 2*len(s.Builds) {
		t.Fatalf("got %d long cooldown screens for %d builds", screens, len(s.Builds))
	}
	ordinary := full
	ordinary.LongCooldown = nil
	ordinaryScenario := s
	ordinaryScenario.Builds = slices.Clone(s.Builds)
	for i := range ordinaryScenario.Builds {
		ordinaryScenario.Builds[i].PresetGear = loadout{}.equipment()
	}
	baseline, err := dps(ordinaryScenario, ordinary, cfg.Pruning, cfg.Ranking, sim, "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(want.Alternatives, baseline.Alternatives) || !reflect.DeepEqual(want.AlternativeSlots, baseline.AlternativeSlots) {
		t.Fatal("long cooldown rows changed ordinary alternatives")
	}
	for _, b := range want.Builds {
		rows := want.LongCooldownAlternatives
		if b.ID != want.Build {
			rows = b.LongCooldownAlternatives
		}
		for _, slot := range []adapter.ItemSlot{adapter.Trinket1, adapter.Trinket2} {
			got := rows[slot.String()]
			if len(got) != 1 || !got[0].BetterThanBiS || got[0].Change.Tie || got[0].Item.ID != longID || got[0].Item.LongCooldownSeconds != 3600 {
				t.Fatalf("%s %s long cooldown rows %+v", b.ID, slot, got)
			}
		}
	}
	// Check every type of searched set before comparing the composed output.
	checkSet := func(set Set) {
		t.Helper()
		for _, item := range set.Gear {
			if item.ID == longID {
				t.Fatalf("long-cooldown trinket in searched gear %+v", set.Gear)
			}
		}
	}
	checkSet(want.Best)
	for _, set := range want.Ties {
		checkSet(set)
	}
	for _, r := range want.Races {
		checkSet(r.Gear)
	}
	checkSet(want.OtherRace.Best)
	for _, r := range want.OtherRace.Without {
		checkSet(r.Best)
	}
	for _, b := range want.Builds {
		checkSet(b.Best)
		for _, r := range b.Without {
			checkSet(r.Best)
		}
		if b.BuildComparison != nil {
			for _, r := range b.Races {
				checkSet(r.Gear)
			}
			for _, set := range b.Ties {
				checkSet(set)
			}
		}
	}
	root := t.TempDir()
	all := indexPool(full)
	start, err := all.pruningStart(base)
	if err != nil || fromProto(start.Player.Equipment)[adapter.Trinket1] != (piece{}) {
		t.Fatalf("pruning start retained long cooldown: %v", err)
	}
	if _, _, ok := all.eligiblePreset(s.Builds[0]); ok {
		t.Fatal("ineligible long-cooldown preset accepted")
	}
	ref, err := comparePrevious(s, &all, loadout{}, want.Best.Metrics, targetSnapshot{Build: "leader", Gear: preset}, cfg.Ranking, nil)
	if err != nil || !strings.Contains(ref.Skipped, "long-cooldown trinket") || ref.Check != nil {
		t.Fatalf("historical comparison: %+v %v", ref, err)
	}
	run := func(task Target, id, input string) {
		t.Helper()
		work := t.TempDir()
		if task.Kind == "fixed" {
			if err := os.CopyFS(filepath.Join(work, "input"), os.DirFS(root)); err != nil {
				t.Fatal(err)
			}
		}
		if input != "" {
			data, err := os.ReadFile(filepath.Join(root, input, "snapshot.json"))
			if err != nil {
				t.Fatal(err)
			}
			if err = os.Mkdir(filepath.Join(work, "input"), 0755); err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(work, "input", "snapshot.json"), data, 0644); err != nil {
				t.Fatal(err)
			}
		}
		b := s.Builds[slices.IndexFunc(s.Builds, func(b config.TalentBuild) bool { return b.ID == task.Build })]
		if task.Kind == "race" {
			b.PresetGear = nil
		}
		if err := executeTarget(&cfg, s, b, task, work, &all, sim, s.Policy, nil); err != nil {
			t.Fatal(err)
		}
		if err := saveTarget(work, "winner.json", map[string]string{"id": id, "kind": task.Kind}); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(work, "output"), filepath.Join(root, id)); err != nil {
			t.Fatal(err)
		}
	}
	leader := "warrior-leader-build"
	lastBonus := ""
	build := func(task Target, id, input string) {
		run(task, id, input)
		var snap targetSnapshot
		if err := readTarget(filepath.Join(root, id), "snapshot.json", &snap); err != nil {
			t.Fatal(err)
		}
		for _, bonus := range snap.Bonuses {
			hash := sha256.Sum256([]byte(bonus))
			lastBonus = fmt.Sprintf("%s-without-%x", id, hash[:8])
			run(Target{Kind: "bonus", Build: task.Build, Spec: s.Spec, Bonus: bonus}, lastBonus, id)
		}
	}
	build(Target{Spec: s.Spec, Kind: "build", Build: "leader"}, leader, "")
	var checks []Check
	if err := readTarget(filepath.Join(root, leader), "checks.json", &checks); err != nil || !slices.ContainsFunc(checks, func(c Check) bool {
		return c.Name == "beat the preset" && strings.Contains(c.Skipped, "long-cooldown trinket")
	}) {
		t.Fatalf("missing preset skip in %+v: %v", checks, err)
	}
	for _, b := range s.Builds[:2] {
		build(Target{Spec: s.Spec, Kind: "build", Build: b.ID}, "warrior-"+b.ID+"-build", "")
	}
	build(Target{Spec: s.Spec, Kind: "race", Build: "promoted", ReferenceRace: troll}, fmt.Sprintf("warrior-promoted-race-%d", troll), "warrior-promoted-build")
	// Only finished targets upload artifacts. A continuation can supply a
	// missing race or bonus, whereas an incomplete downloaded artifact is an error.
	raceID := fmt.Sprintf("warrior-promoted-race-%d", troll)
	if err := readTarget(filepath.Join(root, raceID), "checks.json", &checks); err != nil || len(checks) != 1 || checks[0].Name != "beat the preset" || !checks[0].Passed || checks[0].Skipped != "missing preset gear" {
		t.Fatalf("unexpected challenger checks: %+v, %v", checks, err)
	}
	for _, dependency := range []string{raceID, lastBonus} {
		t.Run("await "+dependency, func(t *testing.T) {
			work := t.TempDir()
			input := filepath.Join(work, "input")
			if err := os.CopyFS(input, os.DirFS(root)); err != nil {
				t.Fatal(err)
			}
			artifact := filepath.Join(input, dependency)
			deferred := filepath.Join(work, "deferred")
			if err := os.Rename(artifact, deferred); err != nil {
				t.Fatal(err)
			}
			fixed := func() error {
				return executeTarget(&cfg, s, s.Builds[0], Target{Spec: s.Spec, Kind: "fixed", Duration: 420}, work, &all, nil, s.Policy, nil)
			}
			if err := fixed(); err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(work, "incomplete")
			if reason, err := os.ReadFile(marker); err != nil || string(reason) != "waiting for canonical winners" {
				t.Fatalf("dependency wait: %q, %v", reason, err)
			}
			if err := os.Remove(marker); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(deferred, artifact); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(artifact, "winner.json")); err != nil {
				t.Fatal(err)
			}
			if err := fixed(); err == nil || !strings.Contains(err.Error(), dependency) {
				t.Fatalf("incomplete winner artifact: %v", err)
			}
		})
	}
	sim.fixedCalls = map[int]int{}
	bulkCalls := len(sim.batches)
	for _, duration := range s.FixedTierSeconds {
		run(Target{Spec: s.Spec, Build: "leader", Kind: "fixed", Duration: duration}, fmt.Sprintf("warrior-fixed-%d", duration), "")
	}
	got, err := Compose(s, root)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sim.fixedCalls, map[int]int{300: 6, 420: 6}) || len(sim.batches) != bulkCalls {
		t.Fatalf("fixed-only targets added calls %v or bulk searches", sim.fixedCalls)
	}
	checkPublishedLinks(t, got, s)
	expected, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	actual, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(actual, expected) {
		t.Fatalf("composed DPS differs\ngot  %s\nwant %s", actual, expected)
	}
	if err := os.Remove(filepath.Join(root, lastBonus, "bonus.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := Compose(s, root); err == nil || !strings.Contains(err.Error(), lastBonus) {
		t.Fatalf("missing target: %v", err)
	}
}

func TestComposePerBuildResults(t *testing.T) {
	root := t.TempDir()
	write := func(id, name string, value any) {
		t.Helper()
		dir := filepath.Join(root, id)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".json"), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	orc, _ := adapter.ParseRace("RaceOrc")
	human, _ := adapter.ParseRace("RaceHuman")
	s := config.Scenario{Spec: "mage", DefaultRace: human, EligibleRaces: []adapter.Race{human, orc}}
	manifest := func(id, kind string) { write(id, "winner", map[string]string{"id": id, "kind": kind}) }
	manifest("mage-screen", "screen")
	write("mage-screen", "screen", map[string][]string{"full": {"fire", "arcane"}, "local": {"frost"}})
	type fixture struct {
		report BuildSearch
		snap   targetSnapshot
	}
	fixtures := map[string]fixture{}
	for i, id := range []string{"arcane", "frost", "fire"} {
		s.Builds = append(s.Builds, config.TalentBuild{ID: id})
		target := "mage-" + id + "-build"
		manifest(target, "build")
		item := Item{ItemAppearance: adapter.ItemAppearance{Icon: "crown", Quality: "rare"}, ID: int32(i + 1), Slot: "ItemSlotHead", Identical: []IdenticalItem{{ID: 42}}}
		best := Set{Gear: []Item{item}, Metrics: Metrics{DPS: adapter.Estimate{Mean: float64(80 + i*10), Error95: 0.5}}}
		other := best
		other.Gear = slices.Clone(best.Gear)
		other.Gear[0].Enchant = 7
		other.Metrics.DPS.Mean++
		report := BuildSearch{Build: id, Race: human.String(), Screened: id == "frost", Best: best, Ties: []Set{best},
			LongCooldownAlternatives: map[string][]Alternative{adapter.Trinket1.String(): {{Item: Item{ID: int32(100 + i)}}}, adapter.Trinket2.String(): {}}, Alternatives: map[string][]Alternative{item.Slot: {{Item: item}}}, AlternativeSlots: map[string]AlternativeSlot{item.Slot: {Candidates: i + 2, FloorPct: -10}},
			Restricted: []RestrictedOption{{Slot: item.Slot, Best: &Alternative{Item: item}}}}
		snap := targetSnapshot{Spec: "mage", Build: id, Race: human, Iterations: []float64{best.Metrics.DPS.Mean - 1, best.Metrics.DPS.Mean + 1},
			Races: []RaceResult{{Race: human.String(), Gear: best}, {Race: orc.String(), Gear: other, Change: difference(other.Metrics, best.Metrics)}}}
		// Arcane represents a checkpoint written before stat_weights.
		if id != "arcane" {
			snap.StatWeights = StatWeights{"dps": {"StatStrength": {Weight: float64(i + 1), Error: .25}}}
		}
		if id == "fire" {
			snap.ChallengerRace = orc
			child := fmt.Sprintf("mage-fire-race-%d", orc)
			manifest(child, "race")
			write(child, "result", BuildSearch{Build: id, Race: orc.String(), Best: other})
			write(child, "snapshot", targetSnapshot{Spec: "mage", Build: id, Race: orc})
			write(child, "checks", []Check{})
		}
		write(target, "result", report)
		write(target, "checks", []Check{})
		write(target, "snapshot", snap)
		fixtures[id] = fixture{report, snap}
	}
	calls := 0
	session := adapter.SimulationSession{Directory: t.TempDir(), Identity: &adapter.SimIdentity{}, Deadline: time.Unix(1, 0), OnBoundary: func(string, time.Duration) { calls++ }}
	restore, err := session.Install()
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	got, err := Compose(s, root)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("compose ran %d sims", calls)
	}
	if got.Build != "fire" || got.OtherRace == nil {
		t.Fatal("missing fixture winner or challenger")
	}
	for _, row := range got.Builds {
		f := fixtures[row.ID]
		if !reflect.DeepEqual(row.StatWeights, f.snap.StatWeights) || !reflect.DeepEqual(got.StatWeights, fixtures["fire"].snap.StatWeights) {
			t.Fatalf("%s: incorrect composed weights %+v", row.ID, row.StatWeights)
		}
		if row.ID == "arcane" {
			data, err := json.Marshal(row)
			if err != nil || bytes.Contains(data, []byte("stat_weights")) {
				t.Fatal("legacy build should omit stat_weights", err)
			}
		}
		if row.ID == got.Build {
			if row.BuildComparison != nil {
				t.Fatal("published row repeats its results")
			}
			continue
		}
		if row.Screened != f.report.Screened || row.BuildComparison == nil {
			t.Fatalf("%s: missing build results or screened flag", row.ID)
		}
		for i := range f.snap.Races {
			race := &f.snap.Races[i]
			delta := difference(race.Gear.Metrics, fixtures["fire"].report.Best.Metrics)
			race.ChangeFromBiS = &delta
		}
		want := BuildComparison{LongCooldownAlternatives: f.report.LongCooldownAlternatives, Alternatives: f.report.Alternatives, AlternativeSlots: f.report.AlternativeSlots, Restricted: f.report.Restricted, Ties: f.report.Ties, Races: f.snap.Races}
		if !reflect.DeepEqual(*row.BuildComparison, want) {
			t.Errorf("%s: build comparison differs from target", row.ID)
		}
	}
	for _, id := range []string{"fire", "arcane", "frost"} {
		snap := fixtures[id].snap
		for _, races := range [][]RaceResult{nil, snap.Races[:1], {snap.Races[0], snap.Races[0]}, append(slices.Clone(snap.Races), snap.Races[0])} {
			incomplete := snap
			incomplete.Races = races
			write("mage-"+id+"-build", "snapshot", incomplete)
			if _, err := Compose(s, root); err == nil || !strings.Contains(err.Error(), id) || !strings.Contains(err.Error(), "race comparison") {
				t.Fatalf("%s: expected race comparison error, got %v", id, err)
			}
		}
		write("mage-"+id+"-build", "snapshot", snap)
	}
}

func TestRaceComparisonReplaysSearchedWeights(t *testing.T) {
	// The Eluding suffix supplies flat dodge, which the adapter weighs via rating.
	suffixes := adapter.LoadItemDatabase().GetRandomSuffixes()
	index := slices.IndexFunc(suffixes, func(s *adapter.RandomSuffix) bool { return s.GetId() == 12739 })
	if index < 0 {
		t.Fatal("missing of Eluding suffix")
	}
	ring := &pool.Item{Gear: &adapter.GearItem{Id: 11945}, Stats: adapter.GearStats{PseudoStats: suffixes[index].GetUnitStats().GetPseudoStats()}}
	const finger1 adapter.ItemSlot = 10
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{finger1: {ring}}}
	e := fixtureEngine(t, full, func(loadout) float64 { return 100 })
	e.directory = "ui/specs/warrior/dps"
	e.id = "warrior/fixture"
	e.sims = &composeSim{weaponRanking: weaponRanking{score: func(loadout) float64 { return 100 }}}
	troll, _ := adapter.ParseRace("RaceTroll")
	s := config.Scenario{Role: config.DPS, DefaultRace: e.base.Player.Race, EligibleRaces: []adapter.Race{e.base.Player.Race, troll}}
	var hits []bool
	session := adapter.SimulationSession{Identity: &adapter.SimIdentity{}, Directory: t.TempDir(), RunID: "replay", MaxCall: time.Minute, Observe: func(event adapter.CallEvent) {
		if event.Kind == "weights" {
			hits = append(hits, event.Hit)
		}
	}}
	restore, err := session.Install()
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	var first []byte
	for i := 0; i < 2; i++ {
		run := buildRun{engine: *e}
		_, _, _, err := run.compareRaces(s, config.Pruning{StatWeightIterations: 12})
		if err != nil {
			t.Fatal(err)
		}
		weights := run.report.StatWeights["dps"]
		if _, ok := weights["PseudoStatDodgePercent"]; !ok || len(weights) != 5 {
			t.Fatalf("expected three hand weights, dodge rating and derived flat dodge, got %v", weights)
		}
		data, err := json.Marshal(run.report)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = data
		} else if !bytes.Equal(first, data) {
			t.Fatal("cached race comparison changed JSON")
		}
	}
	if !slices.Equal(hits, []bool{false, false, true, true}) {
		t.Fatalf("expected one weights request per race and replay: %v", hits)
	}
}
