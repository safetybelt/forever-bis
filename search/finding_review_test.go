package search

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestWarmFindingSampleProvenance(t *testing.T) {
	const slot = adapter.MainHand
	sword := fixtureWeapon(t, 22384, "OneHand", "Mace")
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: {sword}}}, nil)
	if err := protojson.Unmarshal([]byte(`{"player":{"class":"ClassMage","race":"RaceGnome","mage":{"options":{"classOptions":{}}},"rotation":{"type":"TypeAPL","priorityList":[{"action":{"castSpell":{"spellId":{"spellId":10181}}}}]}},"encounter":{"duration":20,"targets":[{"level":63}]}}`), e.base); err != nil {
		t.Fatal(err)
	}
	e.id = "mage/fixture"
	e.sims = liveSimulations{}
	e.cfg.MaxIterations = 4
	e.sampled = map[loadout]Metrics{}
	e.history = map[string][]priorAlternative{slot.String(): {{Origin: "finding", Item: Item{ID: sword.Key().ID}}}}
	var g loadout
	g[slot].ItemKey = sword.Key()
	dir := t.TempDir()
	var events []adapter.CallEvent
	session := func(run, pin, workflow string) func() {
		e.auditRun, e.upstreamPin = run, pin
		s := adapter.SimulationSession{LogicalRun: run, UpstreamPin: pin, RunID: workflow, Identity: &adapter.SimIdentity{Fingerprint: "same-simulator"}, Directory: dir, MaxCall: time.Minute, Observe: func(ev adapter.CallEvent) { events = append(events, ev) }}
		closeSession, err := s.Install()
		if err != nil {
			t.Fatal(err)
		}
		return closeSession
	}
	old := adapter.SampleOrigin{LogicalRun: "previous", UpstreamPin: "previous-pin", WorkflowRun: "old-job"}
	closeSession := session(old.LogicalRun, old.UpstreamPin, old.WorkflowRun)
	if _, err := e.objectiveMetrics(g); err != nil {
		t.Fatal(err)
	}
	closeSession()
	closeSession = session("current", "current-pin", "producer")
	events = nil
	if _, err := e.measure(g); err != nil {
		t.Fatal(err)
	}
	if len(events) == 0 || !events[0].Hit || events[0].Created != old.WorkflowRun {
		t.Fatal("expected compatible warm hit", events)
	}
	run := buildRun{engine: *e, best: g}
	samples, err := run.samplesForAudit()
	if err != nil {
		t.Fatal(err)
	}
	key, err := e.auditRequest(g)
	if err != nil {
		t.Fatal(err)
	}
	dirSnap := t.TempDir()
	if err := saveTarget(dirSnap, "snapshot.json", targetSnapshot{AuditRun: "current", AuditSamples: samples}); err != nil {
		t.Fatal(err)
	}
	var snap targetSnapshot
	if err := readTarget(filepath.Join(dirSnap, "output"), "snapshot.json", &snap); err != nil {
		t.Fatal(err)
	}
	if snap.AuditSamples[key].Origin != old {
		t.Fatal("snapshot relabeled warm samples", snap.AuditSamples[key])
	}
	closeSession()

	closeSession = session("current", "current-pin", "audit")
	e.auditSamples = snap.AuditSamples
	evidence := func(expectShared bool) adapter.SampleOrigin {
		t.Helper()
		e.auditCache = map[loadout]Metrics{}
		f := auditEntry{Slot: slot.String(), Item: &Item{ID: sword.Key().ID}, Groups: map[string]groupDisposition{}}
		current := BuildSearch{Best: Set{Gear: []Item{{Slot: slot.String(), ID: sword.Key().ID}}}, AlternativeSlots: map[string]AlternativeSlot{slot.String(): {}}}
		rows, err := e.settleFindings([]auditEntry{f}, current, g, e.auditRun)
		if err != nil {
			t.Fatal(err)
		}
		row := rows[0]
		if row.Unresolved || row.Admitted != expectShared || row.Shared != expectShared || row.CandidateOrigin == nil {
			t.Fatalf("incorrect sample disposition: %+v", row)
		}
		return *row.CandidateOrigin
	}
	events = nil
	m := evidence(false)
	if len(events) != 1 || events[0].Hit || !m.Matches("current", "current-pin") {
		t.Fatal("old block settled current comparison", events, m)
	}
	closeSession()
	closeSession = session("current", "current-pin", "continuation")
	defer closeSession()
	events = nil
	resumed := evidence(false)
	if len(events) != 1 || !events[0].Hit || events[0].Created != "audit" || resumed != m {
		t.Fatal("lost current logical-run execution", events, resumed)
	}
	// A transferred current block needs no cache lookup on another worker.
	run.engine = *e
	e.auditSamples, err = run.samplesForAudit()
	if err != nil {
		t.Fatal(err)
	}
	events = nil
	shared := evidence(true)
	if len(events) != 0 || shared != m {
		t.Fatal("duplicate current request", events)
	}
}

func TestFuryFoldedHordePvPCutoff(t *testing.T) {
	const slot = adapter.MainHand
	const oh = adapter.OffHand
	const group = "intersection/pvp/Horde"
	ids := []int32{1728, 19550, 22384, 272091, 272452}
	var weapons []*pool.Item
	for _, id := range ids {
		item := fixtureWeapon(t, id, "OneHand", "Sword")
		item.Sources = []adapter.ItemSource{{Category: adapter.SourcePvP}}
		weapons = append(weapons, item)
	}
	weapons[0].Restrictions = []pool.Restriction{{Kind: pool.FactionRestriction, Faction: adapter.Alliance}}
	partner := fixtureWeapon(t, 278218, "OneHand", "Sword")
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: weapons, oh: {partner}}}, nil)
	values := map[int32]float64{0: 90, 1728: 110, 19550: 112, 22384: 111, 272091: 88, 272452: 104}
	sim := &findingSim{weaponRanking: weaponRanking{score: func(g loadout) float64 { return values[g[slot].ID] }}, calls: map[loadout]int{}}
	e.sims = sim
	e.cfg.MaxIterations = 4
	e.selection.PerSource = 3
	e.auditRun, e.upstreamPin = "three", "fixture-pin"
	e.auditCache = map[loadout]Metrics{}
	var winner loadout
	winner[slot].ItemKey = weapons[0].Key()
	winner[oh].ItemKey = partner.Key()
	var rows []Alternative
	for _, item := range weapons[:3] {
		rows = append(rows, Alternative{Item: Item{ID: item.Key().ID}, PairedWith: &Item{ID: partner.Key().ID}, Metrics: Metrics{DPS: adapter.Estimate{Mean: values[item.Key().ID], Samples: 4}}})
	}
	rows[0].Item.Identical = []IdenticalItem{{ID: 272091}}
	current := BuildSearch{AlternativeSlots: map[string]AlternativeSlot{slot.String(): {}}, Alternatives: map[string][]Alternative{slot.String(): rows}}
	f := auditEntry{Build: "fury", Slot: slot.String(), Item: &Item{ID: 272452}, Partner: &Item{ID: 278218}, Groups: map[string]groupDisposition{group: {Status: "outstanding"}}}
	for _, v := range []float64{88, 102} {
		values[272091] = v
		e.auditCache = map[loadout]Metrics{}
		out, err := e.settleFindings([]auditEntry{f}, current, winner, "three")
		if err != nil {
			t.Fatal(err)
		}
		got := out[0].Groups[group]
		if got.Status != "miss" || got.Floor != (v == 88) || got.Gain == nil {
			t.Fatal("omitted 104 DPS pair", got)
		}
		if got.Floor && got.Threshold.Mean != 90 || !got.Floor && (got.Threshold.Mean != 102 || fromProto(got.Reference)[slot].ID != 272091) {
			t.Fatal("wrong qualifying member/floor", got)
		}
	}
}

func TestBeastMasteryFindingsTimer(t *testing.T) {
	const stage = "outstanding findings hunter/beast-mastery"
	// Run the real final-build audit and the publication journal reader with a
	// deterministic clock. The policy-off branch consumes no simulation samples.
	dir := t.TempDir()
	input := filepath.Join(dir, "input")
	build := filepath.Join(input, "hunter-beast-mastery-build")
	if err := os.MkdirAll(build, 0755); err != nil {
		t.Fatal(err)
	}
	write := func(path string, value any) {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	it := fixtureWeapon(t, 22384, "OneHand", "Mace")
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{adapter.MainHand: {it}}}, nil)
	e.cfg.MaxIterations = 4
	var g loadout
	g[adapter.MainHand].ItemKey = it.Key()
	slot := adapter.MainHand.String()
	write(filepath.Join(input, "audit-runs.json"), map[string]string{"current": "three", "previous": "old"})
	write(filepath.Join(input, "audit.json"), []auditReport{{Spec: "hunter", Entries: []auditEntry{{Build: "beast-mastery", Miss: true, Item: &Item{ID: 22384}, Slot: slot}}}})
	write(filepath.Join(build, "snapshot.json"), targetSnapshot{Spec: "hunter", Build: "beast-mastery", Gear: g.equipment()})
	write(filepath.Join(build, "result.json"), BuildSearch{Best: Set{Gear: []Item{{Slot: slot, ID: 22384}}}, AlternativeSlots: map[string]AlternativeSlot{slot: {}}})
	scenario := config.Scenario{Spec: "hunter", FightProfileProvenance: config.FightProfileProvenance{UpstreamCommit: "fixture-pin"}, Builds: []config.TalentBuild{{ID: "beast-mastery", Settings: e.base}}}
	for _, delay := range []int{1000, 900000} {
		var events []map[string]any
		now := 1000
		session := adapter.SimulationSession{Directory: dir}
		session.OnStage = func(name string) { events = append(events, map[string]any{"stage": name, "at": now}) }
		session.PolicyEvidence = func(event any) {
			fields := event.(map[string]any)
			events = append(events, map[string]any{"policy": event, "timestamp_ms": now})
			if fields["branch"] == "off" && fields["complete"] == nil {
				now += delay
			}
		}
		closeSession, err := session.Install()
		if err != nil {
			t.Fatal(err)
		}
		sim := fixedFixtureSim{load: func(_ string, _ *adapter.Settings, _ config.Ranking) (adapter.DPSMeasurement, error) {
			if session.Stage != stage {
				t.Fatalf("unexpected measurement in %s", session.Stage)
			}
			now += 1000
			events = append(events, map[string]any{"stage": stage, "seconds": 1, "iterations": 4, "hit": false})
			return adapter.DPSMeasurement{Origin: adapter.SampleOrigin{WorkflowRun: "job", LogicalRun: "three", UpstreamPin: "fixture-pin"}, RankMetrics: adapter.RankMetrics{DPS: adapter.Estimate{Mean: 100, Samples: 4}}, Iterations: []float64{100, 100, 100, 100}}, nil
		}}
		err = runSearchAudit(scenario, e.all, e.cfg, dir, sim)
		closeSession()
		if err != nil {
			t.Fatal(err)
		}
		session.OnStage("")
		file := filepath.Join(dir, "calls.jsonl")
		stream, err := os.Create(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range events {
			if err := json.NewEncoder(stream).Encode(ev); err != nil {
				t.Fatal(err)
			}
		}
		if err := stream.Close(); err != nil {
			t.Fatal(err)
		}
		js := `import {journalMeasurements} from "./scripts/dps-segment.mjs";
import {findingCounts} from "./scripts/dps-publish.mjs";
import {readFileSync} from "node:fs";
const {stages}=journalMeasurements(process.argv[1],"hunter-audit");
const counts=findingCounts([JSON.parse(readFileSync(process.argv[2]))],stages);
console.log(JSON.stringify(counts["hunter/beast-mastery"]));`
		cmd := exec.Command("node", "--input-type=module", "-e", js, file, filepath.Join(dir, "output", "audit.json"))
		cmd.Dir = ".."
		data, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(string(data), err)
		}
		var got map[string]int
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if got["audit_executions"] != 1 || got["audit_runner_seconds"] != 1 {
			t.Fatalf("replay %d ms: %v", delay, got)
		}
	}
}
