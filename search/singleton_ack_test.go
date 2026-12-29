package search

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
)

func TestFourteenthReservationAcknowledgment(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "coverage.json")
	artifacts := t.TempDir()
	client, err := filepath.Abs("testdata/singleton-receipts.mjs")
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"LOGICAL": "42", "TASK": `{"spec":"mage","build":"fire"}`, "FIXTURE_ARTIFACTS": artifacts,
		"GITHUB_RUN_ID": "42", "GITHUB_RUN_ATTEMPT": "1", "GITHUB_REF_NAME": "main",
		"GITHUB_REPOSITORY_ID": "7", "GITHUB_RETENTION_DAYS": "90", "SINGLETON_RECEIPTS": client,
	} {
		t.Setenv(k, v)
	}
	command := func(mode string) []byte {
		t.Helper()
		out, err := exec.Command("node", client, mode, path).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %s (%v)", mode, out, err)
		}
		return out
	}
	restore := func(run, want string) {
		t.Helper()
		t.Setenv("GITHUB_RUN_ID", run)
		raw := command("restore")
		var writer struct {
			Allowance string
			ID        int
		}
		if err := json.Unmarshal(raw, &writer); err != nil || writer.Allowance != want {
			t.Fatalf("restore %s: %s, %v", run, raw, err)
		}
		t.Setenv("SINGLETON_WRITER", string(raw))
		t.Setenv("SINGLETON_WRITER_ID", fmt.Sprint(writer.ID))
		t.Setenv("SINGLETON_ALLOWANCE", writer.Allowance)
	}
	engineForCheckpoint := func() (*engine, loadout, *singletonFixtureSim) {
		t.Helper()
		t.Setenv("SINGLETON_CHECKPOINT", "")
		e, w, sim := historicalSingleton(t, "mage-fire-build")
		e.id = "mage/fire"
		for g, m := range e.weaponFinals {
			m.metrics.scenario = e.id
			e.weaponFinals[g] = m
		}
		t.Setenv("SINGLETON_CHECKPOINT", path)
		if err := e.startSingletons(); err != nil {
			t.Fatal(err)
		}
		return e, w, sim
	}
	restore("42", "verified")
	e, _, _ := engineForCheckpoint()
	const selection = "dungeon/Alliance"
	for s := range singletonSelections() {
		if s.key() != selection {
			e.singletons.Reservations[s.key()] = &pairReservation{Request: s.key(), Status: "failed"}
		}
	}
	if err := e.singletons.save(); err != nil {
		t.Fatal(err)
	}
	command("close")
	restore("43", "verified")
	e, w, _ := engineForCheckpoint()
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const fourteenth = "singleton-v1-42-mage-fire-1"
	t.Setenv("FAIL_RECEIPT", fourteenth)
	confirmed := 0
	func() {
		e.sims = liveSimulations{}
		session := adapter.SimulationSession{Identity: &adapter.SimIdentity{}, Directory: t.TempDir(), RunID: "43", MaxCall: time.Hour,
			Observe: func(event adapter.CallEvent) {
				if !event.Hit {
					confirmed++
				}
			}}
		closeSession, err := session.Install()
		if err != nil {
			t.Fatal(err)
		}
		defer closeSession()
		if err := e.coverSingletons(w, nil); err == nil || !strings.Contains(err.Error(), "persist singleton receipt 1") {
			t.Fatalf("expected failed acknowledgment: %v", err)
		}
	}()
	if _, err := os.Stat(filepath.Join(artifacts, fourteenth)); !os.IsNotExist(err) {
		t.Fatal("failed upload created an artifact")
	}
	r := e.singletons.Reservations[selection]
	if r == nil || r.Status != "reserved" || len(e.singletons.Reservations) != 14 || confirmed != 0 {
		t.Fatalf("first upload failure: %+v, calls %d", r, confirmed)
	}
	pending, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAIL_RECEIPT", "")
	var sim *singletonFixtureSim
	for _, older := range [][]byte{nil, before} {
		if older == nil {
			err = os.Remove(path)
		} else {
			err = os.WriteFile(path, older, 0600)
		}
		if err != nil {
			t.Fatal(err)
		}
		restore("44", "unverified")
		e, w, sim = engineForCheckpoint()
		if err := e.coverSingletons(w, nil); err != nil {
			t.Fatal(err)
		}
		if d := e.singletons.Selections[selection]; d.Reason != "remaining reservation allowance unverified" || e.singletons.Reservations[selection] != nil || len(e.singletons.Reservations) != 13 || len(sim.requests) != 0 {
			t.Fatalf("unverified recovery granted work: %+v", d)
		}
	}
	// If the exact write-ahead checkpoint survives, acknowledgment is retryable.
	if err := os.WriteFile(path, pending, 0600); err != nil {
		t.Fatal(err)
	}
	restore("44", "unverified")
	command("save")
	command("save")
	e, w, sim = engineForCheckpoint()
	recovered := e.singletons.Reservations[selection]
	if recovered == nil || recovered.Request != r.Request || recovered.Status != "reserved" || e.singletons.ReceiptSequence != 1 || len(e.singletons.Reservations) != 14 {
		t.Fatalf("changed reservation: %+v", recovered)
	}
	sim.onStart = func() { panic(segmentBoundary("runner lost after dispatch")) }
	func() {
		defer func() {
			if _, ok := recover().(segmentBoundary); !ok {
				t.Fatal("expected loss at dispatch")
			}
		}()
		_ = e.coverSingletons(w, nil)
	}()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	restore("45", "unverified")
	e, w, sim = engineForCheckpoint()
	if err := e.coverSingletons(w, nil); err != nil {
		t.Fatal(err)
	}
	if d := e.singletons.Selections[selection]; d.Reason != "dispatch outcome unknown" || e.singletons.Reservations[selection].Status != "dispatch_unknown" || len(e.singletons.Reservations) != 14 || len(e.singletons.samples) != 0 || len(sim.requests) != 0 {
		t.Fatalf("uncertain dispatch was replaced: %+v", d)
	}
}
