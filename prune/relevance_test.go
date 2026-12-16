package prune

import (
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
)

func TestRelevanceRules(t *testing.T) {
	cfg := config.Pruning{ItemsPerSlot: 1, ItemsPerRingOrTrinketSlot: 1, SuffixesPerItem: 2, WeaponsPerGroup: 1, EffectItemsPerSlot: 1, EffectItemsPerRingOrTrinketSlot: 2, EffectConfirmIterations: 10, EffectScreenErrorPct: .5, StatWeightIterations: 20,
		ForceKeep: []config.ForcedItem{{ItemID: 110, Spec: "mage", Reason: "fixture"}, {ItemID: 111, Spec: "*", Reason: "fixture"}, {ItemID: 112, Spec: "rogue", Reason: "fixture"}}}
	head, chest, ring := slot(t, "Head"), slot(t, "Chest"), slot(t, "Finger1")
	item := func(id int32, score float64, g string) *pool.Item { return candidate(t, id, score, g) }
	set := `{"setId":12}`
	dead := `{"setId":13}`
	mob := `{"mobTypes":["MobTypeDemon"]}`
	area := `{"areaTypes":[1]}`
	family := `{"creatureFamilies":[1]}`
	proc := `{"procRate":{"rate":1}}`
	items := []*pool.Item{item(101, 10, "{}"), item(101, 9, "{}"), item(101, 8, "{}"), item(102, 7, set), item(103, 0, dead), item(104, 0, mob), item(105, 0, area), item(106, 0, family), item(107, 0, proc), item(108, 0, "{}"), item(109, 0, "{}"), item(110, 0, "{}"), item(111, 0, "{}"), item(112, 0, "{}"), item(113, 1, "{}")}
	for i := 0; i < 3; i++ {
		items[i].SuffixID = int32(i + 1)
	}
	items[9].UnsimulatedEffect = true
	items[10].Sources = []adapter.ItemSource{{Category: adapter.SourceDungeon}}
	items[len(items)-1].Sources = []adapter.ItemSource{{Category: adapter.SourceRaid}}
	ringItems := []*pool.Item{item(131, 9, "{}"), item(132, 0, proc), item(133, 0, proc), item(134, 0, proc)}
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{head: items, chest: {item(120, 10, "{}"), item(121, 0, set), item(122, 0, dead)}, ring: ringItems}, SetBonusPieces: map[int32]int{12: 2, 13: 2}}
	settings := settings(t, `{"encounter":{"targets":[{"mobType":"MobTypeDemon","creatureFamily":1}],"areaTypes":[1]}}`)
	var screened []int32
	fake := func(_ *adapter.Settings, _ pool.Pool, _ adapter.GearWeights, _ Metric, _ adapter.ItemSlot, items []*pool.Item, policy config.Pruning) ([]ScreenResult, error) {
		if policy.EffectScreenErrorPct != .5 {
			t.Fatal(policy.EffectScreenErrorPct)
		}
		var rows []ScreenResult
		for _, i := range items {
			id := i.Gear.Id
			screened = append(screened, id)
			score := 101.0 // 1 point overlaps the combined error margin.
			switch id {
			case 104, 132, 133:
				score = 105
			case 108, 134:
				score = 106
			}
			rows = append(rows, ScreenResult{Key: i.Key(), Value: adapter.Estimate{Mean: score, Error95: 1}, Floor: adapter.Estimate{Mean: 100, Error95: 1}})
		}
		return rows, nil
	}
	got, round, err := Select("mage", settings, full, full.PossibleSetItems(), adapter.GearWeights{Stats: []float64{1}}, DPS, cfg, fake)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int32{103, 104, 105, 106, 107, 108, 121, 122} {
		if !slices.Contains(screened, id) {
			t.Errorf("did not screen %d", id)
		}
	}
	for sl, want := range map[adapter.ItemSlot][]int32{head: {101, 101, 102, 108, 110, 111, 113}, chest: {120, 121}, ring: {131, 132, 134}} {
		var ids []int32
		for _, i := range got.BySlot[sl] {
			ids = append(ids, i.Gear.Id)
		}
		if !slices.Equal(ids, want) {
			t.Errorf("%s got %v want %v", sl, ids, want)
		}
		if n := round.Counts[sl]["force_keep"]; n.Kept != len(want) || n.Dropped != len(full.BySlot[sl])-len(want) {
			t.Fatal(n)
		}
	}
	if got.BySlot[head][1].SuffixID != 2 {
		t.Fatal("wrong surviving suffix")
	}
	assertPinnedRelevance(t, config.Scenario{Spec: "mage", Builds: []config.TalentBuild{{Settings: settings}}}, full, full.PossibleSetItems(), adapter.GearWeights{Stats: []float64{1}}, cfg)
	screened = nil
	_, _, err = Select("mage", nil, full, full.PossibleSetItems(), adapter.GearWeights{Stats: []float64{1}}, DPS, cfg, fake)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int32{104, 105, 106} {
		if slices.Contains(screened, id) {
			t.Errorf("unmatched tag screened %d", id)
		}
	}
}

func TestPassBeyondEffectCap(t *testing.T) {
	head, chest := slot(t, "Head"), slot(t, "Chest")
	cfg := config.Pruning{ItemsPerSlot: 8, SuffixesPerItem: 1, EffectItemsPerSlot: 8}
	for _, rule := range []string{"set", "coverage"} {
		t.Run(rule, func(t *testing.T) {
			full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{}, SetBonusPieces: map[int32]int{12: 2}}
			for id := int32(1); id <= 9; id++ {
				i := candidate(t, id, 0, "{}")
				i.UnsimulatedEffect = true
				full.BySlot[head] = append(full.BySlot[head], i)
			}
			ninth := full.BySlot[head][8]
			if rule == "set" {
				ninth.Gear.SetId = 12
				full.BySlot[chest] = []*pool.Item{candidate(t, 10, 0, `{"setId":12}`)}
			} else {
				ninth.Sources = []adapter.ItemSource{{Category: adapter.SourceDungeon}}
			}
			screen := func(_ *adapter.Settings, _ pool.Pool, _ adapter.GearWeights, _ Metric, _ adapter.ItemSlot, items []*pool.Item, _ config.Pruning) ([]ScreenResult, error) {
				var rows []ScreenResult
				for _, i := range items {
					rows = append(rows, ScreenResult{Key: i.Key(), Confirmation: &adapter.Estimate{Mean: float64(10 - i.Gear.Id)}})
				}
				return rows, nil
			}
			got, round, err := Select("mage", nil, full, full.PossibleSetItems(), adapter.GearWeights{}, DPS, cfg, screen)
			if err != nil {
				t.Fatal(err)
			}
			counts := round.Counts[head]
			if counts["score"].Kept != 0 || counts["effect"].Kept != 8 || counts["effect"].Passed != 9 ||
				counts[rule].Kept != 9 || !got.EffectPass[head][9] || !slices.Contains(got.BySlot[head], ninth) {
				t.Fatalf("ninth item: counts %+v, kept %v", counts, keys(got.BySlot[head]))
			}
			if rule == "set" && (round.Counts[chest]["effect"].Kept != 0 || round.Counts[chest]["set"].Kept != 1) {
				t.Fatalf("set partner: %+v", round.Counts[chest])
			}
		})
	}
}

func TestWeaponAndMetricLimits(t *testing.T) {
	cfg := config.Pruning{ItemsPerSlot: 2, WeaponsPerGroup: 1}
	var rows []*itemRank
	for i, g := range []string{
		`{"type":13,"handType":4,"weaponType":1}`, `{"type":13,"handType":4,"weaponType":1}`,
		`{"type":13,"handType":2,"weaponType":1}`, `{"type":13,"handType":2,"weaponType":1}`,
		`{"type":13,"handType":2,"weaponType":2}`, `{"type":13,"handType":2,"weaponType":2}`,
		`{"type":13,"handType":2,"weaponType":3}`, `{"type":13,"handType":2,"weaponType":4}`,
	} {
		score := float64(6 - i)
		rows = append(rows, &itemRank{item: candidate(t, int32(i+1), score, g), score: score})
	}
	keepScores(adapter.MainHand, rows, cfg)
	var reasons []string
	for _, r := range rows {
		reasons = append(reasons, r.reason)
	}
	if !slices.Equal(reasons, []string{"score", "score", "score", "score", "weapon", "", "", ""}) {
		t.Fatal(reasons)
	}
	var measured []ScreenResult
	for i, r := range rows {
		measured = append(measured, ScreenResult{Key: r.item.Key(), Value: adapter.Estimate{Mean: float64(100 - i), Error95: 1}, Floor: adapter.Estimate{Mean: 100, Error95: 1}})
	}
	applyScreen(rows, measured, TMI, 1)
	for i, r := range rows {
		if r.passed != (i >= 2) {
			t.Errorf("row %d passed %v", i, r.passed)
		}
	}
}

// The real-pool contract uses actual measured DPS weights and a fixed screen.
// Real effect magnitudes are exercised against the published run in the nightly check.
func assertPinnedRelevance(t *testing.T, s config.Scenario, full pool.Pool, sets map[int32]bool, weights adapter.GearWeights, cfg config.Pruning) {
	t.Helper()
	current := s.Builds[0].Settings
	enc := adapter.EncounterTags(current.GetEncounter())
	var provisional pool.Pool
	passes := map[adapter.ItemSlot]map[int32]bool{}
	screen := func(_ *adapter.Settings, initial pool.Pool, _ adapter.GearWeights, _ Metric, slot adapter.ItemSlot, items []*pool.Item, _ config.Pruning) ([]ScreenResult, error) {
		provisional = initial
		passes[slot] = map[int32]bool{}
		var rows []ScreenResult
		for _, i := range items {
			if !adapter.HasSimulatedEffect(i.Gear) && !i.UnsimulatedEffect && !sets[i.Gear.Id] && !adapter.ConditionalTags(i.Gear).Matches(enc) {
				t.Fatalf("item %d has no matching effect", i.Gear.Id)
			}
			rows = append(rows, ScreenResult{Key: i.Key(), Value: adapter.Estimate{Mean: float64(i.Gear.Id % 2)}})
			passes[slot][i.Gear.Id] = i.Gear.Id%2 == 1
		}
		return rows, nil
	}
	got, _, err := Select(s.Spec, current, full, sets, weights, DPS, cfg, screen)
	if err != nil {
		t.Fatal(err)
	}
	if provisional.BySlot == nil {
		t.Fatal("expected the pinned scenario to screen candidates")
	}
	for slot, items := range provisional.BySlot {
		byGroup := map[adapter.WeaponGroup]int{}
		seen := map[int32]bool{}
		for _, i := range items {
			if !seen[i.Gear.Id] && adapter.IsWeapon(i.Gear) {
				byGroup[adapter.GroupWeapon(i.Gear)]++
				seen[i.Gear.Id] = true
			}
		}
		for group, n := range byGroup {
			if n > cfg.WeaponsPerGroup {
				t.Errorf("%s group %+v: %d weapon IDs", slot, group, n)
			}
		}
	}
	relevantSets := map[setKey]bool{}
	positive := map[adapter.ItemSlot]map[int32]bool{}
	for sl, items := range full.BySlot {
		positive[sl] = map[int32]bool{}
		for _, i := range items {
			if weights.Score(sl, i.Gear, i.Stats) > 0 {
				positive[sl][i.Gear.Id] = true
			}
			if sets[i.Gear.Id] && (positive[sl][i.Gear.Id] || passes[sl][i.Gear.Id]) {
				relevantSets[setOf(i)] = true
			}
		}
	}
	for slot, items := range got.BySlot {
		for _, i := range items {
			id := i.Gear.Id
			forced := slices.ContainsFunc(cfg.ForceKeep, func(f config.ForcedItem) bool {
				return f.ItemID == id && (f.Spec == "*" || f.Spec == s.Spec)
			})
			// A relevant coverage pick also has a positive score or a screen pass.
			relevantSetPiece := sets[id] && relevantSets[setOf(i)]
			if !positive[slot][id] && !passes[slot][id] && !relevantSetPiece && !forced {
				t.Errorf("%s unjustified item %d", slot, i.Gear.Id)
			}
		}
	}
}
