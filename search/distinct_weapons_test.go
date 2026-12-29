package search

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"google.golang.org/protobuf/encoding/protojson"
)

// The held audit supplies the recorded group names. Its producer snapshots
// supply the original request keys, origins and complete shared-seed samples.
// Freeze the corresponding request settings and pool metadata so future pin
// updates cannot silently change this historical comparison.
type heldWeaponBuild struct {
	Spec      string
	Entries   []auditEntry
	Snapshot  targetSnapshot
	Result    BuildSearch
	Settings  json.RawMessage
	Pool      pool.Pool
	Ranking   config.Ranking
	Selection config.Alternatives
}

func TestHeldWeaponFindings(t *testing.T) {
	data, err := os.ReadFile("testdata/distinct-weapons-52257067989.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := reader.Close(); err != nil {
			t.Error(err)
		}
	}()
	var builds []heldWeaponBuild
	if err := json.NewDecoder(reader).Decode(&builds); err != nil {
		t.Fatal(err)
	}
	var findings, groups, applicable, losses, ties int
	for _, held := range builds {
		snap := held.Snapshot
		run := snap.AuditRun
		pin := held.Entries[0].Pin
		settings := new(adapter.Settings)
		if err := protojson.Unmarshal(held.Settings, settings); err != nil {
			t.Fatal(err)
		}
		scenario := config.Scenario{Spec: held.Spec, Builds: []config.TalentBuild{{ID: snap.Build, Settings: settings}}, FightProfileVersion: "raid-v4", Alternatives: held.Selection, FightProfileProvenance: config.FightProfileProvenance{UpstreamCommit: pin}}
		all := indexPool(held.Pool)
		dir := t.TempDir()
		input := filepath.Join(dir, "input")
		buildDir := filepath.Join(input, held.Spec+"-"+snap.Build+"-build")
		if err := os.MkdirAll(buildDir, 0755); err != nil {
			t.Fatal(err)
		}
		write := func(dir, name string, v any) {
			t.Helper()
			data, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name), data, 0644); err != nil {
				t.Fatal(err)
			}
		}
		write(input, "audit-runs.json", map[string]string{"current": run, "previous": "51906698361"})
		write(input, "audit.json", rolloutArchive(t))
		write(buildDir, "result.json", held.Result)
		simulate := fixedFixtureSim{load: func(string, *adapter.Settings, config.Ranking) (adapter.DPSMeasurement, error) {
			return adapter.DPSMeasurement{}, errors.New("fixture sample unavailable")
		}}
		audit := func() []auditEntry {
			t.Helper()
			write(buildDir, "snapshot.json", snap)
			if err := runSearchAudit(scenario, &all, held.Ranking, dir, simulate); err != nil {
				t.Fatal(err)
			}
			var result auditReport
			if err := readTarget(filepath.Join(dir, "output"), "audit.json", &result); err != nil {
				t.Fatal(err)
			}
			if len(result.Entries) != len(held.Entries) {
				t.Fatal("finding count", len(result.Entries))
			}
			return result.Entries
		}
		rows := audit()
		for i, f := range rows {
			expected := held.Entries[i]
			if auditPiece(f.Item) != auditPiece(expected.Item) || auditPiece(f.Partner) != auditPiece(expected.Partner) || f.Slot != expected.Slot || f.Unresolved || !f.Shared || len(f.Groups) != len(expected.Groups) {
				t.Fatalf("%s %d: %+v", snap.Build, f.Item.ID, f)
			}
			slot := adapter.MainHand
			if f.Slot == adapter.OffHand.String() {
				slot = adapter.OffHand
			}
			published := held.Result.Alternatives[f.Slot][i]
			want := exactSetup(fromProto(snap.Gear), slot, published.Item, published.PairedWith)
			var within bool
			for group := range expected.Groups {
				d := f.Groups[group]
				groups++
				if f.Item.ID == 19550 && group == "intersection/vendor/Alliance" {
					if d.Status != "inapplicable" || d.Reason == "" || d.Reference != nil {
						t.Fatal(d)
					}
					continue
				}
				applicable++
				if d.Status != "resolved" || d.Comparator != "published_pairing" || fromProto(d.Reference) != want || d.Floor || d.Gain == nil || d.Comparison == nil || d.Comparison.DPSPct > d.Comparison.ErrorPct {
					t.Fatal(f.Item.ID, group, d)
				}
				within = d.Comparison.Tie
				if within != (held.Spec == "hunter" || f.Item.ID == 276786) {
					t.Fatalf("%s %d %s unexpected paired change %+v", snap.Build, f.Item.ID, group, d.Comparison)
				}
			}
			findings++
			if within {
				ties++
			} else {
				losses++
			}
			if f.Item.ID == 272452 && (within || want[adapter.OffHand].ID != 276786 || f.Partner.ID != 278218) {
				t.Fatal("Blade partner comparison", f)
			}
			if snap.Build == "beast-mastery" && f.Item.ID == 276786 && (!within || want[adapter.MainHand].ID != 278985 || f.Partner.ID != 276786) {
				t.Fatal("double Quel'Shalla comparison", f)
			}
		}
		// Replay the held report itself as intake, including groups that
		// the earlier policy settled against another weapon's cutoff.
		write(input, "audit-runs.json", map[string]string{"current": run, "previous": run})
		write(input, "audit.json", []auditReport{{Spec: held.Spec, Entries: held.Entries}})
		replay := audit()
		for i, row := range replay {
			if row.Unresolved || len(row.Groups) != len(rows[i].Groups) {
				t.Fatal("held intake lost groups", row)
			}
			for group, d := range rows[i].Groups {
				if row.Groups[group].Status != d.Status || row.Groups[group].Reason != d.Reason {
					t.Fatal(row.Item.ID, group, row.Groups[group])
				}
			}
		}
		if snap.Build == "fury" {
			key := rows[0].CandidateRequest
			original := snap.AuditSamples[key]
			challenger := original
			challenger.Values = slices.Clone(original.Values)
			for i := range challenger.Values {
				challenger.Values[i] += 25
			}
			challenger.DPS.Mean += 25
			snap.AuditSamples[key] = challenger
			stronger := audit()[0]
			d := stronger.Groups["intersection/pvp/Horde"]
			if !stronger.Miss || !stronger.Unresolved || d.Status != "miss" || d.Comparator != "published_pairing" || d.Comparison.DPSPct <= d.Comparison.ErrorPct || fromProto(d.Reference)[adapter.OffHand].ID != 276786 {
				t.Fatalf("better Blade + Rumination: %+v", d)
			}
			snap.AuditSamples[key] = original
		}
		// Invalidate only the first finding's published partner block. Its
		// candidate is still reusable and every other finding still settles.
		comparator := rows[0].Groups["all"].Threshold
		for key, sample := range snap.AuditSamples {
			if sample.DPS != *comparator {
				continue
			}
			if snap.Build == "fury" {
				sample.Origin.UpstreamPin = "other-pin"
				snap.AuditSamples[key] = sample
			} else {
				delete(snap.AuditSamples, key)
			}
		}
		pending := outstanding(audit(), snap.Build, run)
		if len(pending) != 1 || auditPiece(pending[0].Item) != auditPiece(rows[0].Item) || auditPiece(pending[0].Partner) != auditPiece(rows[0].Partner) || !slices.Equal(pending[0].Origins, rows[0].Origins) || len(pending[0].Groups) != len(rows[0].Groups) {
			t.Fatalf("next audit intake: %+v", pending)
		}
		for _, d := range pending[0].Groups {
			if d.Status != "outstanding" || d.Reason == "" {
				t.Fatal(d)
			}
		}
	}
	if findings != 14 || groups != 86 || applicable != 85 || losses != 10 || ties != 4 {
		t.Fatalf("findings %d groups %d applicable %d losses %d ties %d", findings, groups, applicable, losses, ties)
	}
}

func TestPublishedPairDependsOnExactMemberAndGroup(t *testing.T) {
	const mh, oh = adapter.MainHand, adapter.OffHand
	focal := fixtureWeapon(t, 22384, "OneHand", "Sword")
	focal.Sources = []adapter.ItemSource{{Category: adapter.SourceQuest}}
	suffix := *focal
	suffix.SuffixID = 7
	sibling := fixtureWeapon(t, 272452, "OneHand", "Sword")
	sibling.Restrictions = []pool.Restriction{{Kind: pool.FactionRestriction, Faction: adapter.Horde}}
	neutral := fixtureWeapon(t, 1728, "OneHand", "Sword")
	challenger := fixtureWeapon(t, 276786, "OneHand", "Sword")
	horde := fixtureWeapon(t, 278218, "OneHand", "Sword")
	horde.Restrictions = sibling.Restrictions
	e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{mh: {focal, &suffix, sibling}, oh: {neutral, challenger, horde}}}, nil)
	e.auditRun, e.upstreamPin, e.id = "three", "fixture-pin", "warrior/fury"
	e.cfg.MaxIterations = 4
	e.auditCache = map[loadout]Metrics{}
	for slot, items := range e.all.BySlot {
		for _, it := range items {
			e.all.enchants[slot][it.Key().ID] = []*adapter.Enchant{{EffectId: 1900}, {EffectId: 2564}}
		}
	}
	var winner loadout
	winner[mh], winner[oh] = piece{ItemKey: sibling.Key()}, piece{ItemKey: neutral.Key()}
	f := auditEntry{Slot: mh.String(), Item: &Item{ID: focal.Key().ID, Enchant: 1900}, Partner: &Item{ID: challenger.Key().ID, Enchant: 2564}, Groups: map[string]groupDisposition{"intersection/quest/Alliance": {}, "intersection/quest/Horde": {}}}
	row := func(item *pool.Item, partner *pool.Item, mean float64) Alternative {
		return Alternative{Item: Item{ID: item.Key().ID, SuffixID: item.SuffixID, Enchant: 2564}, PairedWith: &Item{ID: partner.Key().ID, Enchant: 1900}, Metrics: Metrics{DPS: adapter.Estimate{Mean: mean}}}
	}
	folded := row(sibling, neutral, 90)
	folded.Item.Identical = []IdenticalItem{{ID: focal.Key().ID}}
	rows := []Alternative{row(&suffix, neutral, 120), row(focal, horde, 110), folded}
	current := BuildSearch{Alternatives: map[string][]Alternative{mh.String(): rows}}
	sim := &findingSim{weaponRanking: weaponRanking{score: func(g loadout) float64 {
		if g[mh].ItemKey != focal.Key() {
			t.Fatalf("unexpected focal member: %+v", g[mh])
		}
		if g == exactSetup(winner, mh, *f.Item, f.Partner) {
			return 100
		}
		if g[mh].enchant != 2564 || g[oh].enchant != 1900 {
			t.Fatalf("changed published enchants: %v", g)
		}
		switch g[oh].ID {
		case neutral.Key().ID:
			return 90
		case horde.Key().ID:
			return 110
		}
		t.Fatalf("unexpected partner %d", g[oh].ID)
		return 0
	}}, calls: map[loadout]int{}}
	e.sims = sim
	assessed, err := e.settleFindings([]auditEntry{f}, current, winner, e.auditRun)
	if err != nil {
		t.Fatal(err)
	}
	a, h := assessed[0].Groups["intersection/quest/Alliance"], assessed[0].Groups["intersection/quest/Horde"]
	if !assessed[0].Miss || a.Status != "miss" || h.Status != "resolved" || fromProto(a.Reference)[oh].ID != neutral.Key().ID || fromProto(h.Reference)[oh].ID != horde.Key().ID || len(sim.calls) != 3 {
		t.Fatalf("Alliance %+v Horde %+v calls %v", a, h, sim.calls)
	}
}
