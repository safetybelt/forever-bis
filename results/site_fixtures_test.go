package results

import (
	"bytes"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/search"
)

var updateSite = flag.Bool("update-site-fixtures", false, "write assembled site fixtures")

func TestSiteFixtures(t *testing.T) {
	// Read the same pinned preset files as the publisher. All scores and items below are synthetic.
	dir, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/wowsims/forever").Output()
	if err != nil {
		t.Fatal(err)
	}
	checkout := strings.TrimSpace(string(dir))
	upstream := adapter.Presets{FS: os.DirFS(checkout), Commit: filepath.Base(checkout)}
	input := fixtureAssembly()
	input.Catalog, err = config.Load(os.DirFS("../config"), upstream)
	if err != nil {
		t.Fatal(err)
	}
	input.Metadata.UpstreamCommit = upstream.Commit
	input.KnownIssues = map[string][]string{"mage": {"This sim is in ALPHA and its results may change.", "Spell resistance is not fully modeled."}}
	for _, name := range []string{"dps-only", "with-tanks"} {
		lists := map[listKey]search.Result{}
		for index, scenario := range input.Catalog.Scenarios {
			if scenario.Role == config.Tank && name == "dps-only" {
				continue
			}
			for _, list := range listsFor(scenario.Role) {
				r := fixtureResult(scenario.Spec, list, 4)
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

func enrichMageFixture(r *search.Result, updated bool) {
	best := &r.Best.Gear[0]
	best.Enchant, best.EnchantName = 1503, "Lesser Arcanum of Constitution"
	if updated {
		best.Enchant, best.EnchantName, best.NewItem = 1504, "Lesser Arcanum of Tenacity", true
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
		row.Item.Name = example.name
		row.Item.Sources = []adapter.ItemSource{example.source}
		row.Item.Restrictions = append([]pool.Restriction{}, example.restrictions...)
		if updated && row.Item.Name == "Weathered Crown" {
			row.Item.Enchant, row.Item.EnchantName = best.Enchant, best.EnchantName
		}
		r.Alternatives[slot] = append(r.Alternatives[slot], row)
	}
	different := search.Set{Gear: []search.Item{alternative.Item}, Metrics: alternative.Metrics, Professions: r.Best.Professions}
	tied := different
	tied.Metrics = r.Best.Metrics
	r.Ties = []search.Set{tied}
	r.Without = []search.WithoutBonus{{Bonus: r.Best.Bonuses[0], Best: different, Change: alternative.Change}}
	r.Builds[0].Best = r.Best
	r.Builds = append(r.Builds, search.BuildResult{ID: "frost", Name: "Frost", Purpose: "Conserve mana", Screened: true, Best: different, Change: alternative.Change})
	r.Races[0].Gear = r.Best
	r.Races = append(r.Races, search.RaceResult{Race: "RaceTroll", Gear: r.Best, Change: alternative.Change, Unavailable: []search.Item{*best}})
	r.AlternativeSlots[slot] = search.AlternativeSlot{Candidates: len(r.Alternatives[slot]) + 1, FloorPct: -10}
	r.OtherRace = &search.Challenger{Build: r.Build, Race: "RaceTroll", Best: different}
}
