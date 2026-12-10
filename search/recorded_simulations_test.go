package search

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/rank"
	"google.golang.org/protobuf/encoding/protodelim"
	"google.golang.org/protobuf/encoding/protojson"
	pb "google.golang.org/protobuf/proto"
)

// Each acceptance task has a private directory shared only between jobs on
// the same workflow run. A completed result survives a runner timeout during
// the next call. Replaying still exercises the search and every assertion.
type recordedSimulations struct {
	dir    string
	source simulations
}

func (s recordedSimulations) bulk(r rank.Bulk, gear []*adapter.EquipmentSpec) ([]rank.Result, error) {
	return recorded(s.dir, "bulk", r.ScenarioID, r.Settings, r.Config, gear, func() ([]rank.Result, error) {
		return s.source.bulk(r, gear)
	})
}

func (s recordedSimulations) loadout(id string, settings *adapter.Settings, cfg config.Ranking) (adapter.DPSMeasurement, error) {
	return recorded(s.dir, "paired-loadout", id, settings, cfg, nil, func() (adapter.DPSMeasurement, error) {
		return s.source.loadout(id, settings, cfg)
	})
}

func recorded[T any](dir, kind, id string, settings *adapter.Settings, cfg config.Ranking, gear []*adapter.EquipmentSpec, run func() (T, error)) (T, error) {
	var value T
	hash := sha256.New()
	if err := json.NewEncoder(hash).Encode([]any{kind, id, cfg}); err != nil {
		return value, err
	}
	options := protodelim.MarshalOptions{MarshalOptions: pb.MarshalOptions{Deterministic: true}}
	if _, err := options.MarshalTo(hash, settings); err != nil {
		return value, err
	}
	for _, g := range gear {
		if _, err := options.MarshalTo(hash, g); err != nil {
			return value, err
		}
	}
	path := filepath.Join(dir, hex.EncodeToString(hash.Sum(nil))+".json")
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &value)
		return value, err
	}
	if !errors.Is(err, os.ErrNotExist) {
		return value, err
	}
	value, err = run()
	if err != nil {
		return value, err
	}
	data, err = json.Marshal(value)
	if err != nil {
		return value, err
	}
	if err := os.WriteFile(path+".tmp", data, 0644); err != nil {
		return value, err
	}
	return value, os.Rename(path+".tmp", path)
}

type countingSimulations struct{ bulkCalls, loadoutCalls int }

func (s *countingSimulations) bulk(rank.Bulk, []*adapter.EquipmentSpec) ([]rank.Result, error) {
	s.bulkCalls++
	return []rank.Result{{Index: s.bulkCalls}}, nil
}

func (s *countingSimulations) loadout(string, *adapter.Settings, config.Ranking) (adapter.DPSMeasurement, error) {
	s.loadoutCalls++
	return adapter.DPSMeasurement{RankMetrics: adapter.RankMetrics{DPS: adapter.Estimate{Mean: float64(s.loadoutCalls)}}}, nil
}

func TestRecordedSimulationResumesExactRequests(t *testing.T) {
	source := &countingSimulations{}
	s := recordedSimulations{dir: t.TempDir(), source: source}
	settings := &adapter.Settings{}
	cfg := config.Ranking{Finalists: 5}
	gear := []*adapter.EquipmentSpec{{Items: []*adapter.ItemSpec{{Id: 1, RandomSuffix: 2, Enchant: 3}}}, {}}
	check := func(id string, want int) {
		t.Helper()
		rows, err := s.bulk(rank.Bulk{ScenarioID: id, Settings: settings, Config: cfg}, gear)
		if err != nil || len(rows) != 1 || rows[0].Index != want || source.bulkCalls != want {
			t.Fatalf("got rows %+v, %d calls, %v; want %d", rows, source.bulkCalls, err, want)
		}
	}
	check("mage/frost", 1)
	check("mage/frost", 1)
	gear[0].Items[0].Enchant++
	check("mage/frost", 2)
	gear[0].Items[0].RandomSuffix++
	check("mage/frost", 3)
	gear[0], gear[1] = gear[1], gear[0]
	check("mage/frost", 4)
	check("mage/arcane", 5)
	cfg.MaxIterations++
	check("mage/arcane", 6)
	if err := protojson.Unmarshal([]byte(`{"player":{"name":"different setup"}}`), settings); err != nil {
		t.Fatal(err)
	}
	check("mage/arcane", 7)
	for range 2 {
		m, err := s.loadout("mage/arcane", settings, cfg)
		if err != nil || m.DPS.Mean != 1 || source.loadoutCalls != 1 {
			t.Fatalf("precision result %+v, %d calls, %v", m, source.loadoutCalls, err)
		}
	}
}
