package search

import "testing"

func TestAuditIdentityIncludesEnchantPartnerAndFoldedMembers(t *testing.T) {
	row := Alternative{Item: Item{ID: 11, SuffixID: 2, Enchant: 1900}, PairedWith: &Item{ID: 20, Enchant: 3}}
	current := row
	current.Item.ID = 12
	current.Item.Identical = []IdenticalItem{{ID: 11, SuffixID: 2}}
	if !containsAuditRow([]Alternative{current}, row) {
		t.Fatal("audited a retained identical member")
	}
	current.Item.Enchant++
	if containsAuditRow([]Alternative{current}, row) {
		t.Fatal("changed enchant hid a dropped row")
	}
	current = row
	current.PairedWith = &Item{ID: 21, Enchant: 3}
	if containsAuditRow([]Alternative{current}, row) {
		t.Fatal("changed partner hid a dropped row")
	}
}
