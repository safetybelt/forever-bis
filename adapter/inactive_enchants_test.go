package adapter

import (
	"slices"
	"testing"
)

func TestInactiveEnchantPin(t *testing.T) {
	tree, err := PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	if tree.Commit != "928ed7389919b295a2b38ba6e3596e9e9bbbc466" {
		t.Fatal("review the proc masks, target and class gates, observable APL actions and registered spell IDs for the new simulator pin")
	}
	seen := map[int32]bool{}
	for _, e := range LoadItemDatabase().GetEnchants() {
		spell, ok := weaponProcSpells[e.EffectId]
		if !ok {
			continue
		}
		seen[e.EffectId] = true
		nonzero := func(v float64) bool { return v != 0 }
		if e.SpellId != spell || e.WeaponDamage != 0 || e.RequiredProfession != 0 ||
			slices.ContainsFunc(e.Stats, nonzero) || slices.ContainsFunc(e.PseudoStats, nonzero) {
			t.Fatalf("review static channels, registered spell and profession for %v", e)
		}
	}
	if len(seen) != len(weaponProcSpells) {
		t.Fatalf("missing audited enchant: found %v", seen)
	}
}
