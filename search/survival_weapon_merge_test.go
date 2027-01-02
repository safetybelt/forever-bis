package search

import (
	"archive/zip"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"google.golang.org/protobuf/encoding/protojson"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"github.com/safetybelt/forever-bis/rank"
	pb "google.golang.org/protobuf/proto"
)

type weaponReplay struct {
	*engine
	gear    []loadout
	files   fs.FS
	session *adapter.SimulationSession
	keys    map[string]string
}

func replayFile(t *testing.T, files fs.FS, name string) []byte {
	t.Helper()
	data, err := fs.ReadFile(files, name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Freeze the v1.0.175 setup, record hashes and answers independently of the
// current simulator pin. Every production request still has to match its key.
func newWeaponReplay(t *testing.T) *weaponReplay {
	t.Helper()
	archive, err := zip.OpenReader("testdata/toughness-weapon-merge.zip")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = archive.Close() })
	var f struct {
		Fingerprint string
		Floor       float64
		Gear        [][17][3]int32
	}
	if err := json.Unmarshal(replayFile(t, os.DirFS("testdata"), "toughness-weapon-merge.json"), &f); err != nil {
		t.Fatal(err)
	}
	base := &adapter.Settings{}
	records := &adapter.ItemDatabase{}
	for name, msg := range map[string]pb.Message{"settings.pb": base, "records.pb": records} {
		if err := pb.Unmarshal(replayFile(t, archive, name), msg); err != nil {
			t.Fatal(err)
		}
	}
	identity, err := adapter.FingerprintSim(fstest.MapFS{}, records, "paladin", map[string]string{"paladin": "sim/paladin"})
	if err != nil {
		t.Fatal(err)
	}
	identity.Fingerprint = f.Fingerprint
	session := &adapter.SimulationSession{Directory: t.TempDir(), Identity: identity, RunID: "offline", LogicalRun: "53042831869", UpstreamPin: "b13a5478e90c198e34aeef3825163dc8da5a7397"}
	session.Deadline = time.Unix(1, 0)
	session.OnBoundary = func(kind string, _ time.Duration) { t.Fatalf("unexpected simulator dispatch attempt for %s", kind) }
	stop, err := session.Install()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{}}
	var gear []loadout
	for _, slots := range f.Gear {
		var g loadout
		for i, p := range slots {
			key := pool.ItemKey{ID: p[0], SuffixID: p[1]}
			g[i] = piece{key, p[2]}
			slot := adapter.ItemSlot(i)
			if p[0] == 0 || slices.ContainsFunc(full.BySlot[slot], func(it *pool.Item) bool { return it.Key() == key }) {
				continue
			}
			index := slices.IndexFunc(records.Items, func(it *adapter.GearItem) bool { return it.Id == p[0] })
			if index < 0 {
				t.Fatalf("missing item %d", p[0])
			}
			full.BySlot[slot] = append(full.BySlot[slot], &pool.Item{Gear: records.Items[index], SuffixID: p[1]})
		}
		gear = append(gear, g)
	}
	for _, items := range full.BySlot {
		slices.SortFunc(items, func(a, b *pool.Item) int {
			return cmp.Or(cmp.Compare(a.Gear.Id, b.Gear.Id), cmp.Compare(a.SuffixID, b.SuffixID))
		})
	}
	all := indexPool(full)
	tank := &tankSearch{tankOps: liveSimulations{}.tankOps(), evidence: TankConstraints{CritImmune: true, TPSRule: "melee_110", TPSMin: &f.Floor}}
	e := &engine{id: "protection_paladin/toughness", base: base, all: &all, tank: tank, cfg: config.Ranking{InitialIterations: 100, MaxIterations: 40000, Finalists: 5, TargetErrorPct: .2, TMITargetErrorPct: .25}}
	return &weaponReplay{engine: e, gear: gear, files: archive, session: session, keys: map[string]string{}}
}

func (r *weaponReplay) deliver(t *testing.T, name string, data []byte) {
	t.Helper()
	line, _, _ := bytes.Cut(data, []byte{'\n'})
	var h struct{ Key string }
	if err := json.Unmarshal(line, &h); err != nil {
		t.Fatal(err)
	}
	r.keys[h.Key] = name
	if err := os.WriteFile(filepath.Join(r.session.Directory, h.Key+".sim"), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func weaponBeamIDs(gear []loadout, rows []contender) []int {
	ids := make([]int, len(rows))
	for i, v := range rows {
		ids[i] = 1 + slices.Index(gear, v.gear)
	}
	return ids
}

func TestFrozenWeaponFinalistMerge(t *testing.T) {
	for _, cause := range []string{"complete", "redelivery", "missing", "shield", "pin", "precision"} {
		for _, rounds := range []bool{false, true} {
			direct := cause == "complete" || cause == "redelivery"
			if direct && rounds {
				continue
			}
			t.Run(fmt.Sprintf("%s/rounds=%t", cause, rounds), func(t *testing.T) {
				checkFrozenWeaponMerge(t, cause, rounds, direct)
			})
		}
	}
}

func checkFrozenWeaponMerge(t *testing.T, cause string, rounds, direct bool) {
	t.Helper()
	r := newWeaponReplay(t)
	submitted := slices.Clone(r.gear)
	for i := range r.gear {
		for _, kind := range []string{"stats", "final"} {
			name := fmt.Sprintf("%s/%d", kind, i+1)
			data := replayFile(t, r.files, name)
			if name == "final/6" {
				switch cause {
				case "missing":
					continue
				case "shield":
					name = "final/7"
					data = replayFile(t, r.files, name)
				case "pin":
					data = bytes.Replace(data, []byte(r.session.UpstreamPin), []byte("incompatible-pin"), 1)
				case "precision":
					data = replayFile(t, r.files, "missed-precision")
				case "redelivery":
					r.deliver(t, name, data)
					submitted = append(submitted, r.gear[i])
				}
			}
			r.deliver(t, name, data)
		}
	}
	// Check the fixture independently of the merge's early exit on a miss.
	for i, g := range r.gear {
		pair, ok := r.pair(g)
		if !ok {
			t.Fatal("unexpected professions")
		}
		m, immune, found := adapter.CachedSurvivalFinal(r.id, withGear(r.base, g, pair), r.cfg.MaxIterations, r.cfg.TMITargetErrorPct)
		compatible := found && rank.MeetsPrecision(m.TMI, r.cfg.TMITargetErrorPct)
		if compatible != (direct || i != 5) || compatible && (!immune || m.TPS.Mean < *r.tank.evidence.TPSMin) {
			t.Fatalf("unexpected evidence for input %d", i+1)
		}
	}
	if rounds {
		err := fs.WalkDir(r.files, "round", func(name string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				r.deliver(t, name, replayFile(t, r.files, name))
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	var reads []string
	var visits []loadout
	r.tank.cachedFinal = func(id string, s *adapter.Settings, n int32, target float64) (adapter.RankMetrics, bool, bool) {
		visits = append(visits, fromProto(s.Player.Equipment))
		return adapter.CachedSurvivalFinal(id, s, n, target)
	}
	var rows []contender
	// All sim entry points are cache-only in replay, including equipped stats.
	err := adapter.ReplayCachedWithEvidence(func(event any) { reads = append(reads, r.keys[event.(map[string]any)["request"].(string)]) }, func() error {
		var err error
		rows, err = r.mergeWeaponFinalists(submitted)
		return err
	})
	if !direct {
		for i := range r.gear {
			want := fmt.Sprintf("stats/%d", i+1)
			if i >= len(reads) || reads[i] != want {
				t.Fatalf("fallback traversed %v, want original cohort", reads)
			}
		}
	}
	if !direct && !rounds {
		line, _, _ := bytes.Cut(replayFile(t, r.files, "round/100/1"), []byte{'\n'})
		var first struct{ Key string }
		if parse := json.Unmarshal(line, &first); parse != nil {
			t.Fatal(parse)
		}
		if err == nil || !strings.Contains(err.Error(), first.Key+" (100 planned iterations)") || len(rows) != 0 || len(reads) != 25 {
			t.Fatalf("withheld rounds: %v, beam %v, reads %v", err, rows, reads)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	want := []int{11, 16, 21, 1, 7}
	if direct {
		want = []int{11, 16, 21, 6, 1}
		if !slices.Equal(visits, r.gear) || len(reads) != 0 {
			t.Fatalf("%d evidence reads, simulator requests %v", len(visits), reads)
		}
	} else {
		if len(reads) != 75 {
			t.Fatalf("expected 25 stats, 45 fixed and five final reads, got %v", reads)
		}
		for i, name := range reads[25:] {
			if (i < 45 && !strings.HasPrefix(name, "round/")) || (i >= 45 && !strings.HasPrefix(name, "final/")) {
				t.Fatalf("wrong fallback read %d: %s", i, name)
			}
		}
	}
	if ids := weaponBeamIDs(r.gear, rows); !slices.Equal(ids, want) {
		t.Fatalf("beam %v, want %v", ids, want)
	}
	if rows[0].score != rows[1].score || rows[0].score != rows[2].score {
		t.Fatal("lost exact three-way TMI tie")
	}
}

func TestWeaponFinalistMergeBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name     string
		want     []int
		fallback bool
	}{
		{"five qualify", []int{5, 4, 3, 2, 1}, false},
		{"crit failure", []int{5, 4, 3, 2, 1}, false},
		{"sixth missing", nil, true},
		{"four qualify", []int{6, 4, 3, 1, 2}, true},
		{"profession ties", []int{1, 3, 5, 2, 4}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := &adapter.Settings{}
			if err := protojson.Unmarshal([]byte(`{"player":{"profession1":"Engineering"},"encounter":{}}`), base); err != nil {
				t.Fatal(err)
			}
			r := &engine{base: base, id: "six-finalists", tank: &tankSearch{}, cfg: config.Ranking{InitialIterations: 100, MaxIterations: 40000, Finalists: 5, TargetErrorPct: .2, TMITargetErrorPct: .25}}
			slot := adapter.ItemSlot(0)
			full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{}}
			var gear []loadout
			for id := int32(1); id <= 6; id++ {
				item := &pool.Item{Gear: &adapter.GearItem{Id: id}}
				if tc.name == "profession ties" && id%2 == 0 {
					item.Restrictions = []pool.Restriction{{Kind: pool.ProfessionRestriction, Profession: "Blacksmithing"}}
				}
				full.BySlot[slot] = append(full.BySlot[slot], item)
				var g loadout
				g[slot].ID = id
				gear = append(gear, g)
			}
			all := indexPool(full)
			r.all = &all

			floor := 100.
			r.tank.evidence.TPSMin = &floor
			// Input 1 sits exactly on the floor. Input 6 normally fails by 1 TPS
			// even though its final confidence interval overlaps the floor.
			final := func(id int32) (adapter.RankMetrics, bool) {
				tps := 101.
				tmi := float64(7 - id)
				immune := true
				switch tc.name {
				case "profession ties":
					tmi = 1
				case "four qualify":
					if id == 2 || id == 5 {
						tps = 99
					}
				case "crit failure":
					immune = id != 6
				default:
					if id == 6 {
						tps = 99
					}
				}
				if id == 1 {
					tps = floor
				}
				return adapter.RankMetrics{TMI: adapter.Estimate{Mean: tmi, Samples: 200}, TPS: adapter.Estimate{Mean: tps, Error95: 2, Samples: 200}}, immune
			}
			var visits, fixed, finals []int
			r.tank.cachedFinal = func(_ string, s *adapter.Settings, _ int32, _ float64) (adapter.RankMetrics, bool, bool) {
				id := s.Player.Equipment.Items[slot].Id
				visits = append(visits, int(id))
				m, immune := final(id)
				return m, immune, tc.name != "sixth missing" || id != 6
			}
			r.tank.reuseSurvivalRounds = false
			r.tank.immune = func(s *adapter.Settings) (bool, error) {
				_, immune := final(s.Player.Equipment.Items[slot].Id)
				return immune, nil
			}
			miss := errors.New("withheld fixed round")
			r.tank.measure = func(_ string, _ *adapter.Settings, g *adapter.EquipmentSpec, _ adapter.RankMetric, _ int32, target float64) (adapter.RankMetrics, error) {
				id := g.Items[slot].Id
				m, _ := final(id)
				if target == 0 {
					fixed = append(fixed, int(id))
					if tc.name == "sixth missing" {
						return m, miss
					}
					// Fixed ordering drops 6 into reserve. All six pass the early floor.
					m.TMI.Mean = float64(id)
					m.TPS.Mean = 105
				} else {
					finals = append(finals, int(id))
				}
				return m, nil
			}
			rows, err := r.mergeWeaponFinalists(gear)
			if tc.name == "sixth missing" {
				if !errors.Is(err, miss) || !slices.Equal(fixed, []int{1}) || len(rows) != 0 {
					t.Fatalf("fallback: %v %v %v", fixed, rows, err)
				}
			} else if err != nil || !slices.Equal(weaponBeamIDs(gear, rows), tc.want) {
				t.Fatalf("beam %v, want %v: %v", weaponBeamIDs(gear, rows), tc.want, err)
			}
			if len(visits) != 6 || tc.fallback != (len(fixed) > 0) || !tc.fallback && len(finals) > 0 {
				t.Fatalf("evidence %v, fixed %v, finals %v", visits, fixed, finals)
			}
			if tc.name == "four qualify" {
				// Final 6 is recovered from reserve. Provisional ranking then screens
				// 2 and 5 and selects 2 behind all four qualifying rows.
				if !slices.Equal(fixed, []int{1, 2, 3, 4, 5, 6, 2, 5}) || !slices.Equal(finals, []int{1, 2, 3, 4, 5, 6, 2}) {
					t.Fatalf("reserve/fill traversal: fixed %v, finals %v", fixed, finals)
				}
			}
		})
	}
}
