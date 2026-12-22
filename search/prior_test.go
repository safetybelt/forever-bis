package search

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	pb "google.golang.org/protobuf/proto"
)

type archivedScorer struct {
	weaponRanking
	finalScore func(loadout) float64
	id         string
	race       adapter.Race
	ranking    config.Ranking
}

func (a *archivedScorer) weights(string, *adapter.Settings, int32, []adapter.GearStats) (adapter.MetricWeights, error) {
	return adapter.MetricWeights{}, nil
}

func (a *archivedScorer) loadout(id string, s *adapter.Settings, c config.Ranking) (adapter.DPSMeasurement, error) {
	if id != a.id || s.Player.Race != a.race || s.Encounter.Duration != 180 || s.Encounter.DurationVariation != 15 || c.TargetErrorPct != a.ranking.TargetErrorPct || c.MaxIterations != a.ranking.MaxIterations {
		return adapter.DPSMeasurement{}, fmt.Errorf("unexpected final measurement %s %s %+v", id, s.Player.Race, c)
	}
	v := a.finalScore(fromProto(s.Player.Equipment))
	return adapter.DPSMeasurement{RankMetrics: adapter.RankMetrics{DPS: adapter.Estimate{Mean: v, Samples: 2}}, Iterations: []float64{v, v}}, nil
}

func TestPriorBuildTarget(t *testing.T) {
	up, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(os.DirFS("../config"), up)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		spec, build           string
		priorDPS, searchedDPS float64
	}{
		{"dps_warrior", "fury-two-handed", 1016.484, 1007.727},
		{"mage", "frost", 958.365, 931.442},
	} {
		t.Run(tc.build, func(t *testing.T) {
			cfg := *c
			s := c.Scenarios[slices.IndexFunc(c.Scenarios, func(s config.Scenario) bool { return s.Spec == tc.spec })]
			b := s.Builds[slices.IndexFunc(s.Builds, func(b config.TalentBuild) bool { return b.ID == tc.build })]
			s.Builds = []config.TalentBuild{b}
			s.EligibleRaces = []adapter.Race{s.DefaultRace}
			cfg.Scenarios = []config.Scenario{s}
			cfg.Pruning.StatWeightIterations = 12
			pools, err := pool.Build(&cfg, up, time.Time{})
			if err != nil {
				t.Fatal(err)
			}
			var fixture struct{ Prior, Searched []Item }
			if err := readTarget("testdata", tc.build+"-337.json", &fixture); err != nil {
				t.Fatal(err)
			}
			old, err := publishedGear(fixture.Prior)
			if err != nil {
				t.Fatal(err)
			}
			searched, err := publishedGear(fixture.Searched)
			if err != nil {
				t.Fatal(err)
			}
			p := pools[s.Spec]
			p.LongCooldown = nil
			// One additional ranged item drives a later alternatives promotion.
			// Include a legal one-hand pair so both published partner rows are checked.
			improved := old
			improved[adapter.Ranged] = piece{ItemKey: p.BySlot[adapter.Ranged][0].Key()}
			extras := map[adapter.ItemSlot]pool.ItemKey{adapter.Ranged: improved[adapter.Ranged].ItemKey}
			for _, slot := range []adapter.ItemSlot{adapter.MainHand, adapter.OffHand} {
				i := slices.IndexFunc(p.BySlot[slot], func(it *pool.Item) bool {
					return !adapter.IsTwoHanded(it.Gear) && it.Gear.Id != extras[adapter.MainHand].ID
				})
				extras[slot] = p.BySlot[slot][i].Key()
			}
			for _, key := range extras {
				cfg.Pruning.ForceKeep = append(cfg.Pruning.ForceKeep, config.ForcedItem{Spec: s.Spec, ItemID: key.ID, Reason: "fixture alternatives"})
			}
			for slot, items := range p.BySlot {
				p.BySlot[slot] = slices.DeleteFunc(items, func(it *pool.Item) bool {
					return it.Key() != extras[slot] && it.Key() != old[slot].ItemKey && it.Key() != searched[slot].ItemKey
				})
				p.Enchants[slot] = slices.DeleteFunc(p.Enchants[slot], func(en *adapter.Enchant) bool {
					return en.EffectId != old[slot].enchant && en.EffectId != searched[slot].enchant
				})
			}
			all := indexPool(p)
			// Partial beam parents prefer the archived proposal. Only the intact
			// archived sets receive the two independently measured audit scores.
			sim := &archivedScorer{id: s.Spec + "/" + b.ID, race: s.DefaultRace, ranking: cfg.Ranking}
			sim.score = func(g loadout) float64 {
				if g == old {
					return tc.priorDPS
				}
				score := tc.searchedDPS
				for i, v := range g {
					if v != searched[i] {
						score -= float64(i+1) / 5
						if v.ID == 0 {
							score -= 75
						}
					}
				}
				return score
			}
			b.Settings = withGear(b.Settings, searched, professions{b.Settings.Player.Profession1, b.Settings.Player.Profession2})
			t.Run("direct spec search", func(t *testing.T) {
				// The direct CLI consumes the complete spec publication, in which these
				// two builds were screened. Only simulate this build on its canonical race.
				direct := s
				direct.Builds = []config.TalentBuild{b}
				direct.FixedTierSeconds = nil
				sim.finalScore = sim.score
				result, err := dps(direct, p, cfg.Pruning, cfg.Ranking, sim, filepath.Join("..", "results", "runs", "50437318232"))
				if err != nil {
					t.Fatal(err)
				}
				winner, err := publishedGear(result.Best.Gear)
				if err != nil || winner != old || result.Best.Metrics.DPS.Mean != tc.priorDPS {
					t.Fatalf("direct %s winner: %+v, %v", b.ID, winner, err)
				}
			})
			var first []byte
			for _, mode := range []string{"absent", "illegal item", "illegal enchant", "prior", "repeat", "promotion"} {
				sim.finalScore = sim.score
				if mode == "promotion" {
					sim.finalScore = func(g loadout) float64 {
						if g == improved {
							return tc.priorDPS + 5
						}
						return sim.score(g)
					}
				}
				work := t.TempDir()
				prior := priorInput{Run: "50437318232", Gear: slices.Clone(fixture.Prior)}
				if mode == "illegal item" {
					prior.Gear[0].ID = 99999999
				}
				if mode == "illegal enchant" {
					prior.Gear[0].Enchant = -1
				}
				if mode != "absent" {
					dir := filepath.Join(work, "input")
					if err := os.Mkdir(dir, 0755); err != nil {
						t.Fatal(err)
					}
					data, err := json.Marshal(prior)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(dir, "prior.json"), data, 0644); err != nil {
						t.Fatal(err)
					}
				}
				if err := executeTarget(&cfg, s, b, Target{Kind: "build", Spec: s.Spec, Build: b.ID}, work, &all, sim, s.Policy, nil); err != nil {
					t.Fatal(err)
				}
				var snap targetSnapshot
				out := filepath.Join(work, "output")
				if err := readTarget(out, "snapshot.json", &snap); err != nil {
					t.Fatal(err)
				}
				var result BuildSearch
				if err := readTarget(out, "result.json", &result); err != nil {
					t.Fatal(err)
				}
				winner, err := publishedGear(result.Best.Gear)
				if err != nil {
					t.Fatal(err)
				}
				want := old
				if mode == "promotion" {
					want = improved
					if result.WeaponPartners == nil {
						t.Fatal("missing capture after promotion")
					}
					for _, data := range result.WeaponPartners.Contexts {
						var req adapter.RaidSimRequest
						if err := pb.Unmarshal(data, &req); err != nil {
							t.Fatal(err)
						}
						if fromProto(req.Raid.Parties[0].Players[0].Equipment)[adapter.Ranged] != improved[adapter.Ranged] {
							t.Fatal("stale pre-promotion armor")
						}
					}
					if len(snap.AlternativesPasses) < 2 {
						t.Fatal("alternatives promotion did not regenerate rows")
					}
				}
				if mode == "absent" || mode == "illegal enchant" || mode == "illegal item" {
					want = searched
				}
				if winner != want || fromProto(snap.Gear) != want || snap.Metrics.DPS.Mean != sim.finalScore(want) {
					t.Fatalf("%s: unexpected final gear %+v (%.3f)", mode, winner, snap.Metrics.DPS.Mean)
				}
				if want == searched {
					if (mode == "absent") != (snap.Prior == nil) || snap.Prior != nil && (snap.Prior.Compared || snap.Prior.Promoted || snap.Prior.Skipped == "") {
						t.Fatalf("%s: %+v", mode, snap.Prior)
					}
					continue
				}
				if snap.Prior == nil || !snap.Prior.Promoted || !snap.Prior.Compared {
					t.Fatalf("%s: %+v", mode, snap.Prior)
				}
				// Reconstruct from the publication and serialized output, independently
				// of the search's decision and in-memory measurements.
				audit := engine{id: sim.id, base: b.Settings, all: &all, cfg: cfg.Ranking, sims: sim, selection: s.Alternatives, selected: p, measured: map[loadout]measurement{}}
				if _, err := audit.measure(winner); err != nil {
					t.Fatal(err)
				}
				entries, err := audit.auditBuild(b.ID, BuildSearch{Best: Set{Gear: fixture.Prior}}, result, winner)
				if err != nil || entries[0].Miss || entries[0].Original == nil || entries[0].Original.DPS.Mean != tc.priorDPS {
					t.Fatalf("audit: %v %v", entries, err)
				}
				count, partners := 0, 0
				for i := range winner {
					slot := adapter.ItemSlot(i)
					for _, row := range result.Alternatives[slot.String()] {
						g := audit.auditRowGear(winner, slot, row)
						score := sim.finalScore(g)
						if score != row.Metrics.DPS.Mean || math.Abs(100*(score/sim.finalScore(winner)-1)-row.Change.DPSPct) > 1e-8 {
							t.Fatalf("stale %s row %+v", slot, row)
						}
						count++
						if row.PairedWith != nil {
							partners++
						}
					}
				}
				if partners < 2 || count <= partners {
					t.Fatalf("%s: %d alternatives, %d partners, hand candidates %+v / %+v, pair %+v", mode, count, partners, snap.Candidates[adapter.MainHand], snap.Candidates[adapter.OffHand], snap.BestPair)
				}
				data, err := os.ReadFile(filepath.Join(out, "result.json"))
				if err != nil {
					t.Fatal(err)
				}
				if mode == "repeat" && !bytes.Equal(data, first) {
					t.Fatal("published result changed on repeat")
				}
				first = data
			}
		})
	}
}

func TestPriorChallengeBoundaries(t *testing.T) {
	var searched, prior loadout
	searched[0].ID, prior[0].ID = 1, 2
	metrics := func(a, b float64) Metrics {
		return Metrics{scenario: "fixture", iterations: []float64{a, b}, DPS: adapter.Estimate{Mean: (a + b) / 2}}
	}
	base := metrics(98, 98)
	for _, tc := range []struct {
		name string
		gear loadout
		m    Metrics
		wins bool
	}{
		{"identical", searched, base, false}, {"loses", prior, metrics(80, 80), false}, {"tie", prior, base, false},
		{"at margin", prior, metrics(122, 172), false}, {"over margin", prior, metrics(122.001, 172.001), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := engine{priorStats: &PriorComparison{}, measured: map[loadout]measurement{searched: {metrics: base}}}
			e.measured[tc.gear] = measurement{metrics: tc.m}
			rows, err := e.challengePrior(tc.gear, []contender{{searched, 98}})
			want := searched
			if tc.wins {
				want = tc.gear
			}
			if err != nil || rows[0].gear != want || e.priorStats.Promoted != tc.wins || !e.priorStats.MeasurementHit {
				t.Fatalf("unexpected challenge: %+v %+v %v", rows, e.priorStats, err)
			}
		})
	}
}

func TestPriorGuardAfterSearchKeepsTie(t *testing.T) {
	// The short searched measurement ties the prior on its prefix. The new
	// candidate improves that prefix, but loses directly on the longer series.
	makeMetrics := func(samples []float64) Metrics {
		sum := 0.0
		for _, s := range samples {
			sum += s
		}
		return Metrics{scenario: "fixture", iterations: samples, DPS: adapter.Estimate{Mean: sum / float64(len(samples))}}
	}
	incumbent := makeMetrics([]float64{100, 100})
	p := []float64{100, 100}
	candidate := []float64{110, 110}
	for range 30 {
		p = append(p, 150)
		candidate = append(candidate, 100)
	}
	prior, next := makeMetrics(p), makeMetrics(candidate)
	if promotes(prior, incumbent) || !promotes(next, incumbent) || !promotes(prior, next) {
		t.Fatal("invalid paired fixture")
	}
	var start, g loadout
	start[0].ID, g[0].ID = 1, 2
	e := engine{prior: &prior, measured: map[loadout]measurement{start: {metrics: incumbent}, g: {metrics: next}}}
	got, err := e.confirmSwap(start, g)
	if err != nil || got != start {
		t.Fatal("refinement lost prior guarantee", err)
	}
	check := promotionCheck{base: incumbent, prior: e.prior}
	check.consider(0, g, next)
	if check.best.score != 0 || e.meetsPrior(next) {
		t.Fatal("alternatives or final guard accepted a prior miss")
	}
}

func TestPriorEligibilityUsesFullPool(t *testing.T) {
	item := &pool.Item{Gear: &adapter.GearItem{Id: 278915}}
	slot := adapter.ItemSlot(2)
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: {item}}}, nil)
	e.selected = pool.Pool{}
	input := priorInput{Gear: []Item{{Slot: slot.String(), ID: item.Gear.Id}}}
	g, err := e.resolvePrior(&input)
	if err != nil || g == nil || g[slot].ItemKey != item.Key() || g[slot].enchant != 0 {
		t.Fatalf("eligible gear outside kept pool: %v, %v", g, err)
	}
}

func TestDirectPublicationBuildSelection(t *testing.T) {
	dir := t.TempDir()
	scenario := config.Scenario{Spec: "mage", Policy: &config.SearchPolicy{}, Builds: []config.TalentBuild{{ID: "fire"}, {ID: "frost"}, {ID: "new"}}}
	priors, err := publicationPriors(dir, scenario)
	if err != nil || len(priors) != 0 {
		t.Fatalf("first publication: %+v %v", priors, err)
	}
	specDir := filepath.Join(dir, "specs", "mage")
	if err := os.MkdirAll(specDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "run.json"), []byte(`{"run_id":"42"}`), 0644); err != nil {
		t.Fatal(err)
	}
	const published = `{"spec":"mage","build":"fire","best":{"gear":[{"id":1}]},"talent_comparison":[{"id":"fire"},{"id":"frost","screened":true,"best":{"gear":[{"id":2,"random_suffix_id":7,"enchant":8}]}}]}`
	if err := os.WriteFile(filepath.Join(specDir, "dps.json"), []byte(published), 0644); err != nil {
		t.Fatal(err)
	}
	priors, err = publicationPriors(dir, scenario)
	if err != nil {
		t.Fatal(err)
	}
	if len(priors) != 2 || priors["new"] != nil || priors["fire"].Gear[0].ID != 1 {
		t.Fatalf("matched build inputs: %+v", priors)
	}
	frost := priors["frost"]
	if frost.Run != "42" || frost.Gear[0].ID != 2 || frost.Gear[0].SuffixID != 7 || frost.Gear[0].Enchant != 8 {
		t.Fatalf("screened frost gear: %+v", frost)
	}
}
