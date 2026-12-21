package results

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/search"
	pb "google.golang.org/protobuf/proto"
)

var updateSite = flag.Bool("update-site-fixtures", false, "write assembled site fixtures")

var fixtureCatalog = sync.OnceValues(func() (*config.Catalog, error) {
	dir, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/wowsims/forever").Output()
	if err != nil {
		return nil, err
	}
	checkout := strings.TrimSpace(string(dir))
	return config.Load(os.DirFS("../config"), adapter.Presets{FS: os.DirFS(checkout), Commit: filepath.Base(checkout)})
})

func fixtureScenario(t *testing.T, spec string) config.Scenario {
	t.Helper()
	c, err := fixtureCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range c.Scenarios {
		if s.Spec == spec {
			return s
		}
	}
	t.Fatalf("no fixture scenario for %s", spec)
	return config.Scenario{}
}

func TestSiteFixtures(t *testing.T) {
	input := fixtureAssembly(t)
	var err error
	input.Catalog, err = fixtureCatalog()
	if err != nil {
		t.Fatal(err)
	}
	input.Metadata.UpstreamCommit = input.Catalog.Scenarios[0].FightProfileProvenance.UpstreamCommit
	input.KnownIssues = map[string][]string{"mage": {"This sim is in ALPHA and its results may change.", "Spell resistance is not fully modeled."}}
	for _, name := range []string{"dps-only", "with-tanks"} {
		if name == "with-tanks" {
			// This recorded fixture predates the canonical fight-length change.
			archived := *input.Catalog
			archived.Scenarios = slices.Clone(archived.Scenarios)
			for i := range archived.Scenarios {
				s := &archived.Scenarios[i]
				if s.Role != config.DPS {
					continue
				}
				s.FightProfileVersion, s.FixedTierSeconds = "raid-v3", []int{180, 420}
				s.Builds = slices.Clone(s.Builds)
				for j := range s.Builds {
					b := &s.Builds[j]
					b.Settings = pb.CloneOf(b.Settings)
					b.Settings.Encounter.Duration = 300
				}
			}
			input.Catalog = &archived
		}
		lists := map[listKey]search.Result{}
		for index, scenario := range input.Catalog.Scenarios {
			if scenario.Role == config.Tank && name == "dps-only" {
				continue
			}
			for _, list := range listsFor(scenario.Role) {
				r := fixtureResult(t, scenario.Spec, list, 4)
				// The recorded site fixture uses these list-wide limits.
				switch list {
				case TankThreat:
					*r.Best.Constraints.TMIMax = 46
				case TankSurvival:
					*r.Best.Constraints.TPSMin = 150
				}
				r.Race = scenario.DefaultRace.String()
				build := scenario.Builds[0]
				r.Build, r.Builds[0].ID, r.Builds[0].Name, r.Builds[0].Purpose = build.ID, build.ID, build.Name, build.Purpose
				r.Races[0].Race = r.Race
				if scenario.Spec == "mage" {
					enrichMageFixture(&r, name == "with-tanks")
				} else if list == DPS {
					// Paired scores exercise shared ranks as well as different tiers.
					r.Best.Metrics.DPS.Mean = 110 - float64(index/2)*4
					r.Builds[0].Best = r.Best
					r.Races[0].Gear = r.Best
					r.Restricted[0].Best.Metrics = r.Best.Metrics
				}
				if scenario.Spec == "rogue" {
					best := &r.Best.Gear[0]
					best.Identical = []search.IdenticalItem{{ItemAppearance: adapter.ItemAppearance{Quality: "rare", Icon: "inv_helmet_03"}, Stats: map[string]float64{"StatStamina": 14}, ID: 23, Name: "Outrider Crown", ArmorType: "ArmorTypeLeather", Sources: []adapter.ItemSource{{Category: adapter.SourcePvP}}, Restrictions: []pool.Restriction{{Kind: pool.FactionRestriction, Faction: adapter.Horde}}}}
					row := *r.Restricted[0].Best
					row.Item.Name = "Keeper Cap"
					row.Item.Identical = []search.IdenticalItem{{ItemAppearance: adapter.ItemAppearance{Quality: "rare", Icon: "inv_helmet_03"}, Stats: map[string]float64{"StatStamina": 18}, ID: 24, Name: "Scout Cap", ArmorType: "ArmorTypeLeather", Sources: []adapter.ItemSource{{Category: adapter.SourceQuest}}, Restrictions: []pool.Restriction{{Kind: pool.FactionRestriction, Faction: adapter.Horde}}}}
					r.Alternatives[best.Slot] = []search.Alternative{row}
				}
				if scenario.Spec == "mage" || scenario.Role == config.Tank {
					addPickerFixture(&r, scenario, list)
				}
				if name == "dps-only" {
					for _, b := range scenario.Builds {
						switch b.ID {
						case "affliction-wrack", "subtlety-death-mark", "assassination-mutilate":
							race := r.Races[0]
							race.ChangeFromBiS = &r.Builds[0].Change
							r.Builds = append(r.Builds, search.BuildResult{
								ID: b.ID, Name: b.Name, Purpose: b.Purpose, Screened: b.ID == "assassination-mutilate",
								Best: r.Best, Change: r.Builds[0].Change,
								BuildComparison: &search.BuildComparison{
									Alternatives: r.Alternatives, AlternativeSlots: r.AlternativeSlots, Restricted: r.Restricted,
									Ties: []search.Set{r.Best}, Races: []search.RaceResult{race},
								},
							})
						}
					}
				}
				if scenario.Spec == "rogue" || scenario.Spec == "mage" {
					r.StatWeights = search.StatWeights{"dps": {"StatStamina": {Weight: 2, Error: .1}, "StatCritRating": {Weight: 1, Error: 1}, "StatArmor": {Weight: -1}, "StatStrength": {Weight: 1}, "PseudoStatMainHandDps": {Weight: 3}, "PseudoStatOffHandDps": {Weight: 1}, "PseudoStatRangedDps": {Weight: .5}}}
				}
				if scenario.Role == config.Tank {
					r.StatWeights = search.StatWeights{"tps": {"StatStrength": {Weight: 2, Error: .2}}, "tmi": {"StatStamina": {Weight: -2, Error: .3}}}
				}
				for i := range r.Builds {
					r.Builds[i].StatWeights = r.StatWeights
					if scenario.Spec == "mage" && r.Builds[i].ID != r.Build {
						r.Builds[i].StatWeights = search.StatWeights{"dps": {"StatCritRating": {Weight: 2}}}
					}
				}
				applyFixtureBuilds(t, &r, scenario)
				if list == TankThreat {
					setTierFixtureThreat(&r)
				}
				if list == DPS {
					addDurationFixture(t, &r, scenario)
				}
				lists[listKey{scenario.Spec, list}] = r
			}
		}
		input.Metadata.RunID = "sample-" + name
		input.Inputs = []string{fixtureInput(t, true, lists)}
		input.Output = t.TempDir()
		if err := Assemble(input); err != nil {
			t.Fatal(err)
		}
		generated := checkTree(t, input.Output)
		dest := filepath.Join("../site/fixtures", name)
		for file, data := range generated {
			if strings.HasPrefix(file, "runs/") {
				delete(generated, file)
				continue
			}
			if *updateSite {
				if err := writeFile(dest, file, data); err != nil {
					t.Fatal(err)
				}
			}
		}
		committed := checkTree(t, dest)
		if len(committed) != len(generated) {
			t.Fatalf("%s fixture file count differs: got %d, want %d", name, len(committed), len(generated))
		}
		for file, want := range generated {
			if !bytes.Equal(committed[file], want) {
				t.Errorf("%s/%s is stale; regenerate with -update-site-fixtures", name, file)
			}
		}
		input.Previous = input.Output
		input.Metadata.Timestamp = input.Metadata.Timestamp.Add(24 * time.Hour)
	}
}

// The fixture's tank comparisons use the same two reference sets as composition:
// the build's searched race for change, and the published winner for change_from_bis.
func fixtureTankChange(measured, base search.Metrics, list List) search.Change {
	pct := func(value, baseline float64) float64 { return 100 * (value/baseline - 1) }
	tps := pct(measured.TPS.Mean, base.TPS.Mean)
	tmi := pct(measured.TMI.Mean, base.TMI.Mean)
	death := *measured.ChanceOfDeath - *base.ChanceOfDeath
	score, baseline := measured.TPS, base.TPS
	if list == TankSurvival {
		score, baseline = *measured.TMI, *base.TMI
	}
	margin := math.Hypot(score.Error95, baseline.Error95)
	return search.Change{
		DPSPct: pct(measured.DPS.Mean, base.DPS.Mean), TPSPct: &tps, TMIPct: &tmi,
		DeathChanceDelta: &death, ErrorPct: 100 * margin / baseline.Mean,
		Tie: math.Abs(score.Mean-baseline.Mean) <= margin,
	}
}

// Distinct fixed-race scores expose selection mistakes across specs and builds.
// The Warrior's raw 180 would lead the ranking, but exceeds the shared ceiling.
func setTierFixtureThreat(r *search.Result) {
	measure := func(rows []search.RaceResult, race string, tps, tmi, death float64, baseline search.Metrics) {
		for i := range rows {
			row := &rows[i]
			if row.Race != race {
				continue
			}
			m := &row.Gear.Metrics
			m.TPS.Mean = tps
			estimate := *m.TMI
			estimate.Mean = tmi
			m.TMI, m.ChanceOfDeath = &estimate, &death
			row.Change = fixtureTankChange(*m, baseline, TankThreat)
			if row.ChangeFromBiS != nil {
				published := fixtureTankChange(*m, r.Best.Metrics, TankThreat)
				row.ChangeFromBiS = &published
			}
			c := row.Gear.Constraints
			if excess := tmi - *c.TMIMax; excess > 0 {
				c.TMIExcess = &excess
			}
			return
		}
	}
	base := r.Best.Metrics
	switch r.Spec {
	case "protection_paladin":
		measure(r.Races, "RaceDwarf", 172, 43, .003, base)
	case "feral_bear_druid":
		measure(r.Races, "RaceNightElf", 168, 42, .004, base)
	case "protection_warrior":
		measure(r.Races, "RaceHuman", 180, 48, .006, base)
		offensive := &r.Builds[1]
		measure(offensive.Races, "RaceDwarf", 165, 45, .005, offensive.Best.Metrics)
	}
}

func addDurationFixture(t *testing.T, r *search.Result, s config.Scenario) {
	t.Helper()
	encounter := s.Builds[0].Settings.Encounter
	r.FixedTiers = nil
	r.Fight = &search.FightView{ProfileVersion: s.FightProfileVersion, Duration: int(encounter.Duration), Variation: encounter.DurationVariation}
	for _, duration := range s.FixedTierSeconds {
		tier := search.FixedTier{FightView: *r.Fight}
		tier.Duration = duration
		for _, build := range r.Builds {
			index := slices.IndexFunc(s.Builds, func(b config.TalentBuild) bool { return b.ID == build.ID })
			b := s.Builds[max(0, index)]
			set := build.Best
			race := r.Race
			settings := pb.CloneOf(b.Settings)
			settings.Encounter.Duration = float64(duration)
			src := search.GearSource{Source: "searched"}
			if r.Spec == "mage" && build.Screened && duration == 420 {
				settings.Player.Equipment = b.PresetGear
				src.Source, src.PresetPath, src.PresetPin = "pinned_preset", b.PresetPath, s.FightProfileProvenance.UpstreamCommit
				set.Metrics.DPS.Mean += 20
			} else {
				if build.BuildComparison != nil && duration == s.FixedTierSeconds[0] && len(build.Races) > 1 {
					row := build.Races[1]
					set, race = row.Gear, row.Race
				}
				settings.Player.Equipment = fixtureEquipment(t, set)
				settings.Player.Profession1, settings.Player.Profession2 = 0, 0
				if len(set.Professions) > 0 {
					settings.Player.Profession1, _ = adapter.ParseProfession(set.Professions[0])
				}
				if len(set.Professions) > 1 {
					settings.Player.Profession2, _ = adapter.ParseProfession(set.Professions[1])
				}
			}
			settings.Player.Race, _ = adapter.ParseRace(race)
			var err error
			src.WowsimsLink, err = adapter.SimLink(s.UpstreamDirectory, settings)
			if err != nil {
				t.Fatal(err)
			}
			tier.Rows = append(tier.Rows, search.FixedRow{GearSource: src, Build: build.ID, Race: race, DPS: set.Metrics.DPS})
		}
		r.FixedTiers = append(r.FixedTiers, tier)
	}
}

func enrichMageFixture(r *search.Result, updated bool) {
	best := &r.Best.Gear[0]
	best.Enchant, best.EnchantSpellID, best.EnchantName = 1503, 15389, "Lesser Arcanum of Constitution"
	if updated {
		best.Enchant, best.EnchantSpellID, best.EnchantName, best.NewItem = 1504, 15391, "Lesser Arcanum of Tenacity", true
	}
	r.Best.Professions = []string{"Engineering", "Enchanting"}
	r.Best.Bonuses = []string{"Vault Regalia (2pc)"}
	alternative := *r.Restricted[0].Best
	alternative.Item.Name = "Warden's Cowl"
	alternative.Change.DPSPct, alternative.Change.Tie = -1.5, false
	alternative.Metrics.DPS.Mean = 98.5
	alternative.Lost = r.Best.Bonuses
	alternative.Item.Sources = []adapter.ItemSource{{Category: adapter.SourceDungeon, NPC: "Warden", Zone: "Lower Vault"}, {Category: adapter.SourceWorldDrop, Zone: "Winterspring"}}
	r.Restricted[0].Best = &alternative
	slot := best.Slot
	r.Alternatives[slot] = []search.Alternative{alternative}
	rank := int32(300)
	for i, example := range []struct {
		name         string
		source       adapter.ItemSource
		restrictions []pool.Restriction
	}{
		{"Runesilk Hood", adapter.ItemSource{Category: adapter.SourceCrafted, Profession: "Tailoring", Binding: "BoP"}, []pool.Restriction{{Kind: pool.ProfessionRestriction, Profession: "Tailoring", SkillRank: &rank}}},
		{"Scout's Cap", adapter.ItemSource{Category: adapter.SourceQuest, Quest: "The Lost Scout", Side: adapter.Alliance}, []pool.Restriction{{Kind: pool.FactionSourceRestriction, Faction: adapter.Alliance}}},
		{"Outrider's Helm", adapter.ItemSource{Category: adapter.SourceVendor, NPC: "Quartermaster", Zone: "Orgrimmar", Side: adapter.Horde}, []pool.Restriction{{Kind: pool.FactionSourceRestriction, Faction: adapter.Horde}}},
		{"Warden's Crown", adapter.ItemSource{Category: adapter.SourceReputation, Faction: "Argent Dawn", Standing: "Revered"}, nil},
		{"Gladiator's Hood", adapter.ItemSource{Category: adapter.SourcePvP}, nil},
		{"Weathered Crown", adapter.ItemSource{Category: adapter.SourceUnknown}, nil},
	} {
		row := alternative
		row.Item = fixtureItem(int32(100+i), 0)
		row.Item.Quality = []string{"poor", "common", "uncommon", "legendary", "artifact", "heirloom"}[i]
		if i == 0 {
			row.Item.Stats = map[string]float64{"StatStamina": 15, "StatCritRating": 8}
			row.Item.Icon = ""
		}
		if i == 1 {
			row.Item.Icon = "../invalid"
		}
		row.Item.Name = example.name
		row.Item.Sources = []adapter.ItemSource{example.source}
		row.Item.Restrictions = append([]pool.Restriction{}, example.restrictions...)
		if updated && row.Item.Name == "Weathered Crown" {
			row.Item.Enchant, row.Item.EnchantSpellID, row.Item.EnchantName = best.Enchant, best.EnchantSpellID, best.EnchantName
		}
		r.Alternatives[slot] = append(r.Alternatives[slot], row)
	}
	if updated {
		addLongCooldownFixture(r)
	}
	staff, sword, tome := fixtureItem(873, 0), fixtureItem(22384, 0), fixtureItem(19366, 0)
	staff.Name, staff.Slot, staff.HandType = "Vault Staff", adapter.MainHand.String(), "HandTypeTwoHand"
	sword.Name, sword.Slot, sword.HandType = "Vault Sword", adapter.MainHand.String(), "HandTypeOneHand"
	tome.Name, tome.Slot, tome.HandType = "Vault Tome", adapter.OffHand.String(), "HandTypeOffHand"
	weaponRow := search.Alternative{Metrics: alternative.Metrics, Change: alternative.Change}
	r.AlternativeSlots[sword.Slot] = search.AlternativeSlot{Candidates: 2, FloorPct: -15}
	r.AlternativeSlots[tome.Slot] = search.AlternativeSlot{Candidates: 1, FloorPct: -10}
	if updated {
		r.Best.Gear = append(r.Best.Gear, sword, tome)
		weaponRow.Item, weaponRow.ReplacesOffHand = staff, true
		r.Alternatives[sword.Slot] = []search.Alternative{weaponRow}
	} else {
		r.Best.Gear = append(r.Best.Gear, staff)
		weaponRow.Item, weaponRow.PairedWith = sword, &tome
		r.Alternatives[sword.Slot] = []search.Alternative{weaponRow}
		weaponRow.Item, weaponRow.PairedWith = tome, &sword
		r.Alternatives[tome.Slot] = []search.Alternative{weaponRow}
	}
	different := search.Set{Gear: []search.Item{alternative.Item}, Metrics: alternative.Metrics, Professions: r.Best.Professions}
	tied := different
	tied.Metrics = r.Best.Metrics
	r.Ties = []search.Set{tied}
	r.Without = []search.WithoutBonus{{Bonus: r.Best.Bonuses[0], Best: different, Change: alternative.Change}}
	r.Builds[0].Best = r.Best
	r.Builds = append(r.Builds, search.BuildResult{ID: "frost", Name: "Frost", Purpose: "Conserve mana", Screened: true, Best: different, Change: alternative.Change})
	if updated {
		for _, item := range r.Best.Gear {
			if item.Slot == adapter.Trinket1.String() || item.Slot == adapter.Trinket2.String() {
				r.Builds[len(r.Builds)-1].Best.Gear = append(r.Builds[len(r.Builds)-1].Best.Gear, item)
			}
		}
	}
	r.Races[0].Gear = r.Best
	troll := r.Best
	troll.Metrics.DPS.Mean = 103
	raceChange := alternative.Change
	raceChange.DPSPct = 3
	r.Races = append(r.Races, search.RaceResult{Race: "RaceTroll", Gear: troll, Change: raceChange, Unavailable: []search.Item{*best}})
	r.AlternativeSlots[slot] = search.AlternativeSlot{Candidates: len(r.Alternatives[slot]) + 1, FloorPct: -10}
	r.OtherRace = &search.Challenger{Build: r.Build, Race: "RaceTroll", Best: different}
	r.OtherRace.Best.Metrics.DPS.Mean = 104
}

func addLongCooldownFixture(r *search.Result) {
	r.LongCooldownAlternatives = map[string][]search.Alternative{}
	for n, slot := range []adapter.ItemSlot{adapter.Trinket1, adapter.Trinket2} {
		i := fixtureItem(int32(600+n), 0)
		i.Name, i.Slot = []string{"Vilebranch Icon", "Royal Seal"}[n], slot.String()
		r.Best.Gear = append(r.Best.Gear, i)
		for _, example := range []struct {
			id, seconds int32
			name        string
			gain        float64
		}{
			{16022, 3600, "Arcanite Dragonling", 1.42 - float64(n)}, {7734, 1800, "Six Demon Bag", 0}, {260819, 14400, "Transporter", -3},
		} {
			item := i
			item.Name, item.ID, item.LongCooldownSeconds = example.name, example.id, example.seconds
			if item.ID == 7734 {
				item.Restrictions = []pool.Restriction{{Kind: pool.FactionRestriction, Faction: adapter.Alliance}}
			}
			m := r.Best.Metrics
			m.DPS.Mean *= 1 + example.gain/100
			row := search.Alternative{Item: item, Metrics: m, BetterThanBiS: example.gain > 0, Change: search.Change{DPSPct: example.gain, ErrorPct: .21, Tie: example.gain == 0}}
			r.LongCooldownAlternatives[i.Slot] = append(r.LongCooldownAlternatives[i.Slot], row)
		}
	}
}

// Keep the Troll challenger first among Horde rows for the gear comparison.
func addPickerFixture(r *search.Result, s config.Scenario, list List) {
	rows := func(best search.Set, change search.Change, existing []search.RaceResult) []search.RaceResult {
		for _, race := range s.EligibleRaces {
			if slices.ContainsFunc(existing, func(row search.RaceResult) bool { return row.Race == race.String() }) {
				continue
			}
			set := best
			set.Constraints = nil
			delta := change
			delta.DPSPct = 0
			delta.Tie = true
			if race.String() == "RaceOrc" && race != s.DefaultRace {
				set.Gear = slices.Clone(best.Gear)
				item := &set.Gear[len(set.Gear)-1]
				item.Enchant, item.EnchantSpellID, item.EnchantName = 2504, 22749, "Spell Power"
				set.Metrics.DPS.Mean *= 1.02
				delta.DPSPct, delta.Tie = 2, false
			}
			if list != DPS {
				delta = fixtureTankChange(set.Metrics, best.Metrics, list)
			}
			row := search.RaceResult{Race: race.String(), Gear: set, Change: delta}
			for _, item := range set.Gear {
				if slices.ContainsFunc(item.Restrictions, func(restriction pool.Restriction) bool {
					return restriction.Faction != "" && restriction.Faction != s.RaceFactions[race]
				}) {
					row.Unavailable = append(row.Unavailable, item)
				}
			}
			existing = append(existing, row)
		}
		return existing
	}
	r.Races = rows(r.Best, r.Builds[0].Change, r.Races)
	build := s.Builds[1]
	best := r.Best
	best.Constraints = nil
	best.Metrics.DPS.Mean *= .97
	change := r.Builds[0].Change
	change.DPSPct, change.Tie = -3, false
	if best.Metrics.TMI != nil {
		best.Metrics.TPS.Mean *= .97
		change = fixtureTankChange(best.Metrics, r.Best.Metrics, list)
	}
	r.Builds = append(r.Builds, search.BuildResult{ID: build.ID, Name: build.Name, Purpose: build.Purpose, Best: best, Change: change})
	for i := 1; i < len(r.Builds); i++ {
		b := &r.Builds[i]
		b.BuildComparison = &search.BuildComparison{LongCooldownAlternatives: r.LongCooldownAlternatives, Alternatives: r.Alternatives, AlternativeSlots: r.AlternativeSlots, Restricted: r.Restricted, Ties: []search.Set{b.Best}, Races: rows(b.Best, b.Change, nil)}
		for j := range b.Races {
			row := &b.Races[j]
			delta := b.Change
			delta.DPSPct = 100 * (row.Gear.Metrics.DPS.Mean/r.Best.Metrics.DPS.Mean - 1)
			if list != DPS {
				delta = fixtureTankChange(row.Gear.Metrics, r.Best.Metrics, list)
			}
			row.ChangeFromBiS = &delta
		}
	}
}

// The illustrative gear and scores are synthetic. Encode each actual fixture
// loadout with its own resolved build, race, professions and encounter.
func applyFixtureBuilds(t *testing.T, r *search.Result, s config.Scenario) {
	t.Helper()
	r.PageNotes = append([]config.PageNote{}, s.PageNotes...)
	main := s.Builds[0]
	r.BuildDetails = main.BuildDetails
	link := func(set *search.Set, b config.TalentBuild, race string) {
		t.Helper()
		settings := pb.CloneOf(b.Settings)
		player := settings.Player
		player.Race, _ = adapter.ParseRace(race)
		player.Profession1, player.Profession2 = 0, 0
		if len(set.Professions) > 0 {
			player.Profession1, _ = adapter.ParseProfession(set.Professions[0])
		}
		if len(set.Professions) > 1 {
			player.Profession2, _ = adapter.ParseProfession(set.Professions[1])
		}
		player.Equipment = fixtureEquipment(t, *set)
		var err error
		set.WowsimsLink, err = adapter.SimLink(s.UpstreamDirectory, settings)
		if err != nil {
			t.Fatal(err)
		}
		if set != &r.Best && r.Best.Constraints != nil {
			// Synthetic inputs: each of these fixture loadouts is crit immune.
			limits := r.Best.Constraints
			set.Constraints = &search.TankConstraints{CritImmune: true, TMIMax: limits.TMIMax, TMIMarginPct: limits.TMIMarginPct, TPSMin: limits.TPSMin, TPSRule: limits.TPSRule,
				SetupSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(set.WowsimsLink)))}
		}
	}
	link(&r.Best, main, r.Race)
	for i := range r.Ties {
		link(&r.Ties[i], main, r.Race)
	}
	for i := range r.Without {
		link(&r.Without[i].Best, main, r.Race)
	}
	for i := range r.Builds {
		row := &r.Builds[i]
		b := main
		if idx := slices.IndexFunc(s.Builds, func(candidate config.TalentBuild) bool { return candidate.ID == row.ID }); idx >= 0 {
			b = s.Builds[idx]
		}
		row.BuildDetails = b.BuildDetails
		link(&row.Best, b, r.Race)
		if row.BuildComparison != nil {
			for j := range row.Races {
				link(&row.Races[j].Gear, b, row.Races[j].Race)
			}
			for j := range row.Ties {
				link(&row.Ties[j], b, r.Race)
			}
		}
	}
	for i := range r.Races {
		link(&r.Races[i].Gear, main, r.Races[i].Race)
	}
	if r.OtherRace != nil {
		link(&r.OtherRace.Best, main, r.OtherRace.Race)
		for i := range r.OtherRace.Ties {
			link(&r.OtherRace.Ties[i], main, r.OtherRace.Race)
		}
	}
}

func TestPickerSchemaCompatibility(t *testing.T) {
	// Validate the archived publication and every site fixture in its legacy shape.
	for _, root := range []string{"runs/49049353616", "../site/fixtures/dps-only", "../site/fixtures/with-tanks"} {
		files, err := filepath.Glob(filepath.Join(root, "specs", "*", "*.json"))
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: missing lists: %v", root, err)
		}
		for _, file := range files {
			name := filepath.Base(file)
			if name == "base.json" {
				continue
			}
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if err := Validate(name, data); err != nil {
				t.Fatal(err)
			}
			if root == "runs/49049353616" {
				continue
			}
			var doc map[string]json.RawMessage
			var builds []map[string]json.RawMessage
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(doc["talent_comparison"], &builds); err != nil {
				t.Fatal(err)
			}
			for _, b := range builds {
				for _, key := range []string{"alternatives", "alternative_slots", "restricted_alternatives", "ties", "race_comparison"} {
					delete(b, key)
				}
			}
			doc["talent_comparison"], err = json.Marshal(builds)
			if err != nil {
				t.Fatal(err)
			}
			data, err = json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			if err := Validate(name, data); err != nil {
				t.Fatalf("%s without picker fields: %v", file, err)
			}
		}
	}
}

func fixtureEquipment(t *testing.T, set search.Set) *adapter.EquipmentSpec {
	t.Helper()
	gear := &adapter.EquipmentSpec{}
	for _, item := range set.Gear {
		var slot adapter.ItemSlot
		for slot.String() != item.Slot && slot <= adapter.Ranged {
			slot++
		}
		if slot > adapter.Ranged {
			t.Fatalf("unknown slot %s", item.Slot)
		}
		for len(gear.Items) <= int(slot) {
			gear.Items = append(gear.Items, &adapter.ItemSpec{})
		}
		gear.Items[slot] = &adapter.ItemSpec{Id: item.ID, RandomSuffix: item.SuffixID, Enchant: item.Enchant}
	}
	return gear
}
