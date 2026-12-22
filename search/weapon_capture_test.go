package search

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/rank"
	pb "google.golang.org/protobuf/proto"
)

type captureCall struct {
	Stage, Kind, Key string
	Hit              bool
}
type captureFixture struct {
	archivedScorer
	session *adapter.SimulationSession
	answers map[string][]byte
	trace   []captureCall
	replay  func()
}

func fixtureJSON(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

// Cache the fixture adapter responses as well as observing the real adapter
// session (stats, mana, optimizer and race weights). Record before returning hits.
func fixtureCall[T any](f *captureFixture, kind string, input any, execute func() T) T {
	key := fmt.Sprintf("%x", sha256.Sum256(fixtureJSON([]any{kind, input})))
	f.replay = func() { fixtureCall(f, kind, input, execute) }
	data, hit := f.answers[key]
	f.trace = append(f.trace, captureCall{f.session.Stage, kind, key, hit})
	if !hit {
		result := execute()
		f.answers[key] = fixtureJSON(result)
		return result
	}
	var result T
	if err := json.Unmarshal(data, &result); err != nil {
		panic(err)
	}
	return result
}

func captureScore(g loadout) float64 {
	m, o := g[adapter.MainHand], g[adapter.OffHand]
	// Main 22384 already caps hit. On 22383 the hit off-hand beats raw power.
	hit := 0
	if m.ID == 22384 {
		hit = 2
	}
	if o.ID == 17067 {
		hit += 2
	}
	power := 0
	if o.ID == 10158 {
		power = 1
	}
	score := 100 + float64(min(2, hit)+power)
	if m.ID == 0 {
		score -= 10
	}
	if m.ID == 647 {
		score = 101
	}
	if m.enchant != 0 {
		score += 0.25
	}
	return score
}

func (f *captureFixture) bulk(r rank.Bulk, gear []*adapter.EquipmentSpec) ([]rank.Result, error) {
	return fixtureCall(f, "bulk-fixture", []any{r, gear}, func() []rank.Result {
		rows, err := f.weaponRanking.bulk(r, gear)
		if err != nil {
			panic(err)
		}
		return rows
	}), nil
}
func (f *captureFixture) weights(id string, s *adapter.Settings, n int32, stats []adapter.GearStats) (adapter.MetricWeights, error) {
	return fixtureCall(f, "weights-fixture", []any{id, s, n, stats}, func() adapter.MetricWeights { return adapter.MetricWeights{} }), nil
}
func (f *captureFixture) loadout(id string, s *adapter.Settings, c config.Ranking) (adapter.DPSMeasurement, error) {
	return fixtureCall(f, "final-fixture", adapter.FinalRequest(id, s, adapter.RankDPS, c.MaxIterations, c.TargetErrorPct, true), func() adapter.DPSMeasurement {
		score := captureScore(fromProto(s.Player.Equipment))
		return adapter.DPSMeasurement{RankMetrics: adapter.RankMetrics{DPS: adapter.Estimate{Mean: score, Samples: 2}}, Iterations: []float64{score, score}}
	}), nil
}
func (f *captureFixture) tankOps() tankOps {
	return tankOps{immune: func(s *adapter.Settings) (bool, error) {
		return fixtureCall(f, "immunity-fixture", s, func() bool { return true }), nil
	}, refine: (*engine).optimizedGear, measure: func(id string, s *adapter.Settings, gear *adapter.EquipmentSpec, metric adapter.RankMetric, n int32, precision float64) (adapter.RankMetrics, error) {
		g := fromProto(gear)
		s = withGear(s, g, professions{s.Player.Profession1, s.Player.Profession2})
		return fixtureCall(f, "tank-fixture", adapter.FinalRequest(id, s, metric, n, precision, false), func() adapter.RankMetrics {
			score := captureScore(g)
			tps, tmi := score, 200-score
			if g[adapter.MainHand].ID == 22383 && g[adapter.OffHand].ID == 10158 {
				tps, tmi = 10, 999
			}
			return adapter.RankMetrics{DPS: adapter.Estimate{Mean: score, Samples: 2}, TPS: adapter.Estimate{Mean: tps, Error95: 0.01, Samples: 2}, TMI: adapter.Estimate{Mean: tmi, Error95: 0.02, Samples: 2}}
		}), nil
	}}
}

func WeaponCaptureFixture(t *testing.T, publish func(*testing.T, *config.Catalog, config.Scenario, string, *Result)) {
	up, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(os.DirFS("../config"), up)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Pruning.StatWeightIterations = 2
	cfg.Pruning.DisableRelevanceFilters = true
	cfg.Ranking.Finalists = 12
	cfg.Ranking.InitialIterations = 2
	cfg.Ranking.MaxIterations = 8
	for _, tc := range []struct{ spec, kind string }{{"hunter", "build"}, {"warlock", "build"}, {"protection_warrior", TankSurvivalTarget}, {"protection_warrior", TankThreatTarget}} {
		t.Run(tc.spec+"-"+tc.kind, func(t *testing.T) {
			s := cfg.Scenarios[slices.IndexFunc(cfg.Scenarios, func(s config.Scenario) bool { return s.Spec == tc.spec })]
			b := s.Builds[0]
			s.Builds = []config.TalentBuild{b}
			s.EligibleRaces = []adapter.Race{s.DefaultRace}

			var start loadout
			start[adapter.MainHand].ID = 647
			b.Settings = withGear(b.Settings, start, professions{})
			s.Builds[0] = b
			shield := fixtureWeapon(t, 10158, "OffHand", "Shield")
			shield.SuffixID, shield.SuffixName = 12734, "of Magic"
			all := indexPool(pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{
				adapter.MainHand: {fixtureWeapon(t, 647, "TwoHand", "Staff"), fixtureWeapon(t, 22383, "MainHand", "Dagger"), fixtureWeapon(t, 22384, "MainHand", "Dagger")},
				adapter.OffHand:  {shield, fixtureWeapon(t, 17067, "OffHand", "Shield")},
			}})
			for _, items := range all.BySlot {
				for _, it := range items {
					it.Sources = []adapter.ItemSource{{Category: adapter.SourceRaid}}
					it.Restrictions = []pool.Restriction{}
				}
			}
			for _, it := range all.BySlot[adapter.MainHand] {
				all.enchants[adapter.MainHand][it.Gear.Id] = []*adapter.Enchant{{EffectId: 1900, Name: "Crusader", ProcKind: 1}}
			}
			floor := ThreatFloor{TPSMin: 90, TPSRule: "melee_110"}
			task := Target{Kind: tc.kind, Spec: s.Spec, Build: b.ID, SurvivalFloor: &floor, simulator: SurvivalSimulator{UpstreamCommit: up.Commit, Fingerprint: "fixture"}}
			if tc.kind == TankThreatTarget {
				parent := task
				parent.Kind = TankSurvivalTarget
				parentRoot := t.TempDir()
				producer := captureFixture{answers: map[string][]byte{}, session: &adapter.SimulationSession{}}
				work := t.TempDir()
				if err := executeTarget(cfg, s, b, parent, work, &all, &producer, s.Policy, nil); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(filepath.Join(work, "output"), filepath.Join(parentRoot, s.Spec+"-"+b.ID+"-"+parent.Kind)); err != nil {
					t.Fatal(err)
				}
				input, err := ComposeThreatInput(s, parentRoot, floor, parent.simulator)
				if err != nil {
					t.Fatal(err)
				}
				task.SurvivalRun = t.TempDir()
				p := filepath.Join(task.SurvivalRun, "specs", s.Spec)
				if err := os.MkdirAll(p, 0755); err != nil {
					t.Fatal(err)
				}
				writeThreatFixture(t, filepath.Join(p, "tank-threat-input.json"), input)
			}
			type outcome struct {
				calls                []captureCall
				ordinary, collection []byte
				artifacts            map[string]string
			}
			run := func(enabled bool, cache string, answers map[string][]byte, interrupt bool, final bool) (out outcome) {
				work := t.TempDir()
				f := captureFixture{answers: answers}
				f.score = captureScore
				session := adapter.SimulationSession{Identity: &adapter.SimIdentity{Fingerprint: "fixture"}, Directory: cache, RunID: "fixture", MaxCall: time.Hour, Stage: "start"}
				f.session = &session
				session.Observe = func(e adapter.CallEvent) {
					f.trace = append(f.trace, captureCall{e.Stage, e.Kind, e.Key, e.Hit})
					if interrupt && len(f.trace) >= 16 {
						panic(segmentBoundary("fixture checkpoint"))
					}
				}
				if interrupt {
					defer func() {
						if _, ok := recover().(segmentBoundary); !ok {
							t.Fatal("fixture did not stop at boundary")
						}
						out.calls = f.trace
					}()
				}
				closeSession, err := session.Install()
				if err != nil {
					t.Fatal(err)
				}
				defer closeSession()
				task.disableWeaponCapture = !enabled
				if err := executeTarget(cfg, s, b, task, work, &all, &f, s.Policy, nil); err != nil {
					t.Fatal(err)
				}
				dir := filepath.Join(work, "output")
				var report BuildSearch
				if err := readTarget(dir, "result.json", &report); err != nil {
					t.Fatal(err)
				}
				capture := report.WeaponPartners
				report.WeaponPartners = nil
				if enabled != (capture != nil) {
					t.Fatalf("capture enabled %v, present %v, winner %v", enabled, capture != nil, report.Best.Gear)
				}
				calls := slices.Clone(f.trace)
				root := t.TempDir()
				id := s.Spec + "-" + b.ID + "-" + tc.kind
				if err := os.Rename(dir, filepath.Join(root, id)); err != nil {
					t.Fatal(err)
				}
				dir = filepath.Join(root, id)
				var assembled *Result
				switch tc.kind {
				case "build":
					writeThreatFixture(t, filepath.Join(dir, "winner.json"), map[string]string{"id": id, "kind": "build"})
					for _, duration := range s.FixedTierSeconds {
						fixed := FixedTier{FightView: *canonicalFight(s), Rows: []FixedRow{{Build: b.ID, Race: report.Race, DPS: report.Best.Metrics.DPS, GearSource: GearSource{Source: "searched", WowsimsLink: report.Best.WowsimsLink}}}}
						fixed.Duration = duration
						target := filepath.Join(root, fmt.Sprintf("%s-fixed-%d", s.Spec, duration))
						if err := os.Mkdir(target, 0755); err != nil {
							t.Fatal(err)
						}
						writeThreatFixture(t, filepath.Join(target, "tier.json"), fixed)
					}
					assembled, err = Compose(s, root)
				case TankSurvivalTarget:
					assembled, _, err = ComposeTankSurvival(s, root, floor, task.simulator)
				case TankThreatTarget:
					input, readErr := readThreatInput(task.SurvivalRun, s.Spec)
					if readErr != nil {
						t.Fatal(readErr)
					}
					assembled, err = composeTankBuilds(s, root, task.Kind, TankConstraints{TMIMax: &input.TMIMax, TMIMarginPct: &input.TMIMarginPct}, task.simulator)
				}
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(fixtureJSON(assembled.WeaponPartners), fixtureJSON(capture)) || len(calls) != len(f.trace) {
					t.Fatal("assembly changed capture or issued calls")
				}
				if tc.kind != "build" {
					adapter.SimulationStage("race comparison")
					err = compareTankRaces(cfg, s, &all, assembled, &f, func(id string, settings *adapter.Settings, n int32, _ pool.Pool) (adapter.MetricWeights, error) {
						return f.weights(id, settings, n, nil)
					})
					if err != nil {
						t.Fatal(err)
					}
				}
				calls = slices.Clone(f.trace)
				if final {
					testMissingWeaponEvidence(t, s, b, report, capture)
					if capture.Objective != "dps" {
						checkTankWeaponComparison(t, s, b, report, capture)
					} else {
						checkDPSWeaponComparison(t, s, b, report, capture)
					}
					publish(t, cfg, s, tc.kind, assembled)
					if len(f.trace) != len(calls) {
						t.Fatal("publish issued requests")
					}
				}
				artifacts := map[string]string{}
				entries, err := os.ReadDir(dir)
				if err != nil {
					t.Fatal(err)
				}
				for _, entry := range entries {
					if entry.Name() != "result.json" {
						data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
						if err != nil {
							t.Fatal(err)
						}
						artifacts[entry.Name()] = string(data)
					}
				}
				if enabled {
					checkWeaponEvidence(t, capture, report.Best)
					partners := map[[2]int32]bool{}
					for _, r := range capture.Records {
						if r.OffHand.ID != 0 {
							partners[[2]int32{r.OffHand.ID, r.OffHand.Suffix}] = true
						}
						if tc.kind != "build" && r.MainHand.ID == 22383 && r.OffHand.ID == 10158 {
							t.Fatal("ineligible pair captured")
						}
					}
					info, err := os.Stat(filepath.Join(dir, "result.json"))
					if err != nil {
						t.Fatal(err)
					}
					t.Logf("setups=%d distinct OH partners=%d collection=%d target=%d bytes", len(capture.Records), len(partners), len(fixtureJSON(capture)), info.Size())
				}
				assembled.WeaponPartners = nil
				// Negative control: replay an already-cached fixture request after the
				// ordinary trace is frozen. The same comparison must reject the extra hit.
				if enabled && final {
					before := slices.Clone(f.trace)
					f.replay()
					if len(f.trace) != len(before)+1 || !f.trace[len(before)].Hit || slices.Equal(before, f.trace) {
						t.Fatal("failed to detect extra warm request")
					}
				}
				return outcome{calls, fixtureJSON([]any{report, assembled}), fixtureJSON(capture), artifacts}
			}
			caches := [2]string{t.TempDir(), t.TempDir()}
			answers := [2]map[string][]byte{{}, {}}
			var cold []byte
			for _, phase := range []string{"cold", "warm", "resume"} {
				if phase == "resume" {
					caches = [2]string{t.TempDir(), t.TempDir()}
					answers = [2]map[string][]byte{{}, {}}
					left := run(false, caches[0], answers[0], true, false)
					right := run(true, caches[1], answers[1], true, false)
					if !slices.Equal(left.calls, right.calls) {
						t.Fatal("checkpoint prefix differs")
					}
					for i := range answers {
						data := fixtureJSON(answers[i])
						answers[i] = nil
						if err := json.Unmarshal(data, &answers[i]); err != nil {
							t.Fatal(err)
						}
					}
				}
				a := run(false, caches[0], answers[0], false, false)
				b := run(true, caches[1], answers[1], false, phase == "resume")
				if !slices.Equal(a.calls, b.calls) || !bytes.Equal(a.ordinary, b.ordinary) || !maps.Equal(a.artifacts, b.artifacts) {
					t.Fatalf("%s ordinary search differs: requests %d/%d, artifacts %v, outputs %v", phase, len(a.calls), len(b.calls), maps.Equal(a.artifacts, b.artifacts), bytes.Equal(a.ordinary, b.ordinary))
				}
				hits := 0
				counts := map[string]int{}
				for _, c := range b.calls {
					counts[c.Stage+"/"+c.Kind]++
					if c.Hit {
						hits++
					}
				}
				t.Logf("%s requests=%d executions=%d hits=%d stages/kinds=%v", phase, len(b.calls), len(b.calls)-hits, hits, counts)
				if phase == "cold" {
					cold = b.collection
				} else if (phase == "warm" && hits != len(b.calls)) || !bytes.Equal(cold, b.collection) {
					t.Fatal("cache replay changed records or re-executed calls")
				}
			}
		})
	}
}
func fromFixtureSet(t *testing.T, s Set) loadout {
	t.Helper()
	g, err := loadoutFromSet(s)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func checkWeaponEvidence(t *testing.T, c *WeaponPartners, best Set) {
	t.Helper()
	ref := fromFixtureSet(t, best)
	scores := map[[2]int32]float64{}
	enchants := map[int32]bool{}
	for id, r := range c.Records {
		var req adapter.RaidSimRequest
		if err := pb.Unmarshal(c.Contexts[r.Context], &req); err != nil {
			t.Fatal(err)
		}
		gear := req.Raid.Parties[0].Players[0].Equipment
		for slot, hand := range map[adapter.ItemSlot]MeasuredHand{adapter.MainHand: r.MainHand, adapter.OffHand: r.OffHand} {
			gear.Items[slot] = &adapter.ItemSpec{Id: hand.ID, RandomSuffix: hand.Suffix, Enchant: hand.Enchant}
			index := c.MainHands
			if slot == adapter.OffHand {
				index = c.OffHands
			}
			if hand.ID != 0 && !slices.Contains(index[fmt.Sprintf("%d/%d", hand.ID, hand.Suffix)], id) {
				t.Fatal("missing reciprocal entry")
			}
		}
		data, err := (pb.MarshalOptions{Deterministic: true}).Marshal(&req)
		if err != nil || id != fmt.Sprintf("%x", sha256.Sum256(data)) {
			t.Fatal("saved request differs")
		}
		g := fromProto(gear)
		if id == c.Reference && g != ref {
			t.Fatal("incorrect reference")
		}
		g[adapter.MainHand], g[adapter.OffHand] = ref[adapter.MainHand], ref[adapter.OffHand]
		if g != ref {
			t.Fatal("obsolete comparison armor")
		}
		scores[[2]int32{r.MainHand.ID, r.OffHand.ID}] = r.Metrics.DPS.Mean
		if r.MainHand.ID == 22384 && r.OffHand.ID == 10158 {
			enchants[r.MainHand.Enchant] = true
		}
	}
	if c.Objective == "dps" && (len(enchants) < 2 || scores[[2]int32{22383, 17067}] <= scores[[2]int32{22383, 10158}] || scores[[2]int32{22384, 10158}] <= scores[[2]int32{22384, 17067}] || c.FinalCounts["two_hand"] == 0) {
		t.Fatalf("missing enchant, staff or hit-cap reversal: %v %v", enchants, scores)
	}
}

func testMissingWeaponEvidence(t *testing.T, s config.Scenario, b config.TalentBuild, report BuildSearch, original *WeaponPartners) {
	t.Helper()
	var changed WeaponPartners
	if err := json.Unmarshal(fixtureJSON(original), &changed); err != nil {
		t.Fatal(err)
	}
	for id, row := range changed.Records {
		if id == changed.Reference {
			continue
		}
		row.Context = "missing"
		changed.Records[id] = row
		verified := changed.verified(s, b, report.Best, original.Objective)
		if verified == nil || len(verified.Records) != len(original.Records)-1 {
			t.Fatal("incomplete context was retained or removed a verified setup")
		}
		break
	}
	delete(changed.Contexts, changed.Records[changed.Reference].Context)
	if changed.verified(s, b, report.Best, original.Objective) != nil {
		t.Fatal("missing overall reference was accepted")
	}
}

func checkDPSWeaponComparison(t *testing.T, s config.Scenario, b config.TalentBuild, report BuildSearch, c *WeaponPartners) {
	t.Helper()
	for id, row := range c.Records {
		if row.Comparison.Delta >= 0 || row.OffHand.ID == 0 {
			continue
		}
		for _, field := range []string{"delta", "error95", "candidate_mean", "reference_mean", "paired_samples"} {
			for _, null := range []bool{false, true} {
				var wire map[string]any
				if err := json.Unmarshal(fixtureJSON(row), &wire); err != nil {
					t.Fatal(err)
				}
				comparison := wire["comparison"].(map[string]any)
				if null {
					comparison[field] = nil
				} else {
					delete(comparison, field)
				}
				var decoded WeaponMeasurement
				if err := json.Unmarshal(fixtureJSON(wire), &decoded); err != nil {
					t.Fatal(err)
				}
				collection := *c
				collection.Contexts = maps.Clone(c.Contexts)
				collection.Records = maps.Clone(c.Records)
				collection.Records[id] = decoded
				verified := collection.verified(s, b, report.Best, c.Objective)
				if verified == nil || len(verified.Records) != len(c.Records)-1 {
					t.Fatalf("incomplete %s (null=%t): expected exactly one omitted row", field, null)
				}
				if _, ok := verified.Records[id]; ok {
					t.Fatalf("retained incomplete %s", field)
				}
				for _, index := range []map[string][]string{verified.MainHands, verified.OffHands} {
					for _, ids := range index {
						if slices.Contains(ids, id) {
							t.Fatalf("indexed incomplete %s", field)
						}
					}
				}
				ref, ok := verified.Records[c.Reference]
				if !ok || ref.Comparison.Delta != 0 || ref.Comparison.Error95 != 0 || ref.Comparison.PairedSamples < 2 {
					t.Fatal("lost measured zero comparison")
				}
			}
		}
		return
	}
	t.Fatal("fixture needs a measured pair below the reference")
}

func checkTankWeaponComparison(t *testing.T, s config.Scenario, b config.TalentBuild, report BuildSearch, c *WeaponPartners) {
	t.Helper()
	objective := "tps"
	estimate := func(m Metrics) adapter.Estimate { return m.TPS }
	if c.Objective == TankSurvivalTarget {
		objective = "tmi"
		estimate = func(m Metrics) adapter.Estimate { return *m.TMI }
	}
	ref := c.Records[c.Reference]
	base := estimate(ref.Metrics)
	if base.Error95 <= 0 || ref.Comparison.Error95 != 0 || ref.Comparison.Delta != 0 {
		t.Fatalf("self-comparison %+v, measurement %+v", ref.Comparison, base)
	}
	for id, row := range c.Records {
		a := estimate(row.Metrics)
		if a.Mean == base.Mean {
			continue
		}
		// Exercise decoding of a genuinely absent comparison on a non-tied row.
		var wire map[string]any
		if err := json.Unmarshal(fixtureJSON(row), &wire); err != nil {
			t.Fatal(err)
		}
		delete(wire, "comparison")
		collection := *c
		collection.Records = maps.Clone(c.Records)
		collection.Contexts = maps.Clone(c.Contexts)
		verify := func() *WeaponPartners {
			var decoded WeaponMeasurement
			if err := json.Unmarshal(fixtureJSON(wire), &decoded); err != nil {
				t.Fatal(err)
			}
			collection.Records[id] = decoded
			return collection.verified(s, b, report.Best, c.Objective)
		}
		verified := verify()
		if verified == nil {
			t.Fatal("lost reference")
		}
		got, ok := verified.Records[id]
		want := WeaponComparison{CandidateMean: a.Mean, ReferenceMean: base.Mean, Delta: 100 * (a.Mean - base.Mean) / base.Mean, Error95: 100 * math.Hypot(a.Error95, base.Error95) / base.Mean}
		if !ok || got.Comparison != want {
			t.Fatalf("restored comparison %+v, want %+v", got.Comparison, want)
		}
		// A missing error is different from a measured zero error.
		delete(wire["metrics"].(map[string]any)[objective].(map[string]any), "Error95")
		verified = verify()
		if verified == nil {
			t.Fatal("incomplete alternative removed reference")
		}
		if _, ok := verified.Records[id]; ok {
			t.Fatal("incomplete tank estimate was indexed")
		}
		return
	}
	t.Fatal("fixture needs a non-tied tank setup")
}

func TestWeaponCaptureFinalHandPools(t *testing.T) {
	main := fixtureWeapon(t, 22383, "MainHand", "Dagger")
	other := fixtureWeapon(t, 22384, "MainHand", "Dagger")
	kept := fixtureWeapon(t, 10158, "OffHand", "Shield")
	kept.SuffixID = 12734
	dropped := *kept
	dropped.SuffixID++
	all := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{adapter.MainHand: {main, other}, adapter.OffHand: {kept, &dropped}}}
	e := fixtureEngine(t, all, nil)
	e.id = "fixture"
	e.cfg.MaxIterations = 2
	e.weaponFinals = map[loadout]weaponFinal{}
	var winner loadout
	for _, mh := range all.BySlot[adapter.MainHand] {
		for _, oh := range all.BySlot[adapter.OffHand] {
			var g loadout
			g[adapter.MainHand] = piece{ItemKey: mh.Key()}
			g[adapter.OffHand] = piece{ItemKey: oh.Key()}
			if mh == other && oh == &dropped {
				winner = g
			}
			e.weaponFinals[g] = weaponFinal{measurement: measurement{metrics: Metrics{scenario: e.id, iterations: []float64{100, 100}}}}
		}
	}
	// Round one measured all four pairs on the winning armor. Round two
	// retains one main hand and one suffix, while the prior remains BiS.
	e.selected = pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{adapter.MainHand: {main}, adapter.OffHand: {kept}}}
	c := e.captureWeapons(winner, "pin", "profile")
	if c == nil || len(c.Records) != 2 || c.FinalCounts["pair"] != 2 {
		t.Fatalf("expected winner and one retained pair, got %+v", c)
	}
	for id, r := range c.Records {
		mh, oh := main.Key(), kept.Key()
		if id == c.Reference {
			mh, oh = other.Key(), dropped.Key()
		}
		if r.MainHand.piece().ItemKey != mh || r.OffHand.piece().ItemKey != oh {
			t.Fatalf("wrong hands for %s: %+v", id, r)
		}
		for _, ids := range [][]string{c.MainHands[fmt.Sprintf("%d/%d", mh.ID, mh.SuffixID)], c.OffHands[fmt.Sprintf("%d/%d", oh.ID, oh.SuffixID)]} {
			if !slices.Equal(ids, []string{id}) {
				t.Fatalf("unexpected partners %v", ids)
			}
		}
	}
}
