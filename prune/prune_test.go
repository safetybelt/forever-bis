package prune

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestExhaustivePreservesCoverageAndMustKeepItems(t *testing.T) {
	head, chest, ring, shoulder := slot(t, "Head"), slot(t, "Chest"), slot(t, "Finger1"), slot(t, "Shoulder")
	item := func(id int32, score float64, gear string) *pool.Item {
		return candidate(t, id, score, gear)
	}
	set := item(9, 10, `{"setId": 80}`)
	unavailableSet := item(13, 1, `{"setId": 81}`)
	alliance := pool.Restriction{Kind: pool.FactionRestriction, Faction: adapter.Alliance}
	horde := pool.Restriction{Kind: pool.FactionSourceRestriction, Faction: adapter.Horde}
	profession := pool.Restriction{Kind: pool.ProfessionRestriction, Profession: "Tailoring"}
	base := []*pool.Item{
		item(1, 100, "{}"), item(2, 83, "{}"), item(3, 82, "{}"),
		item(4, 81, "{}"), item(5, 80, "{}"), item(6, 79, "{}"),
		item(7, 15, `{"itemEffects":[{"buffId":99,"proc":{}}]}`),
		item(8, 14, `{"itemEffects":[{"buffId":99,"onUse":{}}]}`),
		set, item(10, 9, "{}"), item(11, 8, "{}"), item(12, 7, "{}"), unavailableSet,
	}
	base[0].Restrictions = []pool.Restriction{alliance}
	base[1].Restrictions = []pool.Restriction{horde, profession}
	base[2].Restrictions = []pool.Restriction{profession}
	base[4].Sources = []adapter.ItemSource{{Category: adapter.SourceRaid}}
	base[5].Sources = []adapter.ItemSource{{Category: adapter.SourceRaid}, {Category: adapter.SourceCrafted}}
	base[9].UnsimulatedEffect = true
	base[10].Sources = []adapter.ItemSource{{Category: adapter.SourcePvP}}
	base[11].Sources = []adapter.ItemSource{{Category: adapter.SourcePvP}}

	// Item 24 wins only for Alliance. Item 26 wins only for the unknown source.
	shoulders := []*pool.Item{item(23, 100, "{}"), item(24, 90, "{}"), item(25, 80, "{}"), item(26, 70, "{}"), item(27, 60, "{}")}
	shoulders[0].Restrictions = []pool.Restriction{horde}
	shoulders[1].Restrictions = []pool.Restriction{alliance}
	shoulders[3].Restrictions = []pool.Restriction{horde}
	shoulders[4].Restrictions = []pool.Restriction{horde}
	for _, item := range []*pool.Item{shoulders[0], shoulders[1], shoulders[2], shoulders[4]} {
		item.Sources = []adapter.ItemSource{{Category: adapter.SourceDungeon}}
	}
	full := pool.Pool{
		BySlot: map[adapter.ItemSlot][]*pool.Item{
			head: base, chest: {item(14, 3, `{"setId":80}`)},
			adapter.MainHand: {item(15, 10, `{"type":"ItemTypeWeapon"}`), item(16, 1, `{"type":"ItemTypeWeapon"}`)},
			adapter.Ranged: {item(17, 5, `{"type":"ItemTypeRanged","rangedWeaponType":"RangedWeaponTypeBow"}`),
				item(18, 1, `{"type":"ItemTypeRanged","rangedWeaponType":"RangedWeaponTypeGun"}`)},
			ring:     {item(19, 80, "{}"), item(20, 70, "{}"), item(21, 60, "{}"), item(22, 50, "{}")},
			shoulder: shoulders,
		},
		SetBonusPieces: map[int32]int{80: 2, 81: 2},
	}
	cfg := config.Pruning{WeaponsPerGroup: 24, EffectItemsPerSlot: 8, EffectItemsPerRingOrTrinketSlot: 16, EffectConfirmIterations: 10, EffectScreenErrorPct: 0.5, ItemsPerSlot: 1, ItemsPerRingOrTrinketSlot: 3, SuffixesPerItem: 2, StatWeightIterations: 20}
	got := candidates(full, full.PossibleSetItems(), adapter.GearWeights{Stats: []float64{1}}, DPS, cfg)
	for sl, want := range map[adapter.ItemSlot][]int32{
		head: {1, 2, 4, 5, 6, 7, 8, 9, 10, 11}, chest: {14},
		adapter.MainHand: {15, 16}, adapter.Ranged: {17, 18}, ring: {19, 20, 21},
		shoulder: {23, 24, 25, 26},
	} {
		var ids []int32
		for _, item := range got.BySlot[sl] {
			ids = append(ids, item.Key().ID)
		}
		if !slices.Equal(ids, want) {
			t.Errorf("%s = %v, want %v", sl, ids, want)
		}
	}
}

func TestPruningCountsSuffixesOnceAndUsesMetricDirection(t *testing.T) {
	head := slot(t, "Head")
	var items []*pool.Item
	for _, row := range []struct {
		id, suffix int32
		value      float64
	}{
		{1, 2, 95}, {1, 3, 100}, {1, 4, 95}, {1, 5, 94},
		{2, 0, 80}, {3, 0, 17}, {4, 2, 16}, {4, 3, 18}, {4, 4, 15},
	} {
		item := candidate(t, row.id, row.value, "{}")
		item.SuffixID = row.suffix
		item.UnsimulatedEffect = row.id == 4
		items = append(items, item)
	}
	for _, tc := range []struct {
		metric Metric
		want   []pool.ItemKey
	}{
		{TPS, []pool.ItemKey{{ID: 1, SuffixID: 2}, {ID: 1, SuffixID: 3}, {ID: 2}, {ID: 4, SuffixID: 2}, {ID: 4, SuffixID: 3}}},
		{TMI, []pool.ItemKey{{ID: 3}, {ID: 4, SuffixID: 2}, {ID: 4, SuffixID: 4}}},
	} {
		got := pruneSlot(head, items, nil, adapter.GearWeights{Stats: []float64{1}}, tc.metric, 2, 2)
		if !slices.Equal(keys(got), tc.want) {
			t.Errorf("%s = %v, want %v", tc.metric, keys(got), tc.want)
		}
	}
}

func TestPinnedPoolsKeepRequiredCandidates(t *testing.T) {
	upstream, err := adapter.PinnedPresets()
	if err != nil {
		dir, listErr := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/wowsims/forever").Output()
		if listErr != nil {
			t.Fatalf("locate pinned simulator: %v, %v", err, listErr)
		}
		path := strings.TrimSpace(string(dir))
		upstream = adapter.Presets{FS: os.DirFS(path), Commit: filepath.Base(path)}
	}
	catalog, err := config.Load(os.DirFS("../config"), upstream)
	if err != nil {
		t.Fatal(err)
	}
	// This leftover relic exercises a registered class effect absent from the
	// database effect fields. It is eligible only with an explicit override.
	const markOfUrsEndris = 263435
	catalog.ItemOverrides = append(catalog.ItemOverrides, config.ItemOverride{ItemID: markOfUrsEndris, Action: "include"})
	pools, err := pool.Build(catalog, upstream, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range catalog.Scenarios {
		t.Run(scenario.Spec, func(t *testing.T) {
			full := pools[scenario.Spec]
			sets := full.PossibleSetItems()
			weights, err := adapter.MeasureGearWeights(scenario.Spec, scenario.Builds[0].Settings, 6, gearStats(full))
			if err != nil {
				t.Fatal(err)
			}
			if scenario.Role == config.Tank {
				assertCoverage(t, full, sets, weights.TPS, TPS, catalog.Pruning)
				assertCoverage(t, full, sets, weights.TMI, TMI, catalog.Pruning)
			} else {
				pruned := assertCoverage(t, full, sets, weights.DPS, DPS, catalog.Pruning)
				assertPinnedRelevance(t, scenario, full, sets, weights.DPS, catalog.Pruning)
				if scenario.Spec == "feral_cat_druid" {
					if !slices.ContainsFunc(pruned.BySlot[adapter.Ranged], func(item *pool.Item) bool {
						return item.Key().ID == markOfUrsEndris
					}) {
						t.Fatalf("Feral Cat pruned Mark of Urs'endris (%d)", markOfUrsEndris)
					}
				}
			}
		})
	}
}

func assertCoverage(t *testing.T, full pool.Pool, sets map[int32]bool, weights adapter.GearWeights, metric Metric, cfg config.Pruning) pool.Pool {
	t.Helper()
	if !slices.ContainsFunc(weights.Stats, func(weight float64) bool { return weight != 0 }) {
		t.Fatalf("%s has no measured stat weights", metric)
	}
	pruned := candidates(full, sets, weights, metric, cfg)
	dropped := 0
	for sl, all := range full.BySlot {
		kept := make(map[int32]int)
		for _, item := range pruned.BySlot[sl] {
			kept[item.Key().ID]++
		}
		dropped += len(all) - len(pruned.BySlot[sl])
		counts := make(map[int32]int)
		for _, item := range all {
			counts[item.Key().ID]++
		}
		var mustKeep = make(map[int32]bool)
		for _, item := range all {
			id := item.Key().ID
			if sets[id] || item.UnsimulatedEffect || adapter.HasItemEffects(item.Gear) || adapter.IsWeapon(item.Gear) {
				mustKeep[id] = true
			}
		}
		for id := range mustKeep {
			if got, want := kept[id], min(cfg.SuffixesPerItem, counts[id]); got != want {
				t.Errorf("%s %s must-keep item %d has %d candidates, want %d", metric, sl, id, got, want)
			}
		}
		bestByCoverage(t, all, pruned.BySlot[sl], weights, metric, sl)
	}
	if dropped == 0 {
		t.Errorf("%s pool was unchanged", metric)
	}
	return pruned
}

func bestByCoverage(t *testing.T, all, kept []*pool.Item, weights adapter.GearWeights, metric Metric, sl adapter.ItemSlot) {
	t.Helper()
	best := func(items []*pool.Item) map[string]float64 {
		scores := make(map[string]float64)
		for _, item := range items {
			score := weights.Score(sl, item.Gear, item.Stats)
			if metric == TMI {
				score *= -1
			}
			categories := []string{}
			for _, source := range item.Sources {
				categories = append(categories, string(source.Category))
			}
			if len(item.Sources) == 0 {
				categories = append(categories, string(adapter.SourceUnknown))
			}
			if len(item.Restrictions) == 0 {
				categories = append(categories, "unrestricted")
			}
			for _, faction := range []adapter.Faction{adapter.Alliance, adapter.Horde} {
				if !slices.ContainsFunc(item.Restrictions, func(r pool.Restriction) bool {
					return r.Faction != "" && r.Faction != faction
				}) {
					categories = append(categories, string(faction))
				}
			}
			for _, category := range categories {
				if existing, ok := scores[category]; !ok || score > existing {
					scores[category] = score
				}
			}
		}
		return scores
	}
	if !maps.Equal(best(all), best(kept)) {
		t.Errorf("%s %s lost a best source, unrestricted or faction candidate", metric, sl)
	}
}

func slot(t *testing.T, name string) adapter.ItemSlot {
	t.Helper()
	for i := range 32 {
		if slot := adapter.ItemSlot(i); slot.String() == "ItemSlot"+name {
			return slot
		}
	}
	t.Fatalf("unknown item slot %s", name)
	return 0
}

func candidate(t *testing.T, id int32, score float64, input string) *pool.Item {
	t.Helper()
	gear := new(adapter.GearItem)
	if err := protojson.Unmarshal([]byte(input), gear); err != nil {
		t.Fatal(err)
	}
	gear.Id = id
	return &pool.Item{Gear: gear, Stats: adapter.GearStats{Stats: []float64{score}}}
}

func keys(items []*pool.Item) []pool.ItemKey {
	var result []pool.ItemKey
	for _, item := range items {
		result = append(result, item.Key())
	}
	return result
}
