package adapter

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/wowsims/forever/sim/core/proto"
	pb "google.golang.org/protobuf/proto"
)

// ValidateDPSDonor decodes each staged entry with its original result type.
// The cache key hashes the request kind, so recover the kind from the
// producing target's call journal. Validation never rewrites an entry.
func ValidateDPSDonor(directory string, journal io.Reader) error {
	kinds := make(map[string]string)
	decoder := json.NewDecoder(journal)
	for {
		var event struct{ Key, Kind string }
		err := decoder.Decode(&event)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("reading donor call journal: %w", err)
		}
		if event.Key == "" {
			continue
		}
		if prior, ok := kinds[event.Key]; ok && prior != event.Kind {
			return fmt.Errorf("conflicting donor result types for %s", event.Key)
		}
		kinds[event.Key] = event.Kind
	}
	files, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	for _, file := range files {
		key := strings.TrimSuffix(file.Name(), ".sim")
		var answer pb.Message
		switch kinds[key] {
		case "raid":
			answer = &RaidSimResult{}
		case "bulk":
			answer = &BulkSimResult{}
		case "weights":
			answer = &StatWeightsResult{}
		case "optimize":
			answer = &ReforgeResult{}
		case "stats":
			answer = &proto.ComputeStatsResult{}
		default:
			return fmt.Errorf("unknown donor result type %q for %s", kinds[key], key)
		}
		data, err := os.ReadFile(filepath.Join(directory, file.Name()))
		if err != nil {
			return err
		}
		if _, _, err := decodeEntry(data, key, answer); err != nil {
			return fmt.Errorf("invalid %s donor answer %s: %w", kinds[key], key, err)
		}
	}
	return nil
}
