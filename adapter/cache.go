package adapter

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	pb "google.golang.org/protobuf/proto"
)

// Each acceptance process serves one target. Calls within that target are sequential.
// Ordinary library callers never install a session.
type SimulationSession struct {
	// RunRaid optionally supplies the uncached raid result. Cache lookup, storage,
	// provenance and observation still run through the ordinary session.
	RunRaid                 func(*RaidSimRequest) *RaidSimResult
	reservedRaidExecution   string
	cachedRaidExecution     func(CallEvent) error
	beforeRaidDispatch      func() error
	beforeRaidMiss          func() error
	requireCurrentSamples   bool
	LogicalRun, UpstreamPin string
	replay                  bool
	PolicyEvidence          func(any)
	Identity                *SimIdentity
	Directory, RunID        string
	Deadline                time.Time
	MaxCall                 time.Duration
	OnBoundary              func(kind string, estimate time.Duration)
	OnStage                 func(string)
	Observe                 func(CallEvent)
	Stage                   string
	BulkPerIteration        time.Duration
	perIteration            time.Duration
	lastDuration            time.Duration
}
type CallEvent struct {
	EstimatedSeconds float64 `json:"estimated_seconds"`
	Key              string  `json:"key"`
	Kind             string  `json:"kind"`
	Stage            string  `json:"stage"`
	Created          string  `json:"created_run"`
	ExecutionID      string  `json:"execution_id,omitempty"`
	Hit              bool    `json:"hit"`
	Iterations       int64   `json:"iterations"`
	Seconds          float64 `json:"seconds"`
}

var currentSession atomic.Pointer[SimulationSession]
var errSegmentDeadline = errors.New("segment deadline reached")

func (s *SimulationSession) Install() (func(), error) {
	if err := os.MkdirAll(s.Directory, 0755); err != nil {
		return nil, err
	}
	if !currentSession.CompareAndSwap(nil, s) {
		return nil, fmt.Errorf("a simulation target is already active")
	}
	return func() { currentSession.CompareAndSwap(s, nil) }, nil
}

func currentStage() string {
	if s := currentSession.Load(); s != nil {
		return s.Stage
	}
	return ""
}

func StageScope(name string) func() {
	previous := currentStage()
	SimulationStage(name)
	return func() { SimulationStage(previous) }
}

func SimulationStage(name string) {
	if s := currentSession.Load(); s != nil {
		s.Stage = name
		if s.OnStage != nil {
			s.OnStage(name)
		}
	}
}

// HasSimulationCache identifies a live session that can reserve on an exact cache miss.
func HasSimulationCache() bool {
	if s := currentSession.Load(); s != nil && !s.replay {
		return true
	}
	return false
}

// TrackRaidExecution binds a cache miss to the ID persisted by its caller.
// On a hit, return the work that originally produced the exact cached result,
// independently of the current invocation's zero-cost read event.
func TrackRaidExecution(id string, cached func(CallEvent) error) func() {
	s := currentSession.Load()
	if s == nil {
		return func() {}
	}
	priorID, priorCached := s.reservedRaidExecution, s.cachedRaidExecution
	s.reservedRaidExecution, s.cachedRaidExecution = id, cached
	return func() { s.reservedRaidExecution, s.cachedRaidExecution = priorID, priorCached }
}

// BeforeRaidMiss runs admission after an exact cache lookup and before dispatch.
func BeforeRaidMiss(f func() error) func() {
	s := currentSession.Load()
	if s == nil {
		return func() {}
	}
	old := s.beforeRaidMiss
	s.beforeRaidMiss = f
	return func() { s.beforeRaidMiss = old }
}

// BeforeRaidDispatch records admission after deadline checks and immediately before the simulator call.
func BeforeRaidDispatch(f func() error) func() {
	s := currentSession.Load()
	if s == nil {
		return func() {}
	}
	old := s.beforeRaidDispatch
	s.beforeRaidDispatch = f
	return func() { s.beforeRaidDispatch = old }
}

// PolicyJournal is installed only for an ordinary DPS publication.
func PolicyJournal() func(any) {
	if s := currentSession.Load(); s != nil {
		return s.PolicyEvidence
	}
	return nil
}

// ReplayCached runs the counterfactual search using the exact saved requests.
// A cache miss terminates replay at the missing sample block, before simulation.
func ReplayCached(f func() error) error {
	return ReplayCachedWithEvidence(PolicyJournal(), f)
}

func ReplayCachedWithEvidence(record func(any), f func() error) error {
	session := currentSession.Load()
	if session == nil || record == nil {
		return errors.New("replay requires a simulation journal")
	}
	replay := *session
	replay.replay = true
	replay.PolicyEvidence = record
	replay.OnStage = nil
	replay.Observe = nil
	currentSession.Store(&replay)
	defer currentSession.Store(session)
	return f()
}

// SampleOrigin identifies the execution that produced a paired sample block.
type SampleOrigin struct {
	LogicalRun  string `json:"logical_run"`
	UpstreamPin string `json:"upstream_pin"`
	WorkflowRun string `json:"workflow_run"`
}

func (o SampleOrigin) Matches(run, pin string) bool {
	return run != "" && pin != "" && o.LogicalRun == run && o.UpstreamPin == pin && o.WorkflowRun != ""
}

// RequireCurrentSamples scopes paired DPS requests to the logical publication.
// Compatible requests elsewhere keep their ordinary cross-publication cache.
func RequireCurrentSamples() func() {
	s := currentSession.Load()
	if s == nil {
		return func() {}
	}
	previous := s.requireCurrentSamples
	s.requireCurrentSamples = true
	return func() { s.requireCurrentSamples = previous }
}

type entryHeader struct {
	SurvivalRange                    *survivalRangeID `json:",omitempty"`
	Origin                           SampleOrigin     `json:",omitzero"`
	Key, Checksum, Created, LastUsed string
	Duration                         time.Duration
	ExecutionID                      string `json:",omitempty"`
}

func atomicWrite(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".call-*")
	if err != nil {
		return err
	}
	defer func() {
		if err := os.Remove(f.Name()); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("warning: removing cache temporary file: %v", err)
		}
	}()
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
func storeEntry(path string, h entryHeader, zipped []byte) error {
	header, err := json.Marshal(h)
	if err != nil {
		return err
	}
	return atomicWrite(path, append(append(header, '\n'), zipped...))
}
func decodeEntry(data []byte, key string, answer pb.Message) (entryHeader, []byte, error) {
	line, compressed, ok := bytes.Cut(data, []byte{'\n'})
	var h entryHeader
	if !ok || json.Unmarshal(line, &h) != nil || h.Key != key || h.Created == "" || h.LastUsed == "" || h.Duration <= 0 {
		return h, nil, fmt.Errorf("invalid entry header")
	}
	digest := sha256.Sum256(compressed)
	if hex.EncodeToString(digest[:]) != h.Checksum {
		return h, nil, fmt.Errorf("answer checksum mismatch")
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return h, nil, err
	}
	raw, err := io.ReadAll(reader)
	if err != nil {
		return h, nil, err
	}
	return h, compressed, pb.Unmarshal(raw, answer)
}

// The header is separate from the compressed protobuf so eviction can inspect it
// without decoding answers, and hits can update last use without recompression.
func cachedCall[Q, R pb.Message](kind string, req Q, blank R, planned int64, call func(Q) R, iterations func(R) int64) (R, error) {
	return cachedCallWithOrigin(kind, req, blank, planned, call, iterations, nil)
}

func cachedCallWithOrigin[Q, R pb.Message](kind string, req Q, blank R, planned int64, call func(Q) R, iterations func(R) int64, origin *SampleOrigin) (R, error) {
	return cachedCallInNamespace(kind, kind, req, blank, planned, call, iterations, origin, nil)
}

func cachedCallInNamespace[Q, R pb.Message](kind, namespace string, req Q, blank R, planned int64, call func(Q) R, iterations func(R) int64, origin *SampleOrigin, sampleRange *survivalRangeID) (R, error) {
	s := currentSession.Load()
	if s == nil {
		return call(req), nil
	}
	start := time.Now()
	key, err := s.Identity.key(namespace, req)
	if err != nil {
		return blank, err
	}
	path := filepath.Join(s.Directory, key+".sim")
	cost := s.perIteration
	if kind == "bulk" && s.BulkPerIteration > 0 {
		cost = s.BulkPerIteration
	}
	estimate := time.Duration(planned) * cost
	observe := func(hit bool, created, executionID string, n int64) {
		if s.Observe != nil {
			s.Observe(CallEvent{estimate.Seconds(), key, kind, s.Stage, created, executionID, hit, n, time.Since(start).Seconds()})
		}
	}
	data, err := os.ReadFile(path)
	requireCurrent := origin != nil && s.requireCurrentSamples
	if requireCurrent {
		var header entryHeader
		line, _, _ := bytes.Cut(data, []byte{'\n'})
		validHeader := json.Unmarshal(line, &header) == nil && header.Origin.Matches(s.LogicalRun, s.UpstreamPin)
		if (err == nil && !validHeader) || errors.Is(err, os.ErrNotExist) {
			// An older compatible answer must remain available for ordinary search
			// and replay. Continuations may have restored just the scoped answer.
			scopedKey, keyErr := s.Identity.key(kind+"/publication/"+s.LogicalRun+"/"+s.UpstreamPin, req)
			if keyErr != nil {
				return blank, keyErr
			}
			scopedPath := filepath.Join(s.Directory, scopedKey+".sim")
			scoped, readErr := os.ReadFile(scopedPath)
			if err == nil || !errors.Is(readErr, os.ErrNotExist) {
				key, path, data, err = scopedKey, scopedPath, scoped, readErr
			}
		}
	}
	if err == nil {
		h, compressed, decodeErr := decodeEntry(data, key, blank)
		if decodeErr == nil && h.SurvivalRange != nil && (sampleRange == nil || *h.SurvivalRange != *sampleRange) {
			decodeErr = errors.New("survival range identity mismatch")
		}
		if decodeErr == nil && (!requireCurrent || h.Origin.Matches(s.LogicalRun, s.UpstreamPin)) {
			if origin != nil {
				*origin = h.Origin
			}
			if s.replay {
				s.PolicyEvidence(map[string]any{"branch": "off", "request": key, "kind": kind, "sample_iterations": iterations(blank), "execution_seconds": h.Duration.Seconds(), "created_run": h.Created, "execution_id": h.ExecutionID})
				s.lastDuration = h.Duration
				return blank, nil
			}
			if h.LastUsed != s.RunID {
				h.LastUsed = s.RunID
				if err := storeEntry(path, h, compressed); err != nil {
					return blank, err
				}
			}
			s.lastDuration = h.Duration
			if s.cachedRaidExecution != nil && kind == "raid" {
				producer := CallEvent{Kind: kind, Stage: s.Stage, Key: key, Created: h.Created, ExecutionID: h.ExecutionID,
					Iterations: iterations(blank), Seconds: h.Duration.Seconds()}
				if err := s.cachedRaidExecution(producer); err != nil {
					return blank, err
				}
			}
			observe(true, h.Created, h.ExecutionID, 0)
			return blank, nil
		}
		if decodeErr != nil {
			if s.replay {
				return blank, fmt.Errorf("unreadable policy-off sample block %s: %w", key, decodeErr)
			}
			log.Printf("warning: deleting corrupt %s entry %s: %v", kind, key, decodeErr)
			if err := os.Remove(path); err != nil {
				return blank, err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return blank, err
	}

	if s.replay {
		return blank, fmt.Errorf("missing policy-off %s sample block %s (%d planned iterations)", kind, key, planned)
	}
	if s.beforeRaidMiss != nil && kind == "raid" {
		if err := s.beforeRaidMiss(); err != nil {
			return blank, err
		}
	}
	if estimate > s.MaxCall {
		return blank, fmt.Errorf("%s %s estimate %s exceeds call limit %s", kind, key, estimate, s.MaxCall)
	}
	if !s.Deadline.IsZero() && !time.Now().Before(s.Deadline) {
		if s.OnBoundary != nil {
			s.OnBoundary(kind, estimate)
		}
		return blank, fmt.Errorf("%w before %s (estimated %s)", errSegmentDeadline, kind, estimate)
	}
	if kind == "raid" && s.beforeRaidDispatch != nil {
		if err := s.beforeRaidDispatch(); err != nil {
			return blank, err
		}
	}
	started := time.Now()
	log.Printf("starting %s call %s (estimated %s)", kind, key, estimate)
	executionID := fmt.Sprintf("%s/%s/%s/%d", s.RunID, os.Getenv("GITHUB_RUN_ATTEMPT"), os.Getenv("RUNNER_NAME"), started.UnixNano())
	if kind == "raid" && s.reservedRaidExecution != "" {
		executionID = s.reservedRaidExecution
	}
	result := call(req)
	defer func() { observe(false, s.RunID, executionID, iterations(result)) }()
	s.lastDuration = max(time.Nanosecond, time.Since(started))
	// All five upstream result types report failures on one of these fields.
	m := result.ProtoReflect()
	for _, fd := range []string{"error", "error_result"} {
		if f := m.Descriptor().Fields().ByTextName(fd); f != nil && m.Has(f) {
			return result, nil
		}
	}
	raw, err := deterministic.Marshal(result)
	if err != nil {
		return blank, err
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		return blank, err
	}
	if err := zw.Close(); err != nil {
		return blank, err
	}
	sum := sha256.Sum256(buf.Bytes())
	header := entryHeader{SurvivalRange: sampleRange, Key: key, Checksum: hex.EncodeToString(sum[:]), Created: s.RunID, LastUsed: s.RunID, Duration: s.lastDuration, ExecutionID: executionID}
	header.Origin = SampleOrigin{LogicalRun: s.LogicalRun, UpstreamPin: s.UpstreamPin, WorkflowRun: s.RunID}
	if origin != nil {
		*origin = header.Origin
	}
	err = storeEntry(path, header, buf.Bytes())
	return result, err
}

// UseFixedEstimate avoids a calibration sim on targets that only measure fixed gear.
// Use the configured ranking cost per iteration to budget their calls.
func (s *SimulationSession) UseFixedEstimate() { s.perIteration = s.BulkPerIteration }

func (s *SimulationSession) Calibrate(id string, settings *Settings) error {
	const iterations = 100
	r := RaidSim(id, SoloRaidRequest(settings, iterations))
	if r.GetError() != nil {
		return fmt.Errorf("time calibration: %s", r.Error.Message)
	}
	if r.GetIterationsDone() != iterations {
		return fmt.Errorf("calibration returned %d iterations", r.GetIterationsDone())
	}
	s.perIteration = max(time.Nanosecond, s.lastDuration/iterations)
	return nil
}
