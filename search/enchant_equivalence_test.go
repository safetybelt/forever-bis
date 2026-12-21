package search

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/rank"
	"google.golang.org/protobuf/encoding/protojson"
)

const enchantFixturePin = "d4c2819d1c8474b4099ba57435bfe1be149ee515"

func rankEnchantFixture(e *engine, slot adapter.ItemSlot, group selectionGroup) ([]contender, error) {
	eq := enchantEquivalence{slot, adapter.InactiveWeaponEnchants(e.upstreamPin, e.base, slot)}
	return e.rankDistinct(slot, group.variants, group.size, e.rankAlternativeScreen, eq)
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
			rows, err := rankEnchantFixture(e, tc.slot, group)
			if err != nil {
				t.Fatal(err)
			}
			batches := e.sims.(*weaponRanking).batches
			if len(batches) != 1 || len(batches[0]) != len(items)*len(tc.kept) {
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
			control, err := e.rankDistinct(tc.slot, group.variants, len(items), e.rankAlternativeScreen, enchantEquivalence{})
			if err != nil || len(rows) != len(items) || !slices.Equal(rows, control) {
				t.Fatalf("rows %+v, control %+v, error %v", rows, control, err)
			}
		})
	}
}

// The mixed zero-enchant partition favors held items. In the final
// comparison the first shield wins, if a shield-only partition survived.
type shieldScreenSim struct {
	weaponRanking
	partitions []int32
}

func (s *shieldScreenSim) bulk(r rank.Bulk, gear []*adapter.EquipmentSpec) ([]rank.Result, error) {
	const slot = adapter.OffHand
	enchant := gear[0].Items[slot].Enchant
	mixed := slices.ContainsFunc(gear, func(g *adapter.EquipmentSpec) bool { return g.Items[slot].Enchant != enchant })
	if !mixed {
		s.partitions = append(s.partitions, enchant)
	}
	s.score = func(g loadout) float64 {
		score := 100 - float64(g[slot].ID)
		if !mixed && g[slot].ID > 24 {
			score += 100
		}
		return score
	}
	return s.weaponRanking.bulk(r, gear)
}

func TestShieldPartitionRepresentative(t *testing.T) {
	const slot = adapter.OffHand
	group := selectionGroup{size: 4, candidates: 48}
	var items []*pool.Item
	for i := int32(1); i <= 48; i++ {
		options := []int32{0}
		kind := "OffHand"
		if i <= 24 {
			options = []int32{0, 43, 463, 1704}
			kind = "Shield"
		}
		it := fixtureWeapon(t, i, "OffHand", kind)
		items = append(items, it)
		for _, id := range options {
			var g loadout
			g[slot] = piece{it.Key(), id}
			group.variants = append(group.variants, g)
		}
	}
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: items}}, nil)
	e.upstreamPin = enchantFixturePin
	e.policy = &config.SearchPolicy{Search: config.Search{ScreenErrorPct: 1}}
	e.selection.ScreenMargin = 0
	sim := &shieldScreenSim{}
	e.sims = sim
	session := adapter.SimulationSession{Directory: t.TempDir(), MaxCall: 45 * time.Second, BulkPerIteration: time.Millisecond}
	stop, err := session.Install()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	// Without a resolved APL, every original variant competes.
	control, err := rankEnchantFixture(e, slot, group)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sim.partitions, []int32{0, 43, 463, 1704}) {
		t.Fatalf("control partitions: %v", sim.partitions)
	}
	sim.partitions = nil
	if err := protojson.Unmarshal([]byte(`{"player":{"class":"ClassWarrior","rotation":{"type":"TypeAPL"}},"encounter":{"targets":[{"id":31146,"swingSpeed":3}]}}`), e.base); err != nil {
		t.Fatal(err)
	}
	rows, err := rankEnchantFixture(e, slot, group)
	if err != nil || len(rows) != group.size || !slices.Equal(rows, control) || rows[0].gear[slot] != (piece{pool.ItemKey{ID: 1}, 43}) || !slices.Equal(sim.partitions, []int32{0, 43}) {
		t.Fatalf("partitions %v rows %v control %v error %v", sim.partitions, rows, control, err)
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
	// Three inputs exceed this budget, two inputs fit. The real chunked
	// ranker sorts these variants by enchant before breaking the DPS tie.
	session := adapter.SimulationSession{Identity: &adapter.SimIdentity{Fingerprint: "tie fixture"}, Directory: t.TempDir(), MaxCall: 3 * time.Second, BulkPerIteration: time.Millisecond}
	stop, err := session.Install()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if !adapter.BulkNeedsChunks(3, 1, 1) || adapter.BulkNeedsChunks(2, 1, 1) {
		t.Fatal("fixture must cross the chunk boundary")
	}
	e.upstreamPin = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	ranker := e.sims.(*weaponRanking)
	if _, err := rankEnchantFixture(e, slot, group); err != nil {
		t.Fatal(err)
	}
	if len(ranker.batches) != 1 || !slices.Equal(ranker.batches[0], group.variants) {
		t.Fatalf("unaudited pin ranked %v", ranker.batches)
	}
	e.sims = liveSimulations{}
	control, err := rankEnchantFixture(e, slot, group)
	if err != nil {
		t.Fatal(err)
	}
	e.upstreamPin = pin.Commit
	rows, err := rankEnchantFixture(e, slot, group)
	if err != nil || len(rows) != 1 || !slices.Equal(rows, control) {
		t.Fatalf("screen %v, full control %v, error %v", rows, control, err)
	}
	if pin.Commit == enchantFixturePin {
		if rows[0].gear[slot].enchant != 36 || rows[0].score <= 0 {
			t.Fatalf("expected Fiery Blaze on the scored finalist: %v", rows)
		}
		ranker.batches = nil
		e.sims = ranker
		if _, err := rankEnchantFixture(e, slot, group); err != nil {
			t.Fatal(err)
		}
		if len(ranker.batches) != 1 || !slices.Equal(ranker.batches[0], []loadout{rows[0].gear}) {
			t.Fatalf("reduced inputs %v", ranker.batches)
		}
	}
}
