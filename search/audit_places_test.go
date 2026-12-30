package search

import (
	"cmp"
	"compress/gzip"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"google.golang.org/protobuf/encoding/protojson"
)

// Projected build artifacts and carried findings from logical run 52512634011.
// The extra sample blocks come from replaying the exact requests against its
// dps_warrior audit checkpoint on continuation 52577348601 (cache hits only).
func absentWeaponBuilds(t *testing.T) []heldWeaponBuild {
	t.Helper()
	file, err := os.Open("testdata/absent-weapons-52512634011.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	})
	reader, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reader.Close(); err != nil {
			t.Error(err)
		}
	})
	var builds []heldWeaponBuild
	if err := json.NewDecoder(reader).Decode(&builds); err != nil {
		t.Fatal(err)
	}
	return builds
}

func auditSavedPlaces(t *testing.T, h heldWeaponBuild, sim fixedFixtureSim) []auditEntry {
	t.Helper()
	return auditSavedPlacesAt(t, h, sim, t.TempDir())
}

func auditSavedPlacesAt(t *testing.T, h heldWeaponBuild, sim fixedFixtureSim, dir string) []auditEntry {
	t.Helper()
	snap := h.Snapshot
	input := filepath.Join(dir, "input")
	build := filepath.Join(input, h.Spec+"-"+snap.Build+"-build")
	if err := os.MkdirAll(build, 0755); err != nil {
		t.Fatal(err)
	}
	write := func(dir, name string, value any) {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, name), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(input, "audit-runs.json", map[string]string{"current": snap.AuditRun, "previous": snap.AuditRun})
	write(input, "audit.json", []auditReport{{Spec: h.Spec, Entries: h.Entries}})
	write(build, "snapshot.json", snap)
	write(build, "result.json", h.Result)
	settings := new(adapter.Settings)
	if err := protojson.Unmarshal(h.Settings, settings); err != nil {
		t.Fatal(err)
	}
	scenario := config.Scenario{Spec: h.Spec, Builds: []config.TalentBuild{{ID: snap.Build, Settings: settings}}, FightProfileVersion: "raid-v4", Alternatives: h.Selection, FightProfileProvenance: config.FightProfileProvenance{UpstreamCommit: h.Entries[0].Pin}}
	all := indexPool(h.Pool)
	if err := runSearchAudit(scenario, &all, h.Ranking, dir, sim); err != nil {
		t.Fatal(err)
	}
	var report auditReport
	if err := readTarget(filepath.Join(dir, "output"), "audit.json", &report); err != nil {
		t.Fatal(err)
	}
	return report.Entries
}

func TestSavedAbsentWeapons(t *testing.T) {
	for _, h := range absentWeaponBuilds(t) {
		t.Run(h.Snapshot.Build, func(t *testing.T) {
			samples := h.Snapshot.AuditSamples
			calls := 0
			sim := fixedFixtureSim{load: func(_ string, settings *adapter.Settings, _ config.Ranking) (adapter.DPSMeasurement, error) {
				calls++
				if h.Snapshot.Build != "arms" {
					return adapter.DPSMeasurement{}, errors.New("sample unavailable")
				}
				f := h.Entries[0]
				g := exactSetup(fromProto(h.Snapshot.Gear), adapter.OffHand, *f.Item, f.Partner)
				if fromProto(settings.Player.Equipment) != g {
					t.Fatal("unexpected Arms measurement")
				}
				s := samples[f.CandidateRequest]
				if s.DPS.Samples != 3000 || len(s.Values) != 3000 || s.DPS.Mean != 906.1487921665981 || s.DPS.Error95 != 1.8125756247804155 || s.valid(h.Ranking) {
					t.Fatal("unexpected Arms prefix", s.DPS)
				}
				return adapter.DPSMeasurement{Origin: s.Origin, Iterations: s.Values, RankMetrics: adapter.RankMetrics{DPS: s.DPS}}, nil
			}}
			rows := auditSavedPlaces(t, h, sim)
			if h.Snapshot.Build == "arms" {
				if len(rows) != 1 || len(rows[0].Groups) != 4 || !rows[0].Unresolved || calls != 1 {
					t.Fatal("Arms carry", len(rows), calls)
				}
				for _, group := range []string{"all", "faction/Horde", "source/world_drop", "intersection/world_drop/Horde"} {
					d := rows[0].Groups[group]
					if d.Status != "outstanding" || d.Reason == "" || d.Proof != nil {
						t.Fatal(group, d)
					}
				}
				return
			}
			brann := slices.IndexFunc(h.Result.Alternatives[adapter.MainHand.String()], func(r Alternative) bool { return r.Item.Name == "Brann's Trusty Pick" })
			if brann < 0 {
				t.Fatal("missing Brann row")
			}
			metric := h.Result.Alternatives[adapter.MainHand.String()][brann].Metrics.DPS
			if metric.Samples != 2600 || metric.Error95 <= metric.Mean*h.Ranking.TargetErrorPct/100 {
				t.Fatal("Brann unexpectedly precise", metric)
			}
			if len(rows) != 6 {
				t.Fatal("Fury findings", len(rows))
			}
			for i, f := range rows {
				if f.Unresolved || f.Miss || f.CandidateRequest != h.Entries[i].CandidateRequest || len(f.Groups) != 3 {
					t.Fatalf("%s unresolved=%v reason=%s groups=%+v", f.Item.Name, f.Unresolved, f.Skipped, f.Groups)
				}
				slot := adapter.MainHand
				if f.Slot == adapter.OffHand.String() {
					slot = adapter.OffHand
				}
				for _, group := range []string{"all", "faction/Alliance", "faction/Horde"} {
					d := f.Groups[group]
					p := d.Proof
					if d.Status != "resolved" || d.Comparator != "supporting_places" || d.Threshold != nil || p == nil || p.Quota != 5 || len(p.Places) != 5 || p.Challenger.Request != f.CandidateRequest {
						t.Fatal(group, d)
					}
					challenger := samples[p.Challenger.Request]
					if p.Challenger.Origin != challenger.Origin || p.Challenger.Samples != len(challenger.Values) || fromProto(p.Challenger.Gear) != exactSetup(fromProto(h.Snapshot.Gear), slot, *f.Item, f.Partner) {
						t.Fatal("challenger reference")
					}
					var members []int32
					seen := map[pool.ItemKey]bool{}
					for _, place := range p.Places {
						row := h.Result.Alternatives[f.Slot][place.Row]
						s := samples[place.Sample.Request]
						gain := pairedDifference(s.Values, challenger.Values)
						if len(place.Fold) == 0 || row.Item.ID != place.Fold[0].ID || seen[place.Member] || !slices.Contains(place.Fold, place.Member) || fromProto(place.Sample.Gear)[slot].ItemKey != place.Member || !s.valid(h.Ranking) || len(place.Sample.Block) != 64 || place.Sample.Origin != s.Origin || place.Sample.Samples != len(s.Values) || place.Shared != min(len(s.Values), len(challenger.Values)) || place.Unit != "percent" || place.Gain != gain.gap || place.Margin != gain.margin || !(place.Gain > place.Margin) {
							t.Fatal(group, place)
						}
						for _, k := range place.Fold {
							seen[k] = true
						}
						members = append(members, place.Member.ID)
					}
					if f.Item.ID == 279261 {
						blade := int32(272452)
						if group == "faction/Alliance" {
							blade = 272693
						}
						if !slices.Equal(members, []int32{blade, 278218, 278224, 1728, 276786}) {
							t.Fatal("Greenhammer supporting members", group, members)
						}
					}
				}
			}
		})
	}
}

func TestFifthWeaponPlace(t *testing.T) {
	const slot = adapter.MainHand
	const group = "intersection/pvp/Horde"
	const challenger = 272452
	const fifth = 276786
	const sibling = 272091
	const unavailable = 17068
	ids := []int32{1728, 19550, 22384, 278218, fifth, sibling, challenger, unavailable}
	for _, mode := range []string{"five", "folded sibling", "partner variant", "sibling route", "equal margin", "same weapon", "imprecise at cap"} {
		t.Run(mode, func(t *testing.T) {
			var weapons []*pool.Item
			for _, id := range ids {
				item := fixtureWeapon(t, id, "OneHand", "Sword")
				item.Sources = []adapter.ItemSource{{Category: adapter.SourcePvP, Side: adapter.Horde}}
				if mode == "sibling route" && id == fifth {
					item.Sources[0].Side = adapter.Alliance
				}
				weapons = append(weapons, item)
			}
			slices.SortFunc(weapons, func(a, b *pool.Item) int { return cmp.Compare(a.Key().ID, b.Key().ID) })
			partner := fixtureWeapon(t, 871, "OneHand", "Axe")
			e := fixtureEngine(t, pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: weapons, adapter.OffHand: {partner}}}, nil)
			e.id = "dps_warrior/fury"
			e.auditRun, e.upstreamPin = "saved", "pin"
			e.cfg.MaxIterations = 2
			e.cfg.TargetErrorPct = 0.2
			e.auditCache = map[loadout]Metrics{}
			e.selection.PerSource = 5
			e.sims = fixedFixtureSim{load: func(_ string, s *adapter.Settings, _ config.Ranking) (adapter.DPSMeasurement, error) {
				id := fromProto(s.Player.Equipment)[slot].ID
				// Give independent places distinct measurements.
				scoreID := id
				if mode == "folded sibling" && id == sibling {
					scoreID = ids[0]
				}
				a := 33000 + float64(scoreID)/1000000
				b := a
				switch {
				case id == 0:
					a, b = 20000, 20000
				case id == unavailable || mode == "sibling route" && id == sibling:
					return adapter.DPSMeasurement{}, errors.New("fixture lacks this sample block")
				case id == challenger:
					a, b = 32768, 32768
				case id == fifth && mode == "equal margin":
					a, b = 32805, 32780
				}
				m := adapter.Estimate{Mean: (a + b) / 2, Samples: 2, Error95: 0.98 * (a - b)}
				if mode == "imprecise at cap" && id == challenger {
					m.Error95 = 100
				}
				return adapter.DPSMeasurement{RankMetrics: adapter.RankMetrics{DPS: m}, Iterations: []float64{a, b}, Origin: adapter.SampleOrigin{LogicalRun: e.auditRun, UpstreamPin: e.upstreamPin, WorkflowRun: "job"}}, nil
			}}
			var rows []Alternative
			for _, id := range ids[:5] {
				rows = append(rows, Alternative{Item: Item{ID: id}, EmptyPartner: true})
			}
			switch mode {
			case "folded sibling":
				rows[0].Item.Identical = []IdenticalItem{{ID: sibling}}
				rows[4].Item.ID = sibling
			case "partner variant":
				rows[4] = rows[0]
				rows[4].EmptyPartner = false
				rows[4].PairedWith = &Item{ID: partner.Key().ID}
			case "sibling route":
				rows[4].Item.Identical = []IdenticalItem{{ID: sibling}}
			case "equal margin":
				diff := pairedDifference([]float64{32805, 32780}, []float64{32768, 32768})
				if diff.margin <= 0 || diff.margin != diff.gap {
					t.Fatalf("boundary %+v", diff)
				}
			case "same weapon":
				rows = append(rows, Alternative{Item: Item{ID: challenger}, EmptyPartner: true})
			}
			// Encounter the unavailable row first. It blocks a cutoff or underfill,
			// while the five other rows can still settle the omission.
			rows = append([]Alternative{{Item: Item{ID: unavailable}, EmptyPartner: true}}, rows...)
			current := BuildSearch{AlternativeSlots: map[string]AlternativeSlot{slot.String(): {}}, Alternatives: map[string][]Alternative{slot.String(): rows}}
			var winner loadout
			winner[slot].ID = ids[0]
			f := auditEntry{Slot: slot.String(), Item: &Item{ID: challenger}, Groups: map[string]groupDisposition{group: {Status: "outstanding"}}}
			settle := func() groupDisposition {
				t.Helper()
				out, err := e.settleFindings([]auditEntry{f}, current, winner, e.auditRun)
				if err != nil {
					t.Fatal(err)
				}
				if out[0].Miss {
					t.Fatal("unsupported miss")
				}
				return out[0].Groups[group]
			}
			d := settle()
			switch mode {
			case "five":
				if d.Proof == nil || len(d.Proof.Places) != 5 {
					t.Fatal(d)
				}
			case "same weapon":
				if d.Status != "represented" || d.Comparator != "published_pairing" || d.Proof != nil {
					t.Fatal(d)
				}
			default:
				if d.Status != "outstanding" || d.Reason == "" || d.Proof != nil {
					t.Fatal(d)
				}
				if mode != "imprecise at cap" {
					e.selection.PerSource = 4
					d = settle()
					if d.Proof == nil || len(d.Proof.Places) != 4 {
						t.Fatal("four places should qualify", d)
					}
				}
			}
		})
	}
}

func TestNightlySplitBladeFold(t *testing.T) {
	h := absentWeaponBuilds(t)[0]
	loser := h.Entries[2]
	h.Entries = h.Entries[:1]
	finding := &h.Entries[0]
	finding.Groups = map[string]groupDisposition{"all": {Status: "outstanding"}}
	slot := adapter.MainHand.String()
	rows := h.Result.Alternatives[slot]
	blade := rows[0]
	blade.Item.Identical = nil
	// Restore the Blade row's full measurement from the saved Fury result.
	// The original replay fixture projects ordinary rows down to DPS.
	blade.Metrics.TPS = adapter.Estimate{Mean: 908.6193183808762, Error95: 1.7929931143494995, Samples: 2800}
	blade.Metrics.ManaSamples = 1
	blade.Metrics.MetPrecision = true
	blade.Change.DPSPct = -1.203962966741845
	blade.Change.ErrorPct = 0.2695483642118281
	twin := blade
	twin.Item.ID = 272693
	// Use the exact Lobotomizer setup and its saved block for the losing place.
	sample := h.Snapshot.AuditSamples[loser.CandidateRequest]
	last := Alternative{Item: *loser.Item, PairedWith: loser.Partner, Metrics: Metrics{DPS: sample.DPS}}
	h.Result.Alternatives[slot] = []Alternative{blade, twin, rows[1], rows[2], rows[3], last}
	sim := fixedFixtureSim{load: func(string, *adapter.Settings, config.Ranking) (adapter.DPSMeasurement, error) {
		return adapter.DPSMeasurement{}, errors.New("fixture sample unavailable")
	}}
	check := func() groupDisposition {
		t.Helper()
		out := auditSavedPlaces(t, h, sim)
		if len(out) != 1 {
			t.Fatal("expected one finding", len(out))
		}
		return out[0].Groups["all"]
	}
	h.Selection.Top = 4
	d := check()
	if d.Proof == nil || len(d.Proof.Places) != 4 || !slices.Contains(d.Proof.Places[0].Fold, pool.ItemKey{ID: twin.Item.ID}) || d.Proof.Places[3].Member.ID != rows[3].Item.ID {
		t.Fatalf("four supporting places: %+v", d.Proof)
	}
	h.Selection.Top = 6
	if got := check(); got.Comparator != "floor" || !got.Floor || got.Status != "miss" {
		t.Fatal("five distinct places underfill six", got)
	}
	h.Selection.Top = 5
	d = check()
	if d.Status != "miss" || d.Comparator != "cutoff" || d.Reference == nil || fromProto(d.Reference)[adapter.MainHand] != auditPiece(loser.Item) || d.Threshold == nil || *d.Threshold != sample.DPS || d.Gain == nil || d.Gain.Mean <= d.Gain.Error95 {
		t.Fatal("Greenhammer must beat fifth distinct place", d)
	}
	// A bit-distinct verified secondary metric can establish another place,
	// even when both published DPS displays and exact DPS blocks agree.
	twinRow := &h.Result.Alternatives[slot][1]
	twinRow.Metrics.TPS.Mean = math.Nextafter(blade.Metrics.TPS.Mean, math.Inf(1))
	if got := check(); got.Proof == nil || len(got.Proof.Places) != 5 {
		t.Fatal("distinct secondary metric", got)
	}
	twinRow.Metrics.TPS = adapter.Estimate{}
	if got := check(); got.Status != "outstanding" || got.Reason == "" || got.Proof != nil || got.Threshold != nil {
		t.Fatal("missing secondary evidence", got)
	}
	twinRow.Metrics.TPS = blade.Metrics.TPS
	delete(h.Snapshot.AuditSamples, loser.CandidateRequest)
	d = check()
	if d.Status != "outstanding" || d.Reason == "" || d.Proof != nil || d.Threshold != nil {
		t.Fatal("unsupported fifth place", d)
	}
}
