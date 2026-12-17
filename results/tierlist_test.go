package results

import (
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/search"
	"github.com/safetybelt/forever-bis/tierlist"
)

func TestTierListFromBuilds(t *testing.T) {
	load := func(path string) search.Result {
		t.Helper()
		data, err := os.ReadFile("../site/fixtures/with-tanks/specs/" + path + ".json")
		if err != nil {
			t.Fatal(err)
		}
		return readFixture[search.Result](t, data)
	}
	mage := load("mage/dps")
	// Frost has two qualifying races in decreasing order of mean. Fire's
	// higher measurement is exactly on the margin, so it stays on Human.
	for _, build := range mage.Builds {
		if build.ID == mage.Build {
			continue
		}
		for i := range build.Races {
			row := &build.Races[i]
			switch {
			case build.ID == "fire" && row.Race == "RaceOrc":
				row.Change.ErrorPct, row.Change.Tie = row.Change.DPSPct, true
			case build.ID == "frost" && row.Race == "RaceGnome":
				row.Gear.Metrics.DPS = adapter.Estimate{Mean: 103.7, Error95: .8, Samples: 200}
				row.Change = search.Change{DPSPct: 5.3, ErrorPct: .6}
			}
		}
	}
	rogue := load("rogue/dps")
	rogue.Best.Metrics.DPS.Mean = 103.6
	rogue.Build, rogue.Builds[0].ID = "fire", "fire" // IDs are local to a spec.
	for i := range rogue.FixedTiers {
		rogue.FixedTiers[i].Rows[0].Build = "fire"
	}
	// Three overlapping 180-second intervals span the configured boundary.
	for i := range mage.FixedTiers[0].Rows {
		r := &mage.FixedTiers[0].Rows[i]
		r.DPS.Mean = map[string]float64{"fire": 100, "arcane": 99.6, "frost": 97}[r.Build]
		r.DPS.Error95 = .35
	}
	rogue.FixedTiers[0].Rows[0].DPS = adapter.Estimate{Mean: 99.2, Error95: .35, Samples: 200}
	results := map[listKey]search.Result{{"mage", DPS}: mage, {"rogue", DPS}: rogue}
	calls := 0
	session := adapter.SimulationSession{Directory: t.TempDir(), Identity: &adapter.SimIdentity{}, Deadline: time.Unix(1, 0), OnBoundary: func(string, time.Duration) { calls++ }}
	restore, err := session.Install()
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	got, err := buildTierList(results, []config.TierBoundary{{Tier: "S"}, {Tier: "A", MinBehindPct: .2}})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("building the tier list made %d simulator calls", calls)
	}
	if got.Tank.Status != "pending" || len(got.Tank.Entries) != 0 {
		t.Fatalf("empty tank ranking: %+v", got.Tank)
	}
	want := []tierlist.Entry{
		{BuildInfo: tierlist.BuildInfo{Spec: "mage", Build: "arcane", BuildName: "Arcane", Race: "RaceTroll", SearchedRace: "RaceHuman", PublishedBuild: true}, Value: 104, Error95: .5, Rank: 1, Tier: "S", Tie: true},
		{BuildInfo: tierlist.BuildInfo{Spec: "mage", Build: "frost", BuildName: "Frost", Race: "RaceGnome", SearchedRace: "RaceHuman", Screened: true}, Value: 103.7, Error95: .8, Rank: 1, Tier: "S", Tie: true},
		{BuildInfo: tierlist.BuildInfo{Spec: "rogue", Build: "fire", BuildName: "Combat Sinister Strike", Race: "RaceHuman", SearchedRace: "RaceHuman", PublishedBuild: true}, Value: 103.6, Error95: .5, Rank: 1, Tier: "S", Tie: true},
		{BuildInfo: tierlist.BuildInfo{Spec: "mage", Build: "fire", BuildName: "Fire", Race: "RaceHuman", SearchedRace: "RaceHuman"}, Value: 97, Error95: .5, Rank: 4, Tier: "A"},
	}
	links := []string{mage.OtherRace.Best.WowsimsLink, "", rogue.Best.WowsimsLink, ""}
	for _, b := range mage.Builds {
		if b.ID == "fire" {
			links[3] = b.Best.WowsimsLink
		}
		if b.ID == "frost" {
			for _, r := range b.Races {
				if r.Race == "RaceGnome" {
					links[1] = r.Gear.WowsimsLink
				}
			}
		}
	}
	for i := range want {
		want[i].GearSource = &search.GearSource{Source: "searched", WowsimsLink: links[i]}
		want[i].SampleCount, want[i].Duration = 200, 300
	}
	if len(got.Fixed) != 2 || got.Fixed[1].Entries[0].Source != "pinned_preset" || got.Fixed[1].Entries[0].Build != "frost" {
		t.Fatalf("unexpected 7 min winner")
	}
	for i, entry := range got.Fixed[0].Entries {
		if i < 3 && (entry.Rank != 1 || entry.Tier != "S" || !entry.Tie) || i == 3 && (entry.Rank != 4 || entry.Tier != "A" || entry.Tie) {
			t.Fatalf("incorrect connected 180-second ranks: %+v", entry)
		}
	}
	if !reflect.DeepEqual(got.DPS.Entries, want) {
		t.Fatalf("DPS rows:\n%+v\nwant:\n%+v", got.DPS.Entries, want)
	}

	threat := load("protection_warrior/tank-threat")
	race := &threat.Builds[1].Races[0]
	gain := 6.0
	race.Change = search.Change{TPSPct: &gain, DPSPct: -2, ErrorPct: .5}
	race.Gear.Metrics.TPS = adapter.Estimate{Mean: 165, Error95: 2, Samples: 200}
	results[listKey{threat.Spec, TankThreat}] = threat
	results[listKey{threat.Spec, TankSurvival}] = load("protection_warrior/tank-survival")
	got, err = buildTierList(results, []config.TierBoundary{{Tier: "S"}})
	if err != nil {
		t.Fatal(err)
	}
	if rows := got.Tank.Entries; len(rows) != 2 || rows[0].Build != "offensive" || rows[0].Race != "RaceHuman" || rows[0].Value != 165 || rows[0].Error95 != 2 || rows[1].Value != 160 {
		t.Fatalf("threat ranking: %+v", rows)
	}
	if calls != 0 {
		t.Fatalf("building the tier list made %d simulator calls", calls)
	}
}

func TestArchivedTierListSchema(t *testing.T) {
	data, err := os.ReadFile("runs/49049353616/tierlist.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate("tierlist.json", data); err != nil {
		t.Fatal(err)
	}
}
