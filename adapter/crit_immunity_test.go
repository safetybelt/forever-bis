package adapter

import (
	"testing"

	"github.com/wowsims/forever/sim/core/proto"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestRaidBossCritImmuneUsesFinalStats(t *testing.T) {
	settings := &Settings{}
	if err := protojson.Unmarshal([]byte(`{"player":{"class":"ClassWarrior","race":"RaceOrc","protectionWarrior":{"options":{"classOptions":{}}}},"encounter":{"targets":[{"level":63}]}}`), settings); err != nil {
		t.Fatal(err)
	}
	settings.Player.Equipment = &EquipmentSpec{}
	settings.Player.BonusStats = &UnitStats{PseudoStats: make([]float64, len(proto.PseudoStat_name))}
	for _, tc := range []struct {
		reduction float64
		immune    bool
	}{{5.59, false}, {5.6, true}} {
		settings.Player.BonusStats.PseudoStats[proto.PseudoStat_PseudoStatReducedCritTakenPercent] = tc.reduction
		immune, err := RaidBossCritImmune(settings)
		if err != nil || immune != tc.immune {
			t.Fatalf("reduction %g: immune %t, error %v", tc.reduction, immune, err)
		}
	}
}
