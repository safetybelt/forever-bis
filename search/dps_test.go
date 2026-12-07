package search

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestDeterministicDPS(t *testing.T) {
	base := new(adapter.Settings)
	if err := protojson.Unmarshal([]byte(`{"player":{"class":"ClassMage","race":"RaceGnome","mage":{"options":{"classOptions":{}}},"distanceFromTarget":20,"rotation":{"type":"TypeAPL","priorityList":[{"action":{"castSpell":{"spellId":{"spellId":10181}}}}]}},"encounter":{"duration":20,"targets":[{"level":63}]}}`), base); err != nil {
		t.Fatal(err)
	}
	db := adapter.LoadItemDatabase()
	var items []*pool.Item
	for _, id := range []int32{10828, 12791} {
		idx := slices.IndexFunc(db.Items, func(i *adapter.GearItem) bool { return i.Id == id })
		gear := db.Items[idx]
		item := &pool.Item{Gear: gear, DisplayName: gear.Name}
		var suffix *adapter.RandomSuffix
		if id == 10828 {
			for _, row := range db.RandomSuffixes {
				if row.Id == 13104 {
					suffix = row
					break
				}
			}
			item.SuffixID, item.SuffixName = suffix.Id, suffix.Name
		}
		item.Stats = adapter.StatsForItem(gear, suffix)
		items = append(items, item)
	}
	var preset loadout
	preset[adapter.MainHand] = piece{ItemKey: items[1].Key()}
	base.Player.Equipment = preset.equipment()
	race := base.Player.Race
	s := config.Scenario{Spec: "mage", Role: config.DPS, DefaultRace: race, EligibleRaces: []adapter.Race{race},
		Builds: []config.TalentBuild{{ID: "frost", Settings: base}}}
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{adapter.MainHand: items}}
	pc := config.Pruning{ItemsPerSlot: 2, ItemsPerRingOrTrinketSlot: 2, SuffixesPerItem: 1, StatWeightIterations: 12}
	rc := config.Ranking{InitialIterations: 10, MaxIterations: 200, TargetErrorPct: 5, Finalists: 2}
	var first []byte
	for i := range 2 {
		r, err := DPS(s, full, pc, rc)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = data
		} else if !bytes.Equal(first, data) {
			t.Fatalf("DPS JSON changed on rerun:\n%s\n%s", first, data)
		}
		if len(r.Best.Gear) != 1 || len(r.Alternatives[adapter.MainHand.String()]) != 1 || len(r.Races) != 1 || len(r.Builds) != 1 {
			t.Fatalf("incomplete result %s", data)
		}
		if r.Best.Gear[0].ID == 10828 && r.Best.Gear[0].SuffixID != 13104 {
			t.Fatal("winner lost suffix")
		}
		if r.Best.Metrics.TPS.Samples == 0 || r.Best.Metrics.ManaLeft <= 0 {
			t.Fatalf("missing secondary metrics: %+v", r.Best.Metrics)
		}
		checkSwaps(t, r.BuildSearch)
	}
}

func checkSwaps(t *testing.T, r BuildSearch) {
	t.Helper()
	for slot, options := range r.Alternatives {
		for _, a := range options {
			if a.Change.DPSPct > a.Change.ErrorPct {
				t.Errorf("%s %s beats %s by %g%% ±%g%%", slot, a.Item.Name, r.Build, a.Change.DPSPct, a.Change.ErrorPct)
			}
		}
	}
}

func TestRestrictionOptionsAndBonusThreshold(t *testing.T) {
	a := pool.Restriction{Kind: pool.FactionRestriction, Faction: adapter.Alliance}
	options := []Alternative{
		{Item: Item{ID: 1, Restrictions: []pool.Restriction{{Kind: pool.FactionSourceRestriction, Faction: adapter.Alliance}}}},
		{Item: Item{ID: 2, Restrictions: []pool.Restriction{{Kind: pool.FactionSourceRestriction, Faction: adapter.Horde}}}},
	}
	if r := restrictionOption("head", a, options); r.Best == nil || r.Best.Item.ID != 2 {
		t.Fatalf("wrong faction alternative: %+v", r)
	}
	bonus, err := parseBonus("Bloodvine Garb (3pc)")
	if err != nil || bonus != (bonusLimit{"Bloodvine Garb", 3}) {
		t.Fatalf("unexpected bonus: %+v %v", bonus, err)
	}
}

func TestSecondaryMetricChanges(t *testing.T) {
	base := Metrics{DPS: adapter.Estimate{Mean: 100}, TPS: adapter.Estimate{Mean: 50}, ManaLeft: 20}
	other := Metrics{DPS: base.DPS, TPS: adapter.Estimate{Mean: 75}, ManaLeft: 5, SecondsOOM: 3}
	c := difference(other, base)
	if *c.TPSPct != 50 || *c.ManaLeftPct != -75 || c.SecondsOOMPct != nil || c.SecondsOOM != 3 {
		t.Fatalf("secondary changes: %+v", c)
	}
}
