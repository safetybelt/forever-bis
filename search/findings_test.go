package search

import (
	"cmp"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
)

func rolloutArchive(t *testing.T) []auditReport {
	t.Helper()
	var reports []auditReport
	if err := readTarget("testdata", "findings-51906698361.json", &reports); err != nil {
		t.Fatal(err)
	}
	return reports
}

func TestRolloutIntake(t *testing.T) {
	type expected struct {
		id     int32
		groups []string
	}
	both := func(s string) []string {
		return []string{"intersection/" + s + "/Alliance", "intersection/" + s + "/Horde"}
	}
	want := [][]expected{
		{{272452, []string{"intersection/pvp/Horde"}}, {1728, both("world_drop")}, {276786, both("unknown")}, {22384, both("crafted")}, {11684, both("dungeon")}, {12940, both("dungeon")}, {17705, both("quest")}, {272091, []string{"intersection/reputation/Horde", "intersection/vendor/Horde"}}, {271936, []string{"intersection/reputation/Alliance"}}, {19550, slices.Concat(both("pvp"), both("vendor"))}, {277244, both("unknown")}},
		{{276786, both("unknown")}, {12783, both("crafted")}, {274753, slices.Concat(both("reputation"), both("vendor"))}},
	}
	for i, r := range rolloutArchive(t) {
		build := []string{"fury", "beast-mastery"}[i]
		rows := outstanding(r.Entries, build, "51906698361")
		if len(rows) != len(want[i]) {
			t.Fatal(build, len(rows))
		}
		for j, f := range rows {
			ex := want[i][j]
			if f.Item.ID != ex.id || f.Item.SuffixID != 0 || f.Partner.SuffixID != 0 || f.Partner.ID != []int32{278218, 276786}[i] || f.Item.Enchant != []int32{1900, 2564}[i] || f.Partner.Enchant != f.Item.Enchant || f.Slot != []string{adapter.MainHand.String(), adapter.OffHand.String()}[i] || !slices.Equal(slices.Sorted(maps.Keys(f.Groups)), ex.groups) || !slices.Equal(f.Origins, []string{"51906698361"}) {
				t.Fatal(build, ex.id, f)
			}
		}
	}
}

type findingSim struct {
	weaponRanking
	calls map[loadout]int
}

func (s *findingSim) loadout(_ string, settings *adapter.Settings, _ config.Ranking) (adapter.DPSMeasurement, error) {
	g := fromProto(settings.Player.Equipment)
	s.calls[g]++
	value := s.score(g)
	return adapter.DPSMeasurement{Origin: adapter.SampleOrigin{LogicalRun: "three", UpstreamPin: "fixture-pin", WorkflowRun: "fixture-job"}, RankMetrics: adapter.RankMetrics{DPS: adapter.Estimate{Mean: value, Samples: 4}}, Iterations: []float64{value, value, value, value}}, nil
}

func TestRolloutSelectionAndAudit(t *testing.T) {
	const mh, oh = adapter.MainHand, adapter.OffHand
	for _, tc := range []struct {
		index, entry int
		slot         adapter.ItemSlot
		qualify      bool
	}{{0, 0, mh, true}, {0, 1, mh, false}, {1, 1, oh, true}} {
		r := rolloutArchive(t)[tc.index]
		f := outstanding(r.Entries, r.Entries[0].Build, "51906698361")[tc.entry]
		t.Run(f.Item.Name, func(t *testing.T) {
			main := fixtureWeapon(t, 22384, "OneHand", "Mace")
			off := fixtureWeapon(t, 276786, "OneHand", "Sword")
			focal := fixtureWeapon(t, f.Item.ID, "OneHand", "Sword")
			focal.Sources, focal.Restrictions = f.Item.Sources, f.Item.Restrictions
			partner := fixtureWeapon(t, f.Partner.ID, "OneHand", "Sword")
			other := otherHand(tc.slot)
			full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{mh: {main}, oh: {off}}}
			full.BySlot[tc.slot] = append(full.BySlot[tc.slot], focal)
			full.BySlot[other] = append(full.BySlot[other], partner)
			for _, items := range full.BySlot {
				slices.SortFunc(items, func(a, b *pool.Item) int { return cmp.Compare(a.Key().ID, b.Key().ID) })
			}
			e := fixtureEngine(t, full, nil)
			e.finalPolicy = true
			e.id = r.Spec + "/" + f.Build
			e.auditRun, e.upstreamPin = "three", "fixture-pin"
			e.cfg.MaxIterations = 4
			e.policy = &config.SearchPolicy{}
			e.selection = config.Alternatives{Top: 1, PerSource: 1, ScreenMargin: 1}
			e.sampled = map[loadout]Metrics{}
			e.selected.BySlot = map[adapter.ItemSlot][]*pool.Item{mh: {main}, oh: {off}}
			var winner loadout
			winner[mh].ItemKey = main.Key()
			winner[oh].ItemKey = off.Key()
			exact := exactSetup(winner, tc.slot, *f.Item, f.Partner)
			e.all.enchants[tc.slot][f.Item.ID] = []*adapter.Enchant{{EffectId: f.Item.Enchant}}
			if tc.index == 1 {
				pending, err := e.disposition(f, BuildSearch{}, winner, "one")
				if err != nil || !pending.Unresolved || pending.Skipped == "" {
					t.Fatal(pending, err)
				}
				dir := t.TempDir()
				input := filepath.Join(dir, "input")
				if err := os.Mkdir(input, 0755); err != nil {
					t.Fatal(err)
				}
				archive, _ := json.Marshal([]auditReport{{Spec: r.Spec, Entries: []auditEntry{pending}}})
				if err := os.WriteFile(filepath.Join(input, "audit.json"), archive, 0644); err != nil {
					t.Fatal(err)
				}
				scenario := config.Scenario{Spec: r.Spec, Builds: []config.TalentBuild{{ID: f.Build}}}
				if err := runSearchAudit(scenario, nil, e.cfg, dir, nil); err != nil {
					t.Fatal(err)
				}
				var skipped auditReport
				if err := readTarget(filepath.Join(dir, "output"), "audit.json", &skipped); err != nil {
					t.Fatal(err)
				}
				reloaded := outstanding(skipped.Entries, f.Build, "two")
				if len(reloaded) != 1 || reloaded[0].Skipped != "build skipped" || !slices.Equal(reloaded[0].Origins, f.Origins) || !reflect.DeepEqual(reloaded[0].Groups, pending.Groups) {
					t.Fatal(reloaded)
				}
				f = reloaded[0]
			}
			e.all.enchants[other][f.Partner.ID] = []*adapter.Enchant{{EffectId: f.Partner.Enchant}}
			e.history = map[string][]priorAlternative{f.Slot: {{Item: *f.Item, Partner: f.Partner, Origin: "finding"}}}
			score := func(g loadout) float64 {
				switch {
				case g == winner:
					return 120
				case g == exact && tc.qualify:
					return 110
				case g == exact:
					return 30
				case g[tc.slot].ID == 0:
					return 60
				case g[tc.slot].ID == f.Item.ID:
					return 80
				default:
					return 45
				}
			}
			sim := &findingSim{weaponRanking: weaponRanking{score: score}, calls: map[loadout]int{}}
			e.sims = sim
			if _, err := e.measure(winner); err != nil {
				t.Fatal(err)
			}
			swaps, err := e.alternatives(winner, nil)
			if err != nil {
				t.Fatal(err)
			}
			list, err := e.report(f.Build, winner, nil, swaps, true)
			if err != nil {
				t.Fatal(err)
			}
			idx := slices.IndexFunc(list.Alternatives[f.Slot], func(row Alternative) bool { return e.auditRowGear(winner, tc.slot, row) == exact })
			if (idx >= 0) != tc.qualify {
				t.Fatalf("exact row index %d", idx)
			}
			run := buildRun{engine: *e, best: winner, report: list}
			samples, err := run.samplesForAudit()
			if err != nil {
				t.Fatal(err)
			}
			payload, err := json.Marshal(samples)
			if err != nil {
				t.Fatal(err)
			}
			samples = nil
			if err := json.Unmarshal(payload, &samples); err != nil {
				t.Fatal(err)
			}
			audit := *e
			audit.auditSamples = samples
			audit.measured = nil
			audit.auditCache = map[loadout]Metrics{}
			audit.floors = nil
			settled, err := audit.disposition(f, list, winner, "three")
			if err != nil || settled.Unresolved || !settled.Shared || sim.calls[exact] != 1 || len(outstanding([]auditEntry{settled}, f.Build, "three")) != 0 {
				t.Fatalf("disposition %+v calls %d err %v", settled, sim.calls[exact], err)
			}
			for _, d := range settled.Groups {
				if d.Threshold == nil || d.Reference == nil || d.Gain == nil {
					t.Fatal("missing group evidence", d)
				}
				if !tc.qualify && (d.Status != "resolved" || d.Gain == nil || d.Gain.Mean >= 0) {
					t.Fatal(d)
				}
			}
			if tc.index == 0 && tc.qualify {
				// The held-candidate failure: one focal ID, Quel'Shalla substituted for Rumination.
				substituted := e.all.entry(oh, winner[oh])
				list.Alternatives[f.Slot][idx].PairedWith = &substituted
				missed, err := audit.disposition(f, list, winner, "three")
				if err != nil || !missed.Miss || missed.Groups["intersection/pvp/Horde"].Status != "miss" || sim.calls[exact] != 1 {
					t.Fatal(missed, err, sim.calls[exact])
				}
			}
			audit.auditCache = map[loadout]Metrics{}
			audit.upstreamPin = "different-pin"
			if _, err := audit.objectiveMetrics(exact); err != nil || sim.calls[exact] != 2 {
				t.Fatal("stale sample reused", err)
			}

		})
	}
}
