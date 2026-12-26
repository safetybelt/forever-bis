package search

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"google.golang.org/protobuf/encoding/protojson"
)

const enchantFixturePin = "f93a49063371fca6ffd103c916e86085a5de4e9d"

// Feed the same ordered variants to the publication window and its final
// measured-row selection. An unaudited pin keeps every variant for the control.
func enchantWindowRows(t *testing.T, e *engine, slot adapter.ItemSlot, group selectionGroup) []swapResult {
	t.Helper()

	base := Metrics{DPS: adapter.Estimate{Mean: 120}}
	w := slotWindow{e: e, slot: slot, base: base, tieEdge: base.DPS.Mean, floor: &Metrics{},
		counts: &AlternativesPassCounts{}, twins: newTwinMeasurements(), candidates: map[pool.ItemKey][]loadout{}}
	e.measured[w.winner] = measurement{metrics: base}
	eq := enchantEquivalence{slot, adapter.InactiveWeaponEnchants(e.upstreamPin, e.base, slot)}
	if _, err := w.rankGroup(&group, eq); err != nil {
		t.Fatal(err)
	}
	rows, err := e.measuredSlot(w.winner, slot, w.pair, nil, w.twins, w.candidates)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestInactiveWeaponAlternativeScreens(t *testing.T) {
	const normal = `{"id":31146,"swingSpeed":3}`
	const demon = `{"mobType":"MobTypeDemon"}`
	const satyr = `{"creatureFamily":"CreatureFamilySatyr"}`
	const tank = `,"tanks":[{"type":"Player"}]`
	const crusaderAPL = `,"valueVariables":[{"value":{"numEquippedStatProcItems":{}}}]`
	const knownDemonSpell = `,"valueVariables":[{"value":{"spellIsKnown":{"spellId":{"spellId":13907}}}}]`
	const observedLeech = `,"valueVariables":[{"value":{"spellIsKnown":{"spellId":{"spellId":15290,"tag":20004}}}}]`
	melee := []int32{8217, 912, 0, 2563}
	caster := []int32{36, 803, 912, 1894, 1898, 1900, 8217, 8216, 8721}
	shield := []int32{0, 43, 463, 1704, 7664}
	for _, tc := range []struct {
		name, class, spec, targets, tanks, apl string
		slot                                   adapter.ItemSlot
		options, kept                          []int32
		strongest                              int32
	}{
		{"Warrior retained Revelation", "Warrior", "dpsWarrior", normal, "", "", adapter.MainHand, melee, []int32{8217, 2563}, 0},
		{"Rogue static enchant wins", "Rogue", "rogue", normal, "", "", adapter.OffHand, melee, []int32{8217, 2563}, 2563},
		{"one demon among targets", "Warrior", "dpsWarrior", normal + "," + demon, "", "", adapter.MainHand, melee, []int32{8217, 912, 2563}, 912},
		{"inferred demon", "Warrior", "dpsWarrior", satyr, "", "", adapter.MainHand, melee, []int32{8217, 912, 2563}, 912},
		{"APL sees Smite Demon", "Warrior", "dpsWarrior", normal, "", knownDemonSpell, adapter.MainHand, melee, []int32{8217, 912, 2563}, 912},
		{"Warlock Revelation", "Warlock", "warlock", normal, "", "", adapter.MainHand, caster, []int32{36, 8217, 8216, 8721}, 8217},
		{"Mage observes Crusader", "Mage", "mage", normal, "", crusaderAPL, adapter.MainHand, caster, []int32{36, 1900, 8217, 8216, 8721}, 1900},
		{"Priest observes a derived heal", "Priest", "dpsPriest", normal, "", observedLeech, adapter.MainHand, caster, []int32{36, 1898, 8217, 8216, 8721}, 1898},
		{"Elemental enables melee", "Shaman", "elementalShaman", demon, "", "", adapter.MainHand, caster, caster, 803},
		{"unassigned shield", "Shaman", "elementalShaman", normal, "", "", adapter.OffHand, shield, []int32{0, 7664}, 7664},
		{"incoming melee", "Warrior", "dpsWarrior", normal, tank, "", adapter.OffHand, shield, shield, 1704},
		{"assigned tank without swings", "Warrior", "dpsWarrior", `{"id":31146,"swingSpeed":0}`, tank, "", adapter.OffHand, shield, []int32{0, 7664}, 7664},
		{"unknown encounter AI", "Warrior", "dpsWarrior", `{"id":99999}`, "", "", adapter.OffHand, shield, shield, 1704},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Both suffixes tie for first, with the same displayed enchant.
			items := []*pool.Item{{Gear: &adapter.GearItem{Id: 15278}, SuffixID: 12907}, {Gear: &adapter.GearItem{Id: 15278}, SuffixID: 12918}}
			group := selectionGroup{size: 2, candidates: len(items)}
			for _, it := range items {
				for _, id := range tc.options {
					var g loadout
					g[tc.slot] = piece{it.Key(), id}
					group.variants = append(group.variants, g)
				}
			}
			score := func(g loadout) float64 {
				if tc.strongest != 0 && g[tc.slot].enchant == tc.strongest {
					return 110
				}
				return 100
			}
			e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{tc.slot: items}}, score)
			e.upstreamPin = enchantFixturePin
			e.policy = &config.SearchPolicy{}
			settings := fmt.Sprintf(`{"player":{"class":"Class%s","%s":{},"rotation":{"type":"TypeAPL"%s}},"encounter":{"targets":[%s]}%s}`, tc.class, tc.spec, tc.apl, tc.targets, tc.tanks)
			if err := protojson.Unmarshal([]byte(settings), e.base); err != nil {
				t.Fatal(err)
			}
			sim := e.sims.(*weaponRanking)
			for _, g := range group.variants {
				e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: score(g)}}}
			}
			rows := enchantWindowRows(t, e, tc.slot, group)
			batches := sim.batches
			if len(batches) == 0 || len(batches[0]) != len(items)*len(tc.kept) {
				t.Fatalf("bulk inputs: %v", batches)
			}
			for i, it := range items {
				for j, id := range tc.kept {
					if g := batches[0][i*len(tc.kept)+j]; g[tc.slot] != (piece{it.Key(), id}) {
						t.Fatalf("unexpected input %v", g[tc.slot])
					}
				}
			}
			// Rank the original input to compare both tied rows and their displayed enchants.
			e.upstreamPin = ""
			sim.batches = nil
			control := enchantWindowRows(t, e, tc.slot, group)
			if len(sim.batches) == 0 || !slices.Equal(sim.batches[0], group.variants) {
				t.Fatal("control did not rank all original variants")
			}
			if len(rows) != len(items) || !slices.Equal(rows, control) {
				t.Fatalf("rows %+v, control %+v", rows, control)
			}
			want := tc.strongest
			if want == 0 {
				want = tc.options[0]
			}
			for i, row := range rows {
				if row.gear[tc.slot] != (piece{items[i].Key(), want}) {
					t.Fatalf("selected %v, want suffix %d enchant %d", row.gear[tc.slot], items[i].SuffixID, want)
				}
			}
		})
	}
}

func TestShieldEnchantDuringWindowWidening(t *testing.T) {
	const slot = adapter.OffHand
	shield := fixtureWeapon(t, 1, "OffHand", "Shield")
	held := fixtureWeapon(t, 2, "OffHand", "OffHand")
	group := selectionGroup{size: 1, candidates: 2}
	for _, id := range []int32{43, 0, 463, 1704, 7664} {
		var g loadout
		g[slot] = piece{shield.Key(), id}
		group.variants = append(group.variants, g)
	}
	var other loadout
	other[slot].ItemKey = held.Key()
	group.variants = append(group.variants, other)
	score := func(g loadout) float64 {
		if g == other {
			return 80
		}
		if g[slot].enchant == 7664 {
			return 99.5
		}
		return 100
	}
	// The active enchant screens behind the retained spike and overtakes it
	// at reporting precision. The held item ends the cutoff window.
	precise := func(g loadout) float64 {
		if g[slot].enchant == 7664 {
			return 100.4
		}
		return score(g)
	}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: {shield, held}}}, score)
	sim := e.sims.(*weaponRanking)
	for _, g := range group.variants {
		e.measured[g] = measurement{metrics: Metrics{DPS: adapter.Estimate{Mean: precise(g)}}}
	}
	e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1}}
	e.selection.ScreenMargin = 0
	if err := protojson.Unmarshal([]byte(`{"player":{"class":"ClassWarrior","rotation":{"type":"TypeAPL"}},"encounter":{"targets":[{"id":31146,"swingSpeed":3}]}}`), e.base); err != nil {
		t.Fatal(err)
	}
	control := enchantWindowRows(t, e, slot, group)
	e.upstreamPin = enchantFixturePin
	sim.batches = nil
	rows := enchantWindowRows(t, e, slot, group)
	if len(sim.batches) < 2 {
		t.Fatal("expected the optimized window to widen")
	}
	if !slices.Equal(rows, control) || len(rows) != 1 || rows[0].gear[slot] != (piece{shield.Key(), 7664}) {
		t.Fatalf("selected %v, control %v", rows, control)
	}
}

func TestEquivalentHandEnchantsKeepPartnersAndRangedProcs(t *testing.T) {
	const slot = adapter.MainHand
	eq := enchantEquivalence{slot, map[int32]bool{36: true, 803: true}}
	var gear, want []loadout
	for _, off := range []int32{17067, 19366} {
		for _, wandEnchant := range []int32{0, 803} {
			for _, id := range []int32{36, 803} {
				var g loadout
				g[slot] = piece{pool.ItemKey{ID: 15801}, id}
				g[adapter.OffHand] = piece{ItemKey: pool.ItemKey{ID: off}}
				g[adapter.Ranged] = piece{pool.ItemKey{ID: 278226}, wandEnchant}
				gear = append(gear, g)
				if id == 36 || id == wandEnchant {
					want = append(want, g)
				}
			}
		}
	}
	if got := eq.distinct(gear); !slices.Equal(got, want) {
		t.Fatalf("representatives %v, want %v", got, want)
	}
}

func TestChunkedEnchantTieAndUnauditedPin(t *testing.T) {
	const slot = adapter.MainHand
	it := fixtureWeapon(t, 15801, "MainHand", "Sword")
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: {it}}}, nil)
	e.id = "warlock/enchant-tie"
	e.cfg = config.Ranking{InitialIterations: 50, MaxIterations: 1000, Finalists: 1}
	e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1}}
	pin, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	e.base, _, err = pin.Read("ui/specs/warlock/dps/builds/destro.build.json")
	if err != nil {
		t.Fatal(err)
	}
	e.base.Encounter = &adapter.Encounter{Duration: 10, Targets: []*adapter.Target{{Level: 63}}}
	group := selectionGroup{size: 1, candidates: 1}
	for _, id := range []int32{1898, 803, 36} {
		var g loadout
		g[slot] = piece{it.Key(), id}
		group.variants = append(group.variants, g)
	}
	// The control starts with a chunked one-finalist ranking and widens
	// to settle the tie. The audited pin folds the three variants to one.
	e.selection.ScreenMargin = 0
	session := adapter.SimulationSession{Identity: &adapter.SimIdentity{Fingerprint: "tie fixture"}, Directory: t.TempDir(), MaxCall: 3 * time.Second, BulkPerIteration: time.Millisecond}
	stop, err := session.Install()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if !adapter.BulkNeedsChunks(3, 1, 1) || adapter.BulkNeedsChunks(2, 1, 1) {
		t.Fatal("fixture must cross the chunk boundary")
	}
	e.sims = liveSimulations{}
	control := enchantWindowRows(t, e, slot, group)
	e.upstreamPin = pin.Commit
	rows := enchantWindowRows(t, e, slot, group)
	if len(rows) != 1 || !slices.Equal(rows, control) {
		t.Fatalf("selected %v, full control %v", rows, control)
	}
	if pin.Commit == enchantFixturePin && rows[0].gear[slot].enchant != group.variants[0][slot].enchant {
		t.Fatalf("expected the retained enchant on the measured row, got %v", rows)
	}
}
