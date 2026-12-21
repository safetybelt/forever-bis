package results

import (
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/search"
	"google.golang.org/protobuf/encoding/protojson"
	pb "google.golang.org/protobuf/proto"
)

func TestTankSurvivalFloor(t *testing.T) {
	for _, tc := range []struct {
		build string
		rule  config.AggroRule
		floor float64
	}{{"survival-weave", "melee_110", 130}, {"marksman", "ranged_130", 110}} {
		t.Run(tc.build, func(t *testing.T) {
			base := new(adapter.Settings)
			if err := protojson.Unmarshal([]byte(`{"player":{"race":"RaceOrc","talentsString":"-123","profession1":"Engineering","buffs":{"greaterBlessingOfKings":true},"consumables":{"foodId":20452,"ohImbueId":12643}},"raidBuffs":{"trueshotAura":true},"partyBuffs":{"bloodPact":true},"debuffs":{"sunderArmor":true},"encounter":{"duration":180,"durationVariation":15}}`), base); err != nil {
				t.Fatal(err)
			}
			other, _ := adapter.ParseRace("RaceTroll")
			const directory = "ui/specs/hunter/dps"
			leader := config.TalentBuild{ID: tc.build, TPSRule: tc.rule, Settings: base}
			catalog := &config.Catalog{Ranking: config.Ranking{MaxIterations: 200, TargetErrorPct: .2}, Scenarios: []config.Scenario{{Spec: "hunter", Role: config.DPS, DefaultRace: base.Player.Race, EligibleRaces: []adapter.Race{base.Player.Race, other}, UpstreamDirectory: directory, FightProfileVersion: "raid-v4", Builds: []config.TalentBuild{leader, {ID: "beast-mastery"}}}}}
			estimate := func(mean float64) adapter.Estimate { return adapter.Estimate{Mean: mean, Samples: 20} }
			makeSet := func(race adapter.Race, enchant int32, dps, tps float64) search.Set {
				settings := pb.CloneOf(base)
				settings.Player.Race = race
				settings.Player.Equipment = &adapter.EquipmentSpec{Items: []*adapter.ItemSpec{{Id: 12, Enchant: enchant, RandomSuffix: 7}}}
				link, err := adapter.SimLink(directory, settings)
				if err != nil {
					t.Fatal(err)
				}
				return search.Set{Gear: []search.Item{{Slot: adapter.ItemSlot(0).String(), ID: 12, Enchant: enchant, SuffixID: 7}}, Professions: []string{"Engineering"}, WowsimsLink: link, Metrics: search.Metrics{DPS: estimate(dps), TPS: estimate(tps)}}
			}
			featured := makeSet(base.Player.Race, 1, 1110, 35)
			searched := makeSet(base.Player.Race, 2, 1100, 90)
			winning := makeSet(other, 3, 1200, 143)
			fight := search.FightView{ProfileVersion: "raid-v4", Duration: 180, Variation: 15}
			result := search.Result{Spec: "hunter", Fight: &fight, BuildSearch: search.BuildSearch{Build: "beast-mastery", Race: base.Player.Race.String(), Best: featured}, Builds: []search.BuildResult{
				{ID: "beast-mastery", Best: featured}, {ID: tc.build, Best: searched, BuildComparison: &search.BuildComparison{Races: []search.RaceResult{{Race: other.String(), Gear: winning, Change: search.Change{DPSPct: 9, ErrorPct: 1}}}}}},
				FixedTiers: []search.FixedTier{{FightView: search.FightView{ProfileVersion: "raid-v4", Duration: 300, Variation: 15}, Rows: []search.FixedRow{{Build: "beast-mastery", Race: base.Player.Race.String(), DPS: estimate(1500)}, {Build: tc.build, Race: other.String(), DPS: estimate(1230)}}}}}
			tiers, err := buildTierList(map[listKey]search.Result{{"hunter", DPS}: result}, []config.TierBoundary{{Tier: "S"}})
			if err != nil {
				t.Fatal(err)
			}
			if tiers.Fixed[0].Entries[0].Build != "beast-mastery" || tiers.DPS.Entries[0].Build != tc.build {
				t.Fatal("fixture leaders do not differ")
			}
			run := fstest.MapFS{}
			save := func(path string, v any) {
				data, err := json.Marshal(v)
				if err != nil {
					t.Fatal(err)
				}
				run[path] = &fstest.MapFile{Data: data}
			}
			save("tierlist.json", tiers)
			const path = "specs/hunter/dps.json"
			save(path, result)
			commit, pin := strings.Repeat("a", 40), strings.Repeat("b", 40)
			metadata := Metadata{Commit: commit, UpstreamCommit: pin}
			save("run.json", metadata)
			loadCatalog := func(rev, upstreamCommit string) (*config.Catalog, error) {
				if rev != commit {
					return nil, errors.New("wrong configuration revision")
				}
				return catalog, nil
			}
			// The DPS dependency can be ready before any tank result exists.
			catalog.Scenarios = append(catalog.Scenarios, config.Scenario{Spec: "feral_bear_druid", Role: config.Tank, Builds: []config.TalentBuild{{ID: "bear"}}})
			got, err := TankSurvivalFloor(run, loadCatalog, "different-simulator")
			check := func(got ThreatFloor, err error) {
				t.Helper()
				if err != nil || got.TPSRule != tc.rule || math.Abs(got.TPSMin-tc.floor) > 1e-10 {
					t.Fatalf("floor %+v, error %v", got, err)
				}
			}
			check(got, err)
			t.Run("missing DPS spec", func(t *testing.T) {
				c := *catalog
				c.Scenarios = append(slices.Clone(c.Scenarios), config.Scenario{Spec: "rogue", Role: config.DPS, Builds: []config.TalentBuild{{ID: tc.build}}})
				_, err := TankSurvivalFloor(run, func(string, string) (*config.Catalog, error) { return &c, nil }, pin)
				if err == nil || !strings.Contains(err.Error(), "rogue/"+tc.build) {
					t.Fatalf("partial DPS ranking: %v", err)
				}
			})
			t.Run("missing DPS build", func(t *testing.T) {
				partial := tiers
				partial.DPS.Entries = tiers.DPS.Entries[:1]
				save("tierlist.json", partial)
				defer save("tierlist.json", tiers)
				if _, err := TankSurvivalFloor(run, loadCatalog, pin); err == nil || !strings.Contains(err.Error(), "hunter/beast-mastery") {
					t.Fatalf("partial build ranking: %v", err)
				}
			})
			set := &result.Builds[1].Races[0].Gear
			set.Metrics.TPS = adapter.Estimate{}
			save(path, result)
			calls := 0
			var simErr error
			measured := estimate(143)
			measure := func(id string, s *adapter.Settings, g *adapter.EquipmentSpec, m adapter.RankMetric, n int32, pct float64) (adapter.RankMetrics, error) {
				calls++
				item := g.GetItems()[0]
				if id != "hunter/"+tc.build || s.Player.Race != other || s.Player.TalentsString != "-123" || s.Player.Profession1.String() != "Engineering" || s.Encounter.Duration != 180 || item.Id != 12 || item.RandomSuffix != 7 || item.Enchant != 3 || m != adapter.RankTPS || n != 200 || pct != .2 {
					t.Fatalf("wrong leader request %s: %+v", id, s)
				}
				if !s.RaidBuffs.GetTrueshotAura() || s.Player.Consumables.GetFoodId() != 20452 || s.Player.Consumables.GetOhImbueId() != 0 {
					t.Fatal("measurement lost the configured aura or food, or applied a weightstone to an empty off hand")
				}
				return adapter.RankMetrics{TPS: measured}, simErr
			}
			for _, mismatch := range []struct {
				name   string
				change func(*adapter.Settings)
			}{
				{"Trueshot Aura", func(s *adapter.Settings) { s.RaidBuffs.TrueshotAura = false }},
				{"party buff", func(s *adapter.Settings) { s.PartyBuffs.BloodPact = false }},
				{"player buff", func(s *adapter.Settings) { s.Player.Buffs.GreaterBlessingOfKings = false }},
				{"debuff", func(s *adapter.Settings) { s.Debuffs.SunderArmor = false }},
				{"food", func(s *adapter.Settings) { s.Player.Consumables.FoodId = 0 }},
			} {
				t.Run(mismatch.name, func(t *testing.T) {
					export, err := adapter.ReadSimLink(directory, winning.WowsimsLink)
					if err != nil {
						t.Fatal(err)
					}
					mismatch.change(export)
					link, err := adapter.SimLink(directory, export)
					if err != nil {
						t.Fatal(err)
					}
					// The tier row and the race set agree on the link. Only the
					// frozen configuration exposes the missing buff or consumable.
					set.WowsimsLink = link
					tiers.DPS.Entries[0].WowsimsLink = link
					save(path, result)
					save("tierlist.json", tiers)
					defer func() {
						set.WowsimsLink = winning.WowsimsLink
						tiers.DPS.Entries[0].WowsimsLink = winning.WowsimsLink
						save(path, result)
						save("tierlist.json", tiers)
					}()
					if _, err := tankSurvivalFloor(run, loadCatalog, pin, measure); err == nil || !strings.Contains(err.Error(), "linked setup differs") || calls != 0 {
						t.Fatalf("mismatched profile: error %v, %d measurement calls", err, calls)
					}
				})
			}
			for _, upstream := range []string{"", strings.Repeat("c", 40)} {
				metadata.UpstreamCommit = upstream
				save("run.json", metadata)
				if _, err := tankSurvivalFloor(run, loadCatalog, pin, measure); err == nil || calls != 0 {
					t.Fatalf("remeasured under incompatible pin %q", upstream)
				}
			}
			metadata.UpstreamCommit = pin
			save("run.json", metadata)
			check(tankSurvivalFloor(run, loadCatalog, pin, measure))
			if calls != 1 {
				t.Fatalf("expected one measurement, got %d", calls)
			}
			simErr = errors.New("measurement failed")
			if _, err := tankSurvivalFloor(run, loadCatalog, pin, measure); !errors.Is(err, simErr) {
				t.Fatalf("measurement failure: %v", err)
			}
			simErr = nil
			measured = adapter.Estimate{}
			if _, err := tankSurvivalFloor(run, loadCatalog, pin, measure); err == nil {
				t.Fatal("accepted absent TPS")
			}
			set.Gear[0].Enchant = 2
			save(path, result)
			if _, err := tankSurvivalFloor(run, loadCatalog, pin, measure); err == nil || calls != 3 {
				t.Fatal("accepted mismatched gear")
			}
			result.Builds = result.Builds[:1]
			save(path, result)
			if _, err := tankSurvivalFloor(run, loadCatalog, pin, measure); err == nil || calls != 3 {
				t.Fatal("substituted another build")
			}
		})
	}
}
