package search

import (
	"maps"
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"google.golang.org/protobuf/encoding/protojson"
)

type daggerCase struct {
	name                                        string
	weak, present, unavailable, illegal, pruned bool
	pairScore                                   float64
	ranged                                      *pool.Item
}

type daggerFixture struct {
	e                   *engine
	build               config.TalentBuild
	start, preset, weak loadout
	otherHead           piece
}

func newDaggerFixture(t *testing.T, tc daggerCase) daggerFixture {
	t.Helper()
	const mh, oh = adapter.MainHand, adapter.OffHand
	sword, mace := fixtureWeapon(t, 871, "OneHand", "Sword"), fixtureWeapon(t, 5194, "OneHand", "Mace")
	upstream, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	gear, _, err := upstream.Read("ui/specs/rogue/dps/gear_sets/muti/muti.gear.json")
	if err != nil {
		t.Fatal(err)
	}
	pinned := gear.Player.Equipment
	main := fixtureWeapon(t, pinned.Items[mh].Id, "OneHand", "Dagger")
	off := fixtureWeapon(t, pinned.Items[oh].Id, "OneHand", "Dagger")
	// The weaker pair has the same item IDs in the same hands, with different suffixes.
	weakMain, weakOff := *main, *off
	main.SuffixID, off.SuffixID = 12907, 12918
	if tc.illegal {
		main.Gear.LimitCategory, off.Gear.LimitCategory = 7, 7
	}
	head := &pool.Item{Gear: &adapter.GearItem{Id: 12640}}
	hood := &pool.Item{Gear: &adapter.GearItem{Id: 22267}}
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{
		0: {head, hood}, mh: {sword, &weakMain, main}, oh: {mace, &weakOff, off},
	}}
	if tc.ranged != nil {
		full.BySlot[adapter.Ranged] = []*pool.Item{tc.ranged}
	}
	if tc.unavailable {
		full.BySlot[oh] = full.BySlot[oh][:2]
	}
	e := fixtureEngine(t, full, nil)
	if err := protojson.Unmarshal([]byte(`{"player":{"class":"ClassRogue","race":"RaceHuman","rogue":{"options":{"classOptions":{}}}},"encounter":{"duration":20,"targets":[{"level":63}]}}`), e.base); err != nil {
		t.Fatal(err)
	}
	e.cfg.Finalists = 2
	e.policy = &config.SearchPolicy{Search: config.Search{WeaponsPerHand: 1, WeaponBeamWidth: 2, ScreenErrorPct: 1}, Local: config.LocalSearch{Seeds: 1, Rounds: 1, SetCombos: 1}}
	if tc.pruned {
		e.selected.BySlot = map[adapter.ItemSlot][]*pool.Item{0: {head, hood}, mh: {sword}, oh: {mace}}
	}
	for _, h := range []*pool.Item{head, hood} {
		e.all.enchants[0][h.Gear.Id] = []*adapter.Enchant{{EffectId: 1508}}
	}
	// The ordinary stat enchant differs from the enchants in the gear preset.
	e.all.enchants[mh][main.Gear.Id] = []*adapter.Enchant{{EffectId: 2564}}
	var start loadout
	start[0], start[mh], start[oh] = piece{head.Key(), 1508}, piece{ItemKey: sword.Key()}, piece{ItemKey: mace.Key()}
	preset, weak := start, start
	preset[mh], preset[oh] = piece{main.Key(), 2564}, piece{ItemKey: off.Key()}
	weak[mh], weak[oh] = piece{weakMain.Key(), 2564}, piece{ItemKey: weakOff.Key()}
	// Give the test build suffixed versions of the pinned weapons.
	pinned.Items[mh].RandomSuffix, pinned.Items[oh].RandomSuffix = main.SuffixID, off.SuffixID
	build := config.TalentBuild{ID: "fixture-mutilate", Settings: e.base, PresetGear: pinned}
	build.Talents.Picks = []config.TalentPick{{Tree: "Assassination", Name: "Mutilate", Rank: 1}}
	build.Settings.Player.Equipment = start.equipment()
	score := func(g loadout) float64 {
		switch {
		case g[mh] == preset[mh] && g[oh] == preset[oh]:
			return tc.pairScore
		case g[mh] == start[mh] && g[oh] == start[oh]:
			return 100
		case tc.weak && g[mh] == weak[mh] && g[oh] == weak[oh]:
			return 110
		case tc.weak && (g[mh] == weak[mh] || g[oh] == weak[oh]):
			return 105
		case tc.present && (g[mh] == preset[mh] || g[oh] == preset[oh]):
			return 105
		}
		return 80
	}
	sim := &alternativeSim{}
	sim.score = func(g loadout) float64 {
		dps := score(g)
		if g[0] != start[0] {
			dps--
		}
		return dps
	}
	e.sims = sim
	return daggerFixture{e, build, start, preset, weak, piece{hood.Key(), 1508}}
}

// Capture the comparison containing the ordinary main-hand-only candidate.
// Neither individual hand screen on this dual-wield start includes it.
func (f daggerFixture) search(t *testing.T, b config.TalentBuild, local bool) (*buildRun, []loadout) {
	t.Helper()
	e := f.e
	sim := e.sims.(*alternativeSim)
	sim.batches = nil
	start := fromProto(b.Settings.Player.Equipment)
	rows, err := e.searchRound(start, pool.Pool{}, 1, talentSearchMode(local), e.all.mutilateDaggers("rogue", b))
	if err != nil {
		t.Fatal(err)
	}
	if len(e.hands[adapter.MainHand]) != 1 || len(e.hands[adapter.OffHand]) != 1 {
		t.Fatalf("ordinary hand cap changed: %v", e.hands)
	}
	solo := f.start
	solo[adapter.OffHand] = piece{}
	for _, batch := range sim.batches {
		if slices.Contains(batch, solo) {
			run := &buildRun{best: rows[0].gear}
			run.report.Best.Metrics = e.measured[run.best].metrics
			return run, batch
		}
	}
	t.Fatal("missing weapon or seed ranking")
	return nil, nil
}

func TestMutilateDaggerShortlist(t *testing.T) {
	for _, tc := range []daggerCase{
		{name: "no dagger pair", pairScore: 120},
		{name: "weaker dagger pair", weak: true, pairScore: 120},
		{name: "already present", present: true, pairScore: 120},
		{name: "unavailable suffix", unavailable: true, pairScore: 120},
		{name: "illegal pair", illegal: true, pairScore: 120},
		{name: "losing pair", pairScore: 90},
		{name: "available outside pruning", pruned: true, pairScore: 120},
	} {
		for _, path := range []string{"full", "screened"} {
			t.Run(tc.name+"/"+path, func(t *testing.T) {
				f := newDaggerFixture(t, tc)
				local := path == "screened"
				combat := f.build
				combat.ID, combat.Talents = "combat-sinister", config.Talents{}
				control, ordinary := f.search(t, combat, local)
				if slices.Contains(ordinary, f.weak) != tc.weak || slices.Contains(ordinary, f.preset) != tc.present {
					t.Fatal("unexpected ordinary shortlist for preset or weaker pair")
				}
				if !tc.weak && !tc.present {
					for _, g := range ordinary {
						if g[adapter.MainHand].ID == f.preset[adapter.MainHand].ID && g[adapter.OffHand].ID == f.preset[adapter.OffHand].ID {
							t.Fatal("ordinary comparison already contains two daggers")
						}
					}
				}
				want := slices.Clone(ordinary)
				wantWinner := control.best
				if !tc.illegal && !tc.unavailable {
					if !tc.present {
						want = append(want, f.preset)
						if !local {
							second := f.preset
							second[0] = f.otherHead
							want = append(want, second)
						}
					}
					if tc.pairScore > 100 {
						wantWinner = f.preset
					}
				}
				run, batch := f.search(t, f.build, local)
				if len(batch) != len(want) {
					t.Errorf("ranked %d candidates, want %d (ordinary %d)", len(batch), len(want), len(ordinary))
				}
				for _, g := range want {
					if !slices.Contains(batch, g) {
						t.Errorf("missing ranked MH %v OH %v on head %v", g[adapter.MainHand], g[adapter.OffHand], g[0])
					}
				}
				if run.best != wantWinner {
					t.Errorf("winner %.0f DPS, want %.0f", run.report.Best.Metrics.DPS.Mean, f.e.sims.(*alternativeSim).score(wantWinner))
				}
			})
		}
	}
}

func TestMutilateFullSearchWithEmptyHandLists(t *testing.T) {
	const mh, oh = adapter.MainHand, adapter.OffHand
	for _, tc := range []struct {
		name  string
		empty []adapter.ItemSlot
	}{
		{"empty off hand", []adapter.ItemSlot{oh}},
		{"empty main hand", []adapter.ItemSlot{mh}},
		{"both empty", []adapter.ItemSlot{mh, oh}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDaggerFixture(t, daggerCase{pruned: true, pairScore: 120})
			want := []loadout{f.start, f.preset}
			for _, slot := range []adapter.ItemSlot{mh, oh} {
				if slices.Contains(tc.empty, slot) {
					delete(f.e.selected.BySlot, slot)
					continue
				}
				// The nonempty list still offers its ordinary single-hand swap.
				f.e.selected.BySlot[slot] = []*pool.Item{f.e.all.items[slot][f.weak[slot].ItemKey]}
				swap := f.start
				swap[slot] = f.weak[slot]
				want = append(want, swap)
			}
			for _, g := range want {
				g[0] = f.otherHead
				want = append(want, g)
			}
			rows, err := f.e.searchRound(f.start, pool.Pool{}, 1, fullGearSearch, f.e.all.mutilateDaggers("rogue", f.build))
			if err != nil {
				t.Fatal(err)
			}
			if rows[0].gear != f.preset {
				t.Errorf("winner %.0f DPS, want preset pair at 120", rows[0].score)
			}
			for _, batch := range f.e.sims.(*alternativeSim).batches {
				if slices.Contains(batch, f.preset) {
					if len(batch) != len(want) {
						t.Fatalf("ranked %d weapon candidates, want %d", len(batch), len(want))
					}
					for _, g := range want {
						if !slices.Contains(batch, g) {
							t.Errorf("missing ranked MH %v OH %v on head %v", g[mh], g[oh], g[0])
						}
					}
					return
				}
			}
			t.Error("preset pair absent from weapon ranking")
		})
	}
}

func TestMutilateLosingPairPreservesOrdinaryBeam(t *testing.T) {
	for _, tc := range []struct {
		name  string
		hands []adapter.ItemSlot
	}{
		{"both empty", nil},
		{"only main hand", []adapter.ItemSlot{adapter.MainHand}},
		{"only off hand", []adapter.ItemSlot{adapter.OffHand}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ranged := &pool.Item{Gear: &adapter.GearItem{Id: 18323}}
			f := newDaggerFixture(t, daggerCase{pairScore: 80, ranged: ranged})
			e := f.e
			e.policy.Search.WeaponBeamWidth = 1
			e.selected.BySlot = maps.Clone(e.selected.BySlot)
			parent := f.start
			parent[0] = f.otherHead
			delete(e.selected.BySlot, adapter.MainHand)
			delete(e.selected.BySlot, adapter.OffHand)
			for _, hand := range tc.hands {
				e.selected.BySlot[hand] = []*pool.Item{e.all.items[hand][f.weak[hand].ItemKey]}
				parent[hand] = f.weak[hand]
			}
			winner := parent
			winner[adapter.Ranged] = piece{ItemKey: ranged.Key()}
			sim := e.sims.(*alternativeSim)
			score := sim.score
			sim.score = func(g loadout) float64 {
				switch g {
				case parent:
					return 99.5 // Ordinary finalist behind the 100-DPS leader.
				case winner:
					return 130
				}
				return score(g)
			}

			daggers := e.all.mutilateDaggers("rogue", f.build)
			if daggers == nil {
				t.Fatal("missing fixture daggers")
			}
			for _, pair := range []*daggerPair{nil, daggers} {
				sim.batches = nil
				rows, err := e.search(f.start, pair)
				if err != nil {
					t.Fatal(err)
				}
				if rows[0].gear != winner {
					t.Errorf("preset enabled=%t: winner %.1f DPS, want ordinary ranged winner at 130", pair != nil, rows[0].score)
				}
				otherPreset := f.preset
				otherPreset[0] = f.otherHead
				scoredPreset := false
				for _, batch := range sim.batches {
					scoredPreset = scoredPreset || slices.Contains(batch, f.preset)
					if slices.Contains(batch, otherPreset) {
						t.Fatal("preset pair scored outside weapon beam width")
					}
				}
				if scoredPreset != (pair != nil) {
					t.Fatalf("preset enabled=%t: scored on leader=%t", pair != nil, scoredPreset)
				}
			}
		})
	}
}

func TestMutilateSingleHandConflictOnStart(t *testing.T) {
	for _, hand := range []adapter.ItemSlot{adapter.MainHand, adapter.OffHand} {
		t.Run(hand.String(), func(t *testing.T) {
			f := newDaggerFixture(t, daggerCase{pruned: true, pairScore: 80})
			e := f.e
			e.policy.Search.WeaponBeamWidth = 1
			item := e.all.items[hand][f.weak[hand].ItemKey]
			item.Gear.LimitCategory = 7
			e.all.items[0][f.start[0].ItemKey].Gear.LimitCategory = 7
			delete(e.selected.BySlot, otherHand(hand))
			e.selected.BySlot[hand] = []*pool.Item{item}

			winner := f.start
			winner[0], winner[hand] = f.otherHead, f.weak[hand]
			sim := e.sims.(*alternativeSim)
			score := sim.score
			sim.score = func(g loadout) float64 {
				if g == winner {
					return 130
				}
				return score(g)
			}
			daggers := e.all.mutilateDaggers("rogue", f.build)
			if daggers == nil {
				t.Fatal("missing fixture daggers")
			}
			for _, pair := range []*daggerPair{nil, daggers} {
				rows, err := e.search(f.start, pair)
				if err != nil {
					t.Fatal(err)
				}
				if _, kept := e.hands[hand]; kept {
					t.Fatal("expected no hand shortlist after the starting helm conflict")
				}
				if rows[0].gear != winner {
					t.Errorf("preset enabled=%t: winner %.0f DPS, want 130 with the other helm", pair != nil, rows[0].score)
				}
			}
		})
	}
}

func TestMutilateScreenedPromotion(t *testing.T) {
	f := newDaggerFixture(t, daggerCase{weak: true, pairScore: 120})
	var calls []bool
	run, err := searchScreenedBuild(f.build, f.start.equipment(), Metrics{DPS: adapter.Estimate{Mean: 115, Error95: .5}}, func(b config.TalentBuild, local bool) (*buildRun, error) {
		calls = append(calls, local)
		result, _ := f.search(t, b, local)
		return result, nil
	})
	if err != nil || !slices.Equal(calls, []bool{true, false}) || run.report.Screened || run.best != f.preset {
		t.Fatalf("promotion search calls %v, error %v", calls, err)
	}
}
