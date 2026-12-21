package search_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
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
