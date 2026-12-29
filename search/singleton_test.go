package search

import (
	"cmp"
	"encoding/json"
	"errors"
	"os/exec"

	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"google.golang.org/protobuf/encoding/protojson"
)

type singletonFixtureSim struct {
	weaponRanking
	requests  []loadout
	score     float64
	fail      bool
	interrupt bool
	onStart   func()
}

func (f *singletonFixtureSim) loadout(_ string, s *adapter.Settings, _ config.Ranking) (adapter.DPSMeasurement, error) {
	if f.interrupt {
		panic(segmentBoundary("fixture deadline"))
	}
	f.requests = append(f.requests, fromProto(s.Player.Equipment))
	if f.onStart != nil {
		f.onStart()
	}
	if f.fail {
		return adapter.DPSMeasurement{}, errors.New("fixture failure")
	}
	return adapter.DPSMeasurement{RankMetrics: adapter.RankMetrics{DPS: adapter.Estimate{Mean: f.score, Samples: 2}}, Iterations: []float64{f.score, f.score}}, nil
}
func fixtureFinal(id string, score float64) weaponFinal {
	return weaponFinal{measurement: measurement{metrics: Metrics{scenario: id, DPS: adapter.Estimate{Mean: score, Samples: 2}, iterations: []float64{score, score}}}}
}

// Replay the final-pass boundary from the saved winner artifacts. The retained
// Dungeon admissions and the means, effects and routes come from run 51906698361.
// Only the two-sample comparisons and newly requested results are synthetic.
func historicalSingleton(t *testing.T, name string) (*engine, loadout, *singletonFixtureSim) {
	t.Helper()
	var fixtures map[string]struct {
		Reference, Pin string
		Admitted       map[string][]int32
		Rows           []struct {
			Request, Style string
			MH             MeasuredHand `json:"main_hand"`
			OH             MeasuredHand `json:"off_hand"`
			Mean           float64
		}
	}
	if err := readTarget("testdata", "singleton-51906698361.json", &fixtures); err != nil {
		t.Fatal(err)
	}
	f := fixtures[name]
	sim := &singletonFixtureSim{score: 900}
	c := indexPool(pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{}})
	var winner loadout
	e := &engine{id: name, upstreamPin: f.Pin, profile: "fixture", all: &c, sims: sim, base: &adapter.Settings{}, weaponFinals: map[loadout]weaponFinal{}, admitted: map[adapter.ItemSlot][]*pool.Item{}, cfg: config.Ranking{MaxIterations: 2, TargetErrorPct: .2}}
	if err := protojson.Unmarshal([]byte(`{"player":{}}`), e.base); err != nil {
		t.Fatal(err)
	}
	for _, r := range f.Rows {
		var g loadout
		for _, slot := range []adapter.ItemSlot{adapter.MainHand, adapter.OffHand} {
			hand := r.MH
			label := "main_hand"
			if slot == adapter.OffHand {
				hand = r.OH
				label = "off_hand"
			}
			if hand.ID == 0 {
				continue
			}
			g[slot] = hand.piece()
			if !slices.ContainsFunc(c.BySlot[slot], func(it *pool.Item) bool { return it.Key() == g[slot].ItemKey }) {
				kind, weapon := "OneHand", "Dagger"
				if r.Style == "two_hand" {
					kind, weapon = "TwoHand", "Staff"
				}
				it := fixtureWeapon(t, hand.ID, kind, weapon)
				it.SuffixID, it.Sources, it.Restrictions = hand.Suffix, hand.Sources, hand.Restrictions
				c.BySlot[slot] = append(c.BySlot[slot], it)
				if slices.Contains(f.Admitted[label], hand.ID) {
					e.admitted[slot] = append(e.admitted[slot], it)
				}
			}
		}
		e.weaponFinals[g] = fixtureFinal(name, r.Mean)
		if r.Request == f.Reference {
			winner = g
		}
	}
	for slot, rows := range c.BySlot {
		slices.SortFunc(rows, func(a, b *pool.Item) int {
			return cmp.Or(cmp.Compare(a.Key().ID, b.Key().ID), cmp.Compare(a.SuffixID, b.SuffixID))
		})
		c.indexSlot(slot)
		for g := range e.weaponFinals {
			p := g[slot]
			if p.enchant != 0 {
				c.enchants[slot][p.ID] = append(c.enchants[slot][p.ID], &adapter.Enchant{EffectId: p.enchant})
			}
		}
	}
	e.selected = c.Pool
	if err := e.startSingletons(); err != nil {
		t.Fatal(err)
	}
	return e, winner, sim
}

func TestHistoricalSingletonCoverage(t *testing.T) {
	for _, tc := range []struct {
		name           string
		mh, oh, me, oe int32
		before, change string
	}{
		{"dps_warrior-fury-build", 11684, 10847, 1900, 1900, "neither", "first complete setup"},
		{"mage-fire-build", 13964, 13353, 8217, 7659, "two-hander only", "additional weapon style"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, w, sim := historicalSingleton(t, tc.name)
			if err := e.coverSingletons(w, &promotionCheck{base: e.weaponFinals[w].metrics}); err != nil {
				t.Fatal(err)
			}
			a, h := e.singletons.Selections["dungeon/Alliance"], e.singletons.Selections["dungeon/Horde"]
			r := e.singletons.Reservations["dungeon/Alliance"]
			if r == nil || a.Before != tc.before || a.After != "measured pair" || a.Change != tc.change || a.Evidence != r.Request || h.Reused != r.Request {
				t.Fatalf("selection %+v / %+v reservation %+v", a, h, r)
			}
			g := fromProto(r.Gear)
			if g[adapter.MainHand].ID != tc.mh || g[adapter.OffHand].ID != tc.oh || g[adapter.MainHand].enchant != tc.me || g[adapter.OffHand].enchant != tc.oe {
				t.Fatalf("unexpected selected hands %v", g)
			}
			if len(sim.requests) != 1 || sim.requests[0] != g {
				t.Fatal("duplicate execution")
			}
			partners := e.captureWeapons(w, e.upstreamPin, e.profile)
			if partners == nil || !slices.ContainsFunc(slices.Collect(maps.Values(partners.Records)), func(row WeaponMeasurement) bool {
				return row.MainHand.piece() == g[adapter.MainHand] && row.OffHand.piece() == g[adapter.OffHand] && row.Comparison.PairedSamples == 2
			}) {
				t.Fatal("missing exact exported pair")
			}
			// Change measured ordinary hand evidence, keeping the same admissions.
			for gear := range e.weaponFinals {
				if gear[adapter.MainHand].ID != tc.mh && slices.ContainsFunc(e.admitted[adapter.MainHand], func(it *pool.Item) bool { return it.Key() == gear[adapter.MainHand].ItemKey }) {
					e.weaponFinals[gear] = fixtureFinal(e.id, 9999)
					break
				}
			}
			hands := e.singletonHands(w, adapter.MainHand)
			if hands[0].item.Key().ID == tc.mh {
				t.Fatal("ordering ignored changed evidence")
			}
		})
	}
}
func TestSingletonProfessionFallbackAndContinuation(t *testing.T) {
	t.Setenv("LOGICAL", "test-run")
	dir := t.TempDir()
	t.Setenv("SINGLETON_CHECKPOINT", filepath.Join(dir, "singleton-coverage.json"))
	session := adapter.SimulationSession{Directory: dir, RunID: "fixture", MaxCall: time.Hour}
	closeSession, err := session.Install()
	if err != nil {
		t.Fatal(err)
	}
	defer closeSession()
	e, w, sim := historicalSingleton(t, "mage-fire-build")
	a, _ := adapter.ParseProfession("Engineering")
	b, _ := adapter.ParseProfession("Enchanting")
	c, _ := adapter.ParseProfession("Tailoring")
	armor := &pool.Item{Gear: &adapter.GearItem{Id: 1}, Restrictions: []pool.Restriction{{Kind: pool.ProfessionRestriction, Profession: a.String()}}}
	e.all.BySlot[0] = []*pool.Item{armor}
	e.all.indexSlot(0)
	for g, m := range maps.Clone(e.weaponFinals) {
		delete(e.weaponFinals, g)
		g[0].ID = 1
		e.weaponFinals[g] = m
	}
	w[0].ID = 1
	for _, en := range e.all.enchants[adapter.MainHand][13964] {
		en.RequiredProfession = b
	}
	for _, en := range e.all.enchants[adapter.OffHand][13353] {
		en.RequiredProfession = c
	}
	w[adapter.MainHand].enchant, w[adapter.OffHand].enchant = 0, 0
	e.weaponFinals[w] = fixtureFinal(e.id, 1000)
	illegal := w
	illegal[adapter.MainHand] = piece{pool.ItemKey{ID: 13964}, 8217}
	illegal[adapter.OffHand] = piece{pool.ItemKey{ID: 13353}, 7659}
	if e.unavailable(illegal) == "" || len(e.singletons.Reservations) != 0 {
		t.Fatal("illegal setup admitted")
	}
	sim.interrupt = true
	func() {
		defer func() {
			if _, ok := recover().(segmentBoundary); !ok {
				t.Fatal("expected segment boundary")
			}
		}()
		_ = e.coverSingletons(w, nil)
	}()
	var saved singletonCheckpoint
	saved.singletonCoverage = &singletonCoverage{}
	if err := readTarget(dir, "singleton-coverage.json", &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Reservations) != 1 || len(saved.Requests) != 1 {
		t.Fatal("reservation not checkpointed before dispatch")
	}
	r := saved.Reservations["dungeon/Alliance"]
	g := fromProto(r.Gear)
	pair, ok := e.pair(g)
	if !ok || !slices.Contains(pair[:], a) || !slices.Contains(pair[:], b) || g[adapter.MainHand].enchant != 8217 || g[adapter.OffHand].enchant != 0 {
		t.Fatalf("fallback %v professions %v", g, pair)
	}
	if err := e.startSingletons(); err != nil {
		t.Fatal(err)
	}
	sim.interrupt = false
	sim.score = 5000
	promo := promotionCheck{base: e.weaponFinals[w].metrics}
	if err := e.coverSingletons(w, &promo); err != nil {
		t.Fatal(err)
	}
	if promo.best.gear != g || len(sim.requests) != 1 {
		t.Fatalf("promotion or reuse: %v / %v", promo.best, sim.requests)
	}
	// A changed armor reference cannot reuse the measured comparison. Force
	// every selection to have spent its own reservation on an earlier pass.
	for s := range singletonSelections() {
		if e.singletons.Reservations[s.key()] == nil {
			e.singletons.Reservations[s.key()] = &pairReservation{Request: "old/" + s.key(), Status: "failed"}
		}
	}
	w[0] = piece{}
	e.weaponFinals[w] = fixtureFinal(e.id, 1100)
	if err := e.coverSingletons(w, nil); err != nil {
		t.Fatal(err)
	}
	d := e.singletons.Selections["dungeon/Alliance"]
	if len(sim.requests) != 1 || len(e.singletons.Reservations) != 14 || d.After == "measured pair" || d.Reason != "selection reservation spent" {
		t.Fatalf("stale comparison %+v", d)
	}
	if filepath.Dir(e.singletons.path) != dir {
		t.Fatal("wrong checkpoint")
	}
}
func TestFailedSingletonStaysSpent(t *testing.T) {
	e, w, sim := historicalSingleton(t, "mage-fire-build")
	sim.fail = true
	for range 2 {
		if err := e.coverSingletons(w, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, side := range []string{"Alliance", "Horde"} {
		d := e.singletons.Selections["dungeon/"+side]
		if d.After != "two-hander only" || d.Reason != "fixture failure" {
			t.Fatalf("%s: %+v", side, d)
		}
	}
	if len(sim.requests) != 1 || len(e.singletons.Reservations) != 1 {
		t.Fatalf("unexpected attempts %v", sim.requests)
	}
}

type singletonTargetSim struct{ archivedScorer }

func (f *singletonTargetSim) loadout(_ string, s *adapter.Settings, _ config.Ranking) (adapter.DPSMeasurement, error) {
	score := f.score(fromProto(s.Player.Equipment))
	return adapter.DPSMeasurement{RankMetrics: adapter.RankMetrics{DPS: adapter.Estimate{Mean: score, Samples: 2}}, Iterations: []float64{score, score}}, nil
}

func TestSingletonNightlyBuild(t *testing.T) {
	up, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(os.DirFS("../config"), up)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Pruning.StatWeightIterations = 12
	cfg.Pruning.DisableRelevanceFilters = true
	cfg.Ranking.MaxIterations = 8
	cfg.Ranking.InitialIterations = 2
	for _, tc := range []struct {
		spec, build string
		mh, oh      int32
	}{{"dps_warrior", "fury", 11684, 10847}, {"mage", "fire", 13964, 13353}} {
		t.Run(tc.build, func(t *testing.T) {
			e, w, _ := historicalSingleton(t, tc.spec+"-"+tc.build+"-build")
			s := cfg.Scenarios[slices.IndexFunc(cfg.Scenarios, func(s config.Scenario) bool { return s.Spec == tc.spec })]
			b := s.Builds[slices.IndexFunc(s.Builds, func(b config.TalentBuild) bool { return b.ID == tc.build })]
			b.Settings = withGear(b.Settings, w, professions{})
			s.Builds = []config.TalentBuild{b}
			s.EligibleRaces = []adapter.Race{s.DefaultRace}
			c := *cfg
			c.Pruning.ForceKeep = nil
			for _, items := range e.all.BySlot {
				for _, it := range items {
					c.Pruning.ForceKeep = append(c.Pruning.ForceKeep, config.ForcedItem{Spec: tc.spec, ItemID: it.Gear.Id, Reason: "archived hand admission"})
				}
			}
			sim := &singletonTargetSim{}
			sim.score = func(g loadout) float64 {
				if m, ok := e.weaponFinals[g]; ok {
					return m.metrics.DPS.Mean
				}
				score := 700.
				if g[adapter.MainHand].ID != 0 {
					score += 40
				}
				if g[adapter.OffHand].ID != 0 {
					score += 20
				}
				return score
			}
			work := t.TempDir()
			path := filepath.Join(work, "singleton-coverage.json")
			t.Setenv("LOGICAL", "fixture")
			t.Setenv("SINGLETON_CHECKPOINT", path)
			if err := executeTarget(&c, s, b, Target{Kind: "build", Spec: s.Spec, Build: b.ID}, work, e.all, sim, s.Policy, nil); err != nil {
				t.Fatal(err)
			}
			var state singletonCoverage
			if err := readTarget(work, "singleton-coverage.json", &state); err != nil {
				t.Fatal(err)
			}
			r := state.Reservations["dungeon/Alliance"]
			if r == nil {
				t.Fatalf("expected gap, got %+v", state.Selections["dungeon/Alliance"])
			}
			g := fromProto(r.Gear)
			wantBefore, wantChange, me, oe := "neither", "first complete setup", int32(1900), int32(1900)
			if tc.build == "fire" {
				wantBefore, wantChange, me, oe = "two-hander only", "additional weapon style", 8217, 7659
			}
			d := state.Selections["dungeon/Alliance"]
			if d.Before != wantBefore || d.Change != wantChange || d.After != "measured pair" || state.Selections["dungeon/Horde"].Reused != r.Request || g[adapter.MainHand].enchant != me || g[adapter.OffHand].enchant != oe {
				t.Fatalf("nightly disposition %+v and hands %v", d, g)
			}
			if g[adapter.MainHand].ID != tc.mh || g[adapter.OffHand].ID != tc.oh {
				t.Fatalf("selected %v", g)
			}
			var output BuildSearch
			if err := readTarget(filepath.Join(work, "output"), "result.json", &output); err != nil {
				t.Fatal(err)
			}
			if output.WeaponPartners == nil || !slices.ContainsFunc(slices.Collect(maps.Values(output.WeaponPartners.Records)), func(r WeaponMeasurement) bool {
				return r.MainHand.piece() == g[adapter.MainHand] && r.OffHand.piece() == g[adapter.OffHand]
			}) {
				t.Fatal("missing pair in final build")
			}
		})
	}
}
func TestSingletonCapAcrossPasses(t *testing.T) {
	e, w, sim := historicalSingleton(t, "mage-fire-build")
	for _, items := range e.all.BySlot {
		for _, it := range items {
			it.Sources = nil
		}
	}
	e.admitted = map[adapter.ItemSlot][]*pool.Item{}
	id := int32(900000)
	for selection := range singletonSelections() {
		for _, slot := range []adapter.ItemSlot{adapter.MainHand, adapter.OffHand} {
			id++
			it := fixtureWeapon(t, id, "OneHand", "Dagger")
			it.Sources = []adapter.ItemSource{{Category: selection.source, Side: selection.side}}
			e.admitted[slot] = append(e.admitted[slot], it)
			e.all.BySlot[slot] = append(e.all.BySlot[slot], it)
		}
	}
	e.all.indexSlot(adapter.MainHand)
	e.all.indexSlot(adapter.OffHand)
	if err := e.coverSingletons(w, nil); err != nil {
		t.Fatal(err)
	}
	if len(sim.requests) != 14 || len(e.singletons.Reservations) != 14 {
		t.Fatalf("reservations %d, executions %d", len(e.singletons.Reservations), len(sim.requests))
	}
	for _, d := range e.singletons.Selections {
		if d.Change != "first complete setup" {
			t.Fatalf("missing final %+v", d)
		}
	}
	// A promotion on different armor invalidates all fourteen comparisons.
	chest := &pool.Item{Gear: &adapter.GearItem{Id: 1}}
	e.all.BySlot[0] = []*pool.Item{chest}
	e.all.indexSlot(0)
	w[0].ID = 1
	e.weaponFinals[w] = fixtureFinal(e.id, 2000)
	if err := e.coverSingletons(w, nil); err != nil {
		t.Fatal(err)
	}
	if len(sim.requests) != 14 || len(e.singletons.Reservations) != 14 {
		t.Fatal("promotion replenished reservations")
	}
	for _, d := range e.singletons.Selections {
		if d.After != "neither" || d.Reason != "selection reservation spent" {
			t.Fatalf("stale final %+v", d)
		}
	}
}

func TestInterruptedPromotionInvalidatesFuryDungeon(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOGICAL", "promotion")
	t.Setenv("SINGLETON_CHECKPOINT", filepath.Join(dir, "coverage.json"))
	e, w, sim := historicalSingleton(t, "dps_warrior-fury-build")
	if err := e.coverSingletons(w, nil); err != nil {
		t.Fatal(err)
	}
	old := e.singletons.Reference
	if e.singletons.Selections["dungeon/Alliance"].After != "measured pair" {
		t.Fatal("expected original pair")
	}
	e.all.BySlot[0] = []*pool.Item{{Gear: &adapter.GearItem{Id: 1}}}
	e.all.indexSlot(0)
	w[0].ID = 1
	e.weaponFinals[w] = fixtureFinal(e.id, 2000)
	e.sims = liveSimulations{}
	session := adapter.SimulationSession{Identity: &adapter.SimIdentity{}, Directory: t.TempDir(), MaxCall: time.Hour,
		Deadline: time.Unix(1, 0), OnBoundary: func(string, time.Duration) { panic(segmentBoundary("before dispatch")) }}
	closeSession, err := session.Install()
	if err != nil {
		t.Fatal(err)
	}
	defer closeSession()
	func() {
		defer func() {
			if _, ok := recover().(segmentBoundary); !ok {
				t.Fatal("missing interruption")
			}
		}()
		_ = e.coverSingletons(w, nil)
	}()
	if err := e.startSingletons(); err != nil {
		t.Fatal(err)
	}
	if e.singletons.Reference == old || len(e.singletons.Reservations) != 2 || e.singletons.Reservations["dungeon/Horde"].Status != "reserved" {
		t.Fatalf("checkpoint reference/reservations %v", e.singletons.checkpoint())
	}
	for _, key := range []string{"dungeon/Alliance", "dungeon/Horde"} {
		d := e.singletons.Selections[key]
		if d.After == "measured pair" || d.Change != "" || d.Evidence != "" || d.Reused != "" {
			t.Fatalf("stale %s %+v", key, d)
		}
	}
	e.sims = sim
	if err := e.coverSingletons(w, nil); err != nil {
		t.Fatal(err)
	}
	if len(sim.requests) != 2 || len(e.singletons.Reservations) != 2 {
		t.Fatal("resume replenished reservation")
	}
}

func TestRunnerLossRestoresSpentSingleton(t *testing.T) {
	if os.Getenv("SINGLETON_LOSS_CHILD") == "1" {
		e, w, sim := historicalSingleton(t, "mage-fire-build")
		for selection := range singletonSelections() {
			if selection.key() != "dungeon/Alliance" {
				e.singletons.Reservations[selection.key()] = &pairReservation{Request: selection.key(), Status: "failed"}
			}
		}
		sim.onStart = func() { os.Exit(23) }
		t.Fatal(e.coverSingletons(w, nil))
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "coverage.json")
	t.Setenv("LOGICAL", "runner-loss")
	t.Setenv("SINGLETON_CHECKPOINT", path)
	client := filepath.Join(dir, "archive.cjs")
	if err := os.WriteFile(client, []byte("const fs=require('node:fs');const p=process.argv[3];fs.copyFileSync(p,process.env.ARCHIVE+JSON.parse(fs.readFileSync(p)).receipt_sequence,fs.constants.COPYFILE_EXCL);"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SINGLETON_RECEIPTS", client)
	t.Setenv("ARCHIVE", filepath.Join(dir, "receipt"))
	child := exec.Command(os.Args[0], "-test.run=^TestRunnerLossRestoresSpentSingleton$")
	child.Env = append(os.Environ(), "SINGLETON_LOSS_CHILD=1")
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	var lost *exec.ExitError
	if err := child.Run(); !errors.As(err, &lost) || lost.ExitCode() != 23 {
		t.Fatalf("unexpected child exit %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "receipt2"))
	if err != nil {
		t.Fatal(err)
	}
	// Discard every runner-local write. Only the acknowledged artifact survives.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	e, w, sim := historicalSingleton(t, "mage-fire-build")
	if err := e.coverSingletons(w, nil); err != nil {
		t.Fatal(err)
	}
	if r := e.singletons.Reservations["dungeon/Alliance"]; r.Status != "dispatch_unknown" || len(e.singletons.Reservations) != 14 || len(sim.requests) != 0 || len(e.singletons.samples) != 0 || e.singletons.ReceiptSequence != 2 || e.singletons.Selections["dungeon/Alliance"].Reason != "dispatch outcome unknown" {
		t.Fatalf("unexpected retry %+v", e.singletons.checkpoint())
	}
}

func TestOpeningScreenOrdersSingletonShortlist(t *testing.T) {
	const slot = adapter.MainHand
	var items []*pool.Item
	for _, suffix := range []int32{1, 2, 3, 4} {
		it := fixtureWeapon(t, 100001, "OneHand", "Dagger")
		it.SuffixID = suffix
		it.Stats.Stats = []float64{float64(suffix)}
		it.Sources = []adapter.ItemSource{{Category: adapter.SourceDungeon}}
		items = append(items, it)
	}
	score := func(g loadout) float64 {
		s := float64(g[slot].SuffixID)
		if g[0].ID != 0 {
			s = -s
		}
		v := 100 - 10*s
		if g[slot].enchant == 1900 {
			v++
		}
		return v
	}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: items, 0: {{Gear: &adapter.GearItem{Id: 1}}}}}, score)
	e.all.enchants[slot][100001] = []*adapter.Enchant{{EffectId: 1900}, {EffectId: 2563}}
	e.policy = &config.SearchPolicy{Search: config.Search{WeaponsPerHand: 3, WeaponEffectEnchantsPerSlot: 1, ScreenErrorPct: 1}}
	e.weights.Stats = []float64{1}
	e.singletons = e.newSingletons()
	e.singletons.hands = map[adapter.ItemSlot][]*pool.Item{}
	e.admitted = map[adapter.ItemSlot][]*pool.Item{slot: items}
	var other loadout
	other[0].ID = 1
	for _, w := range []loadout{{}, other} {
		if err := e.prepareScreens(w); err != nil {
			t.Fatal(err)
		}
	}
	other[slot] = piece{items[3].Key(), 1900}
	if got := e.singletons.screens[slot][other]; got != 141 {
		t.Fatalf("incompatible hand was not screened: %v", got)
	}
	s := singletonSelection{adapter.SourceDungeon, adapter.Alliance}
	hands := s.shortlist(e.singletonHands(loadout{}, slot))
	if len(hands) != 3 || hands[0].item != items[0] || hands[0].best.mean != 91 || hands[0].best.effect != 1900 || hands[2].item != items[2] {
		t.Fatalf("unexpected shortlist %+v", hands)
	}
}

func TestFailedCacheWriteKeepsSingletonSpent(t *testing.T) {
	dir := t.TempDir()
	cache := filepath.Join(dir, "cache")
	if err := os.Mkdir(cache, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOGICAL", "cache-failure")
	t.Setenv("SINGLETON_CHECKPOINT", filepath.Join(dir, "coverage.json"))
	t.Setenv("TEST_CACHE", cache)
	client := filepath.Join(dir, "receipt.cjs")
	// The dispatch receipt runs after the adapter has established a cache miss.
	if err := os.WriteFile(client, []byte("const fs=require('node:fs');if(JSON.parse(fs.readFileSync(process.argv[3])).receipt_sequence===2){fs.rmdirSync(process.env.TEST_CACHE);fs.writeFileSync(process.env.TEST_CACHE,'occupied');}"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SINGLETON_RECEIPTS", client)
	e, w, _ := historicalSingleton(t, "mage-fire-build")
	presets, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(os.DirFS("../config"), presets)
	if err != nil {
		t.Fatal(err)
	}
	mage := cfg.Scenarios[slices.IndexFunc(cfg.Scenarios, func(s config.Scenario) bool { return s.Spec == "mage" })]
	e.base = mage.Builds[slices.IndexFunc(mage.Builds, func(b config.TalentBuild) bool { return b.ID == "fire" })].Settings
	e.sims = liveSimulations{}
	var calls []adapter.CallEvent
	session := adapter.SimulationSession{Identity: &adapter.SimIdentity{}, Directory: cache, RunID: "fixture", MaxCall: time.Hour, Observe: func(v adapter.CallEvent) { calls = append(calls, v) }}
	done, err := session.Install()
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	for range 2 {
		if err := e.coverSingletons(w, nil); err != nil {
			t.Fatal(err)
		}
	}
	r := e.singletons.Reservations["dungeon/Alliance"]
	if len(calls) != 1 || calls[0].Hit || calls[0].Iterations != int64(e.cfg.MaxIterations) || calls[0].ExecutionID == "" || len(e.singletons.Reservations) != 1 || r.Status != "failed" || !strings.Contains(r.Reason, cache) || e.singletons.Selections["dungeon/Horde"].Reason != r.Reason {
		t.Fatalf("calls %+v reservation %+v", calls, r)
	}
	// Feed the actual adapter event and recovered ledger through the ordinary segment and publication reducers.
	path := filepath.Join(dir, "calls.jsonl")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	encoder := json.NewEncoder(file)
	if err := encoder.Encode(calls[0]); err != nil {
		t.Fatal(err)
	}
	if err := encoder.Encode(map[string]any{"policy": map[string]any{"singleton_coverage": e.singletons}}); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("node", "--input-type=module", "-e", `
		import {journalMeasurements} from "./scripts/dps-segment.mjs";
		import {singletonBudget} from "./scripts/dps-publish.mjs";
		import assert from "node:assert/strict";
		const id="mage-fire-build", part={target_id:id,workflow_run:"42",segment:1,attempt:1,task:{kind:"build"},...journalMeasurements(process.argv[1],id)};
		const result=singletonBudget({segments:[part,part],targets:[{target:id}],run_id:"42"},undefined,1000).builds[id];
		assert.deepEqual([result.executions,result.iterations,result.reservations,result.unconfirmed_dispatches],[1,2,1,0]);
		assert.equal(result.coverage.reservations["dungeon/Alliance"].status,"failed");
	`, path)
	cmd.Dir = ".."
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("segment accounting: %s (%v)", output, err)
	}
}
