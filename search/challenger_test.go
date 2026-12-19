package search

import (
	"math"
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/rank"
)

type savedChallenger struct {
	weaponRanking
	groupScore       *savedGroupScore
	answers          map[loadout]adapter.DPSMeasurement
	shortOffHandWith piece
	// Number of bulk requests already issued when each precise answer was read.
	reads map[loadout]int
}

// A bulk screen can rank the same enchants differently in different groups.
type savedGroupScore struct {
	batch []loadout
	row   contender
}

func (*savedChallenger) weights(string, *adapter.Settings, int32, []adapter.GearStats) (adapter.MetricWeights, error) {
	return adapter.MetricWeights{}, nil
}

func (s *savedChallenger) bulk(r rank.Bulk, gear []*adapter.EquipmentSpec) ([]rank.Result, error) {
	if group := s.groupScore; group != nil && slices.EqualFunc(gear, group.batch, func(spec *adapter.EquipmentSpec, g loadout) bool {
		return fromProto(spec) == g
	}) {
		ordinary := s.score
		s.score = func(g loadout) float64 {
			if g == group.row.gear {
				return group.row.score
			}
			return ordinary(g)
		}
		defer func() { s.score = ordinary }()
	}
	rows, err := s.weaponRanking.bulk(r, gear)
	if s.shortOffHandWith.ID != 0 && len(rows) > 1 {
		batch := s.batches[len(s.batches)-1]
		if !slices.ContainsFunc(batch, func(g loadout) bool { return g[adapter.MainHand] != s.shortOffHandWith }) {
			return rows[:1], err
		}
	}
	return rows, err
}

func savedDPS(mean, halfWidth float64) adapter.DPSMeasurement {
	// Two equally spaced samples against a constant 1,000-DPS incumbent.
	residual := halfWidth * 10 / 1.96
	return adapter.DPSMeasurement{Iterations: []float64{mean - residual, mean + residual},
		RankMetrics: adapter.RankMetrics{DPS: adapter.Estimate{Mean: mean, Samples: 2, Error95: 1.96 * residual}}}
}

func (s *savedChallenger) loadout(_ string, settings *adapter.Settings, _ config.Ranking) (adapter.DPSMeasurement, error) {
	g := fromProto(settings.Player.Equipment)
	s.reads[g] = len(s.batches)
	if answer, ok := s.answers[g]; ok {
		return answer, nil
	}
	return savedDPS(880, 0), nil
}

type challengerFixture struct {
	refineRounds                                             int
	groupScore                                               *savedGroupScore
	shortOffHandWith                                         piece
	all                                                      catalog
	scenario                                                 config.Scenario
	build                                                    config.TalentBuild
	winner, staffTie, opening, first, later, retainedEnchant loadout
}

func newChallengerFixture(t *testing.T) challengerFixture {
	t.Helper()
	const mh, oh = adapter.MainHand, adapter.OffHand
	staff := fixtureWeapon(t, 647, "TwoHand", "Staff")
	staffTie := fixtureWeapon(t, 943, "TwoHand", "Staff")
	main := fixtureWeapon(t, 871, "MainHand", "Dagger")
	source := fixtureWeapon(t, 3187, "MainHand", "Dagger")
	source.SuffixID = 12718
	source.Sources = []adapter.ItemSource{{Category: "quest"}}
	off := fixtureWeapon(t, 1608, "OneHand", "Mace")
	swap := fixtureWeapon(t, 8196, "OneHand", "Sword")
	swap.SuffixID = 12719
	items := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{mh: {staff, main, staffTie, source}, oh: {off, swap}}}
	e := fixtureEngine(t, items, nil)
	for _, item := range []*pool.Item{main, source} {
		e.all.enchants[mh][item.Key().ID] = []*adapter.Enchant{{EffectId: 1900, ProcKind: 1}}
	}
	e.all.enchants[oh][swap.Key().ID] = []*adapter.Enchant{{EffectId: 1900, ProcKind: 1}}
	defaultRace, _ := adapter.ParseRace("Troll")
	f := challengerFixture{refineRounds: 2, all: *e.all, build: config.TalentBuild{ID: "fixture", Settings: e.base},
		scenario: config.Scenario{Spec: "dps_warrior", Role: config.DPS, DefaultRace: defaultRace,
			Alternatives: config.Alternatives{Top: 1, PerSource: 1, ScreenMargin: 1}}}
	f.winner[mh], f.staffTie[mh] = piece{ItemKey: staff.Key()}, piece{ItemKey: staffTie.Key()}
	f.opening[mh], f.opening[oh] = piece{ItemKey: main.Key()}, piece{ItemKey: off.Key()}
	f.retainedEnchant = f.opening
	f.retainedEnchant[mh].enchant = 1900
	f.first = f.opening
	f.first[mh] = piece{source.Key(), 1900}
	f.later = f.first
	f.later[oh] = piece{swap.Key(), 1900}
	return f
}

func (f challengerFixture) run(t *testing.T, width float64, answers map[loadout]adapter.DPSMeasurement) (*buildRun, *savedChallenger) {
	t.Helper()
	f.scenario.Policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: width, WeaponsPerHand: 1, RefineRounds: f.refineRounds},
		Local: config.LocalSearch{Seeds: 1, Rounds: 1, SetCombos: 1}}
	// The staff and opening pair fill the overall and both faction cutoffs.
	// Only the quest screen selects the proc on the second main hand.
	sim := &savedChallenger{groupScore: f.groupScore, shortOffHandWith: f.shortOffHandWith, answers: answers, reads: map[loadout]int{}, weaponRanking: weaponRanking{score: func(g loadout) float64 {
		switch g {
		case f.winner:
			return 1000
		case f.staffTie:
			return 985
		case f.opening:
			return 955
		case f.first:
			return 930
		case f.later:
			return 999
		default:
			return 890
		}
	}}}
	pc := config.Pruning{DisableRelevanceFilters: true, ItemsPerSlot: 10, ItemsPerRingOrTrinketSlot: 10, SuffixesPerItem: 2,
		StatWeightIterations: 2, WeaponsPerGroup: 10, EffectItemsPerSlot: 1, EffectItemsPerRingOrTrinketSlot: 1, EffectConfirmIterations: 2, EffectScreenErrorPct: 1}
	rc := config.Ranking{InitialIterations: 2, MaxIterations: 4, TargetErrorPct: .2, Finalists: 1}
	run, err := rerunRace(f.scenario, f.build, f.build.Settings.Player.Race, f.winner, &f.all, pc, rc, sim)
	if err != nil {
		t.Fatal(err)
	}
	return run, sim
}

// The first off-hand rerun ranks both off-hand items with the expected main hand.
// Return the index of its first request, so STOP can be checked against the
// ordinary search's entire pre-rerun request history.
func (f challengerFixture) firstRerun(sim *savedChallenger) int {
	beforeSwap := f.later
	beforeSwap[adapter.OffHand] = f.opening[adapter.OffHand]
	return slices.IndexFunc(sim.batches, func(batch []loadout) bool {
		return slices.Contains(batch, beforeSwap) && slices.Contains(batch, f.later) &&
			!slices.ContainsFunc(batch, func(g loadout) bool { return g[adapter.MainHand] != beforeSwap[adapter.MainHand] })
	})
}

func TestChallengerPartnerReruns(t *testing.T) {
	for _, tc := range []struct {
		name                             string
		opening, first, halfWidth, later float64
		stop, missing                    bool
		shortCutoff                      bool
	}{
		{"source enchant leads to tie", 960, 967.5, .2, 999, false, false, false},
		{"decisive stop", 920, 925, .2, 940, true, false, false},
		{"equal cutoff", 916.25, 937.5, 0, 950, false, false, false},
		{"missing retained enchant samples", 920, 925, .2, 940, false, true, false},
		{"unresolved off-hand cutoff", 920, 925, .2, 940, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newChallengerFixture(t)
			if tc.shortCutoff {
				f.shortOffHandWith = f.opening[adapter.MainHand]
			}
			answers := map[loadout]adapter.DPSMeasurement{
				f.winner: savedDPS(1000, 0), f.staffTie: savedDPS(999.5, .2), f.opening: savedDPS(tc.opening, 0),
				f.first: savedDPS(tc.first, tc.halfWidth), f.later: savedDPS(tc.later, .2),
				f.retainedEnchant: savedDPS(880, 0),
			}
			if tc.missing {
				a := answers[f.retainedEnchant]
				a.Iterations = nil
				answers[f.retainedEnchant] = a
				d := difference(Metrics{DPS: a.DPS}, Metrics{DPS: answers[f.winner].DPS})
				if d.DPSPct+d.ErrorPct >= -3 {
					t.Fatal("independent estimate should look decisive")
				}
			}
			// The adjacent width disables Policy B with an identical floating-point
			// group cutoff, leaving the ordinary search as the control.
			ordinaryWidth := math.Nextafter(1, 2)
			if 1000*(1-ordinaryWidth/100) != 990 {
				t.Fatal("ordinary cutoff differs")
			}
			ordinary, control := f.run(t, ordinaryWidth, answers)
			policy, actual := f.run(t, 1, answers)
			first := f.firstRerun(control)
			if first < 0 || control.reads[f.later] <= first {
				t.Fatalf("ordinary search missed off-hand rerun or its precise answer: first %d, reads %v", first, control.reads)
			}
			if !slices.EqualFunc(control.batches[:first], actual.batches[:min(first, len(actual.batches))], slices.Equal[[]loadout]) {
				t.Fatal("Policy B changed a screen before the ordinary rerun")
			}
			s := policy.challenger.decision
			if ordinary.challenger.decision != nil || s == nil || s.complete == (tc.missing || tc.shortCutoff) || s.stop() != tc.stop {
				t.Fatalf("wrong partner decision: ordinary %+v, Policy B %+v", ordinary.challenger.decision, s)
			}
			if tc.stop {
				if len(actual.batches) != first || f.firstRerun(actual) >= 0 {
					t.Fatalf("STOP issued a partner rerun: %d bulk calls, want exactly %d", len(actual.batches), first)
				}
				if _, measured := actual.reads[f.later]; measured {
					t.Fatal("STOP measured the later swap")
				}
			} else if f.firstRerun(actual) != first || actual.reads[f.later] <= first {
				t.Fatal("CONTINUE missed the off-hand partner rerun")
			}
			if tc.later == 999 {
				for g, wantChange := range map[loadout]float64{f.first: -3.25, f.later: -.10} {
					d := difference(policy.measured[g].metrics, policy.measured[f.winner].metrics)
					if math.Abs(d.DPSPct-wantChange) > 1e-9 || math.Abs(d.ErrorPct-.20) > 1e-9 {
						t.Fatalf("paired change %g +/- %g, want %g +/- .20", d.DPSPct, d.ErrorPct, wantChange)
					}
				}
				if math.Abs(s.upper+3.05) > 1e-9 || s.buffer != 3.5 {
					t.Fatalf("upper %g, buffer %g", s.upper, s.buffer)
				}
				without := newChallengerFixture(t)
				without.all.items[adapter.MainHand][f.first[adapter.MainHand].ItemKey].Sources = nil
				noSource, sim := without.run(t, 1, answers)
				if _, read := sim.reads[f.first]; read || noSource.challenger.decision != nil || f.firstRerun(sim) >= 0 {
					t.Fatal("removing the source group should leave the opening pair with no rerun due")
				}
			}
			if tc.name == "equal cutoff" && (s.upper != -6.25 || s.upper != -s.buffer) {
				t.Fatalf("fixture missed equality: %+v", s)
			}
			for _, run := range []*buildRun{ordinary, policy} {
				want := map[loadout]float64{f.staffTie: 999.5}
				if tc.later == 999 {
					want[f.later] = 999
				}
				checkChallengerTies(t, run, f.winner, want)
			}
		})
	}
}

func distinctGroupEnchants(t *testing.T) (challengerFixture, loadout) {
	t.Helper()
	f := newChallengerFixture(t)
	const mh = adapter.MainHand
	bare := f.first
	bare[mh].enchant = 0
	vendor := adapter.ItemSource{Category: adapter.SourceVendor}
	item := f.all.items[mh][bare[mh].ItemKey]
	item.Sources = append(item.Sources, vendor)
	f.all.items[mh][f.staffTie[mh].ItemKey].Sources = []adapter.ItemSource{vendor}
	// The quest group advances the proc at 930 bulk DPS. The vendor group
	// advances the same item and suffix bare at a higher bulk score.
	f.groupScore = &savedGroupScore{[]loadout{f.staffTie, bare, f.first}, contender{bare, 950}}
	f.later[mh] = bare[mh]
	return f, bare
}

func TestChallengerConfirmsDistinctGroupEnchants(t *testing.T) {
	f, bare := distinctGroupEnchants(t)
	run, sim := f.run(t, 1, map[loadout]adapter.DPSMeasurement{
		f.winner: savedDPS(1000, 0), f.opening: savedDPS(920, 0),
		bare: savedDPS(925, .2), f.first: savedDPS(999, .2),
	})
	rerun := f.firstRerun(sim)
	for _, g := range []loadout{bare, f.first} {
		if n, ok := sim.reads[g]; !ok || n > rerun {
			t.Errorf("advancing enchant %d: precise read %d (present %t), first rerun %d", g[adapter.MainHand].enchant, n, ok, rerun)
		}
	}
	s := run.challenger.decision
	if s == nil || !s.complete || s.stop() || math.Abs(s.upper-.1) > 1e-9 || math.Abs(s.buffer-17.8) > 1e-9 {
		t.Errorf("quest tie should force CONTINUE, got %+v", s)
	}
	checkChallengerTies(t, run, f.winner, map[loadout]float64{f.first: 999})
}

func TestChallengerPromotesSignificantGroupEnchant(t *testing.T) {
	f, vendor := distinctGroupEnchants(t)
	for _, tc := range []struct {
		name     string
		win, tie loadout
	}{
		{"ordinary vendor winner", vendor, f.first},
		{"additional quest winner", f.first, vendor},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answers := map[loadout]adapter.DPSMeasurement{
				f.winner: savedDPS(1000, 0), f.opening: savedDPS(960, 0),
				tc.win: savedDPS(1000.7, .02), tc.tie: savedDPS(1001, .2),
			}
			if tc.win == vendor {
				ordinary, _ := f.run(t, math.Nextafter(1, 2), answers)
				if ordinary.best != vendor {
					t.Fatal("ordinary search did not promote the vendor variant")
				}
			}
			run, _ := f.run(t, 1, answers)
			s := run.challenger.decision
			if s == nil || !s.complete || s.stop() || !run.beats(tc.win, f.winner) ||
				!difference(run.measured[tc.tie].metrics, run.measured[f.winner].metrics).Tie {
				t.Fatal("expected CONTINUE with one significant winner and a higher-mean tie")
			}
			report := run.report.challenger()
			winner, err := loadoutFromSet(report.Best)
			if err != nil || winner != tc.win || report.Best.Metrics.DPS.Mean != 1000.7 {
				t.Fatalf("expected the significant 1000.7-DPS variant, got %g DPS (%v)", report.Best.Metrics.DPS.Mean, err)
			}
		})
	}
}

func TestChallengerRefineLimitFailsLocalOptimum(t *testing.T) {
	f, vendor := distinctGroupEnchants(t)
	f.refineRounds = 1
	answers := map[loadout]adapter.DPSMeasurement{
		f.winner: savedDPS(1000, 0), f.opening: savedDPS(960, 0),
		vendor: savedDPS(1001, .2), f.first: savedDPS(1000.7, .02),
	}
	run, _ := f.run(t, 1, answers)
	report := run.report.challenger()
	winner, err := loadoutFromSet(report.Best)
	if err != nil || winner != f.winner || !run.beats(f.first, winner) {
		t.Fatalf("expected the capped incumbent and a measured quest improvement, got %v, %v", winner, err)
	}
	var failures []Check
	for _, check := range report.checks {
		if check.Name == "local optimum" && !check.Passed {
			failures = append(failures, check)
		}
	}
	if len(failures) != 1 {
		t.Fatalf("want one failed local-optimum check for the quest enchant, got %+v", report.checks)
	}
	n := failures[0].Numbers
	if n["winner_dps"] != 1000 || n["alternative_dps"] != 1000.7 ||
		math.Abs(n["change_pct"]-.07) > 1e-9 || math.Abs(n["margin_pct"]-.02) > 1e-9 {
		t.Errorf("wrong round-limit evidence: %+v", failures[0])
	}
}

func TestChallengerContinueKeepsOrdinaryPartner(t *testing.T) {
	f, vendor := distinctGroupEnchants(t)
	answers := map[loadout]adapter.DPSMeasurement{
		f.winner: savedDPS(1000, 0), f.opening: savedDPS(960, 0),
		vendor: savedDPS(966, .2), f.first: savedDPS(967.5, .2), f.later: savedDPS(999, .2),
	}
	ordinary, control := f.run(t, math.Nextafter(1, 2), answers)
	policy, actual := f.run(t, 1, answers)
	s := policy.challenger.decision
	if s == nil || !s.complete || s.stop() || math.Abs(s.upper+3.05) > 1e-9 || s.buffer != 3.5 {
		t.Fatalf("expected CONTINUE using the quest variant's upper endpoint and buffer, got %+v", s)
	}
	for _, sim := range []*savedChallenger{control, actual} {
		if i := f.firstRerun(sim); i < 0 || sim.reads[f.later] <= i {
			t.Errorf("missing off-hand rerun with the vendor partner or its precise 999-DPS answer (rerun %d)", i)
		}
	}
	if !slices.EqualFunc(control.batches, actual.batches, slices.Equal[[]loadout]) {
		t.Error("CONTINUE changed the ordinary bulk request trace")
	}
	for _, run := range []*buildRun{ordinary, policy} {
		checkChallengerTies(t, run, f.winner, map[loadout]float64{f.later: 999})
	}
}

func TestChallengerStopKeepsRefinementEnchantTie(t *testing.T) {
	f := newChallengerFixture(t)
	const mh = adapter.MainHand
	alternate := f.winner
	alternate[mh].enchant = 1900
	f.all.enchants[mh][alternate[mh].ID] = []*adapter.Enchant{{EffectId: 1900, ProcKind: 1}}
	f.groupScore = &savedGroupScore{[]loadout{f.winner, alternate}, contender{alternate, 1005}}
	run, sim := f.run(t, 1, map[loadout]adapter.DPSMeasurement{
		f.winner: savedDPS(1000, 0), alternate: savedDPS(999.5, .2),
		f.opening: savedDPS(920, 0), f.first: savedDPS(925, .2),
	})
	if n := sim.reads[alternate]; n == 0 || !slices.Equal(sim.batches[n-1], f.groupScore.batch) {
		t.Fatal("refinement did not precisely confirm the alternate enchant")
	}
	if s := run.challenger.decision; s == nil || !s.stop() || f.firstRerun(sim) >= 0 {
		t.Fatalf("expected a decisive STOP after the enchant check, got %+v", s)
	}
	checkChallengerTies(t, run, f.winner, map[loadout]float64{alternate: 999.5})
}

func checkChallengerTies(t *testing.T, run *buildRun, incumbent loadout, want map[loadout]float64) {
	t.Helper()
	report := run.report.challenger()
	winner, err := loadoutFromSet(report.Best)
	if err != nil || winner != incumbent || report.Best.Metrics.DPS.Mean != 1000 {
		t.Fatalf("incumbent changed: %+v, %v", report.Best, err)
	}
	for _, tie := range report.Ties {
		g, err := loadoutFromSet(tie)
		if expected, ok := want[g]; err != nil || !ok || expected != tie.Metrics.DPS.Mean {
			t.Fatalf("unexpected tied loadout %v at %g DPS, %v", g, tie.Metrics.DPS.Mean, err)
		}
		delete(want, g)
	}
	if len(want) != 0 {
		t.Fatalf("missing exact tied loadouts (item, suffix, enchant): %v", want)
	}
}

func TestPartnerScreenCommonPrefix(t *testing.T) {
	f := newChallengerFixture(t)
	e := engine{id: "fixture", measured: map[loadout]measurement{}}
	record := func(g loadout, id string, mean float64, samples ...float64) {
		e.measured[g] = measurement{metrics: Metrics{scenario: id, DPS: adapter.Estimate{Mean: mean}, iterations: samples}}
	}
	// The third incumbent sample contributes to the buffer denominator only.
	// The selected pair has a lower whole-run mean than the opening pair.
	record(f.winner, e.id, 1100, 1000, 1000, 1300)
	record(f.opening, e.id, 950, 950, 950)
	record(f.first, e.id, 925, 925, 925)
	rows := []contender{{gear: f.first}}
	s := e.partnerScreen(f.winner, f.opening, rows)
	if !s.stop() || math.Abs(s.upper+7.5) > 1e-10 || math.Abs(s.buffer-(2+200.0*(925-950)/1100)) > 1e-10 {
		t.Fatalf("common prefix and signed whole-run gain: %+v", s)
	}
	record(f.winner, e.id, 980, 980, 980)
	record(f.first, e.id, 784, 779, 789)
	if !e.partnerScreen(f.winner, f.opening, rows).stop() {
		t.Error("a paired half-width of exactly one point should qualify")
	}
	for _, tc := range []struct {
		name, id string
		samples  []float64
	}{
		{"one sample", e.id, []float64{925}},
		{"different seed", "another scenario", []float64{925, 925}},
		{"wide paired interval", e.id, []float64{915, 935}},
	} {
		record(f.first, tc.id, 925, tc.samples...)
		if e.partnerScreen(f.winner, f.opening, rows).stop() {
			t.Errorf("%s authorized STOP", tc.name)
		}
	}
	delete(e.measured, f.first)
	if e.partnerScreen(f.winner, f.opening, rows).stop() {
		t.Error("missing advancing pair authorized STOP")
	}
}
