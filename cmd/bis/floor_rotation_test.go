package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/results"
	"github.com/safetybelt/forever-bis/search"
	"github.com/safetybelt/forever-bis/tierlist"
	pb "google.golang.org/protobuf/proto"
)

const armsAPL = "ui/specs/warrior/dps/apls/arms.apl.json"

// The fixture overlays archived game data on the prepared source tree.
type rotationCheckouts struct {
	fs.FS
	linked, archived string
	overrides        fstest.MapFS
}

func (c rotationCheckouts) Open(name string) (fs.File, error) {
	pin, file, _ := strings.Cut(name, "/")
	if pin != c.linked && pin != c.archived {
		return nil, fs.ErrNotExist
	}
	if file == "" {
		return c.FS.Open(".")
	}
	if _, ok := c.overrides[file]; pin == c.archived && ok {
		return c.overrides.Open(file)
	}
	return c.FS.Open(file)
}

func TestTankSurvivalFloorUsesArchivedArmsRotation(t *testing.T) {
	path, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/wowsims/forever").Output()
	if err != nil {
		t.Fatal(err)
	}
	checkout := strings.TrimSpace(string(path))
	cache := rotationCheckouts{FS: os.DirFS(checkout), linked: filepath.Base(checkout), archived: strings.Repeat("a", 40), overrides: fstest.MapFS{armsAPL: {Data: []byte(`{"type":"TypeAPL","priorityList":[{"action":{"castSpell":{"spellId":{"spellId":1680}}}}]}`)}}}
	linked, err := adapter.OpenPreparedPresets(cache, cache.linked)
	if err != nil {
		t.Fatal(err)
	}
	// Change an encounter field supplied by db.bin as well as the authored APL.
	db, err := linked.ProfileDatabase()
	if err != nil {
		t.Fatal(err)
	}
	const archivedDamage = 9876
	for _, enc := range db.Encounters {
		if enc.Path == "Default/Raid Target" {
			enc.Targets[0].Target.MinBaseDamage = archivedDamage
		}
	}
	data, err := pb.Marshal(db)
	if err != nil {
		t.Fatal(err)
	}
	cache.overrides["assets/database/db.bin"] = &fstest.MapFile{Data: data}
	cache.overrides["assets/database/leftover_db.bin"] = &fstest.MapFile{}
	configPath, err := filepath.Abs("../../config")
	if err != nil {
		t.Fatal(err)
	}
	files := os.DirFS(configPath)
	t.Chdir(t.TempDir())
	if err := os.CopyFS("config", files); err != nil {
		t.Fatal(err)
	}
	gitFixture(t, "init", "-q")
	gitFixture(t, "add", "config")
	gitFixture(t, "-c", "user.name=fixture", "-c", "user.email=fixture@example.test", "-c", "commit.gpgsign=false", "commit", "-qm", "freeze config")
	commit := gitFixture(t, "rev-parse", "HEAD")

	// Export the fixture from the linked catalog with the archived APL and boss damage.
	// The command must independently resolve this archived build from run.json.
	catalog, err := config.Load(files, linked)
	if err != nil {
		t.Fatal(err)
	}
	var rows []tierlist.Entry
	var result search.Result
	for _, s := range catalog.Scenarios {
		if s.Role != config.DPS {
			continue
		}
		for _, b := range s.Builds {
			row := tierlist.Entry{BuildInfo: tierlist.BuildInfo{Spec: s.Spec, Build: b.ID}}
			if s.Spec != "dps_warrior" || b.ID != "arms" {
				rows = append(rows, row)
				continue
			}
			settings := pb.CloneOf(b.Settings)
			archivedFiles, err := fs.Sub(cache, cache.archived)
			if err != nil {
				t.Fatal(err)
			}
			rotation, _, err := (adapter.Presets{FS: archivedFiles}).Read(armsAPL)
			if err != nil {
				t.Fatal(err)
			}
			if err := adapter.SetAPL(settings, rotation); err != nil {
				t.Fatal(err)
			}
			if pb.Equal(settings.Player.Rotation, b.Settings.Player.Rotation) {
				t.Fatal("pins have identical Arms rotations")
			}
			settings.Encounter.Targets[0].MinBaseDamage = archivedDamage
			settings.Player.Equipment = &adapter.EquipmentSpec{Items: []*adapter.ItemSpec{{Id: 12, Enchant: 3}}}
			link, err := adapter.SimLink(s.UpstreamDirectory, settings)
			if err != nil {
				t.Fatal(err)
			}
			dps := adapter.Estimate{Mean: 1200, Samples: 20}
			set := search.Set{WowsimsLink: link, Gear: []search.Item{{Slot: adapter.ItemSlot(0).String(), ID: 12, Enchant: 3}}, Metrics: search.Metrics{DPS: dps, TPS: adapter.Estimate{Mean: 143, Samples: 20}}}
			for _, prof := range []adapter.Profession{settings.Player.Profession1, settings.Player.Profession2} {
				if prof != 0 {
					set.Professions = append(set.Professions, prof.String())
				}
			}
			fight := &search.FightView{ProfileVersion: s.FightProfileVersion, Duration: int(settings.Encounter.Duration), Variation: settings.Encounter.DurationVariation}
			result = search.Result{Spec: s.Spec, Fight: fight, BuildSearch: search.BuildSearch{Build: b.ID, Race: s.DefaultRace.String(), Best: set}, Builds: []search.BuildResult{{ID: b.ID, Best: set}}}
			row.GearSource = &search.GearSource{Source: "searched", WowsimsLink: link}
			row.Duration, row.SampleCount, row.Value, row.Race, row.Rank = fight.Duration, dps.Samples, dps.Mean, result.Race, 1
			rows = append([]tierlist.Entry{row}, rows...)
		}
	}
	run := fstest.MapFS{}
	save := func(name string, v any) {
		t.Helper()
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		run[name] = &fstest.MapFile{Data: data}
	}
	save("run.json", results.Metadata{Commit: commit, UpstreamCommit: cache.archived})
	save("tierlist.json", results.TierList{DPS: tierlist.Ranking{FightView: result.Fight, Status: "complete", Metric: "dps", Entries: rows}})
	save("specs/dps_warrior/dps.json", result)
	got, err := tankSurvivalFloor(run, files, linked, false)
	if err != nil || got.TPSRule != "melee_110" || math.Abs(got.TPSMin-130) > 1e-10 {
		t.Fatalf("archived floor %+v: %v", got, err)
	}
	if _, err := tankSurvivalFloor(run, files, linked, true); err == nil || !strings.Contains(err.Error(), "tank target simulator pin") {
		t.Fatalf("live target accepted archived TPS: %v", err)
	}
	archived, err := linked.AtCommit(cache.archived)
	if err != nil {
		t.Fatal(err)
	}
	liveFloor, err := tankSurvivalFloor(run, files, archived, true)
	if err != nil || liveFloor != got {
		t.Fatalf("matching target pin: floor %+v, error %v", liveFloor, err)
	}
	save("run.json", results.Metadata{Commit: commit, UpstreamCommit: cache.linked})
	if _, err := tankSurvivalFloor(run, files, linked, false); err == nil || !strings.Contains(err.Error(), "linked DPS setup differs") {
		t.Fatalf("accepted a different Arms rotation: %v", err)
	}
	save("run.json", results.Metadata{Commit: commit, UpstreamCommit: strings.Repeat("b", 40)})
	if _, err := tankSurvivalFloor(run, files, linked, false); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing archived checkout: %v", err)
	}
}
