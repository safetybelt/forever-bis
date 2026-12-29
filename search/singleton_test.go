package search

import (
	"cmp"
	"errors"

	"maps"
	"os"
	"path/filepath"
	"slices"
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
}

func (f *singletonFixtureSim) loadout(_ string, s *adapter.Settings, _ config.Ranking) (adapter.DPSMeasurement, error) {
	if f.interrupt {
		panic(segmentBoundary("fixture deadline"))
	}
	f.requests = append(f.requests, fromProto(s.Player.Equipment))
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
