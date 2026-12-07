package adapter

import (
	"testing"

	"github.com/wowsims/forever/sim/core"
)

func TestFitStone(t *testing.T) {
	const sharp, blunt = core.DenseSharpeningStoneID, core.DenseWeightstoneID
	for _, tc := range []struct {
		name              string
		item, imbue, want int32
	}{
		{"dagger", 12791, blunt, sharp},
		{"mace", 18376, sharp, blunt},
		{"shield", 12602, sharp, 0},
		{"empty", 0, blunt, 0},
		{"other imbue", 12791, 3824, 3824},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gear := &EquipmentSpec{Items: make([]*ItemSpec, OffHand+1)}
			gear.Items[OffHand] = &ItemSpec{Id: tc.item}
			if got := fitStone(gear, OffHand, tc.imbue); got != tc.want {
				t.Fatalf("fitStone = %d, want %d", got, tc.want)
			}
		})
	}
	if got := fitStone(&EquipmentSpec{}, MainHand, sharp); got != 0 {
		t.Fatalf("omitted main hand kept stone %d", got)
	}
}
