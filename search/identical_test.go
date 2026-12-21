package search

import (
	"encoding/json"
	"math"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	pb "google.golang.org/protobuf/proto"
)

func TestIdenticalMemberSelection(t *testing.T) {
	const slot = adapter.MainHand
	alliance := []pool.Restriction{{Kind: pool.FactionRestriction, Faction: adapter.Alliance}}
	horde := []pool.Restriction{{Kind: pool.FactionRestriction, Faction: adapter.Horde}}
	var items []*pool.Item
	var options []Alternative
	add := func(id, suffix int32, score float64, source adapter.SourceCategory, restrictions []pool.Restriction, weapon string) Item {
		i := Item{Stats: map[string]float64{"StatStrength": float64(id)}, Weapon: &Weapon{Speed: 2, MinDamage: float64(id), MaxDamage: 20}, ID: id, SuffixID: suffix, Slot: slot.String(), WeaponType: weapon, Sources: []adapter.ItemSource{{Category: source}}, Restrictions: restrictions}
		items = append(items, &pool.Item{Gear: &adapter.GearItem{Id: id}, SuffixID: suffix, Sources: i.Sources, Restrictions: restrictions})
		options = append(options, Alternative{Item: i, Metrics: Metrics{DPS: adapter.Estimate{Mean: score}}})
		return i
	}
	best := add(1, 0, 100, adapter.SourceRaid, alliance, "Sword")
	options = nil
	add(7, 0, 100, adapter.SourceVendor, nil, "Mace")
	add(4, 0, 95, adapter.SourcePvP, nil, "Sword")
	add(3, 0, 95, adapter.SourceQuest, horde, "Axe")
	add(8, 2, 95, adapter.SourceRaid, nil, "Mace")
	add(8, 1, 95, adapter.SourceRaid, nil, "Mace")
	add(9, 0, math.Nextafter(95, 0), adapter.SourceRaid, alliance, "Fist")
	add(10, 0, 90, adapter.SourceRaid, alliance, "Sword")
	add(11, 0, 89, adapter.SourceQuest, horde, "Sword")
	add(12, 0, 88, adapter.SourceQuest, horde, "Sword")
	add(13, 0, 87, adapter.SourcePvP, alliance, "Axe")
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: items}}, nil)
	e.selection = config.Alternatives{Top: 2, PerSource: 1}
	r := BuildSearch{Best: Set{Gear: []Item{best}, Metrics: Metrics{DPS: adapter.Estimate{Mean: 100}}}, Alternatives: map[string][]Alternative{}}
	for i := range options {
		options[i].Change = difference(options[i].Metrics, r.Best.Metrics)
	}
	e.publishSlot(&r, slot, items[0], options, loadout{})
	rows := r.Alternatives[slot.String()]
	var ids []int32
	for _, r := range rows {
		ids = append(ids, r.Item.ID)
	}
	if !slices.Equal(ids, []int32{8, 9, 11}) {
		t.Fatalf("grouped rows %v", ids)
	}
	if rows[0].Item.SuffixID != 1 || !reflect.DeepEqual(rows[0].Item.Identical, []IdenticalItem{member(options[2].Item), member(options[1].Item), member(options[3].Item)}) {
		t.Fatalf("representative or sorted members: %+v", rows[0].Item)
	}
	for _, m := range append(slices.Clone(rows[0].Item.Identical), r.Best.Gear[0].Identical...) {
		if m.Stats["StatStrength"] != float64(m.ID) || m.Weapon == nil || m.Weapon.MinDamage != float64(m.ID) {
			t.Fatalf("member lacks its own stats or weapon: %+v", m)
		}
	}
	if best := r.Best.Gear[0]; best.ID != 1 || len(best.Identical) != 1 || best.Identical[0].ID != 7 {
		t.Fatalf("BiS %+v", best)
	}
	if opt := r.Restricted[0].Best; opt == nil || opt.Item.ID != 7 || opt.Change.DPSPct != 0 {
		t.Fatalf("best without %+v", opt)
	}
}

func TestIdenticalKeyKeepsEveryPublishedMeasurement(t *testing.T) {
	base := Alternative{Item: Item{Enchant: 1}, Metrics: Metrics{scenario: "winner", DPS: adapter.Estimate{Mean: 100, Error95: 1, Samples: 200}, TPS: adapter.Estimate{Mean: 80, Error95: 2, Samples: 200}}}
	diff := func(v float64) float64 { return math.Nextafter(v, math.Inf(1)) }
	for name, alter := range map[string]func(*Alternative){
		"seed":             func(a *Alternative) { a.Metrics.scenario = "other" },
		"dps":              func(a *Alternative) { a.Metrics.DPS.Mean = diff(a.Metrics.DPS.Mean) },
		"dps error":        func(a *Alternative) { a.Metrics.DPS.Error95 = diff(a.Metrics.DPS.Error95) },
		"dps samples":      func(a *Alternative) { a.Metrics.DPS.Samples++ },
		"tps":              func(a *Alternative) { a.Metrics.TPS.Mean = diff(a.Metrics.TPS.Mean) },
		"tps error":        func(a *Alternative) { a.Metrics.TPS.Error95 = diff(a.Metrics.TPS.Error95) },
		"tps samples":      func(a *Alternative) { a.Metrics.TPS.Samples++ },
		"tmi":              func(a *Alternative) { a.Metrics.TMI = &adapter.Estimate{} },
		"chance of death":  func(a *Alternative) { a.Metrics.ChanceOfDeath = new(float64) },
		"mana signed zero": func(a *Alternative) { a.Metrics.ManaLeft = math.Copysign(0, -1) },
		"mana samples":     func(a *Alternative) { a.Metrics.ManaSamples++ },
		"oom":              func(a *Alternative) { a.Metrics.SecondsOOM = diff(0) },
		"precision":        func(a *Alternative) { a.Metrics.MetPrecision = true },
		"enchant":          func(a *Alternative) { a.Item.Enchant++ },
		"partner":          func(a *Alternative) { a.PairedWith = &Item{ID: 7} },
		"paired error":     func(a *Alternative) { a.Change.ErrorPct = diff(0) },
		"paired change":    func(a *Alternative) { a.Change.DPSPct = diff(0) },
	} {
		t.Run(name, func(t *testing.T) {
			a := base
			alter(&a)
			if identicalKey(a) == identicalKey(base) {
				t.Fatal("merged different measurements")
			}
		})
	}
	a, b := base, base
	a.Metrics.TMI = &adapter.Estimate{Mean: 1}
	b.Metrics.TMI = &adapter.Estimate{Mean: diff(1)}
	if identicalKey(a) == identicalKey(b) {
		t.Fatal("merged different tank TMI")
	}
	a.PairedWith = &Item{ID: 12, SuffixID: 1, Enchant: 7}
	b = a
	b.PairedWith = &Item{ID: 12, SuffixID: 1, Enchant: 8}
	if identicalKey(a) == identicalKey(b) {
		t.Fatal("merged differently enchanted partners")
	}
}

func TestIdenticalScreenCountsDistinctScores(t *testing.T) {
	const slot = adapter.MainHand
	var items []*pool.Item
	group := selectionGroup{size: 2}
	scores := map[int32]float64{}
	for i, score := range []float64{100, 100, 100, 100, 95, 90, 80, 70, 60, 50, 40, 30} {
		it := &pool.Item{Gear: &adapter.GearItem{Id: int32(i + 1)}}
		scores[it.Gear.Id] = score
		items = append(items, it)
		var g loadout
		g[slot] = piece{ItemKey: it.Key()}
		group.variants = append(group.variants, g)
	}
	group.candidates = len(items)
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: items}}, func(g loadout) float64 { return scores[g[slot].ID] })
	e.selection = config.Alternatives{Top: 2}
	e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1}}
	base := Metrics{DPS: adapter.Estimate{Mean: 110}}
	e.measured[loadout{}] = measurement{metrics: base}
	for _, g := range group.variants {
		e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: scores[g[slot].ID]}}}
	}
	w := slotWindow{e: e, slot: slot, base: base, tieEdge: 110, floor: &Metrics{}, counts: &AlternativesPassCounts{}, twins: newTwinMeasurements(), candidates: map[pool.ItemKey][]loadout{}}
	if _, err := w.rankGroup(&group, enchantEquivalence{}); err != nil {
		t.Fatal(err)
	}
	for _, g := range group.variants {
		if got, want := slices.Contains(w.candidates[g[slot].ItemKey], g), scores[g[slot].ID] >= 95; got != want {
			t.Errorf("score %v selected %v, want %v", scores[g[slot].ID], got, want)
		}
	}
}

type countedMeasurements struct {
	liveSimulations
	calls int
}

func (c *countedMeasurements) loadout(id string, s *adapter.Settings, r config.Ranking) (adapter.DPSMeasurement, error) {
	c.calls++
	return c.liveSimulations.loadout(id, s, r)
}

func warriorPool(t *testing.T) (config.Scenario, catalog) {
	t.Helper()
	up, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(os.DirFS("../config"), up)
	if err != nil {
		t.Fatal(err)
	}
	scenario := c.Scenarios[slices.IndexFunc(c.Scenarios, func(s config.Scenario) bool { return s.Spec == "dps_warrior" })]
	c.Scenarios = []config.Scenario{scenario}
	pools, err := pool.Build(c, up, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	return scenario, indexPool(pools[scenario.Spec])
}

func TestRecordTwinsShareRealSim(t *testing.T) {
	scenario, all := warriorPool(t)
	b := scenario.Builds[0]
	counter := &countedMeasurements{}
	e := engine{all: &all, id: scenario.Spec + "/" + b.ID, base: b.Settings, sims: counter, cfg: config.Ranking{MaxIterations: 50, TargetErrorPct: 0.2}, measured: map[loadout]measurement{}}
	const slot adapter.ItemSlot = 7 // waist
	g := fromProto(b.PresetGear)
	// The winner and its only alternative wear the same enchant. Exercise
	// the production finalist path using the two real upstream records.
	first, second := pool.ItemKey{ID: 19087}, pool.ItemKey{ID: 19091}
	g[slot].ItemKey = first
	winner := g
	e.selected.BySlot = map[adapter.ItemSlot][]*pool.Item{slot: {all.items[slot][first], all.items[slot][second]}}
	e.screened = make(map[adapter.ItemSlot]map[pool.ItemKey]bool)
	e.all.enchants[slot] = nil
	e.policy = scenario.Policy
	e.selection = scenario.Alternatives
	if _, err := e.measure(winner); err != nil {
		t.Fatal(err)
	}
	rows, err := e.slotAlternatives(winner, slot, nil)
	if err != nil || len(rows) != 1 || rows[0].gear[slot].ItemKey != second {
		t.Fatalf("belt swap %v, %v", rows, err)
	}
	g = rows[0].gear
	shared := e.measured[g]
	if counter.calls != 1 {
		t.Fatalf("simmed twins %d times", counter.calls)
	}
	delete(e.measured, g)
	actual, err := e.measure(g)
	if err != nil || !reflect.DeepEqual(shared, actual) {
		t.Fatalf("shared twin differs from direct sim: %v", err)
	}
	// A different enchant needs a new measurement.
	twins := newTwinMeasurements()
	if _, err := twins.measure(&e, slot, all.items[slot][second], g); err != nil {
		t.Fatal(err)
	}
	g[slot].enchant = 0
	if g[slot].enchant == fromProto(b.PresetGear)[slot].enchant {
		g[slot].enchant = 1
	}
	if _, err := twins.measure(&e, slot, all.items[slot][g[slot].ItemKey], g); err != nil || counter.calls != 3 {
		t.Fatalf("different enchant shared: calls=%d err=%v", counter.calls, err)
	}
}

func TestTwinRecordEligibility(t *testing.T) {
	base := &adapter.GearItem{Id: 19087, Ilvl: 60}
	key, err := twinRecord(&pool.Item{Gear: base})
	if key == "" || err != nil {
		t.Fatal("eligible twin rejected")
	}
	for name, alter := range map[string]func(*pool.Item){
		"unsimulated": func(i *pool.Item) { i.UnsimulatedEffect = true },
		"set id":      func(i *pool.Item) { i.Gear.SetId = 1 },
		"set name":    func(i *pool.Item) { i.Gear.SetName = "Set" },
		"effect":      func(i *pool.Item) { i.Gear.Id = 11815 },
		"ilvl":        func(i *pool.Item) { i.Gear.Ilvl++ },
		"icon":        func(i *pool.Item) { i.Gear.Icon = "different" },
	} {
		t.Run(name, func(t *testing.T) {
			i := &pool.Item{Gear: pb.CloneOf(base)}
			alter(i)
			got, err := twinRecord(i)
			ineligible := name != "ilvl" && name != "icon"
			if err != nil || got == key || (got == "") != ineligible {
				t.Fatalf("unsafe twin key for %s", name)
			}
		})
	}
}
func TestIdenticalGroupConsumesEveryEligibleQuota(t *testing.T) {
	const slot = adapter.MainHand
	sides := []adapter.Faction{adapter.Alliance, adapter.Horde, adapter.Horde}
	sources := []adapter.SourceCategory{adapter.SourceRaid, adapter.SourceQuest, adapter.SourceQuest}
	var items []*pool.Item
	var rows []Alternative
	for i, side := range sides {
		item := &pool.Item{Gear: &adapter.GearItem{Id: int32(i + 1)}, Restrictions: []pool.Restriction{{Kind: pool.FactionRestriction, Faction: side}}, Sources: []adapter.ItemSource{{Category: sources[i]}}}
		items = append(items, item)
		score := 90.0
		if i == 2 {
			score = 80
		}
		rows = append(rows, Alternative{Item: Item{ID: item.Gear.Id, Restrictions: item.Restrictions, Sources: item.Sources}, Metrics: Metrics{DPS: adapter.Estimate{Mean: score}}})
	}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: items}}, nil)
	e.selection = config.Alternatives{Top: 1, PerSource: 1}
	r := BuildSearch{Alternatives: map[string][]Alternative{}}
	e.publishSlot(&r, slot, nil, rows, loadout{})
	if got := r.Alternatives[slot.String()]; len(got) != 1 || got[0].Item.ID != 1 || len(got[0].Item.Identical) != 1 || got[0].Item.Identical[0].ID != 2 {
		t.Fatalf("quota counted members separately: %+v", got)
	}
}

func TestFiveDistinctAlternativesFillPanel(t *testing.T) {
	const slot = adapter.MainHand
	var items []*pool.Item
	var rows []Alternative
	for i, score := range []float64{99, 99, 99, 99, 99, 99, 98, 97, 96, 95, 94} {
		item := &pool.Item{Gear: &adapter.GearItem{Id: int32(i + 1)}, Sources: []adapter.ItemSource{{Category: adapter.SourceRaid}}}
		items = append(items, item)
		rows = append(rows, Alternative{Item: Item{ID: item.Gear.Id, Sources: item.Sources}, Metrics: Metrics{DPS: adapter.Estimate{Mean: score}}})
	}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: items}}, nil)
	r := BuildSearch{Alternatives: map[string][]Alternative{}}
	e.publishSlot(&r, slot, nil, rows, loadout{})
	got := r.Alternatives[slot.String()]
	if len(got) != 5 || len(got[0].Item.Identical) != 5 || got[4].Item.ID != 10 {
		t.Fatalf("top five %+v", got)
	}
}

// Keep the upstream probe reproducible on the same build, equipment and pin.
func TestWarriorIdenticalBulkScores(t *testing.T) {
	scenario, all := warriorPool(t)
	var result struct {
		Best  struct{ Gear []Item }
		Build string
	}
	data, err := os.ReadFile("../results/runs/49049353616/specs/dps_warrior/dps.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	start, err := loadoutFromSet(Set{Gear: result.Best.Gear})
	if err != nil {
		t.Fatal(err)
	}
	build := scenario.Builds[slices.IndexFunc(scenario.Builds, func(b config.TalentBuild) bool { return b.ID == result.Build })]
	// The historical winner wore the now-excluded Battle Chicken. Use its
	// first published alternative, Heart of Wyrmthalak, for all eight weapons.
	for slot, item := range start {
		if item.ID == 10725 {
			start[slot].ID = 22321
		}
	}
	e := engine{all: &all, id: scenario.Spec + "/" + build.ID, base: build.Settings, policy: scenario.Policy,
		cfg: config.Ranking{InitialIterations: 50, MaxIterations: 10000, Finalists: 1}, sims: liveSimulations{}}
	ids := []int32{272452, 272592, 272597, 272600, 272693, 272839, 272844, 272847}
	var candidates []loadout
	for _, id := range ids {
		g := start
		g[adapter.MainHand].ID = id
		if all.items[adapter.MainHand][g[adapter.MainHand].ItemKey] == nil {
			t.Fatalf("main hand %d absent from Warrior pool", id)
		}
		candidates = append(candidates, g)
	}
	rows, err := e.rankAlternativeScreen(candidates, int32(len(candidates)))
	if err != nil || len(rows) != len(ids) {
		t.Fatalf("upstream returned %d weapons, %v", len(rows), err)
	}
	for _, row := range rows {
		t.Logf("%d: %.15f DPS (%016x)", row.gear[adapter.MainHand].ID, row.score, math.Float64bits(row.score))
		if math.Float64bits(row.score) != math.Float64bits(rows[0].score) {
			t.Fatal("equal weapons received different screened scores")
		}
	}
}
