package config

import (
	"os"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
)

func TestPruningSettings(t *testing.T) {
	var settings projectSettings
	if err := readJSON(os.DirFS("."), "settings.json", &settings); err != nil {
		t.Fatal(err)
	}
	p := settings.Pruning
	if p.WeaponsPerGroup != 24 || p.EffectItemsPerSlot != 8 || p.EffectItemsPerRingOrTrinketSlot != 16 || p.EffectConfirmIterations != 1000 || p.EffectScreenErrorPct != .5 || len(p.ForceKeep) != 0 {
		t.Fatalf("defaults %+v", p)
	}
	hash := func(p Pruning) string {
		h, err := settings.Fingerprint(settings.Alternatives, p, settings.Ranking, adapter.EffectTags{})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	for _, change := range []func(*Pruning){
		func(v *Pruning) { v.EffectConfirmIterations = 1 },
		func(v *Pruning) { v.WeaponsPerGroup = 0 }, func(v *Pruning) { v.EffectItemsPerSlot = 0 },
		func(v *Pruning) { v.EffectItemsPerRingOrTrinketSlot = 0 }, func(v *Pruning) { v.EffectScreenErrorPct = 0 },
		func(v *Pruning) { v.ForceKeep = []ForcedItem{{ItemID: 1, Spec: "typo", Reason: "fixture"}} },
		func(v *Pruning) { v.ForceKeep = []ForcedItem{{ItemID: 0, Spec: "*", Reason: "fixture"}} },
		func(v *Pruning) { v.ForceKeep = []ForcedItem{{ItemID: 1, Spec: "mage", Reason: " "}} },
	} {
		v := p
		change(&v)
		if v.Validate() == nil || hash(v) == hash(p) {
			t.Fatalf("accepted invalid or unchanged fingerprint: %+v", v)
		}
	}
}
