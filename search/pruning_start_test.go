//go:build with_db

package search

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/prune"
	pb "google.golang.org/protobuf/proto"
)

func TestShippedPruningStarts(t *testing.T) {
	up, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(os.DirFS("../config"), up)
	if err != nil {
		t.Fatal(err)
	}
	pools, err := pool.Build(c, up, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range c.Scenarios {
		all := indexPool(pools[s.Spec])
		for _, b := range s.Builds {
			t.Run(s.Spec+"/"+b.ID, func(t *testing.T) {
				for _, equipment := range []*adapter.EquipmentSpec{b.Settings.Player.Equipment, b.PresetGear} {
					if equipment == nil {
						continue
					}
					settings := pb.CloneOf(b.Settings)
					settings.Player.Equipment = equipment
					start := fromProto(all.pruningStart(settings, s.DefaultRace).Player.Equipment)
					want := all.seed(fromProto(equipment), bonusLimit{})
					if start != want || !all.legal(start, bonusLimit{}) {
						t.Fatalf("pruning start %v, want legal seed %v", start, want)
					}
				}
			})
		}
	}
}

func TestSearchBuildSeedsBeforeWeightsAndScreen(t *testing.T) {
	up, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(os.DirFS("../config"), up)
	if err != nil {
		t.Fatal(err)
	}
	s := c.Scenarios[slices.IndexFunc(c.Scenarios, func(s config.Scenario) bool { return s.Spec == "mage" })]
	b := s.Builds[0]
	b.PresetGear = nil
	b.Settings.Encounter.Duration, b.Settings.Encounter.DurationVariation = 20, 0
	head := &pool.Item{Gear: &adapter.GearItem{Id: 22267}, UnsimulatedEffect: true}
	weapon := &pool.Item{Gear: &adapter.GearItem{Id: 20069}}
	full := indexPool(pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{0: {head}, adapter.MainHand: {weapon}}})
	var legal loadout
	legal[adapter.MainHand] = piece{ItemKey: weapon.Key()}
	preset := legal
	preset[1].ID = 18814 // Valid upstream necklace excluded from this pool.
	b.Settings.Player.Equipment = preset.equipment()
	c.Pruning.StatWeightIterations = 12

	// Prime only the legal starting request. The first production weight call
	// must hit this exact input, even if the two setups happen to score alike.
	var weights []adapter.CallEvent
	session := &adapter.SimulationSession{Identity: &adapter.SimIdentity{Fingerprint: "fixture"}, Directory: t.TempDir(), RunID: "pruning-start"}
	closeSession, err := session.Install()
	if err != nil {
		t.Fatal(err)
	}
	defer closeSession()
	expected := pb.CloneOf(b.Settings)
	expected.Player.Equipment = legal.equipment()
	expected.Player.Race = s.DefaultRace
	if _, err := prune.WeightsAt(s.Spec, expected, c.Pruning.StatWeightIterations, full.Pool); err != nil {
		t.Fatal(err)
	}
	session.Observe = func(event adapter.CallEvent) {
		if event.Kind == "weights" {
			weights = append(weights, event)
		}
	}
	sim := &alternativeSim{weaponRanking: weaponRanking{score: func(g loadout) float64 { return 100 + float64(g[0].ID) }}}
	run, err := searchBuild(s, b, s.DefaultRace, &full, c.Pruning, c.Ranking, sim, fullGearSearch)
	if len(weights) == 0 || !weights[0].Hit {
		t.Error("first pruning weights did not use the expected legal start")
	}
	if err != nil {
		t.Fatal(err)
	}
	first := run.pruning[0]
	if fromProto(first.Gear) != legal || len(first.Floors[0]) != 1 || fromProto(first.Floors[0][0].Gear) != legal || first.Counts[0]["effect"].Kept != 1 {
		t.Errorf("first head screen: gear=%v floors=%v count=%+v", fromProto(first.Gear), first.Floors[0], first.Counts[0]["effect"])
	}
	if fromProto(b.Settings.Player.Equipment) != preset {
		t.Error("search mutated its caller's starting equipment")
	}
}
