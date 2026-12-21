package search

import (
	"bytes"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestDeterministicDPS(t *testing.T) {
	for _, fast := range []bool{false, true} {
		t.Run(map[bool]string{false: "exhaustive", true: "fast"}[fast], func(t *testing.T) { deterministicDPS(t, fast) })
	}
}
func deterministicDPS(t *testing.T, fast bool) {
	base := new(adapter.Settings)
	if err := protojson.Unmarshal([]byte(`{"player":{"class":"ClassMage","talentsString":"--3","race":"RaceGnome","mage":{"options":{"classOptions":{}}},"distanceFromTarget":20,"rotation":{"type":"TypeAPL","priorityList":[{"action":{"castSpell":{"spellId":{"spellId":10181}}}}]}},"encounter":{"duration":20,"targets":[{"level":63}]}}`), base); err != nil {
		t.Fatal(err)
	}
	db := adapter.LoadItemDatabase()
	var items []*pool.Item
	for _, id := range []int32{10828, 20069} {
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
	s := config.Scenario{UpstreamDirectory: "ui/specs/mage/dps", Alternatives: config.Alternatives{Top: 5, PerSource: 3, ScreenMargin: 2}, Spec: "mage", Role: config.DPS, DefaultRace: race, EligibleRaces: []adapter.Race{race},
		Builds: []config.TalentBuild{{ID: "frost", Settings: base}}}
	if fast {
		s.Builds[0].PresetGear = preset.equipment()
		s.Policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 5, WeaponsPerHand: 2, EffectEnchantsPerSlot: 1, RefineRounds: 4}, Local: config.LocalSearch{Seeds: 1, Rounds: 1, SetCombos: 1, PruningRetries: 1}}
	}
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{adapter.MainHand: items}}
	pc := config.Pruning{WeaponsPerGroup: 24, EffectItemsPerSlot: 8, EffectItemsPerRingOrTrinketSlot: 16, EffectConfirmIterations: 10, EffectScreenErrorPct: 0.5, ItemsPerSlot: 2, ItemsPerRingOrTrinketSlot: 2, SuffixesPerItem: 1, StatWeightIterations: 12}
	rc := config.Ranking{InitialIterations: 10, MaxIterations: 200, TargetErrorPct: 5, Finalists: 2}
	var first []byte
	session := &adapter.SimulationSession{Identity: &adapter.SimIdentity{Fingerprint: "fixture"}, Directory: t.TempDir(), RunID: "warm", MaxCall: time.Hour}
	// Keep the original two independent live searches. The second fills the
	// cache, the third must replay the same JSON without any upstream work.
	hits := 0
	for i := range 3 {
		if i == 1 {
			closeSession, err := session.Install()
			if err != nil {
				t.Fatal(err)
			}
			defer closeSession()
		}
		if i == 2 {
			session.RunID = "replay"
			session.Observe = func(e adapter.CallEvent) {
				if !e.Hit {
					t.Errorf("repeated %s %s", e.Kind, e.Key)
				}
				hits++
			}
		}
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
			checkPublishedLinks(t, r, s)
			for _, entry := range []Item{r.Best.Gear[0], r.Alternatives[adapter.MainHand.String()][0].Item} {
				idx := slices.IndexFunc(items, func(i *pool.Item) bool { return i.Key() == (pool.ItemKey{ID: entry.ID, SuffixID: entry.SuffixID}) })
				candidate := items[idx]
				if !maps.Equal(entry.Stats, candidate.Stats.NamedStats()) || entry.Weapon == nil || entry.Weapon.MinDamage != candidate.Stats.WeaponDamageMin || entry.Weapon.MaxDamage != candidate.Stats.WeaponDamageMax || entry.Weapon.Speed != candidate.Gear.GetWeaponSpeed() {
					t.Fatalf("incorrect published stats for %+v", entry)
				}
			}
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
	if hits == 0 {
		t.Fatal("expected replayed calls")
	}
}

func checkSwaps(t *testing.T, r BuildSearch) {
	t.Helper()
	assertChecks(t, r.checks)
}
func assertChecks(t *testing.T, checks []Check) {
	t.Helper()
	for _, c := range checks {
		if !c.Passed {
			t.Errorf("failed check: %+v", c)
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

func TestZeroDPSBaselineComparison(t *testing.T) {
	for _, tc := range []struct {
		name                                         string
		candidate, candidateError, baseError, margin float64
		pass                                         bool
	}{
		{"clear improvement", 100, 0, 0, 0, false},
		{"at combined margin", 5, 3, 4, 5, true},
		{"outside combined margin", 5.01, 3, 4, 5, false},
		{"equal means", 0, 0, 0, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := Metrics{DPS: adapter.Estimate{Error95: tc.baseError}}
			candidate := Metrics{DPS: adapter.Estimate{Mean: tc.candidate, Error95: tc.candidateError}}
			check := swapCheck(Item{}, compareDPS(candidate, base), 0, tc.candidate)
			if check.Passed != tc.pass || !maps.Equal(check.Numbers, map[string]float64{"winner_dps": 0, "alternative_dps": tc.candidate, "change_dps": tc.candidate, "margin_dps": tc.margin}) {
				t.Fatalf("local optimum: %+v", check)
			}
			if promotes(candidate, base) == tc.pass || difference(candidate, base).Tie != tc.pass {
				t.Fatal("ranking disagrees with the local optimum check")
			}
		})
	}
	// The shared prefix gives a constant gain; the independent errors would mask it.
	base := Metrics{scenario: "fixture", iterations: []float64{0, 0}, DPS: adapter.Estimate{Error95: 100}}
	candidate := Metrics{scenario: "fixture", iterations: []float64{5, 5, 80}, DPS: adapter.Estimate{Mean: 30, Error95: 100}}
	if d := compareDPS(candidate, base); !d.absolute || d.gap != 5 || d.margin != 0 || !promotes(candidate, base) {
		t.Fatalf("paired DPS gain: %+v", d)
	}
}

func TestPairedZeroBaselinePrefix(t *testing.T) {
	base := Metrics{scenario: "fixture", iterations: []float64{0, 0, 600}, DPS: adapter.Estimate{Mean: 200, Samples: 3}}
	candidate := Metrics{scenario: base.scenario, iterations: []float64{100, 100}, DPS: adapter.Estimate{Mean: 100, Samples: 2}}
	race := RaceResult{Race: "RaceGnome", Gear: Set{Metrics: candidate}, Change: difference(candidate, base)}
	data, err := json.Marshal(race)
	if err != nil {
		t.Fatal(err)
	}
	var loaded RaceResult
	if err := json.Unmarshal(data, &loaded); err != nil {
		t.Fatal(err)
	}
	d := compareDPS(candidate, base)
	c := loaded.Change
	if !d.absolute || d.gap != 100 || d.margin != 0 || c.DPSDelta == nil || *c.DPSDelta != 100 || c.Tie || c.DPSPct != 0 || c.ErrorPct != 0 {
		t.Fatalf("paired comparison %+v, serialized %s", d, data)
	}
	if !promotes(candidate, base) || !race.ImprovesDPS(base.DPS.Mean) || !loaded.ImprovesDPS(base.DPS.Mean) {
		t.Fatal("lost the positive paired gain over the zero baseline prefix")
	}
}

func TestDifferenceUsesCommonSeeds(t *testing.T) {
	base := Metrics{DPS: adapter.Estimate{Mean: 100, Error95: 20}, scenario: "mage/fire", iterations: []float64{80, 100, 120}}
	if c := difference(base, base); c.ErrorPct != 0 || c.DPSPct != 0 || !c.Tie {
		t.Fatalf("reference vs itself: %+v", c)
	}
	other := Metrics{DPS: adapter.Estimate{Mean: 110, Error95: 22}, scenario: base.scenario, iterations: []float64{88, 110, 132, 300}}
	if c := difference(other, base); math.Abs(c.DPSPct-10) > 1e-10 || c.ErrorPct > 1e-10 || c.Tie {
		t.Fatalf("proportional paired iterations: %+v", c)
	}
	other.iterations = []float64{90, 108, 132}
	if c := difference(other, base); math.Abs(c.ErrorPct-1.96*math.Sqrt(4.0/3)) > 1e-10 {
		t.Fatalf("paired residuals [2,-2,0]: %+v", c)
	}
	other.scenario = "mage/frost"
	if c := difference(other, base); !c.Tie || math.Abs(c.ErrorPct-math.Hypot(22, 22)) > 1e-10 {
		t.Fatalf("independently seeded builds: %+v", c)
	}
}

func TestPublishedItemLevel(t *testing.T) {
	db := adapter.LoadItemDatabase()
	for _, gear := range db.Items {
		if gear.Name != "Spellweaver's Turban" {
			continue
		}
		item := &pool.Item{Gear: gear}
		c := indexPool(pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{0: {item}}})
		p := piece{ItemKey: item.Key()}
		gear.Ilvl = 10
		if got := c.entry(0, p).Ilvl; got != 63 {
			t.Fatalf("compact item level = %d, want 63", got)
		}
		gear.ScalingOptions = nil
		if got := c.entry(0, p).Ilvl; got != 10 {
			t.Fatalf("standalone item level = %d, want 10", got)
		}
		return
	}
	t.Fatal("pinned database missing Spellweaver's Turban")
}

func TestItemEnchantSpellID(t *testing.T) {
	item := &pool.Item{Gear: &adapter.GearItem{Id: 1}}
	var c catalog
	c.items[0] = map[pool.ItemKey]*pool.Item{item.Key(): item}
	c.enchants[0] = map[int32][]*adapter.Enchant{1: {
		{EffectId: 2, SpellId: 20, ApplySpellIds: []int32{21, 22}},
		{EffectId: 3, SpellId: 30},
	}}
	for effect, want := range map[int32]int32{0: 0, 2: 21, 3: 30} {
		got := c.entry(0, piece{ItemKey: item.Key(), enchant: effect})
		if got.EnchantSpellID != want {
			t.Errorf("enchant %d: got spell %d, want %d", effect, got.EnchantSpellID, want)
		}
	}
}
