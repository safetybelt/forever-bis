package adapter

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/wowsims/forever/sim/core/proto"
	pb "google.golang.org/protobuf/proto"
)

func TestSimFingerprintAndRecordKeys(t *testing.T) {
	tree := fstest.MapFS{}
	for _, name := range []string{"go.sum", "sim/mage/m.go", "sim/warlock/w.go", "sim/core/s.go", "sim/new/s.go", "ui/excluded.go", "sim/mage/m_test.go", "proto/shared.proto"} {
		tree[name] = &fstest.MapFile{Data: []byte(name)}
	}
	db := &ItemDatabase{Items: []*proto.UIItem{{Id: 1}, {Id: 2}}, Enchants: []*proto.UIEnchant{{EffectId: 3}, {EffectId: 3}}, RandomSuffixes: []*proto.ItemRandomSuffix{{Id: 4}}}
	fingerprint := func() *SimIdentity {
		t.Helper()
		s, err := FingerprintSim(tree, db, "mage", map[string]string{"mage": "sim/mage", "warlock": "sim/warlock"})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	base := fingerprint()
	for name, f := range tree {
		original := f.Data
		f.Data = []byte("changed")
		same := fingerprint().Fingerprint == base.Fingerprint
		want := name == "sim/warlock/w.go" || strings.HasPrefix(name, "ui/") || strings.HasSuffix(name, "_test.go")
		if same != want {
			t.Errorf("%s: unchanged=%t", name, same)
		}
		f.Data = original
	}
	req := &EquipmentSpec{Items: []*ItemSpec{{Id: 1, Enchant: 3, RandomSuffix: 4}}}
	key := func(s *SimIdentity) string {
		t.Helper()
		k, err := s.key("stats", req)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	old := key(base)
	db.Items[1].Name = "unused"
	if key(fingerprint()) != old {
		t.Fatal("unreferenced item invalidated request")
	}
	for _, edit := range []func(){func() { db.Items[0].Name = "item" }, func() { db.Enchants[1].Name = "enchant" }, func() { db.RandomSuffixes[0].Name = "suffix" }} {
		edit()
		s := fingerprint()
		k := key(s)
		if k == old || s.Fingerprint != base.Fingerprint {
			t.Fatal("record must affect request alone")
		}
		old = k
	}
	db.Zones = []*proto.UIZone{{Id: 5}}
	if fingerprint().Fingerprint == base.Fingerprint {
		t.Fatal("global table ignored")
	}
}

func TestChunkedFinalists(t *testing.T) {
	const m = 3
	budget := plannedBulkIterations(7, m, 10000)
	var gear []*EquipmentSpec
	for i := 64; i > 0; i-- {
		gear = append(gear, &EquipmentSpec{Items: []*ItemSpec{{Id: int32(i)}}})
	}
	rows, err := chunkedRanking(gear, m, budget, 10000, func(chunk []*EquipmentSpec) ([]BulkDPSRow, error) {
		if plannedBulkIterations(len(chunk), m, 10000) > budget {
			t.Fatal("oversized call")
		}
		for i := 1; i < len(chunk); i++ {
			if chunk[i-1].Items[0].Id > chunk[i].Items[0].Id {
				t.Fatal("unstable chunk order")
			}
		}
		var top []BulkDPSRow
		for i := len(chunk) - 1; i >= 0 && len(top) < m; i-- {
			top = append(top, BulkDPSRow{Index: i})
		}
		return top, nil
	})
	if err != nil || len(rows) != m {
		t.Fatalf("%v %v", rows, err)
	}
	for i, r := range rows {
		if i != r.Index {
			t.Fatalf("top %d original index %d", i, r.Index)
		}
	}
}

func TestSeededProcessResume(t *testing.T) {
	if dir := os.Getenv("BIS_FIXTURE_CACHE"); dir != "" {
		end, err := strconv.Atoi(os.Getenv("BIS_FIXTURE_END"))
		if err != nil {
			t.Fatal(err)
		}
		var calls, hits int
		s := &SimulationSession{Identity: &SimIdentity{Fingerprint: "fixture"}, Directory: dir, RunID: fmt.Sprint(end), MaxCall: time.Hour}
		s.Observe = func(e CallEvent) {
			if e.Hit {
				hits++
			} else {
				calls++
			}
		}
		closeSession, err := s.Install()
		if err != nil {
			t.Fatal(err)
		}
		defer closeSession()
		for i := 1; i <= 4; i++ {
			req := &RaidSimRequest{SimOptions: seededOptions("fixture", &proto.SimOptions{Iterations: int32(i)})}
			r, err := cachedCall("raid", req, &RaidSimResult{}, 1, func(q *RaidSimRequest) *RaidSimResult {
				if i == 2 && os.Getenv("BIS_FIXTURE_CANCEL") == "1" {
					fmt.Println("inside second upstream call")
					time.Sleep(time.Minute)
				}
				return &RaidSimResult{IterationsDone: q.SimOptions.Iterations}
			}, func(r *RaidSimResult) int64 { return int64(r.IterationsDone) })
			if i > end && errors.Is(err, errSegmentDeadline) {
				break
			}
			if err != nil || r.IterationsDone != int32(i) {
				t.Fatalf("call %d: %v %v", i, r, err)
			}
			if i == end {
				s.Deadline = time.Now()
			}
		}
		t.Logf("sims_run=%d hits=%d", calls, hits)
		return
	}
	dir := t.TempDir()
	for _, end := range []int{1, 2, 3, 4, 4} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestSeededProcessResume$", "-test.v")
		cmd.Env = append(os.Environ(), "BIS_FIXTURE_CACHE="+dir, "BIS_FIXTURE_END="+strconv.Itoa(end))
		files, err := filepath.Glob(filepath.Join(dir, "*.sim"))
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), fmt.Sprintf("sims_run=%d hits=%d", end-len(files), len(files))) {
			t.Fatalf("%s %v", out, err)
		}
		t.Log(strings.TrimSpace(string(out)))
	}
}

func TestCancelDuringCall(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSeededProcessResume$", "-test.v")
	child.Env = append(os.Environ(), "BIS_FIXTURE_CACHE="+dir, "BIS_FIXTURE_END=3", "BIS_FIXTURE_CANCEL=1")
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(stdout)
	for lines.Scan() && lines.Text() != "inside second upstream call" {
	}
	if lines.Text() != "inside second upstream call" {
		t.Fatalf("upstream call never started: %v", child.Wait())
	}
	cancel()
	if err := child.Wait(); err == nil {
		t.Fatal("expected the in-flight call to be interrupted")
	}
	resumed := exec.Command(os.Args[0], "-test.run=^TestSeededProcessResume$", "-test.v")
	resumed.Env = append(os.Environ(), "BIS_FIXTURE_CACHE="+dir, "BIS_FIXTURE_END=4")
	out, err := resumed.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "sims_run=3 hits=1") {
		t.Fatalf("resume after cancellation: %s %v", out, err)
	}
}

func TestCorruptCallRecomputed(t *testing.T) {
	s := &SimulationSession{Identity: &SimIdentity{}, Directory: t.TempDir(), RunID: "a", MaxCall: time.Hour}
	closeSession, err := s.Install()
	if err != nil {
		t.Fatal(err)
	}
	defer closeSession()
	req := &EquipmentSpec{}
	key, err := s.Identity.key("fixture", req)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(s.Directory, key+".sim")
	var runs int
	run := func() {
		r, err := cachedCall("fixture", req, &EquipmentSpec{}, 0, func(q *EquipmentSpec) *EquipmentSpec { runs++; return pb.CloneOf(q) }, func(*EquipmentSpec) int64 { return 0 })
		if err != nil || !pb.Equal(req, r) {
			t.Fatalf("%v %v", r, err)
		}
	}
	run()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] ^= 1
	if err := os.WriteFile(file, data, 0644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)
	run()
	run()
	if !strings.Contains(buf.String(), "checksum") || runs != 2 {
		t.Fatalf("%s, sims_run=%d", buf.String(), runs)
	}
	names, err := os.ReadDir(s.Directory)
	if err != nil || len(names) != 1 || names[0].Name() != key+".sim" {
		t.Fatal("unexpected cache files", names, err)
	}
}

func TestBulkChunksIgnoreRunnerSpeed(t *testing.T) {
	a := SimulationSession{MaxCall: 30 * time.Minute, BulkPerIteration: 4 * time.Millisecond, perIteration: time.Millisecond}
	b := a
	b.perIteration = 9 * time.Millisecond
	if a.bulkBudget() != b.bulkBudget() || a.bulkBudget() != 450000 {
		t.Fatal("runner speed changed bulk partition")
	}
}

func TestPolicyReplayUsesOnlyExactSavedCalls(t *testing.T) {
	s := &SimulationSession{Identity: &SimIdentity{}, Directory: t.TempDir(), RunID: "fixture", MaxCall: time.Hour, PolicyEvidence: func(any) {}}
	closeSession, err := s.Install()
	if err != nil {
		t.Fatal(err)
	}
	defer closeSession()
	executed := 0
	call := func(req *EquipmentSpec) error {
		_, err := cachedCall("fixture", req, &EquipmentSpec{}, 0, func(q *EquipmentSpec) *EquipmentSpec { executed++; return pb.CloneOf(q) }, func(*EquipmentSpec) int64 { return 1 })
		return err
	}
	req := &EquipmentSpec{}
	if err := call(req); err != nil {
		t.Fatal(err)
	}
	if err := ReplayCached(func() error { return call(req) }); err != nil {
		t.Fatal(err)
	}
	missing := &EquipmentSpec{Items: []*ItemSpec{{Id: 22383}}}
	if err := ReplayCached(func() error { return call(missing) }); err == nil || !strings.Contains(err.Error(), "missing policy-off fixture sample block") {
		t.Fatal(err)
	}
	if executed != 1 {
		t.Fatalf("replay executed %d additional calls", executed-1)
	}
}
func TestReserveOnlyOnRaidCacheMiss(t *testing.T) {
	s := &SimulationSession{Identity: &SimIdentity{Fingerprint: "coverage-fixture"}, Directory: t.TempDir(), RunID: "fixture", MaxCall: time.Hour}
	closeSession, err := s.Install()
	if err != nil {
		t.Fatal(err)
	}
	defer closeSession()
	reservations, executions := 0, 0
	restore := BeforeRaidMiss(func() error {
		if reservations > 0 {
			return errors.New("selection spent")
		}
		reservations++
		return nil
	})
	defer restore()
	run := func(n int32) error {
		_, err := cachedCall("raid", &RaidSimRequest{SimOptions: seededOptions("fixture", &proto.SimOptions{Iterations: n})}, &RaidSimResult{}, int64(n), func(*RaidSimRequest) *RaidSimResult {
			if reservations != 1 {
				t.Fatal("dispatched before reservation")
			}
			executions++
			return &RaidSimResult{IterationsDone: n}
		}, func(r *RaidSimResult) int64 { return int64(r.IterationsDone) })
		return err
	}
	if err := run(2); err != nil {
		t.Fatal(err)
	}
	if err := run(2); err != nil {
		t.Fatalf("identical cached request: %v", err)
	}
	if err := run(3); err == nil || reservations != 1 || executions != 1 {
		t.Fatalf("%d reservations, %d executions, error %v", reservations, executions, err)
	}
}
