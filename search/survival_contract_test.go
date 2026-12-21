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
	// Feed just the target-owned fields into the merged v9 contract.
	data, err := os.ReadFile("../site/fixtures/with-tanks/specs/protection_warrior/tank-survival.json")
	if err != nil {
		t.Fatal(err)
	}
	var list map[string]any
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	list["best"], list["ties"] = best, r.Ties
	data, err = json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	if err := results.Validate("tank-survival.json", data); err != nil {
		t.Fatal(err)
	}
	// The later threat target consumes the serialized winner's mean TMI.
	if ceiling := best.Metrics.TMI.Mean * (1 + 15.0/100); ceiling != 23 {
		t.Fatalf("threat ceiling %g", ceiling)
	}
}
