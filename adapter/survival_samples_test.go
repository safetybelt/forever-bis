package adapter

import (
	"slices"
	"testing"
)

func TestSurvivalRangeDelivery(t *testing.T) {
	var p survivalPrefix
	deliver := func(start int, tmi, threat []float64) {
		t.Helper()
		if err := p.deliver(start, tmi, threat); err != nil {
			t.Fatal(err)
		}
	}
	deliver(0, []float64{3, 2}, []float64{10, 20})
	deliver(0, []float64{3, 2}, []float64{10, 20})
	deliver(1, []float64{2, 1}, []float64{20, 30})
	for _, tc := range []struct {
		start       int
		tmi, threat []float64
	}{
		{1, []float64{2, 1}, []float64{20, 31}}, {1, []float64{4}, []float64{20}}, {4, []float64{0}, []float64{0}}, {2, []float64{1}, nil},
	} {
		if err := p.deliver(tc.start, tc.tmi, tc.threat); err == nil {
			t.Fatal("accepted invalid delivery", tc)
		}
	}
	if !slices.Equal(p.tmi, []float64{3, 2, 1}) || !slices.Equal(p.threat, []float64{10, 20, 30}) {
		t.Fatal("duplicate or rejected range changed prefix", p)
	}
}
