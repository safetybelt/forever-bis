package tierlist

import (
	"reflect"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

func TestBuild(t *testing.T) {
	boundaries := []config.TierBoundary{{Tier: "A", MinBehindPct: 0}, {Tier: "B", MinBehindPct: 4}, {Tier: "C", MinBehindPct: 10}}
	score := func(spec string, mean, error95 float64) Score {
		return Score{BuildInfo: BuildInfo{Spec: spec, Build: "default"}, Estimate: adapter.Estimate{Mean: mean, Error95: error95, Samples: 200}}
	}
	scores := []Score{
		score("fifth", 85, .1), score("third", 92, 3), score("leader", 100, .1),
		score("fourth", 91, .1), score("second", 97, 3),
	}
	got, err := Build("dps", scores, boundaries)
	if err != nil {
		t.Fatal(err)
	}
	want := []Entry{
		{BuildInfo{Spec: "leader", Build: "default"}, 100, .1, 1, "A", true}, {BuildInfo{Spec: "second", Build: "default"}, 97, 3, 1, "A", true},
		{BuildInfo{Spec: "third", Build: "default"}, 92, 3, 3, "B", true}, {BuildInfo{Spec: "fourth", Build: "default"}, 91, .1, 3, "B", true},
		{BuildInfo{Spec: "fifth", Build: "default"}, 85, .1, 5, "C", false},
	}
	if got.Status != "complete" || !reflect.DeepEqual(got.Entries, want) {
		t.Fatalf("ranking = %+v, want %+v", got, want)
	}
	got, err = Build("tps", nil, boundaries)
	if err != nil || got.Status != "pending" || got.Entries == nil || len(got.Entries) != 0 {
		t.Fatalf("empty ranking = %+v, %v", got, err)
	}
}

func TestTieCrossesConfiguredBoundary(t *testing.T) {
	boundaries := []config.TierBoundary{{Tier: "S", MinBehindPct: 0}, {Tier: "A", MinBehindPct: 1}}
	scores := []Score{
		{BuildInfo: BuildInfo{Spec: "mage", Build: "arcane"}, Estimate: adapter.Estimate{Mean: 100, Error95: 2, Samples: 200}},
		{BuildInfo: BuildInfo{Spec: "mage", Build: "fire"}, Estimate: adapter.Estimate{Mean: 98, Error95: .3, Samples: 200}},
		{BuildInfo: BuildInfo{Spec: "shaman", Build: "fire"}, Estimate: adapter.Estimate{Mean: 97, Error95: .2, Samples: 200}},
	}
	got, err := Build("tps", scores, boundaries)
	if err != nil {
		t.Fatal(err)
	}
	if got.Entries[0].Tier != "S" || got.Entries[1].Tier != "S" || got.Entries[2].Tier != "A" || got.Entries[2].Tie {
		t.Fatalf("tiers across boundary: %+v", got.Entries)
	}
}

func TestBuildIdentity(t *testing.T) {
	boundaries := []config.TierBoundary{{Tier: "S"}}
	score := Score{BuildInfo: BuildInfo{Spec: "mage", Build: "frost"}, Estimate: adapter.Estimate{Mean: 100, Samples: 200}}
	other := score
	other.Build = "fire"
	got, err := Build("dps", []Score{score, other}, boundaries)
	if err != nil || got.Entries[0].Build != "fire" || !got.Entries[0].Tie {
		t.Fatalf("equal builds: %+v, %v", got, err)
	}
	if _, err := Build("dps", []Score{score, score}, boundaries); err == nil {
		t.Fatal("accepted duplicate spec and build")
	}
}
