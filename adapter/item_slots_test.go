package adapter

import (
	"maps"
	"testing"
)

func TestDualWieldAtPin(t *testing.T) {
	tree, err := PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	rules, err := tree.EquipmentRules()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"hunter": true, "rogue": true, "dpswarrior": true, "protectionwarrior": true}
	if !maps.Equal(rules.dualWield, want) {
		t.Fatalf("SPEC_CAN_DUAL_WIELD changed: got %v, want %v; review the Enhancement scenario page note", rules.dualWield, want)
	}
}
