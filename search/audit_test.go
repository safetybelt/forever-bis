package search

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

func TestAuditIdentityIncludesEnchantPartnerAndFoldedMembers(t *testing.T) {
	row := Alternative{Item: Item{ID: 11, SuffixID: 2, Enchant: 1900}, PairedWith: &Item{ID: 20, Enchant: 3}}
	current := row
	current.Item.ID = 12
	current.Item.Identical = []IdenticalItem{{ID: 11, SuffixID: 2}}
	contains := func(current, old Alternative) bool {
		var winner loadout
		e := engine{}
		ref := e.auditRowGear(winner, adapter.MainHand, current)
		goal := e.auditRowGear(winner, adapter.MainHand, old)
		return slices.Contains(auditAliases(ref, adapter.MainHand, current.Item), goal)
	}
	if !contains(current, row) {
		t.Fatal("audited a retained identical member")
	}
	current.Item.Enchant++
	if contains(current, row) {
		t.Fatal("changed enchant hid a dropped row")
	}
	current = row
	current.PairedWith = &Item{ID: 21, Enchant: 3}
	if contains(current, row) {
		t.Fatal("changed partner hid a dropped row")
	}
}

func TestAuditWithoutHistoricalBuilds(t *testing.T) {
	s := config.Scenario{Spec: "mage", Builds: []config.TalentBuild{{ID: "new"}}}
	for _, tc := range []struct{ name, previous string }{{"new spec", ""}, {"renamed builds", `{"build":"old","talent_comparison":[{"id":"old"}]}`}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.previous != "" {
				input := filepath.Join(dir, "input")
				if err := os.Mkdir(input, 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(input, "previous.json"), []byte(tc.previous), 0644); err != nil {
					t.Fatal(err)
				}
			}
			if err := runSearchAudit(s, nil, config.Ranking{}, dir, nil); err != nil {
				t.Fatal(err)
			}
			var report auditReport
			if err := readTarget(filepath.Join(dir, "output"), "audit.json", &report); err != nil {
				t.Fatal(err)
			}
			if report.Spec != s.Spec || report.Entries == nil || len(report.Entries) != 0 {
				t.Fatalf("expected an empty audit array: %#v", report)
			}
		})
	}
}
