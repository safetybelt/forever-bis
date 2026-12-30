package search

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
)

type segmentBoundary string

// WithTankRaceSegment checkpoints the simulation calls made by a list composer,
// including challenger searches. Replaying a segment restores its exact requests.
func WithTankRaceSegment(c *config.Catalog, tree adapter.Presets, s config.Scenario, dir, kind string, compose func() error) error {
	return withSegment(c, tree, s, s.Builds[0], dir, Target{Kind: kind, Spec: s.Spec}, func(Target) error {
		return compose()
	})
}

func withSegment(c *config.Catalog, tree adapter.Presets, scenario config.Scenario, b config.TalentBuild, dir string, task Target, execute func(Target) error) (err error) {

	identity, err := adapter.FingerprintSim(tree, adapter.LoadItemDatabase(), b.Settings.Player.Class.String(), c.ClassDirectories)
	if err != nil {
		return err
	}
	if expected := os.Getenv("SIM_FINGERPRINT"); expected != "" && expected != identity.Fingerprint {
		return fmt.Errorf("restored fingerprint %q, loaded %q", expected, identity.Fingerprint)
	}
	if task.Kind == TankSurvivalTarget || task.Kind == TankThreatTarget {
		task.simulator = SurvivalSimulator{UpstreamCommit: tree.Commit, Fingerprint: identity.Fingerprint}
	}
	identity.Fingerprint += "/" + scenario.FightProfileVersion
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	// The marker belongs to this invocation, even when a local caller reuses dir.
	if err := os.Remove(filepath.Join(dir, "incomplete")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	journal, err := os.OpenFile(filepath.Join(dir, "calls.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, journal.Close()) }()
	defer func() {
		if r := recover(); r != nil {
			boundary, ok := r.(segmentBoundary)
			if !ok {
				panic(r)
			}
			err = errors.Join(err, os.WriteFile(filepath.Join(dir, "incomplete"), []byte(boundary), 0644))
		}
	}()
	deadline := time.Now().Add(time.Duration(c.Resume.SegmentMinutes) * time.Minute)
	if value := os.Getenv("SEGMENT_DEADLINE"); value != "" {
		deadline, err = time.Parse(time.RFC3339, value)
		if err != nil {
			return err
		}
	}
	run := os.Getenv("GITHUB_RUN_ID")
	if run == "" {
		run = "local"
	}
	session := adapter.SimulationSession{LogicalRun: os.Getenv("LOGICAL"), UpstreamPin: tree.Commit, BulkPerIteration: time.Duration(c.Resume.BulkMSPerIteration * float64(time.Millisecond)), Identity: identity, Directory: filepath.Join(dir, "simulations"), RunID: run, MaxCall: time.Duration(c.Resume.MaxCallMinutes) * time.Minute, Deadline: deadline, Stage: "calibration"}
	if cache := os.Getenv("SIM_CACHE"); cache != "" {
		session.Directory = cache
	}
	session.OnBoundary = func(kind string, estimate time.Duration) {
		panic(segmentBoundary(fmt.Sprintf("segment limit before %s (estimated %s)", kind, estimate)))
	}
	enc := json.NewEncoder(journal)
	var journalErr error
	record := func(value any) {
		if journalErr == nil {
			journalErr = enc.Encode(value)
		}
	}
	if scenario.Role == config.DPS && os.Getenv("PUBLISH") == "true" && (task.Kind == "build" || task.Kind == "audit") {
		session.PolicyEvidence = func(v any) {
			record(map[string]any{"policy": v, "target": task, "timestamp_ms": time.Now().UnixMilli()})
		}
	}
	session.Observe = func(e adapter.CallEvent) {
		record(struct {
			Completed int64  `json:"completed_ms"`
			Target    Target `json:"target"`
			adapter.CallEvent
		}{time.Now().UnixMilli(), task, e})
	}
	session.OnStage = func(stage string) {
		record(map[string]any{"target": task, "stage": stage, "at": time.Now().UnixMilli()})
	}
	session.OnStage(session.Stage)
	defer func() { session.OnStage(""); err = errors.Join(err, journalErr) }()
	if task.Kind == TankSurvivalTarget {
		task.progress, err = restoreSurvivalProgress(dir, task.Spec+"/"+task.Build)
		if err != nil {
			return err
		}
		defer func() { record(map[string]any{"survival_progress": task.progress, "target": task}) }()
	}
	closeSession, err := session.Install()
	if err != nil {
		return err
	}
	defer closeSession()
	if task.Kind == "fixed" {
		session.UseFixedEstimate()
		return execute(task)
	}
	if err := session.Calibrate(task.Spec+"/"+task.Build, b.Settings); err != nil {
		return err
	}
	return execute(task)
}
