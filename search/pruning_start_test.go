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
	"github.com/safetybelt/forever-bis/rank"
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
					current, err := all.pruningStart(settings)
					if err != nil {
						t.Fatal(err)
					}
					start := fromProto(current.Player.Equipment)
					want := all.seed(fromProto(equipment), bonusLimit{})
					if start != want || !all.legal(start, bonusLimit{}) {
						t.Fatalf("pruning start %v, want legal seed %v", start, want)
					}
				}
			})
		}
	}
}

type professionScreen struct {
	alternativeSim
	session *adapter.SimulationSession
	players map[loadout]*adapter.Settings
}

func (s *professionScreen) bulk(r rank.Bulk, gear []*adapter.EquipmentSpec) ([]rank.Result, error) {
	if s.session.Stage == "pruning effect screen" {
		for _, g := range gear {
			start := fromProto(g)
			if s.players[start] == nil {
				s.players[start] = r.Settings
			}
		}
	}
	return s.alternativeSim.bulk(r, gear)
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
	s := c.Scenarios[slices.IndexFunc(c.Scenarios, func(s config.Scenario) bool { return s.Spec == "balance_druid" })]
	c.CurrentPhase, c.Scenarios = 2, []config.Scenario{s}
	pools, err := pool.Build(c, up, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	b := s.Builds[0]
	b.PresetGear = nil
	b.Settings.Encounter.Duration, b.Settings.Encounter.DurationVariation = 20, 0
	head := &pool.Item{Gear: &adapter.GearItem{Id: 22267}, UnsimulatedEffect: true}
	weapon := &pool.Item{Gear: &adapter.GearItem{Id: 20069}}
	fixture := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{0: {head}, adapter.MainHand: {weapon}}, SetBonusPieces: pools[s.Spec].SetBonusPieces}
	var legal loadout
	legal[adapter.MainHand] = piece{ItemKey: weapon.Key()}
	var setSlots []adapter.ItemSlot
	for slot, items := range pools[s.Spec].BySlot {
		for _, item := range items {
			if item.Gear.GetSetName() == "Bloodvine Garb" {
				// Zero the fixture's stat score so each piece and its set-breaking
				// floor go through the effect screen.
				row := *item
				row.Stats = adapter.GearStats{}
				fixture.BySlot[slot] = []*pool.Item{&row}
				legal[slot] = piece{ItemKey: item.Key()}
				setSlots = append(setSlots, slot)
			}
		}
	}
	if len(setSlots) != 3 {
		t.Fatalf("phase 2 Bloodvine slots: %v", setSlots)
	}
	full := indexPool(fixture)
	preset := legal
	preset[1].ID = 18814 // Valid upstream necklace excluded from this pool.
	b.Settings.Player.Equipment = preset.equipment()
	enchanting, _ := adapter.ParseProfession("Enchanting")
	leatherworking, _ := adapter.ParseProfession("Leatherworking")
	tailoring, _ := adapter.ParseProfession("Tailoring")
	b.Settings.Player.Profession1, b.Settings.Player.Profession2 = enchanting, leatherworking
	b.Settings.Player.Prof1Rank, b.Settings.Player.Prof2Rank = 300, 275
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
	expected.Player.Profession2, expected.Player.Prof2Rank = tailoring, 0
	if _, err := prune.WeightsAt(s.Spec, expected, c.Pruning.StatWeightIterations, full.Pool); err != nil {
		t.Fatal(err)
	}
	session.Observe = func(event adapter.CallEvent) {
		if event.Kind == "weights" {
			weights = append(weights, event)
		}
	}
	sim := &professionScreen{session: session, players: map[loadout]*adapter.Settings{}}
	sim.score = func(g loadout) float64 { return 100 + float64(g[0].ID) }
	run, err := searchBuild(s, b, s.DefaultRace, &full, c.Pruning, c.Ranking, sim, fullGearSearch)
	if len(weights) == 0 || !weights[0].Hit {
		t.Error("first pruning weights missed the seeded Bloodvine request with Enchanting and Tailoring")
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
	checkPair := func(g loadout, second adapter.Profession, rank int32) {
		t.Helper()
		p := sim.players[g].GetPlayer()
		if p.GetProfession1() != enchanting || p.GetProf1Rank() != 300 || p.GetProfession2() != second || p.GetProf2Rank() != rank {
			t.Errorf("screened %v with %v/%d and %v/%d, want Enchanting/300 and %v/%d", g, p.GetProfession1(), p.GetProf1Rank(), p.GetProfession2(), p.GetProf2Rank(), second, rank)
		}
	}
	checkPair(legal, tailoring, 0)
	for _, slot := range setSlots {
		floor := legal
		floor[slot] = piece{}
		checkPair(floor, leatherworking, 275)
	}
}
