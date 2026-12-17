package search

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	"github.com/safetybelt/forever-bis/pool"
	"google.golang.org/protobuf/encoding/protojson"
	pb "google.golang.org/protobuf/proto"
)

func TestFixedTierRequests(t *testing.T) {
	const slot = adapter.MainHand
	eng, _ := adapter.ParseProfession("Engineering")
	ench, _ := adapter.ParseProfession("Enchanting")
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{slot: {
		{Gear: &adapter.GearItem{Id: 11}, SuffixID: 5},
		{Gear: &adapter.GearItem{Id: 22}, SuffixID: 6, Restrictions: []pool.Restriction{{Kind: pool.ProfessionRestriction, Profession: "Engineering"}}},
		{Gear: &adapter.GearItem{Id: 33}},
	}}}
	e := fixtureEngine(t, full, nil)
	e.all.enchants[slot][22] = []*adapter.Enchant{{EffectId: 333}}
	base := e.base
	if err := protojson.Unmarshal([]byte(`{"player":{"race":"RaceGnome","class":"ClassMage","talentsString":"--3","mage":{"options":{"classOptions":{}}},"rotation":{"type":"TypeAPL","priorityList":[{"action":{"castSpell":{"spellId":{"spellId":10181}}}}]}},"encounter":{"duration":300,"durationVariation":15,"targets":[{"level":63}]},"raidBuffs":{"arcaneIntellect":true},"debuffs":{"sunderArmor":true}}`), base); err != nil {
		t.Fatal(err)
	}
	base.Player.Profession1 = ench
	other, _ := adapter.ParseRace("RaceTroll")
	s := config.Scenario{Spec: "mage", DefaultRace: base.Player.Race, EligibleRaces: []adapter.Race{other, base.Player.Race}, UpstreamDirectory: "ui/specs/mage/dps", FightProfileVersion: "raid-v3", FixedTierSeconds: []int{180, 420}, FightProfileProvenance: config.FightProfileProvenance{UpstreamCommit: strings.Repeat("a", 40)}}
	set := func(id, suffix, enchant int32) Set {
		return Set{Gear: []Item{{Slot: slot.String(), ID: id, SuffixID: suffix, Enchant: enchant}}, Metrics: Metrics{DPS: adapter.Estimate{Mean: 100, Error95: 1, Samples: 20}}}
	}
	canonical, racial, challenger, preset := set(11, 5, 100), set(11, 5, 200), set(33, 0, 225), set(22, 6, 333)
	// The intact duplicate must be eligible before it can exercise deduplication.
	e.all.enchants[slot][11] = []*adapter.Enchant{{EffectId: 100}, {EffectId: 200}}
	rows := []RaceResult{{Race: other.String(), Gear: racial}}
	result := &Result{BuildSearch: BuildSearch{Build: "published", Best: canonical}, OtherRace: &Challenger{Race: other.String(), Best: challenger}, Races: rows}
	talents := map[string]string{"published": "--1", "screened": "--2", "duplicate": "--3", "illegal": "--4"}
	for _, id := range []string{"published", "screened", "duplicate", "illegal"} {
		b := config.TalentBuild{ID: id, Settings: pb.CloneOf(base), PresetPath: "ui/specs/mage/dps/gear_sets/" + id + ".gear.json"}
		b.Settings.Player.TalentsString = talents[id]
		r := BuildResult{ID: id, Best: canonical, Screened: id == "screened"}
		if id != "published" {
			r.BuildComparison = &BuildComparison{Races: rows}
		}
		var gear Set
		switch id {
		case "screened":
			gear = preset
		case "duplicate":
			gear = canonical
			r.Races = []RaceResult{{Race: other.String(), Gear: canonical}}
		case "illegal":
			gear = set(999, 0, 0)
		}
		if len(gear.Gear) > 0 {
			g, err := loadoutFromSet(gear)
			if err != nil {
				t.Fatal(err)
			}
			b.PresetGear = g.equipment()
		}
		s.Builds = append(s.Builds, b)
		result.Builds = append(result.Builds, r)
	}
	cfg := config.Ranking{MaxIterations: 40000, TargetErrorPct: .2}
	for _, duration := range []int{180, 420} {
		calls := 0
		var presetRequest *adapter.Settings
		simulate := func(id string, settings *adapter.Settings, ranking config.Ranking) (adapter.DPSMeasurement, error) {
			calls++
			build := strings.TrimPrefix(id, "mage/")
			p := settings.Player
			expected := canonical
			if p.Race == other && build != "duplicate" {
				expected = racial
				if build == "published" {
					expected = challenger
				}
			}
			isPreset := p.Equipment.Items[slot].Id == 22
			if isPreset {
				if build != "screened" {
					t.Fatal("unexpected preset")
				}
				expected = preset
			}
			g, err := loadoutFromSet(expected)
			if err != nil {
				t.Fatal(err)
			}
			professions := professions{ench, 0}
			if isPreset {
				professions[1] = eng
			}
			want := withGear(base, g, professions)
			want.Player.Race = p.Race
			want.Player.TalentsString = talents[build]
			want.Encounter.Duration = float64(duration)
			if !pb.Equal(settings, want) || cfg != ranking {
				t.Fatalf("%s: unexpected effective settings or precision: %v", id, settings)
			}
			score := 100.
			if duration == 180 && p.Race == other {
				score += 10
			}
			if isPreset && duration == 420 {
				score += 20
				if p.Race == s.DefaultRace {
					presetRequest = pb.CloneOf(settings)
				}
			}
			// A small independent-error lead stays on canonical gear / searched race.
			if duration == 180 && isPreset || duration == 420 && p.Race == other {
				score += 0.1
			}
			return adapter.DPSMeasurement{RankMetrics: adapter.RankMetrics{DPS: adapter.Estimate{Mean: score, Error95: 1, Samples: 20}}}, nil
		}
		tier, err := measureFixed(s, result, duration, e.all, cfg, simulate)
		if err != nil {
			t.Fatal(err)
		}
		if calls != 10 || len(tier.Rows) != 4 {
			t.Fatalf("duration %d: %d calls, %d rows", duration, calls, len(tier.Rows))
		}
		for _, row := range tier.Rows {
			race, source, mean := s.DefaultRace, "searched", 100.
			if duration == 180 {
				race, mean = other, 110
			}
			if duration == 420 && row.Build == "screened" {
				source, mean = "pinned_preset", 120
				_, hash, _ := strings.Cut(row.WowsimsLink, "/#")
				decoded := decodeSimLink(t, hash)
				presetRequest.ApiVersion = decoded.ApiVersion
				if !pb.Equal(decoded, presetRequest) || row.PresetPath != s.Builds[1].PresetPath || row.PresetPin != s.FightProfileProvenance.UpstreamCommit {
					t.Fatal("preset import or provenance differs from winning request")
				}
			}
			if row.Race != race.String() || row.Source != source || row.DPS != (adapter.Estimate{Mean: mean, Error95: 1, Samples: 20}) {
				t.Fatalf("%d/%s: unexpected winner %+v", duration, row.Build, row.DPS)
			}
		}
	}
	// The recorded five-minute result beat the same screened build's pinned preset.
	check, err := presetCheck(s, s.Builds[1], professions{ench, eng}, s.DefaultRace, canonical.Metrics, cfg, fixedFixtureSim{load: func(id string, settings *adapter.Settings, _ config.Ranking) (adapter.DPSMeasurement, error) {
		if id != "mage/screened" || settings.Encounter.Duration != 300 || settings.Player.Equipment.Items[slot].Id != 22 {
			t.Fatal("wrong canonical preset request")
		}
		return adapter.DPSMeasurement{RankMetrics: adapter.RankMetrics{DPS: adapter.Estimate{Mean: 85, Error95: 1, Samples: 20}}}, nil
	}})
	if err != nil || !check.Passed || check.Numbers["change_pct"] <= check.Numbers["margin_pct"] {
		t.Fatal("expected five-minute preset loss", check, err)
	}
}

type fixedFixtureSim struct {
	simulations
	load fixedSim
}

func (f fixedFixtureSim) loadout(id string, s *adapter.Settings, c config.Ranking) (adapter.DPSMeasurement, error) {
	return f.load(id, s, c)
}

func TestFixedTierCheckpointReplay(t *testing.T) {
	base := new(adapter.Settings)
	if err := protojson.Unmarshal([]byte(`{"player":{"class":"ClassMage","talentsString":"--3","race":"RaceGnome","mage":{"options":{"classOptions":{}}},"distanceFromTarget":20,"rotation":{"type":"TypeAPL","priorityList":[{"action":{"castSpell":{"spellId":{"spellId":10181}}}}]}},"encounter":{"duration":300,"durationVariation":15,"targets":[{"level":63}]}}`), base); err != nil {
		t.Fatal(err)
	}
	other, _ := adapter.ParseRace("RaceTroll")
	s := config.Scenario{Spec: "mage", UpstreamDirectory: "ui/specs/mage/dps", FightProfileVersion: "raid-v3", DefaultRace: base.Player.Race, EligibleRaces: []adapter.Race{base.Player.Race, other}, FixedTierSeconds: []int{180, 420}, Builds: []config.TalentBuild{{ID: "build", Settings: base}}}
	r := Result{BuildSearch: BuildSearch{Build: "build"}, Builds: []BuildResult{{ID: "build"}}, Races: []RaceResult{{Race: other.String()}}}
	c := indexPool(pool.Pool{})
	run := func(dir string, duration int, interrupt bool) (FixedTier, []bool, error) {
		session := adapter.SimulationSession{Directory: dir, RunID: "test", Identity: &adapter.SimIdentity{Fingerprint: "fixture/raid-v3"}, MaxCall: time.Minute}
		var hits []bool
		session.Observe = func(e adapter.CallEvent) {
			if e.Kind != "raid" {
				t.Fatalf("unexpected %s call", e.Kind)
			}
			hits = append(hits, e.Hit)
			if interrupt {
				session.Deadline = time.Unix(1, 0)
			}
		}
		restore, err := session.Install()
		if err != nil {
			t.Fatal(err)
		}
		defer restore()
		out, err := measureFixed(s, &r, duration, &c, config.Ranking{MaxIterations: 20, TargetErrorPct: .2}, liveSimulations{}.loadout)
		return out, hits, err
	}
	dir := t.TempDir()
	if _, hits, err := run(dir, 180, true); err == nil || !slices.Equal(hits, []bool{false}) {
		t.Fatal("expected interruption after first measurement", hits, err)
	}
	resumed, hits, err := run(dir, 180, false)
	if err != nil || !slices.Equal(hits, []bool{true, false}) {
		t.Fatal("expected one remaining measurement", hits, err)
	}
	fresh, hits, err := run(t.TempDir(), 180, false)
	if err != nil || !reflect.DeepEqual(fresh, resumed) || !slices.Equal(hits, []bool{false, false}) {
		t.Fatal("resumed ranking differs", hits, err)
	}
	if _, hits, err := run(dir, 420, false); err != nil || !slices.Equal(hits, []bool{false, false}) {
		t.Fatal("changing only the duration must miss", hits, err)
	}
}

func TestFixedComparisonMargins(t *testing.T) {
	baseline := Metrics{DPS: adapter.Estimate{Mean: 100, Samples: 2}, scenario: "build"}
	other := Metrics{DPS: adapter.Estimate{Mean: 125, Error95: 25, Samples: 2}, scenario: "build"}
	if promotes(other, baseline) {
		t.Fatal("preset exactly at the independent margin displaced canonical gear")
	}
	baseline.iterations = []float64{90, 110}
	other.iterations = []float64{112.5, 137.5, 100}
	if !promotes(other, baseline) {
		t.Fatal("preset gain on the shared seed prefix ignored")
	}
}
