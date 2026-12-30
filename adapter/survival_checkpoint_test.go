package adapter

import (
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/wowsims/forever/sim/core/proto"
)

// Generate the reviewer's floor case with the production cache writer, range
// identity and compact protobuf. Drive both Node restore consumers on disk.
func TestSurvivalCheckpointRestore(t *testing.T) {
	root := t.TempDir()
	identity := &SimIdentity{Fingerprint: "survival-restore-fixture"}
	req := &RaidSimRequest{SimOptions: seededOptions("protection_paladin/toughness", &proto.SimOptions{SaveAllValues: true})}
	baseSeed := req.SimOptions.RandomSeed
	context, err := identity.key("survival-range-v1/protection_paladin/toughness/fixture-pin", req)
	if err != nil {
		t.Fatal(err)
	}
	for _, copyName := range []string{"incoming", "shared", "tmi-conflict", "matching"} {
		session := SimulationSession{Directory: filepath.Join(root, copyName), RunID: "42", UpstreamPin: "fixture-pin", Identity: identity, MaxCall: time.Minute}
		stop, err := session.Install()
		if err != nil {
			t.Fatal(err)
		}
		for _, start := range []int32{0, 100} {
			setSampleRange(req, baseSeed, int64(start), 100)
			score := func(*RaidSimRequest) *RaidSimResult {
				threat, tmi := make([]float64, 100), make([]float64, 100)
				for i := range threat {
					threat[i] = 100
					if start == 100 && copyName != "shared" {
						threat[i] = 98
					}
					tmi[i] = float64(i)
				}
				if copyName == "tmi-conflict" && start == 100 {
					tmi[0], tmi[1] = tmi[1], tmi[0]
				}
				result := compactSurvivalBlock(tmi, threat)
				if copyName == "matching" {
					result.Logs = "different metadata, same ordered samples"
				}
				return result
			}
			_, err = cachedCallInNamespace("raid", context, req, &RaidSimResult{}, 100, score, func(r *RaidSimResult) int64 { return int64(r.IterationsDone) }, nil, &survivalRangeID{context, start, 100})
			if err != nil {
				stop()
				t.Fatal(err)
			}
		}
		if copyName == "incoming" {
			// A separate, ordinary answer sorts before the conflicting suffix.
			// A restore that validates as it installs would leak this answer.
			suffixKey, err := identity.key(context, req)
			if err != nil {
				t.Fatal(err)
			}
			for {
				req.SimOptions.RandomSeed++
				key, err := identity.key("raid", req)
				if err != nil {
					t.Fatal(err)
				}
				if key < suffixKey {
					break
				}
			}
			_, err = cachedCall("raid", req, &RaidSimResult{}, 100, func(*RaidSimRequest) *RaidSimResult { return &RaidSimResult{IterationsDone: 100} }, func(r *RaidSimResult) int64 { return int64(r.IterationsDone) })
			if err != nil {
				stop()
				t.Fatal(err)
			}
		}
		stop()
	}
	output, err := exec.Command("node", "testdata/survival-checkpoint.mjs", root).CombinedOutput()
	if err != nil {
		t.Fatalf("checkpoint restore: %v\n%s", err, output)
	}
	t.Logf("%s", output)
}
