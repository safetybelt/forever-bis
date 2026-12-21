package search_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"os"
	"path/filepath"
	"testing"

	"github.com/safetybelt/forever-bis/results"
	"github.com/safetybelt/forever-bis/search"
)

func TestTankSurvivalWinnerContract(t *testing.T) {
	r, err := search.SurvivalFixture(t, 150, 149)
	if err != nil {
		t.Fatal(err)
	}
	best := r.Best
	if best.Gear[0].ID != 12427 || best.Gear[0].Enchant != 0 || best.Metrics.TPS.Mean != 150 || best.Metrics.TMI.Mean != 20 || *best.Metrics.ChanceOfDeath != .03 || *best.Constraints.TPSMin != 150 || !best.Constraints.CritImmune {
		t.Fatalf("wrong winner %+v", best)
	}
	if len(r.Ties) != 1 || r.Ties[0].Gear[0].ID != 12587 || r.Ties[0].Constraints.SetupSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(r.Ties[0].WowsimsLink))) {
		t.Fatalf("wrong ties %+v", r.Ties)
	}
	validateTankContract(t, "tank-survival", r)
	// The later threat target consumes the serialized winner's mean TMI.
	if ceiling := best.Metrics.TMI.Mean * (1 + 15.0/100); ceiling != 23 {
		t.Fatalf("threat ceiling %g", ceiling)
	}
}

func validateTankContract(t *testing.T, kind string, r search.BuildSearch) {
	t.Helper()
	// Feed just the target-owned fields into the merged v9 contract.
	data, err := os.ReadFile("../site/fixtures/with-tanks/specs/protection_warrior/" + kind + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var list map[string]any
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	list["best"], list["ties"] = r.Best, r.Ties
	data, err = json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	if err := results.Validate(kind+".json", data); err != nil {
		t.Fatal(err)
	}
}

func TestTankThreatWinnerContract(t *testing.T) {
	r, err := search.ThreatFixture(t, "over-ceiling refinement")
	if err != nil {
		t.Fatal(err)
	}
	if r.Best.Gear[0].ID != 12427 || r.Best.Gear[0].Enchant != 0 || r.Best.Metrics.TPS.Mean != 200 || r.Best.Metrics.TMI.Mean != 23 || r.Best.Constraints.SetupSHA256 != "" {
		t.Fatalf("wrong winner %+v", r.Best)
	}
	if len(r.Ties) != 1 || r.Ties[0].Gear[0].ID != 12587 || r.Ties[0].Metrics.TPS.Mean != 199.9 || r.Ties[0].Metrics.TMI.Mean != 22 || r.Ties[0].Constraints.SetupSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(r.Ties[0].WowsimsLink))) {
		t.Fatalf("wrong ties %+v", r.Ties)
	}
	for _, set := range append([]search.Set{r.Best}, r.Ties...) {
		if !set.Constraints.CritImmune || *set.Constraints.TMIMax != 23 || *set.Constraints.TMIMarginPct != 15 || *set.Metrics.ChanceOfDeath != .04 {
			t.Fatalf("wrong evidence %+v", set)
		}
	}
	validateTankContract(t, "tank-threat", r)
}

func TestCanonicalTankRaceContract(t *testing.T) {
	for _, list := range []results.List{results.TankSurvival, results.TankThreat} {
		for _, variant := range []string{"qualifying challenger", "no eligible challenger", "exact margin"} {
			if variant == "exact margin" && list == results.TankSurvival {
				continue
			}
			absent := variant == "no eligible challenger"
			s, r := search.TankRaceFixture(t, string(list), variant)
			data, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			wire, err := results.ValidatedTankList(data, list, s)
			if err != nil {
				t.Fatal(err)
			}
			var got search.Result
			if err := json.Unmarshal(wire, &got); err != nil {
				t.Fatal(err)
			}
			for i, b := range got.Builds {
				value := float64(s.DefaultRace) + 10*float64(i)
				if b.StatWeights["tps"]["StatStrength"] != (search.StatWeight{Weight: value, Error: .1}) || b.StatWeights["tmi"]["StatStrength"] != (search.StatWeight{Weight: -value, Error: .2}) {
					t.Fatalf("wrong searched-race weights on %s: %+v", b.ID, b.StatWeights)
				}
			}
			if list == results.TankThreat {
				checkRaceTier(t, s, wire, variant)
			}
			for _, rows := range [][]search.RaceResult{got.Races, got.Builds[1].Races} {
				if len(rows) != 3 {
					t.Fatalf("%s: incomplete race rows", list)
				}
				for _, row := range rows {
					if row.Gear.Gear[0].ID != 7540 || row.Gear.Gear[0].SuffixID != 12718 {
						t.Fatal("wrong fixed gear")
					}
				}
				human := rows[1].Gear
				if human.Gear[0].Enchant != 1503 || human.Constraints.CritImmune == absent {
					t.Fatal("wrong race enchant or immunity")
				}
				if list == results.TankSurvival {
					if human.Constraints.TPSShortfall == nil || *human.Constraints.TPSShortfall != 5 || human.Metrics.TPS.Mean != 145 {
						t.Fatal("missing TPS shortfall")
					}
				} else if human.Metrics.TPS.Mean != 170 || human.Constraints.TMIExcess == nil || *human.Constraints.TMIExcess != 2 || (variant != "exact margin" && rows[2].Gear.Metrics.TPS.Mean != 165) {
					t.Fatal("wrong fixed threat measurements")
				}
			}
			if absent {
				if got.OtherRace != nil {
					t.Fatal("ineligible challenger published")
				}
			} else {
				wantTPS := 155.
				if variant == "exact margin" {
					wantTPS = 165
				}
				other := got.OtherRace
				if other == nil || other.Build != got.Build || other.Race != "RaceHuman" || other.Best.Gear[0].ID != 12587 || other.Best.Gear[0].Enchant != 1503 || other.Best.Metrics.TPS.Mean != wantTPS || other.Best.WowsimsLink == got.Races[1].Gear.WowsimsLink {
					t.Fatalf("%s: wrong challenger %+v", list, other)
				}
			}
		}
	}
}

func checkRaceTier(t *testing.T, s config.Scenario, wire []byte, variant string) {
	t.Helper()
	input := t.TempDir()
	dir := filepath.Join(input, "specs", s.Spec)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tank-threat.json"), wire, 0644); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../site/fixtures/with-tanks/run.json")
	if err != nil {
		t.Fatal(err)
	}
	var meta results.Metadata
	if err := json.Unmarshal(data, &meta); err != nil {
		t.Fatal(err)
	}
	up, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(os.DirFS("../config"), up)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Scenarios = []config.Scenario{s}
	out := t.TempDir()
	if err := results.Assemble(results.Assembly{Catalog: cfg, Metadata: meta, Inputs: []string{input}, Output: out, Boundaries: []config.TierBoundary{{Tier: "S"}}}); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(filepath.Join(out, "tierlist.json"))
	if err != nil {
		t.Fatal(err)
	}
	var tier results.TierList
	if err := json.Unmarshal(data, &tier); err != nil {
		t.Fatal(err)
	}
	for _, row := range tier.Tank.Entries {
		if !row.PublishedBuild {
			continue
		}
		race, value, margin := "RaceDwarf", 165., 2.
		if variant == "exact margin" {
			race, value, margin = s.DefaultRace.String(), 160, 3
		}
		if row.Race != race || row.Value != value || row.Error95 != margin {
			t.Fatalf("%s: wrong tier entry %+v", variant, row)
		}
		return
	}
	t.Fatal("missing published tank build")
}
