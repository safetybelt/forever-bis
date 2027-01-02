package config

import (
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	pb "google.golang.org/protobuf/proto"
)

func TestPinnedCatalog(t *testing.T) {
	goMod, err := os.ReadFile("../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	pin := regexp.MustCompile(`(?m)^[ \t]*github\.com/wowsims/forever[ \t]+\S+[ \t]+//[ \t]+([0-9a-f]{40})[ \t]*\r?$`).FindSubmatch(goMod)
	if pin == nil {
		t.Fatal("go.mod is missing the full commit comment for github.com/wowsims/forever")
	}
	wantCommit := string(pin[1])

	upstream, err := adapter.PinnedPresets()
	if err != nil {
		// Go can omit dependency information from test binaries. Use the test's
		// active workspace to locate the same pinned source in that case.
		t.Logf("PinnedPresets: %v; locating the checkout with go list -m", err)
		dir, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/wowsims/forever").Output()
		if err != nil {
			t.Fatal(err)
		}
		checkout := strings.TrimSpace(string(dir))
		upstream = adapter.Presets{FS: os.DirFS(checkout), Commit: filepath.Base(checkout)}
	}
	t.Run("fight profile overrides", func(t *testing.T) {
		var fights map[string]fightConfig
		if err := readJSON(os.DirFS("."), "fight_profiles.json", &fights); err != nil {
			t.Fatal(err)
		}
		var history struct {
			Fight map[string]map[string]fightConfig
		}
		data, err := os.ReadFile("profile_history.json")
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(data, &history); err != nil {
			t.Fatal(err)
		}
		archive := history.Fight["raid"]["raid-v2"]
		if archive.Version != "raid-v2" || archive.Duration != 180 || archive.Variation != 15 || !reflect.DeepEqual(archive, fights["tank-raid"]) {
			t.Fatal("archived, tank or fixed profile mismatch")
		}
		cfg := fights["raid"]
		if cfg.Version != "raid-v4" || cfg.Duration != 180 || cfg.Variation != 15 || !slices.Equal(cfg.FixedTierSeconds, []int{300, 420}) {
			t.Fatalf("unexpected canonical DPS profile: %+v", cfg)
		}
		previous := cfg
		previous.Version, previous.Duration, previous.FixedTierSeconds = "raid-v3", 300, nil
		if !reflect.DeepEqual(history.Fight["raid"]["raid-v3"], previous) {
			t.Fatal("archived raid-v3 encounter differs")
		}
		db := adapter.LoadItemDatabase()
		invalid := cfg
		invalid.FixedTierSeconds = []int{int(cfg.Duration)}
		if _, err := loadFight(upstream, db, invalid); err == nil {
			t.Fatal("accepted canonical duration as a fixed view")
		}
		cfg.Duration, cfg.Variation, cfg.Targets = 90, 0, 2
		damage, spread, swing := 3000.0, 0.0, 1.8
		cfg.BossDamage, cfg.DamageSpread, cfg.SwingSeconds = &damage, &spread, &swing
		cfg.HealingModel = json.RawMessage(`{"hps":1800,"cadenceSeconds":0.4,"burstWindow":6}`)
		profile, err := loadFight(upstream, db, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if profile.healing.Hps != 1800 || profile.encounter.Duration != 90 || profile.encounter.DurationVariation != 0 || len(profile.encounter.Targets) != 2 {
			t.Fatalf("incorrect fight overrides: %v, %v", profile.healing, profile.encounter)
		}
		for _, target := range profile.encounter.Targets {
			if target.MinBaseDamage != 3000 || target.DamageSpread != 0 || target.SwingSpeed != 1.8 {
				t.Fatalf("incorrect boss overrides: %v", target)
			}
		}
	})
	catalog, err := Load(os.DirFS("."), upstream)
	if err != nil {
		t.Fatal(err)
	}
	if catalog.Ranking.TMITargetErrorPct != 0.25 || catalog.Ranking.TargetErrorPct != 0.2 {
		t.Fatalf("configured final precision: %+v", catalog.Ranking)
	}
	if len(catalog.Scenarios) != 14 {
		t.Fatalf("got %d scenarios, want 14", len(catalog.Scenarios))
	}
	t.Run("feral comparison benchmarks", func(t *testing.T) {
		for _, tc := range []struct{ spec, id, dir, gear, talents string }{
			{"feral_bear_druid", "defensive", "feralbear", "bear", "-51230302123112125511-055"},
			{"feral_bear_druid", "offensive", "feralbear", "phase_1", "050022-50230202123110125011-055"},
			{"feral_cat_druid", "hybrid", "feralcat", "phase_1", "050012-50230302123110125011-055"},
		} {
			t.Run(tc.spec+"/"+tc.id, func(t *testing.T) {
				dir := "ui/specs/druid/" + tc.dir + "/"
				path := dir + "gear_sets/" + tc.gear + ".gear.siml"
				gear, _, err := upstream.Read(path)
				if err != nil {
					t.Fatal(err)
				}
				for _, scenario := range catalog.Scenarios {
					if scenario.Spec != tc.spec {
						continue
					}
					for _, build := range scenario.Builds {
						if build.ID != tc.id {
							continue
						}
						if build.PresetPath != path || !pb.Equal(build.PresetGear, gear.Player.Equipment) ||
							build.Settings.Player.TalentsString != tc.talents || build.Rotation.UpstreamFile != dir+"apls/adaptive.apl.siml" {
							t.Fatal("comparison gear, talents or adaptive rotation differs from the approved benchmark")
						}
						return
					}
				}
				t.Fatal("missing configured build")
			})
		}
	})
	t.Run("raid DPS builds", func(t *testing.T) { checkRaidDPSBuilds(t, catalog, upstream) })
	t.Run("Rogue APL booleans", func(t *testing.T) {
		var cfg scenarioConfig
		if err := readJSON(os.DirFS("."), "scenarios/rogue.json", &cfg); err != nil {
			t.Fatal(err)
		}
		var bridge map[string]BridgeValue
		if err := json.Unmarshal(cfg.Base.Bridge, &bridge); err != nil {
			t.Fatal(err)
		}
		for _, value := range []string{"null", "false"} {
			t.Run(value, func(t *testing.T) {
				entry := bridge["aplBooleans"]
				entry.Value = json.RawMessage(`{"Use Slice and Dice":` + value + `}`)
				bridge["aplBooleans"] = entry
				raw, err := json.Marshal(bridge)
				if err != nil {
					t.Fatal(err)
				}
				cfg.Base.Bridge = raw
				settings, _, err := resolveBase(upstream, spec("rogue", "rogue/dps", "Rogue", DPS), cfg)
				if value == "null" {
					if err == nil || !strings.Contains(err.Error(), `bridge.aplBooleans["Use Slice and Dice"]`) {
						t.Fatalf("expected null option to be rejected by name, got %v", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				for _, variable := range settings.Player.Rotation.ValueVariables {
					if variable.Name == "Use Slice and Dice" && variable.GetValue().GetConst().GetVal() == "false" {
						return
					}
				}
				t.Fatal("explicit false did not resolve to a disabled Slice and Dice option")
			})
		}
	})
	t.Run("no Battle Chicken override or page notes", func(t *testing.T) {
		if slices.ContainsFunc(catalog.ItemOverrides, func(o ItemOverride) bool { return o.ItemID == 10725 }) {
			t.Error("Battle Chicken override remains")
		}
		for _, s := range catalog.Scenarios {
			if slices.ContainsFunc(s.PageNotes, func(n PageNote) bool { return strings.Contains(n.Text+n.Reason, "Battle Chicken") }) {
				t.Errorf("%s has Battle Chicken note", s.Spec)
			}
			if s.Spec == "enhancement_shaman" && !slices.ContainsFunc(s.PageNotes, func(n PageNote) bool { return strings.Contains(n.Text, "dual wield") }) {
				t.Error("missing Enhancement dual wield note")
			}
		}
	})
	var settings projectSettings
	if err := readJSON(os.DirFS("."), "settings.json", &settings); err != nil {
		t.Fatal(err)
	}
	policy := settings.SearchPolicy
	if policy.Local.PruningRetries != 1 {
		t.Fatalf("pruning retries=%d, want one", policy.Local.PruningRetries)
	}
	if settings.Alternatives != (Alternatives{Top: 5, PerSource: 3, ScreenMargin: 2, MaxPairSteps: 8}) {
		t.Fatalf("alternatives selection: %+v", settings.Alternatives)
	}
	fingerprint, err := policy.Fingerprint(settings.Alternatives, settings.Pruning, settings.Ranking, adapter.EffectTags{})
	if err != nil {
		t.Fatal(err)
	}
	changedPolicy := policy
	if changedPolicy.LongCooldownTrinkets.MinCooldownSeconds != 1200 {
		t.Fatal("unexpected long cooldown threshold")
	}
	changedPolicy.LongCooldownTrinkets.MinCooldownSeconds++
	if changed, err := changedPolicy.Fingerprint(settings.Alternatives, settings.Pruning, settings.Ranking, adapter.EffectTags{}); err != nil || changed == fingerprint {
		t.Fatalf("threshold fingerprint: %s, %v", changed, err)
	}
	changedPolicy.LongCooldownTrinkets.MinCooldownSeconds = 0
	if changedPolicy.Validate() == nil {
		t.Fatal("accepted zero cooldown threshold")
	}
	for _, change := range []func(*Alternatives){func(a *Alternatives) { a.Top++ }, func(a *Alternatives) { a.PerSource++ }, func(a *Alternatives) { a.ScreenMargin++ }} {
		changed := settings.Alternatives
		change(&changed)
		got, err := policy.Fingerprint(changed, settings.Pruning, settings.Ranking, adapter.EffectTags{})
		if err != nil || got == fingerprint {
			t.Fatalf("unchanged search fingerprint for %+v: %v", changed, err)
		}
	}
	for _, invalid := range []Alternatives{{Top: 1, PerSource: 1, MaxPairSteps: 1}, {Top: 0, PerSource: 1, MaxPairSteps: 8}, {Top: 1, PerSource: 0, MaxPairSteps: 8}, {Top: 1, PerSource: 1, ScreenMargin: -1, MaxPairSteps: 8}} {
		if invalid.Validate() == nil {
			t.Fatalf("accepted invalid alternatives %+v", invalid)
		}
	}
	if got := settings.RaceToFaction.Commit; got != wantCommit {
		t.Errorf("race_to_faction commit = %s, want %s", got, wantCommit)
	}
	t.Run("missing eligible race faction", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.CopyFS(dir, os.DirFS(".")); err != nil {
			t.Fatal(err)
		}
		delete(settings.RaceToFaction.Value, "RaceOrc")
		if err := writeJSON(filepath.Join(dir, "settings.json"), settings); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(os.DirFS(dir), upstream); err == nil || !strings.Contains(err.Error(), "eligible race RaceOrc has no faction") {
			t.Fatalf("Load with a missing faction: %v", err)
		}
	})
	if got := settings.SpecIcons.Commit; got != wantCommit {
		t.Errorf("spec_icons commit = %s, want %s", got, wantCommit)
	}
	t.Run("spec icons", func(t *testing.T) {
		// Each case edits a fresh copy of the checked-in settings.
		loadWith := func(t *testing.T, edit func(*projectSettings)) (*Catalog, error) {
			t.Helper()
			var fresh projectSettings
			if err := readJSON(os.DirFS("."), "settings.json", &fresh); err != nil {
				t.Fatal(err)
			}
			edit(&fresh)
			dir := t.TempDir()
			if err := os.CopyFS(dir, os.DirFS(".")); err != nil {
				t.Fatal(err)
			}
			if err := writeJSON(filepath.Join(dir, "settings.json"), fresh); err != nil {
				t.Fatal(err)
			}
			return Load(os.DirFS(dir), upstream)
		}
		icons := func(edit func(*specIconConfig)) func(*projectSettings) {
			return func(s *projectSettings) { edit(&s.SpecIcons) }
		}
		trees := func(edit func(*treeIconConfig)) func(*projectSettings) {
			return func(s *projectSettings) { edit(&s.TreeIcons) }
		}
		for name, tc := range map[string]struct {
			edit func(*projectSettings)
			want string
		}{
			"missing scenario":        {icons(func(c *specIconConfig) { delete(c.Value, "warlock") }), "spec_icons: scenario warlock has no icon"},
			"invalid name":            {icons(func(c *specIconConfig) { c.Value["mage"] = "Classicon Mage" }), `spec_icons: invalid icon name "Classicon Mage" for mage`},
			"not in class file":       {icons(func(c *specIconConfig) { c.Value["dps_warrior"] = "classicon_mage" }), "spec_icons: ui/sim/player/specs/warrior.ts does not contain icon: 'classicon_mage'"},
			"unknown scenario":        {icons(func(c *specIconConfig) { c.Value["holy_paladin"] = "spell_holy_holybolt" }), `spec_icons: unknown scenario "holy_paladin"`},
			"wrong path":              {icons(func(c *specIconConfig) { c.Path = "ui/sim/player/" }), "spec_icons: expected the upstream spec icon path"},
			"short commit":            {icons(func(c *specIconConfig) { c.Commit = c.Commit[:12] }), "spec_icons: expected the upstream spec icon path and full commit"},
			"tree icon scenario":      {trees(func(c *treeIconConfig) { c.Value["balance_druidx"] = map[string]string{} }), `tree_icons: unknown scenario "balance_druidx"`},
			"tree not upstream":       {trees(func(c *treeIconConfig) { c.Value["mage"]["Frostfire"] = "spell_frost_frostbolt02" }), `tree_icons: mage: "Frostfire" is not a talent tree in ui/sim/talents/trees/mage.json`},
			"tree icon name":          {trees(func(c *treeIconConfig) { c.Value["rogue"]["Combat"] = "Ability Backstab" }), `tree_icons: rogue: invalid icon name "Ability Backstab" for Combat`},
			"build tree without icon": {trees(func(c *treeIconConfig) { delete(c.Value["dps_warrior"], "Arms") }), "tree_icons: dps_warrior build arms: main tree Arms has no icon"},
			"tree icon source":        {trees(func(c *treeIconConfig) { c.Source = "" }), "tree_icons: expected an https source citation"},
		} {
			t.Run(name, func(t *testing.T) {
				if _, err := loadWith(t, tc.edit); err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("Load = %v, want error containing %q", err, tc.want)
				}
			})
		}
		// Another valid icon from the same class file changes no loaded value, so
		// no scenario, policy or fingerprint input depends on spec_icons.
		changed, err := loadWith(t, func(s *projectSettings) {
			s.SpecIcons.Value["dps_warrior"] = "ability_warrior_defensivestance"
			s.TreeIcons.Value["rogue"]["Combat"] = "ability_stealth"
		})
		if err != nil {
			t.Fatal(err)
		}
		original, err := Load(os.DirFS("."), upstream)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(changed, original) {
			t.Fatal("spec_icons or tree_icons changed the loaded catalog")
		}
		// Every configured build of a tree-icon scenario has an icon for its main tree.
		var shipped projectSettings
		if err := readJSON(os.DirFS("."), "settings.json", &shipped); err != nil {
			t.Fatal(err)
		}
		for _, scenario := range original.Scenarios {
			trees, ok := shipped.TreeIcons.Value[scenario.Spec]
			for _, build := range scenario.Builds {
				if !ok {
					continue
				}
				tree, err := MainTree(build.Talents.Trees)
				if err != nil || trees[tree] == "" {
					t.Errorf("%s/%s: main tree %q (%v) has no icon", scenario.Spec, build.ID, tree, err)
				}
			}
		}
	})
	t.Run("main tree", func(t *testing.T) {
		if got, err := MainTree([]TalentTree{{"Arms", 18}, {"Fury", 33}, {"Protection", 0}}); got != "Fury" || err != nil {
			t.Fatalf("MainTree = %q, %v", got, err)
		}
		if _, err := MainTree([]TalentTree{{"Arms", 20}, {"Fury", 20}, {"Protection", 11}}); err == nil || !strings.Contains(err.Error(), "tied main tree Arms and Fury") {
			t.Fatalf("tie: %v", err)
		}
		if _, err := MainTree(nil); err == nil {
			t.Fatal("no trees accepted")
		}
	})
	dir := t.TempDir()
	if err := catalog.WriteMetadata(dir); err != nil {
		t.Fatal(err)
	}
	var run RunMetadata
	if err := readJSON(os.DirFS(dir), "run.json", &run); err != nil {
		t.Fatal(err)
	}
	if run.CurrentPhase != 1 || run.FightProfileVersions["raid"] != "raid-v4" || run.FightProfileVersions["tank-raid"] != "raid-v2" || run.BuffProfileVersions["standard-raid"] != "standard-raid-v2" {
		t.Fatalf("unexpected run metadata: %+v", run)
	}
	for profile, provenance := range run.FightProfileProvenance {
		if provenance.UpstreamCommit != wantCommit {
			t.Errorf("fight profile %q upstream commit = %q, want %q from go.mod", profile, provenance.UpstreamCommit, wantCommit)
		}
	}
	raid := run.FightProfileProvenance["raid"]
	if !slices.Contains(raid.UpstreamFiles, "ui/specs/paladin/retribution/defaults.siml") || !slices.Contains(raid.UpstreamFiles, "assets/database/db.bin") {
		t.Fatalf("incorrect raid fight provenance: %+v", raid)
	}
	var healing *adapter.HealingModel
	for _, scenario := range catalog.Scenarios {
		t.Run(scenario.Spec, func(t *testing.T) {
			var base BaseMetadata
			if err := readJSON(os.DirFS(dir), "specs/"+scenario.Spec+"/base.json", &base); err != nil {
				t.Fatal(err)
			}
			if base.Source != scenario.Base.Source || len(base.UpstreamFiles) == 0 || (base.Source == Presets && len(base.Bridge) == 0) {
				t.Fatalf("incomplete base.json: %+v", base)
			}
			if _, bridged := base.Bridge["healingModel"]; scenario.Role == Tank && bridged {
				t.Error("tank healing should come from the fight profile")
			}
			for _, build := range scenario.Builds {
				t.Run(build.ID, func(t *testing.T) {
					files, ok := base.BuildUpstreamFiles[build.ID]
					if !ok || files == nil {
						t.Fatal("base.json is missing the build's upstream file list")
					}
					switch scenario.Spec + "/" + build.ID {
					case "hunter/marksman":
						for _, file := range []string{
							"builds/mm.siml", "gear_sets/prebis_turret.gear.siml", "apls/turret.apl.siml", "apls/common.apl.siml",
						} {
							if !slices.Contains(files, "ui/specs/hunter/dps/"+file) {
								t.Errorf("missing %s from upstream files %v", file, files)
							}
						}
					case "mage/fire":
						if !slices.Equal(files, []string{"ui/specs/mage/dps/apls/deepFire.apl.json", "ui/specs/mage/dps/gear_sets/preraidFire.gear.json"}) {
							t.Errorf("incorrect rotation or preset gear provenance: %v", files)
						}
					case "retribution_paladin/holy-shock":
						const prefix = "ui/specs/paladin/retribution/"
						if !slices.Contains(files, prefix+"builds/holy_shock.siml") || !slices.Contains(files, prefix+"apls/holy_shock.apl.siml") {
							t.Errorf("expected both build and rotation files: %v", files)
						}
					case "hunter/survival-weave":
						if len(files) != 0 {
							t.Errorf("build inherits its upstream files from the base: %v", files)
						}
					}
					checkPublishedBuild(t, upstream, build)
					settings := build.Settings
					if settings.Encounter.Duration != 180 || settings.Encounter.DurationVariation != 15 || len(settings.Encounter.Targets) != 1 ||
						settings.Player.Race != scenario.DefaultRace || settings.Player.Rotation.GetType().String() != "TypeAPL" {
						t.Fatal("resolved build does not have the shared encounter, base race and an APL")
					}
					if scenario.Role == Tank {
						if healing == nil {
							healing = settings.Player.HealingModel
						}
						if healing.GetHps() <= 0 || !pb.Equal(healing, settings.Player.HealingModel) || !adapter.HasSoloTank(settings) {
							t.Fatal("resolved tank does not have the shared healing model and tank assignment")
						}
					}
					result := adapter.RaidSim(scenario.Spec+"/"+build.ID, adapter.SoloRaidRequest(settings, 1))
					if err := result.GetError(); err != nil {
						t.Fatal(err)
					}
					if result.GetRaidMetrics().GetDps().GetAvg() <= 0 {
						t.Fatal("resolved build dealt no damage")
					}
				})
			}
		})
	}
}

func TestScenarioWarnings(t *testing.T) {
	cfg := scenarioConfig{Role: Tank, FightProfile: "raid", BuffProfile: "standard-raid"}
	base := Base{
		Source: Presets,
		Bridge: map[string]BridgeValue{"healingModel": {}, "consumables": {}},
	}
	want := []string{
		`base.bridge.healingModel is overridden by fight profile "raid"`,
		`base.bridge.consumables is overridden by buff profile "standard-raid"`,
	}
	if got := scenarioWarnings(cfg, base); !slices.Equal(got, want) {
		t.Errorf("got warnings %q, want %q", got, want)
	}
	cfg.Role = DPS
	if got := scenarioWarnings(cfg, base); !slices.Equal(got, want[1:]) {
		t.Errorf("got warnings %q, want %q", got, want[1:])
	}
	if got := scenarioWarnings(cfg, Base{Source: SIML}); len(got) != 0 {
		t.Errorf("got warnings without bridge settings or a rotation fallback: %q", got)
	}
}

func TestWorldBuffsRejected(t *testing.T) {
	knownIDs := knownConsumableIDs(adapter.LoadItemDatabase())
	for _, input := range []struct {
		name, key, invalid, wantError string
	}{
		{"profile field", "world_buffs", `{"rallyingCryOfTheDragonslayer":true}`, "unknown field"},
		{"raid buff", "raid_buffs", `{"rallyingCryOfTheDragonslayer":true}`, "unknown field"},
		{"player buff", "player_buffs", `{"songflowerSerenade":true}`, "unknown field"},
		{"consumables", "consumables", `{"default":{"spiritOfZandalar":true}}`, "unknown field"},
		{"world buff spell id", "consumables", `{"default":{"extraIds":[15366]}}`, "unknown consumable ID 15366"},
	} {
		t.Run(input.name, func(t *testing.T) {
			data, err := os.ReadFile("buff_profiles.json")
			if err != nil {
				t.Fatal(err)
			}
			var profiles map[string]map[string]json.RawMessage
			if err := json.Unmarshal(data, &profiles); err != nil {
				t.Fatal(err)
			}
			profile := profiles["standard-raid"]
			profile[input.key] = json.RawMessage(input.invalid)
			modified, err := json.Marshal(profile)
			if err != nil {
				t.Fatal(err)
			}
			var cfg buffConfig
			err = decodeJSON(modified, &cfg)
			if err == nil {
				_, err = loadBuffs(cfg, knownIDs)
			}
			if err == nil || !strings.Contains(err.Error(), input.wantError) {
				t.Fatalf("expected rejection of world buff, got %v", err)
			}
		})
	}
}

func TestItemOverrides(t *testing.T) {
	valid := ItemOverride{ItemID: 42, Action: "include", Reason: "Available from a quest", Date: "2026-12-06"}
	if err := validateOverrides([]ItemOverride{valid}); err != nil {
		t.Fatal(err)
	}
	for _, overrides := range [][]ItemOverride{
		{{ItemID: 42, Action: "exclude", Date: "2026-12-06"}},
		{{ItemID: 42, Action: "exclude", Reason: "Raid closed", Date: "2026-02-30"}},
		{valid, valid},
	} {
		if err := validateOverrides(overrides); err == nil {
			t.Errorf("accepted invalid overrides %+v", overrides)
		}
	}
}

func checkRaidDPSBuilds(t *testing.T, catalog *Catalog, upstream adapter.Presets) {
	const (
		rogue        = "ui/specs/rogue/dps/"
		directAPL    = rogue + "apls/default.apl.json"
		wrackBuild   = "ui/specs/warlock/dps/builds/aff_wrack.build.json"
		wrack        = 1316697
		deathMark    = 1325758
		sliceAndDice = 6774
		mutilate     = 1241584
	)
	builds := map[string]TalentBuild{}
	var rogueStart *adapter.EquipmentSpec
	var scenarios int
	for _, s := range catalog.Scenarios {
		if s.Spec == "rogue" {
			rogueStart = s.Builds[0].PresetGear
		}
		if s.Role == DPS {
			scenarios++
			for _, b := range s.Builds {
				builds[s.Spec+"/"+b.ID] = b
			}
		}
	}
	if scenarios != 11 || len(builds) != 30 {
		t.Errorf("got %d DPS scenarios and %d builds, want 11 and 30", scenarios, len(builds))
	}
	for build, want := range map[string]AggroRule{"hunter/survival-weave": "melee_110", "hunter/marksman": "ranged_130", "hunter/beast-mastery": "ranged_130"} {
		if got := builds[build].TPSRule; got != want {
			t.Errorf("%s tps_rule = %q, want %q", build, got, want)
		}
	}
	t.Run("Human Arcane Wrath threat", func(t *testing.T) {
		settings := builds["mage/arcane"].Settings
		if settings.GetPlayer().GetRace().String() != "RaceHuman" {
			t.Fatal("expected the configured Human Arcane build")
		}
		result := adapter.RaidSim("mage/arcane-hotfix", adapter.SoloRaidRequest(settings, 1))
		if err := result.GetError(); err != nil {
			t.Fatal(err)
		}
		for _, action := range result.RaidMetrics.Parties[0].Players[0].Actions {
			if action.Id.GetSpellId() == 1326082 {
				target := action.Targets[0]
				if target.Casts == 0 || target.Damage <= 0 || math.Abs(target.Threat/target.Damage-0.70) > 1e-8 {
					t.Fatalf("Arcane Wrath with two points in Arcane Subtlety: casts %d, damage %g, threat %g", target.Casts, target.Damage, target.Threat)
				}
				return
			}
		}
		t.Fatal("configured Arcane rotation did not cast Arcane Wrath")
	})
	for _, tc := range []struct {
		id, talents, rotation, gear string
		mainHand, offHand           int32
		spells                      []int32
	}{
		{
			id: "mage/arcane-fire", talents: "050205203100311531-525000012001-003",
			rotation: "ui/specs/mage/dps/apls/arcaneFireFill.apl.json", gear: "ui/specs/mage/dps/gear_sets/raidArcane.gear.json",
			spells: []int32{1239700, 10207}, // Arcane Blast and Scorch
		},
		{
			id: "warlock/affliction-wrack", talents: "25500020135201351-0050203001-05",
			rotation: wrackBuild, gear: wrackBuild, spells: []int32{wrack},
		},
		{
			id: "rogue/combat-sinister", talents: "00530320201-3200132202012321551",
			rotation: directAPL, gear: rogue + "gear_sets/sinister/sinister_ar.gear.json", mainHand: 17068, offHand: 278218, spells: []int32{11294, sliceAndDice},
		},
		{
			id: "rogue/combat-venom", talents: "00530320241001-320013220201232115",
			rotation: directAPL, gear: rogue + "gear_sets/sinister/sinister_ar.gear.json", mainHand: 17068, offHand: 278218, spells: []int32{11294, sliceAndDice},
		},
		{
			id: "rogue/subtlety-death-mark", mainHand: 17068, offHand: 18202, talents: "005303012-320001-025210231321101151",
			rotation: directAPL, gear: rogue + "gear_sets/hemo/hemo.gear.json", spells: []int32{deathMark, sliceAndDice},
		},
		{
			id: "rogue/assassination-mutilate", mainHand: 278461, offHand: 12590, talents: "00530311231251031-32030302020103-001",
			rotation: directAPL, gear: rogue + "gear_sets/muti/muti.gear.json", spells: []int32{mutilate},
		},
	} {
		t.Run(tc.id, func(t *testing.T) {
			b, ok := builds[tc.id]
			if !ok {
				t.Fatal("missing build")
			}
			if b.Talents.String != tc.talents || b.Rotation.UpstreamFile != tc.rotation {
				t.Fatalf("got talents %s and rotation %s", b.Talents.String, b.Rotation.UpstreamFile)
			}
			preset, _, err := upstream.Read(tc.gear)
			if err != nil {
				t.Fatal(err)
			}
			if b.PresetPath != tc.gear || !pb.Equal(b.PresetGear, preset.GetPlayer().GetEquipment()) {
				t.Fatalf("preset gear differs from %s", tc.gear)
			}
			settings := pb.CloneOf(b.Settings)
			if tc.mainHand != 0 {
				player := settings.Player
				if player.Race.String() != "RaceHuman" || player.GetRogue().GetOptions().GetClassOptions() == nil {
					t.Fatalf("unexpected Rogue race or options: %v, %v", player.Race, player.GetRogue())
				}
				consumes := player.GetConsumables()
				if consumes.GetMhWeaponImbueId() != 8928 || consumes.GetOhWeaponImbueId() != 8985 {
					t.Fatalf("unexpected raid profile poisons: %v", consumes)
				}
				mh, oh := b.PresetGear.Items[adapter.MainHand].Id, b.PresetGear.Items[adapter.OffHand].Id
				if mh != tc.mainHand || oh != tc.offHand {
					t.Fatalf("preset weapons = %d/%d, want %d/%d", mh, oh, tc.mainHand, tc.offHand)
				}
			}
			if tc.id == "rogue/assassination-mutilate" {
				settings.Player.Equipment = pb.CloneOf(rogueStart)
				if casts := spellCasts(t, tc.id, settings)[mutilate]; casts != 0 {
					t.Fatalf("Mutilate cast %d times with the common starting weapons", casts)
				}
				// Keep every other slot fixed, as in the dagger-pair comparison.
				for _, hand := range []adapter.ItemSlot{adapter.MainHand, adapter.OffHand} {
					settings.Player.Equipment.Items[hand] = b.PresetGear.Items[hand]
				}
			} else {
				settings.Player.Equipment = b.PresetGear
			}
			casts := spellCasts(t, tc.id, settings)
			for _, spell := range tc.spells {
				if casts[spell] == 0 {
					t.Errorf("loaded APL did not cast spell %d", spell)
				}
			}
		})
	}
}

func spellCasts(t *testing.T, id string, settings *adapter.Settings) map[int32]int32 {
	t.Helper()
	result := adapter.RaidSim(id, adapter.SoloRaidRequest(settings, 1))
	if err := result.GetError(); err != nil {
		t.Fatal(err)
	}
	casts := map[int32]int32{}
	for _, action := range result.RaidMetrics.Parties[0].Players[0].Actions {
		for _, target := range action.Targets {
			casts[action.Id.GetSpellId()] += target.Casts
		}
	}
	return casts
}

func checkPublishedBuild(t *testing.T, up adapter.Presets, b TalentBuild) {
	t.Helper()
	player := b.Settings.Player
	trees, err := up.TalentTrees(player.Class.String())
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Talents.Trees) != len(trees) || b.Talents.String != player.TalentsString {
		t.Fatal("missing talent allocation")
	}
	// Rebuild the talent string in upstream order using only the published picks.
	ranks := make(map[int32]TalentPick)
	for _, pick := range b.Talents.Picks {
		ranks[pick.SpellID] = pick
	}
	var parts []string
	for i, tree := range trees {
		var part strings.Builder
		points := 0
		for _, talent := range tree.Talents {
			pick, ok := ranks[talent.SpellID]
			if ok {
				if pick.Rank <= 0 || pick.Rank > talent.MaxPoints || pick.MaxRank != talent.MaxPoints || pick.Tree != tree.Name || pick.Name != talent.Name {
					t.Fatalf("wrong talent metadata: %+v", pick)
				}
				delete(ranks, talent.SpellID)
			}
			part.WriteByte(byte('0' + pick.Rank))
			points += pick.Rank
		}
		if b.Talents.Trees[i] != (TalentTree{tree.Name, points}) {
			t.Fatalf("wrong points for %s", tree.Name)
		}
		parts = append(parts, strings.TrimRight(part.String(), "0"))
	}
	want := strings.Split(player.TalentsString, "-")
	for i := range want {
		want[i] = strings.TrimRight(want[i], "0")
	}
	if len(ranks) != 0 || strings.TrimRight(strings.Join(parts, "-"), "-") != strings.TrimRight(strings.Join(want, "-"), "-") {
		t.Fatalf("picks do not match %s", player.TalentsString)
	}
	rotation, _, err := up.Read(b.Rotation.UpstreamFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := adapter.SetAPL(rotation, rotation); err != nil {
		t.Fatal(err)
	}
	if player.GetRogue() != nil {
		if err := adapter.SetAPLBoolean(rotation, "Use Slice and Dice", true); err != nil {
			t.Fatal(err)
		}
	}
	if !pb.Equal(rotation.Player.Rotation, player.Rotation) {
		t.Fatalf("rotation differs from %s with its preset options", b.Rotation.UpstreamFile)
	}
}
