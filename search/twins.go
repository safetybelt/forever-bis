package search

import (
	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/pool"
	pb "google.golang.org/protobuf/proto"
)

// Slot-local only. Keep the suffix, enchant and every other equipped piece in
// the measurement key. Pool legality has already been checked for each swap.
type twinMeasurements struct {
	records      map[string]int32
	measurements map[loadout]measurement
}

func newTwinMeasurements() twinMeasurements {
	return twinMeasurements{make(map[string]int32), make(map[loadout]measurement)}
}

func twinRecord(item *pool.Item) (string, error) {
	g := item.Gear
	if item.UnsimulatedEffect || g.GetSetId() != 0 || g.GetSetName() != "" || adapter.HasItemEffects(g) {
		return "", nil
	}
	record := pb.CloneOf(g)
	record.Id, record.Name, record.Sources, record.FactionRestriction = 0, "", nil, 0
	data, err := (pb.MarshalOptions{Deterministic: true}).Marshal(record)
	return string(data), err
}

func (t twinMeasurements) measure(e *engine, slot adapter.ItemSlot, item *pool.Item, g loadout) (measurement, error) {
	record, err := twinRecord(item)
	if err != nil {
		return measurement{}, err
	}
	if record == "" {
		return e.measure(g)
	}
	id, exists := t.records[record]
	if !exists {
		id = item.Gear.Id
		t.records[record] = id
	}
	key := g
	key[slot].ID = id
	if m, ok := t.measurements[key]; ok {
		e.measured[g] = m
		return m, nil
	}
	m, err := e.measure(g)
	if err == nil {
		t.measurements[key] = m
	}
	return m, err
}
