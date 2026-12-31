package adapter

import (
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/wowsims/forever/sim/core/proto"
	"google.golang.org/protobuf/encoding/protojson"
	pb "google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/testing/protocmp"
)

func checkRequestUnchanged(t *testing.T, request pb.Message) {
	t.Helper()
	original := pb.Clone(request)
	t.Cleanup(func() {
		if !pb.Equal(request, original) {
			t.Errorf("adapter mutated the caller's %T", request)
		}
	})
}

func TestAdapterContract(t *testing.T) {
	for _, tc := range []struct {
		class, race, spec string
		spell             int
		weight            proto.Stat
	}{
		{"Druid", "NightElf", "balanceDruid", 9912, proto.Stat_StatSpellDamage},       // Wrath
		{"Hunter", "Orc", "hunter", 14287, proto.Stat_StatRangedAttackPower},          // Arcane Shot
		{"Mage", "Gnome", "mage", 10181, proto.Stat_StatSpellDamage},                  // Frostbolt
		{"Paladin", "Human", "retributionPaladin", 20271, proto.Stat_StatAttackPower}, // Judgement
		{"Priest", "Human", "dpsPriest", 10934, proto.Stat_StatSpellDamage},           // Smite
		{"Rogue", "Human", "rogue", 11294, proto.Stat_StatAttackPower},                // Sinister Strike
		{"Shaman", "Troll", "elementalShaman", 15208, proto.Stat_StatSpellDamage},     // Lightning Bolt
		{"Warlock", "Orc", "warlock", 11659, proto.Stat_StatSpellDamage},              // Shadow Bolt
		{"Warrior", "Orc", "dpsWarrior", 11567, proto.Stat_StatAttackPower},           // Heroic Strike
	} {
		t.Run(tc.spec, func(t *testing.T) {
			player := &proto.Player{}
			fixture := fmt.Sprintf(`{
				"class":"Class%s", "race":"Race%s", "%s":{"options":{"classOptions":{}}},
				"rotation":{"type":"TypeAPL","priorityList":[{"action":{"castSpell":{"spellId":{"spellId":%d}}}}]}
			}`, tc.class, tc.race, tc.spec, tc.spell)
			if err := protojson.Unmarshal([]byte(fixture), player); err != nil {
				t.Fatal(err)
			}
			gear := &proto.EquipmentSpec{Items: make([]*proto.ItemSpec, len(proto.ItemSlot_name))}
			for i := range gear.Items {
				gear.Items[i] = &proto.ItemSpec{}
			}
			gear.Items[proto.ItemSlot_ItemSlotWrist].Id = 18497    // Sublime Wristguards
			gear.Items[proto.ItemSlot_ItemSlotMainHand].Id = 12791 // Barman Shanker
			if tc.class == "Paladin" {
				gear.Items[proto.ItemSlot_ItemSlotMainHand].Id = 18376 // Timeworn Mace
			}
			if tc.class == "Hunter" {
				gear.Items[proto.ItemSlot_ItemSlotRanged].Id = 12651 // Blackcrow
				player.DistanceFromTarget = 20
			}
			player.Equipment = gear
			base := &RaidSimRequest{
				Raid:       &proto.Raid{Parties: []*proto.Party{{Players: []*proto.Player{player}}}},
				Encounter:  &proto.Encounter{Duration: 15, Targets: []*proto.Target{{Level: 63}}},
				SimOptions: &proto.SimOptions{Iterations: 16},
			}
			t.Run("raid", func(t *testing.T) {
				repeatRequest := pb.CloneOf(base)
				checkRequestUnchanged(t, base)
				result := RaidSim(tc.spec, base)
				if err := result.GetError(); err != nil {
					t.Fatal(err)
				}
				dps := result.GetRaidMetrics().GetDps().GetAvg()
				if !(dps > 0) {
					t.Fatalf("raid DPS = %v", dps)
				}
				checkRequestUnchanged(t, repeatRequest)
				repeat := RaidSim(tc.spec, repeatRequest)
				if diff := cmp.Diff(result, repeat, protocmp.Transform(), cmpopts.EquateNaNs(),
					protocmp.SortRepeatedFields(&proto.UnitMetrics{}, "actions", "auras", "resources")); diff != "" {
					t.Fatalf("seeded raid result changed (-first +second):\n%s", diff)
				}
			})
			t.Run("weights", func(t *testing.T) {
				request := &StatWeightsRequest{
					Player: player, Encounter: base.Encounter, SimOptions: base.SimOptions,
					StatsToWeigh: []proto.Stat{tc.weight}, EpReferenceStat: tc.weight, HpsReferenceStat: tc.weight,
				}
				checkRequestUnchanged(t, request)
				result := StatWeights(tc.spec, request)
				if err := result.GetError(); err != nil {
					t.Fatal(err)
				}
				for _, metric := range []*proto.StatWeightValues{result.GetDps(), result.GetTps(), result.GetTmi()} {
					stdev := metric.GetWeightsStdev()
					if len(stdev.GetStats()) != len(proto.Stat_name) || len(stdev.GetPseudoStats()) != len(proto.PseudoStat_name) {
						t.Fatal("incomplete stat weight stdev vectors")
					}
				}
				samples := result.GetSampleCounts().GetStats()
				if len(samples) <= int(tc.weight) || samples[tc.weight] <= 0 || result.GetDps().GetWeights() == nil {
					t.Fatalf("missing DPS weight or samples for %s", tc.weight)
				}
			})
			t.Run("bulk", func(t *testing.T) {
				candidate := pb.CloneOf(gear)
				candidate.Items[proto.ItemSlot_ItemSlotWrist].Enchant = 929
				request := &BulkSimRequest{BaseRequest: base,
					Candidates: []*proto.BulkGearCandidate{{Index: 7, Gear: candidate}}}
				if tc.class == "Hunter" {
					seeded := pb.CloneOf(request)
					seeded.BaseRequest.SimOptions = seededOptions(tc.spec, seeded.BaseRequest.SimOptions)
					seeded.BaseRequest.SimOptions.Iterations = 200
					seeded.Candidates[0].Gear.Items[proto.ItemSlot_ItemSlotRanged].Id = 18713 // Rhokdelar changes DPS and paired differences.
					t.Run("two-chunk-Hunter", func(t *testing.T) {
						trial := pb.CloneOf(seeded)
						trial.BaseRequest.SimOptions.IsTest = true
						trial.BaseRequest.SimOptions.Iterations = 2000
						cache := newRankingSamples(simulateRankingBlock)
						var reused, native int64
						for chunk := range 2 {
							if chunk == 1 {
								trial.Candidates[0].Index = 3
								trial.Candidates = append(trial.Candidates, &proto.BulkGearCandidate{Index: 8, Gear: candidate})
							}
							want, w := nativeBulk(trial)
							got, n := cache.run(trial)
							equalRanking(t, want, got)
							native += w
							reused += n
						}
						if reused != 6000 || native != 10000 {
							t.Fatalf("executed %d iterations, native reported %d", reused, native)
						}
					})
					t.Run("full-cache-three-workers", func(t *testing.T) {
						trial := pb.CloneOf(seeded)
						trial.BaseRequest.SimOptions.IsTest = true
						trial.BaseRequest.SimOptions.Iterations = 2000
						cache := newRankingSamples(func(*RaidSimRequest, *EquipmentSpec, int32) (*proto.BulkRankingBlock, *proto.ErrorOutcome) {
							t.Error("full unrelated cache entered the local scheduler")
							return nil, &proto.ErrorOutcome{Message: "unexpected local block"}
						})
						fillUnrelatedBlocks(cache)
						want, _ := nativeBulk(trial)
						session := &SimulationSession{Identity: &SimIdentity{}, Directory: t.TempDir(), RunID: "tail", MaxCall: time.Hour}
						var events []CallEvent
						session.Observe = func(e CallEvent) { events = append(events, e) }
						stop, err := session.Install()
						if err != nil {
							t.Fatal(err)
						}
						defer stop()
						got := cachedBulkSim(tc.spec, trial, cache.run)
						hit := cachedBulkSim(tc.spec, trial, func(*BulkSimRequest) (*BulkSimResult, int64) {
							t.Fatal("cap-full whole-request hit entered runner")
							return nil, 0
						})
						if len(events) != 2 || events[0].Hit || !events[1].Hit || events[1].Iterations != 0 {
							t.Fatalf("call events: %v", events)
						}
						n := events[0].Iterations
						equalRanking(t, want, got)
						equalRanking(t, got, hit)
						if n != 4000 || len(cache.blocks) != maxSampleBlocks {
							t.Fatalf("iterations %d, retained blocks %d", n, len(cache.blocks))
						}
					})
					seeded.Candidates = append(seeded.Candidates, &proto.BulkGearCandidate{Index: 8, Gear: gear})
					cache := newRankingSamples(simulateRankingBlock)
					defer cache.release()
					for pass := range 2 {
						want, _ := nativeBulk(seeded)
						got, executed := cache.run(seeded)
						equalRanking(t, want, got)
						if pass == 1 && executed != 0 {
							t.Fatalf("reordered lanes executed %d iterations", executed)
						}
						slices.Reverse(seeded.Candidates)
					}
				}
				checkRequestUnchanged(t, request)
				result := BulkSim(tc.spec, request)
				if err := result.GetError(); err != nil {
					t.Fatal(err)
				}
				rows := result.GetTopResults()
				if len(rows) != 1 || rows[0].CandidateIndex != 7 || !pb.Equal(rows[0].Gear, candidate) ||
					!(rows[0].GetDpsMetrics().GetAvg() > 0) || !pb.Equal(result.GetBaseline().GetGear(), gear) {
					t.Fatalf("unexpected bulk ranking: %v", result)
				}
			})
			t.Run("reforge", func(t *testing.T) {
				checkReforgeContract(t, base.Raid, gear)
			})
		})
	}
}

func TestTankAdapterContract(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		player   *proto.Player
		spell    int32
		weapon   int32
		shield   int32
	}{
		{
			scenario: "protectionWarrior",
			player: &proto.Player{
				Class: proto.Class_ClassWarrior,
				Race:  proto.Race_RaceOrc,
				Spec: &proto.Player_ProtectionWarrior{ProtectionWarrior: &proto.ProtectionWarrior{
					Options: &proto.ProtectionWarrior_Options{ClassOptions: &proto.WarriorOptions{
						DefaultStance: proto.WarriorStance_WarriorStanceDefensive,
						StartingRage:  20,
					}},
				}},
			},
			spell:  11567, // Heroic Strike
			weapon: 12791, // Barman Shanker
			shield: 12602, // Draconian Deflector
		},
		{
			scenario: "feralBearDruid",
			player: &proto.Player{
				Class: proto.Class_ClassDruid,
				Race:  proto.Race_RaceNightElf,
				Spec: &proto.Player_FeralBearDruid{FeralBearDruid: &proto.FeralBearDruid{
					Options: &proto.FeralBearDruid_Options{
						ClassOptions: &proto.DruidOptions{},
						StartingRage: 20,
					},
				}},
			},
			spell:  9881, // Maul
			weapon: 9449, // Manual Crowd Pummeler
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			gear := &proto.EquipmentSpec{Items: make([]*proto.ItemSpec, len(proto.ItemSlot_name))}
			for i := range gear.Items {
				gear.Items[i] = &proto.ItemSpec{}
			}
			gear.Items[proto.ItemSlot_ItemSlotWrist].Id = 18497 // Sublime Wristguards
			gear.Items[proto.ItemSlot_ItemSlotMainHand].Id = tc.weapon
			gear.Items[proto.ItemSlot_ItemSlotOffHand].Id = tc.shield

			player := tc.player
			player.Equipment = gear
			player.InFrontOfTarget = true
			player.Rotation = &proto.APLRotation{
				Type: proto.APLRotation_TypeAPL,
				PriorityList: []*proto.APLListItem{{Action: &proto.APLAction{
					Action: &proto.APLAction_CastSpell{CastSpell: &proto.APLActionCastSpell{
						SpellId: &proto.ActionID{RawId: &proto.ActionID_SpellId{SpellId: tc.spell}},
					}},
				}}},
			}
			// Track six-second damage bursts and let the boss's swings deplete the tank's health.
			player.HealingModel = &proto.HealingModel{BurstWindow: 6, Presimmed: true}
			base := &RaidSimRequest{
				Raid: &proto.Raid{
					Parties: []*proto.Party{{Players: []*proto.Player{player}}},
					Tanks:   []*proto.UnitReference{{Type: proto.UnitReference_Player, Index: 0}},
				},
				Encounter: &proto.Encounter{Duration: 20, Targets: []*proto.Target{{
					Level: 63, TankIndex: 0, SwingSpeed: 2, MinBaseDamage: 400, DamageSpread: 0.2,
				}}},
				SimOptions: &proto.SimOptions{Iterations: 32},
			}

			t.Run("raid", func(t *testing.T) {
				repeatRequest := pb.CloneOf(base)
				checkRequestUnchanged(t, base)
				result := RaidSim(tc.scenario, base)
				if err := result.GetError(); err != nil {
					t.Fatal(err)
				}
				parties := result.GetRaidMetrics().GetParties()
				if len(parties) != 1 || len(parties[0].GetPlayers()) != 1 {
					t.Fatal("raid result is missing the tank's player metrics")
				}
				tank := parties[0].GetPlayers()[0]
				for _, metric := range []struct {
					name string
					avg  float64
				}{
					{"TPS", tank.GetThreat().GetAvg()},
					{"DTPS", tank.GetDtps().GetAvg()},
					{"TMI", tank.GetTmi().GetAvg()},
				} {
					if !(metric.avg > 0) || math.IsInf(metric.avg, 0) {
						t.Errorf("tank %s = %v, want a finite positive average", metric.name, metric.avg)
					}
				}
				if chance := tank.GetChanceOfDeath(); !(chance > 0 && chance <= 1) {
					t.Errorf("tank chance of death = %v, want a probability in (0, 1]", chance)
				}
				settings := &Settings{Player: player, Encounter: base.Encounter, Tanks: base.Raid.Tanks}
				metrics, err := SimulateLoadout(tc.scenario, settings, gear, RankTMI, base.SimOptions.Iterations, 0)
				if err != nil {
					t.Fatal(err)
				}
				if metrics.TPS.Mean != tank.GetThreat().GetAvg() || metrics.TMI.Mean != tank.GetTmi().GetAvg() ||
					metrics.TPS.Samples != base.SimOptions.Iterations || metrics.TMI.Samples != base.SimOptions.Iterations ||
					metrics.ChanceOfDeath != tank.GetChanceOfDeath() {
					t.Fatalf("loadout metrics do not match the solo tank sim: %+v", metrics)
				}
				checkRequestUnchanged(t, repeatRequest)
				repeat := RaidSim(tc.scenario, repeatRequest)
				if diff := cmp.Diff(result, repeat, protocmp.Transform(), cmpopts.EquateNaNs(),
					protocmp.SortRepeatedFields(&proto.UnitMetrics{}, "actions", "auras", "resources")); diff != "" {
					t.Fatalf("seeded raid result changed (-first +second):\n%s", diff)
				}
			})

			t.Run("survival range vectors", func(t *testing.T) {
				settings := &Settings{Player: player, Encounter: base.Encounter, Tanks: base.Raid.Tanks}
				rounds := SurvivalRounds{Initial: 8}
				for _, n := range []int32{8, 16, 32} {
					if _, err := rounds.Measure(tc.scenario, settings, gear, n); err != nil {
						t.Fatal(err)
					}
					req := finalLoadoutRequest(settings, gear, RankTMI, n, 0, true)
					result := RaidSim(tc.scenario, req)
					if result.Error != nil {
						t.Fatal(result.Error)
					}
					unit := survivalPlayer(result)
					for _, prefix := range rounds.prefixes {
						if !slices.Equal(prefix.tmi, unit.GetTmi().GetAllValues()) || !slices.Equal(prefix.threat, unit.GetThreat().GetAllValues()) {
							t.Fatalf("%d samples differ from uninterrupted run", n)
						}
					}
				}
			})

			if tc.scenario == "protectionWarrior" {
				t.Run("TMI precision", func(t *testing.T) {
					// At this target the seeded fixture reaches TMI precision before DPS precision.
					const capIterations, targetErrorPct = 2000, 1.0
					settings := &Settings{Player: player, Encounter: base.Encounter, Tanks: base.Raid.Tanks}
					request := SoloRaidRequest(settings, capIterations)
					request.SimOptions.Precision = &proto.SimPrecision{Metric: RankTMI, TargetErrorPct: targetErrorPct}
					tmiRun := RaidSim(tc.scenario, request)
					if err := tmiRun.GetError(); err != nil {
						t.Fatal(err)
					}
					request.SimOptions.Precision.Metric = RankDPS
					dpsRun := RaidSim(tc.scenario, request)
					if err := dpsRun.GetError(); err != nil {
						t.Fatal(err)
					}
					if tmiRun.GetIterationsDone() == dpsRun.GetIterationsDone() {
						t.Fatalf("precision fixture did not distinguish TMI and DPS: both stopped at %d iterations (TMI error %.3f%%, DPS error %.3f%%)",
							tmiRun.GetIterationsDone(), tmiRun.GetErrorPct(), dpsRun.GetErrorPct())
					}
					metrics, err := SimulateLoadout(tc.scenario, settings, gear, RankTMI, capIterations, targetErrorPct)
					if err != nil {
						t.Fatal(err)
					}
					if got, want := metrics.TMI.Samples, tmiRun.GetIterationsDone(); got != want {
						t.Fatalf("TMI loadout used %d iterations, want %d from TMI precision (DPS precision used %d)", got, want, dpsRun.GetIterationsDone())
					}
				})
			}

			if tc.scenario == "protectionWarrior" {
				t.Run("cached dodge weights", func(t *testing.T) {
					settings := &Settings{Player: player, Encounter: base.Encounter, Tanks: base.Raid.Tanks}
					raid := SoloRaidRequest(settings, 32)
					req := &StatWeightsRequest{Player: player, Raid: raid.Raid, Tanks: raid.Raid.Tanks, Encounter: raid.Encounter, SimOptions: seededOptions(tc.scenario, raid.SimOptions)}
					dodge := proto.PseudoStat_PseudoStatDodgePercent
					rating := proto.Stat_StatDodgeRating
					gear := []GearStats{{PseudoStats: make([]float64, len(proto.PseudoStat_name))}}
					gear[0].PseudoStats[dodge] = 1
					if _, err := selectGearStats(req, gear); err != nil {
						t.Fatal(err)
					}
					metric := func(value float64) *proto.StatWeightValues {
						vector := func(v float64) *proto.UnitStats {
							u := &proto.UnitStats{Stats: make([]float64, len(proto.Stat_name)), PseudoStats: make([]float64, len(proto.PseudoStat_name))}
							u.Stats[rating] = v
							return u
						}
						return &proto.StatWeightValues{Weights: vector(value), WeightsStdev: vector(value / 4)}
					}
					answer := &StatWeightsResult{Dps: metric(4), Tps: metric(8), Tmi: metric(12)}
					var hits []bool
					session := SimulationSession{Identity: &SimIdentity{}, Directory: t.TempDir(), RunID: "replay", MaxCall: time.Minute, Observe: func(e CallEvent) {
						if e.Kind == "weights" {
							hits = append(hits, e.Hit)
						}
					}}
					restore, err := session.Install()
					if err != nil {
						t.Fatal(err)
					}
					defer restore()
					_, err = cachedCall("weights", req, &StatWeightsResult{}, 0, func(*StatWeightsRequest) *StatWeightsResult { return answer }, func(*StatWeightsResult) int64 { return 32 })
					if err != nil {
						t.Fatal(err)
					}
					got, err := MeasureGearWeights(tc.scenario, settings, 32, gear)
					if err != nil {
						t.Fatal(err)
					}
					factor, err := measureDodgeConversion(raid)
					if err != nil {
						t.Fatal(err)
					}
					if !slices.Equal(hits, []bool{false, true}) || !slices.Equal(got.StatsToWeigh, req.StatsToWeigh) || !slices.Equal(got.PseudoStatsToWeigh, req.PseudoStatsToWeigh) {
						t.Fatal("expected exactly one cached weights read", hits)
					}
					if slices.Contains(req.PseudoStatsToWeigh, dodge) || !slices.Contains(got.WeightedPseudoStats(), dodge) {
						t.Fatal("converted flat dodge must be available for publication")
					}
					for i, stdev := range []GearWeights{got.DPSStdev, got.TPSStdev, got.TMIStdev} {
						want := float64(i + 1)
						if stdev.Stats[rating] != want || stdev.PseudoStats[dodge] != want/factor {
							t.Fatalf("metric %d: rating %g, dodge %g", i, stdev.Stats[rating], stdev.PseudoStats[dodge])
						}
					}
				})
			}

			t.Run("weights", func(t *testing.T) {
				const attackPower, armor = proto.Stat_StatAttackPower, proto.Stat_StatArmor
				request := &StatWeightsRequest{
					Player: player, Encounter: base.Encounter, SimOptions: base.SimOptions,
					Tanks: base.Raid.Tanks, StatsToWeigh: []proto.Stat{attackPower, armor},
					EpReferenceStat: attackPower, HpsReferenceStat: attackPower,
				}
				checkRequestUnchanged(t, request)
				result := StatWeights(tc.scenario, request)
				if err := result.GetError(); err != nil {
					t.Fatal(err)
				}
				for _, metric := range []*proto.StatWeightValues{result.GetDps(), result.GetTps(), result.GetTmi()} {
					stdev := metric.GetWeightsStdev()
					if len(stdev.GetStats()) != len(proto.Stat_name) || len(stdev.GetPseudoStats()) != len(proto.PseudoStat_name) {
						t.Fatal("incomplete stat weight stdev vectors")
					}
				}
				samples := result.GetSampleCounts().GetStats()
				// Pruning uses weights as changes in the raw metric per stat point.
				// More attack power raises TPS; more armor lowers DTPS and TMI.
				for _, metric := range []struct {
					name     string
					stat     proto.Stat
					weights  []float64
					wantSign float64
				}{
					{"TPS", attackPower, result.GetTps().GetWeights().GetStats(), 1},
					{"DTPS", armor, result.GetDtps().GetWeights().GetStats(), -1},
					{"TMI", armor, result.GetTmi().GetWeights().GetStats(), -1},
				} {
					if len(samples) <= int(metric.stat) || samples[metric.stat] <= 0 || len(metric.weights) <= int(metric.stat) {
						t.Errorf("missing %s weight or samples for %s", metric.name, metric.stat)
						continue
					}
					if weight := metric.weights[metric.stat]; !(weight*metric.wantSign > 0) || math.IsInf(weight, 0) {
						t.Errorf("%s weight for %s = %v, want a finite weight with sign %+.0f", metric.name, metric.stat, weight, metric.wantSign)
					}
				}
			})

			t.Run("bulk", func(t *testing.T) {
				fields := (&proto.BulkGearResult{}).ProtoReflect().Descriptor().Fields()
				names := make([]string, fields.Len())
				for i := range names {
					names[i] = string(fields.Get(i).Name())
				}
				slices.Sort(names)
				want := []string{"candidate_index", "dps_metrics", "gear", "other_metrics", "paired_diff_to_baseline", "paired_error_to_baseline", "tie_group"}
				if diff := cmp.Diff(want, names); diff != "" {
					t.Fatalf("upstream BulkGearResult fields changed (-want +got); revisit #21 and #11:\n%s", diff)
				}

				candidate := pb.CloneOf(gear)
				candidate.Items[proto.ItemSlot_ItemSlotWrist].Enchant = 929 // +7 stamina
				request := &BulkSimRequest{BaseRequest: base,
					Candidates: []*proto.BulkGearCandidate{{Index: 7, Gear: candidate}}}
				checkRequestUnchanged(t, request)
				result := BulkSim(tc.scenario, request)
				if err := result.GetError(); err != nil {
					t.Fatal(err)
				}
				rows := result.GetTopResults()
				if len(rows) != 1 || rows[0].GetCandidateIndex() != 7 || !(rows[0].GetDpsMetrics().GetAvg() > 0) {
					t.Fatalf("expected a DPS row for tank candidate 7: %v", rows)
				}
			})

			t.Run("reforge", func(t *testing.T) {
				checkReforgeContract(t, base.Raid, gear)
			})
		})
	}
}

func checkReforgeContract(t *testing.T, raid *proto.Raid, gear *proto.EquipmentSpec) {
	t.Helper()
	ep := &proto.UnitStats{Stats: make([]float64, len(proto.Stat_name))}
	ep.Stats[proto.Stat_StatStamina] = 1
	request := &ReforgeRequest{
		Raid: raid, PreCapEpWeights: ep,
		EnchantOptions: []*proto.BulkEnchantSlotOptions{
			{Slot: proto.ItemSlot_ItemSlotWrist, EffectIds: []int32{66, 929}}, // +3 and +7 stamina
		},
	}
	checkRequestUnchanged(t, request)
	result := OptimizeReforge(request)
	if err := result.GetError(); err != nil {
		t.Fatal(err)
	}
	expected := pb.CloneOf(gear)
	expected.Items[proto.ItemSlot_ItemSlotWrist].Enchant = 929
	if !pb.Equal(result.GetOptimizedGear(), expected) || result.GetPassesDone() == 0 {
		t.Fatalf("expected the +7 stamina enchant: %v", result)
	}
}

func TestLoadItemDatabase(t *testing.T) {
	db := LoadItemDatabase()
	if len(db.GetItems()) == 0 || len(db.GetEnchants()) == 0 {
		t.Fatal("upstream item or enchant database is empty")
	}
}

func TestScenarioSeed(t *testing.T) {
	a := seededOptions("mage/frost", nil).RandomSeed
	if a == 0 || a != seededOptions("mage/frost", nil).RandomSeed || a == seededOptions("mage/fire", nil).RandomSeed {
		t.Fatal("expected a stable nonzero seed specific to each scenario")
	}
}
