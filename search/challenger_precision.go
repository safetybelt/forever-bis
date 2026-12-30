package search

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

// Both ranges start at the scenario's first seed. The block digest covers the
// exact ordered float64 observations, independently of the request digest.
type precisionBlock struct {
	placeSample
	Simulator float64 `json:"simulator_error_pct"`
	Auditor   float64 `json:"audit_error_pct"`
}
type precisionAttempt struct {
	Restored   bool               `json:"restored,omitempty"`
	Run        string             `json:"logical_run"`
	Original   precisionBlock     `json:"original"`
	Target     float64            `json:"ordinary_target_pct"`
	Tighter    float64            `json:"follow_up_target_pct"`
	Request    string             `json:"follow_up_request"`
	Returned   *precisionBlock    `json:"returned,omitempty"`
	Work       *adapter.CallEvent `json:"work"`
	Additional int                `json:"additional_observations"`
	Status     string             `json:"status"`
	Reason     string             `json:"reason,omitempty"`
}
type precisionCheckpoint struct {
	precisionAttempt
	CachedExecution   string    `json:"cached_execution,omitempty"`
	ReservedExecution string    `json:"reserved_execution,omitempty"`
	ExactRequest      []byte    `json:"exact_request"`
	Values            []float64 `json:"accepted_values,omitempty"`
}

func finiteNumber(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

func precisionErrors(values []float64) (estimate adapter.Estimate, simulator, auditor float64, ok bool) {
	var mean, m2 float64
	for i, x := range values {
		delta := x - mean
		mean += delta / float64(i+1)
		m2 += delta * (x - mean)
	}
	n := float64(len(values))
	if n < 2 || !(mean > 0) {
		return
	}
	sd := math.Sqrt(m2 / n)
	factor := 100 * 1.96 * sd / mean
	simulator, auditor = factor/math.Sqrt(n), factor/math.Sqrt(n-1)
	estimate = adapter.Estimate{Mean: mean, Error95: 1.96 * sd / math.Sqrt(n-1), Samples: int32(len(values))}
	ok = finiteNumber(mean) && finiteNumber(simulator) && finiteNumber(auditor)
	return
}

func (s auditSample) validCountAndEstimate(cfg config.Ranking) bool {
	n := len(s.Values)
	return n >= 2 && n <= int(cfg.MaxIterations) && n == int(s.DPS.Samples) &&
		finiteNumber(s.DPS.Mean) && s.DPS.Mean > 0 && finiteNumber(s.DPS.Error95) && s.DPS.Error95 >= 0
}

func (s auditSample) followUpEligible(cfg config.Ranking) bool {
	if !s.validCountAndEstimate(cfg) {
		return false
	}
	_, sim, audit, ok := precisionErrors(s.Values)
	return ok && precisionStop(cfg, s.DPS.Samples, sim, audit)
}

func precisionStop(cfg config.Ranking, n int32, simulator, auditor float64) bool {
	return n >= 2 && n < cfg.MaxIterations && finiteNumber(cfg.TargetErrorPct) && cfg.TargetErrorPct > 0 && simulator <= cfg.TargetErrorPct && cfg.TargetErrorPct < auditor
}

func (e *engine) challengerMetrics(g loadout, slot adapter.ItemSlot, key string, groups []string) (Metrics, *precisionAttempt, error) {
	original := e.auditSamples[key]
	var m Metrics
	if original.Origin.Matches(e.auditRun, e.upstreamPin) && original.validCountAndEstimate(e.cfg) {
		m = Metrics{sampleOrigin: original.Origin, scenario: e.id, iterations: original.Values, DPS: original.DPS}
	} else {
		var err error
		m, err = e.slotMetrics(g, slot)
		if !m.sampleOrigin.Matches(e.auditRun, e.upstreamPin) || !m.auditSample().validCountAndEstimate(e.cfg) {
			if err == nil {
				err = errors.New("invalid ordinary challenger sample block")
			}
			return Metrics{}, nil, err
		}
	}
	estimate, sim, audit, ok := precisionErrors(m.iterations)
	target := e.cfg.TargetErrorPct
	if !ok || !finiteNumber(target) || target <= 0 {
		return Metrics{}, nil, errors.New("invalid challenger precision")
	}
	if audit <= target {
		m.DPS = estimate
		return m, nil, nil
	}
	if !precisionStop(e.cfg, m.DPS.Samples, sim, audit) {
		return Metrics{}, nil, errors.New("challenger exceeds audit precision target")
	}
	return e.extendChallenger(key, g, m, groups)
}

func describePrecision(key string, g loadout, m Metrics) precisionBlock {
	ref := sampleReference(key, g, m)
	_, sim, audit, _ := precisionErrors(m.iterations)
	return precisionBlock{ref, sim, audit}
}

func (e *engine) journalPrecision(attempt *precisionAttempt, groups []string) {
	if journal := adapter.PolicyJournal(); journal != nil {
		journal(map[string]any{"precision_follow_up": attempt, "groups": groups, "build": e.id})
	}
}

func (e *engine) extendChallenger(key string, g loadout, original Metrics, groups []string) (Metrics, *precisionAttempt, error) {
	cfg := e.cfg
	n := float64(len(original.iterations))
	cfg.TargetErrorPct *= math.Sqrt((n - 1) / n)
	request, raw, err := e.exactAuditRequest(g, cfg.TargetErrorPct)
	if err != nil {
		return Metrics{}, nil, err
	}
	pair, _ := e.pair(g)
	settings := withGear(e.base, g, pair)
	state := precisionCheckpoint{
		precisionAttempt: precisionAttempt{
			Run: e.auditRun, Original: describePrecision(key, g, original),
			Target: e.cfg.TargetErrorPct, Tighter: cfg.TargetErrorPct, Request: request,
			Status: "pending", Reason: "follow-up completion uncertain",
		},
		ExactRequest: raw,
	}
	if err := os.MkdirAll(e.precisionDir, 0755); err != nil {
		return Metrics{}, nil, err
	}
	name := fmt.Sprintf("%x.json", sha256.Sum256([]byte(e.auditRun+"/"+state.Original.Request)))
	path := filepath.Join(e.precisionDir, name)
	if err := precisionReceipt("restore", path); err != nil {
		return Metrics{}, &state.precisionAttempt, err
	}
	var saved precisionCheckpoint
	err = readTarget(e.precisionDir, name, &saved)
	switch {
	case err == nil:
		if saved.Run != state.Run || saved.Original.Request != key ||
			saved.Original.Block != state.Original.Block || saved.Original.Samples != int(n) ||
			saved.Target != state.Target || saved.Tighter != state.Tighter ||
			saved.Request != request || !slices.Equal(saved.ExactRequest, raw) {
			return Metrics{}, &state.precisionAttempt, errors.New("conflicting precision checkpoint")
		}
		// Older pending checkpoints did not bind the producer to an attempt.
		// A terminal cache recovery written by those versions also lacks attribution.
		if saved.Status == "pending" || (saved.Restored && saved.ReservedExecution == "" && saved.Work != nil && saved.Work.Hit) {
			saved.Work = nil
		}
		saved.Restored = true
		if _, live := e.sims.(liveSimulations); saved.Status != "pending" || !live || !adapter.HasSimulationCache() {
			return saved.result(e, g, original)
		}
		// A lost terminal receipt can still have a completed exact cache entry.
		// Reject the miss inside the adapter, before it can dispatch any work.
		defer adapter.BeforeRaidMiss(func() error { return errors.New("follow-up completion uncertain") })()
		state = saved
	case !errors.Is(err, os.ErrNotExist):
		return Metrics{}, &state.precisionAttempt, err
	default:
		state.ReservedExecution = "precision/" + rand.Text()
		if err := state.write(path, true); err != nil {
			return Metrics{}, &state.precisionAttempt, err
		}
		e.journalPrecision(&state.precisionAttempt, groups)
		if err := precisionReceipt("reserve", path); err != nil {
			return Metrics{}, &state.precisionAttempt, err
		}
	}
	var producer adapter.CallEvent
	defer adapter.TrackRaidExecution(state.ReservedExecution, func(event adapter.CallEvent) error {
		producer = event
		if state.Restored || event.ExecutionID == "" {
			return nil
		}
		// Remember which pre-existing execution this runner actually read. Merely
		// finding a different producer on another runner cannot establish zero cost.
		state.CachedExecution = event.ExecutionID
		if err := state.write(path, false); err != nil {
			return err
		}
		return precisionReceipt("cache-hit", path)
	})()
	measured, measureErr := e.sims.loadout(e.id, settings, cfg)
	if state.Restored && measureErr != nil {
		return state.result(e, g, original)
	}
	state.Work = state.attributedWork(measured.Work, producer)
	state.Status = "outstanding"
	if measureErr != nil {
		state.Reason = measureErr.Error()
	} else {
		state.assess(e, g, original, measured)
	}
	if err := state.write(path, false); err != nil {
		return Metrics{}, &state.precisionAttempt, err
	}
	if err := precisionReceipt("finish", path); err != nil {
		return Metrics{}, &state.precisionAttempt, err
	}
	return state.result(e, g, original)
}

// The invocation journal always charges a cache read zero. The audit records
// the entire logical attempt, including the execution preceding a runner loss.
func (s *precisionCheckpoint) attributedWork(read, producer adapter.CallEvent) *adapter.CallEvent {
	if !read.Hit {
		if read.ExecutionID == "" {
			return nil
		}
		return &read
	}
	read.Seconds = 0
	if !s.Restored {
		return &read
	}
	if s.ReservedExecution == "" || producer.ExecutionID == "" || producer.Key != read.Key || producer.ExecutionID != read.ExecutionID {
		return nil
	}
	if producer.ExecutionID == s.CachedExecution {
		return &read
	}
	if producer.ExecutionID != s.ReservedExecution {
		return nil
	}
	if producer.Iterations <= 0 || producer.Seconds <= 0 {
		return nil
	}
	return &producer
}

func (s *precisionCheckpoint) assess(e *engine, g loadout, original Metrics, m adapter.DPSMeasurement) {
	_, _, _, valid := precisionErrors(m.Iterations)
	sample := auditSample{Origin: m.Origin, DPS: m.DPS, Values: m.Iterations}
	if !valid || !sample.validCountAndEstimate(e.cfg) || !sample.Origin.Matches(e.auditRun, e.upstreamPin) {
		s.Reason = "invalid follow-up sample block"
		return
	}
	metric := Metrics{auditRequestID: s.Request, sampleOrigin: m.Origin, iterations: m.Iterations}
	block := describePrecision(s.Request, g, metric)
	s.Returned = &block
	n := len(original.iterations)
	if len(m.Iterations) < n || !sameObservations(original.iterations, m.Iterations[:n]) {
		s.Reason = "conflicting follow-up prefix"
		return
	}
	s.Additional = len(m.Iterations) - n
	switch {
	case s.Additional == 0:
		s.Reason = "identical follow-up prefix"
	case block.Auditor > s.Target:
		s.Reason = "follow-up exceeds audit precision target"
	default:
		s.Status = "accepted"
		s.Reason = ""
		s.Values = m.Iterations
	}
}

func sameObservations(a, b []float64) bool {
	return slices.EqualFunc(a, b, func(x, y float64) bool { return math.Float64bits(x) == math.Float64bits(y) })
}

func (s *precisionCheckpoint) result(e *engine, g loadout, original Metrics) (Metrics, *precisionAttempt, error) {
	if s.Status != "accepted" {
		return Metrics{}, &s.precisionAttempt, fmt.Errorf("challenger precision: %s", s.Reason)
	}
	est, _, audit, ok := precisionErrors(s.Values)
	m := Metrics{scenario: e.id, auditRequestID: s.Request, iterations: s.Values, DPS: est}
	n := len(original.iterations)
	if s.Returned != nil {
		m.sampleOrigin = s.Returned.Origin
	}
	if !ok || audit > e.cfg.TargetErrorPct || len(s.Values) <= n || len(s.Values) > int(e.cfg.MaxIterations) ||
		!sameObservations(original.iterations, s.Values[:n]) || !m.sampleOrigin.Matches(e.auditRun, e.upstreamPin) ||
		s.Returned.Request != s.Request || s.Returned.Samples != len(s.Values) || s.Additional != len(s.Values)-n ||
		sampleReference(s.Request, g, m).Block != s.Returned.Block {
		return Metrics{}, &s.precisionAttempt, errors.New("invalid saved follow-up evidence")
	}
	return m, &s.precisionAttempt, nil
}

func (s *precisionCheckpoint) write(path string, reserve bool) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".precision-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	_, err = file.Write(data)
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	if reserve {
		return os.Link(file.Name(), path)
	}
	return os.Rename(file.Name(), path)
}

func precisionReceipt(mode, path string) error {
	client := os.Getenv("PRECISION_RECEIPTS")
	if client == "" {
		return nil
	}
	command := exec.Command("node", client, "precision-"+mode, path)
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("precision receipt %s: %w: %s", mode, err, output)
	}
	return nil
}
