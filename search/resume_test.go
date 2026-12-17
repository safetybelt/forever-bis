package search

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/prune"
	pb "google.golang.org/protobuf/proto"
)

// The two dodge-conversion reads reuse one request. A live baseline must
// leave exactly the same request for the boosted read as a cached baseline.
func TestDestructionWeightsReplay(t *testing.T) {
	tree, err := adapter.PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(os.DirFS("../config"), tree)
	if err != nil {
		t.Fatal(err)
	}
	s := c.Scenarios[slices.IndexFunc(c.Scenarios, func(s config.Scenario) bool { return s.Spec == "warlock" })]
	b := s.Builds[slices.IndexFunc(s.Builds, func(b config.TalentBuild) bool { return b.ID == "destruction" })]
	c.Scenarios = []config.Scenario{s}
	pools, err := pool.Build(c, tree, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	session := &adapter.SimulationSession{Identity: &adapter.SimIdentity{Fingerprint: "fixture"}, Directory: t.TempDir(), RunID: "cold", MaxCall: time.Hour}
	closeSession, err := session.Install()
	if err != nil {
		t.Fatal(err)
	}
	defer closeSession()
	var keys []string
	for pass := range 2 {
		var calls []string
		session.Observe = func(e adapter.CallEvent) {
			if (pass == 1) != e.Hit {
				t.Errorf("pass %d: %s %s hit=%t", pass, e.Kind, e.Key, e.Hit)
			}
			calls = append(calls, e.Key)
			// The new raid gear adds haste rating and feral combat skill to the Warlock pool.
			if pass == 0 && e.Kind == "weights" && e.Iterations != 8000 {
				t.Errorf("Destruction pruning ran %d iterations, want 8000", e.Iterations)
			}
		}
		_, err := prune.WeightsAt("warlock/destruction", pb.CloneOf(b.Settings), c.Pruning.StatWeightIterations, pools[s.Spec])
		if err != nil {
			t.Fatal(err)
		}
		if pass == 0 {
			keys = calls
			session.RunID = "resume"
		} else if len(calls) != 3 || !slices.Equal(calls, keys) {
			t.Errorf("expected identical weights and both stats requests on replay")
		}
	}
}
