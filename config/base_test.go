package config

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/safetybelt/forever-bis/adapter"
)

func TestScenarioBase(t *testing.T) {
	def := spec("hunter", "hunter/dps", "Hunter", DPS)
	const gear = `{"items":[{"id":16425}]}`
	const apl = `{"priorityList":[{"action":{"castSpell":{"spellId":{"spellId":14288}}}}]}`
	const build = `{"player":{"class":"ClassHunter","race":"RaceOrc","hunter":{},"talentsString":"5","equipment":` + gear + `,"rotation":` + apl + `}}`
	const defaults = `siml 1
spec hunter
talents "5"
use "gear_sets/default.gear.siml"
use "apls/default.apl.siml"

settings:
  race orc
`
	const citation = "ui/specs/hunter/dps/presets.ts"
	for _, test := range []struct {
		name        string
		base        BaseSource
		mutation    string
		wantError   string
		wantWarning string
	}{
		{name: "presets", base: Presets},
		{name: "named build wins over presets", base: Build, mutation: "build"},
		{name: "fallback supplies missing base APL", base: Build, mutation: "build without APL"},
		{name: "SIML build wins over presets", base: Build, mutation: "siml build"},
		{name: "defaults win and ignore the bridge", base: SIML, mutation: "defaults", wantWarning: `rotation "apls/default.apl.siml" is a fallback and the siml base already supplies an APL`},
		{name: "missing named build", mutation: "missing build", wantError: "miss.build.json"},
		{name: "missing gear", mutation: "missing gear", wantError: "default.gear.json"},
		{name: "uncited bridge value", mutation: "uncited", wantError: "bridge.race requires"},
		{name: "missing SIML dependency", mutation: "missing dependency", wantError: "default.apl.siml"},
		{name: "corrupt defaults do not fall back", mutation: "corrupt defaults", wantError: "defaults.siml"},
	} {
		t.Run(test.name, func(t *testing.T) {
			files := fstest.MapFS{
				def.directory + "/gear_sets/default.gear.json": {Data: []byte(gear)},
				def.directory + "/apls/default.apl.json":       {Data: []byte(apl)},
				def.directory + "/builds/demo.build.json":      {Data: []byte(build)},
				citation: {},
			}
			cfg := scenarioConfig{Base: baseConfig{Gear: "gear_sets/default.gear.json", APL: "apls/default.apl.json"}}
			bridge := make(map[string]BridgeValue)
			for key, value := range map[string]string{
				"race": `"RaceOrc"`, "talentsString": `"5"`, "profession1": `"Engineering"`, "profession2": `"Enchanting"`,
				"specOptions": "{}", "distanceFromTarget": "25", "reactionTimeMs": "150", "reactionTimeMaxMs": "350",
			} {
				bridge[key] = BridgeValue{Value: json.RawMessage(value), Path: citation, Commit: strings.Repeat("a", 40)}
			}
			if test.mutation == "uncited" {
				bridge["race"] = BridgeValue{Value: json.RawMessage(`"RaceOrc"`)}
			}
			var err error
			cfg.Base.Bridge, err = json.Marshal(bridge)
			if err != nil {
				t.Fatal(err)
			}
			switch test.mutation {
			case "build":
				cfg.Base.Build = "builds/demo.build.json"
			case "build without APL":
				cfg.Base.Build = "builds/demo.build.json"
				cfg.Rotation = "apls/default.apl.json"
				files[def.directory+"/"+cfg.Base.Build].Data = []byte(strings.Replace(build, `,"rotation":`+apl, "", 1))
			case "siml build":
				cfg.Base.Build = "builds/demo.siml"
				files[def.directory+"/builds/demo.siml"] = &fstest.MapFile{Data: []byte(strings.ReplaceAll(defaults, `use "`, `use "../`))}
				files[def.directory+"/gear_sets/default.gear.siml"] = &fstest.MapFile{Data: []byte("siml 1\n\nhead lieutenant_commanders_chain_helmet\n")}
				files[def.directory+"/apls/default.apl.siml"] = &fstest.MapFile{Data: []byte("siml 1\nspec hunter\n\npriority:\n  cast multi_shot\n")}
			case "missing build":
				cfg.Base.Build = "builds/miss.build.json"
			case "missing gear":
				delete(files, def.directory+"/gear_sets/default.gear.json")
			case "defaults", "missing dependency":
				cfg.Base.Build = "builds/demo.build.json"
				cfg.Base.Bridge = json.RawMessage(`{"unknown":"ignored"}`)
				files[def.directory+"/defaults.siml"] = &fstest.MapFile{Data: []byte(defaults)}
				files[def.directory+"/gear_sets/default.gear.siml"] = &fstest.MapFile{Data: []byte("siml 1\n\nhead lieutenant_commanders_chain_helmet\n")}
				if test.mutation == "defaults" {
					cfg.Rotation = "apls/default.apl.siml"
					files[def.directory+"/apls/default.apl.siml"] = &fstest.MapFile{Data: []byte("siml 1\nspec hunter\n\npriority:\n  cast multi_shot\n")}
				}
			case "corrupt defaults":
				files[def.directory+"/defaults.siml"] = &fstest.MapFile{Data: []byte("siml 1\nthis won't parse\n")}
			}
			settings, base, err := resolveBase(adapter.Presets{FS: files}, def, cfg)
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("got error %v, want %q", err, test.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if base.Source != test.base || settings.GetPlayer().GetRotation().GetType().String() != "TypeAPL" {
				t.Fatalf("unexpected base %v or rotation %v", base, settings.GetPlayer().GetRotation())
			}
			var wantWarnings []string
			if test.wantWarning != "" {
				wantWarnings = []string{test.wantWarning}
			}
			if got := scenarioWarnings(cfg, base); !slices.Equal(got, wantWarnings) {
				t.Errorf("got warnings %q, want %q", got, wantWarnings)
			}
			switch test.base {
			case SIML:
				want := []string{def.directory + "/defaults.siml", def.directory + "/gear_sets/default.gear.siml", def.directory + "/apls/default.apl.siml"}
				if !slices.Equal(base.UpstreamFiles, want) || len(base.Bridge) != 0 {
					t.Fatalf("incorrect SIML provenance: %+v", base)
				}
			case Build:
				if !slices.Contains(base.UpstreamFiles, def.directory+"/"+cfg.Base.Build) || len(base.Bridge) != 0 {
					t.Fatalf("incorrect build provenance: %+v", base)
				}
			case Presets:
				if len(base.UpstreamFiles) != 2 || base.Bridge["race"].Path != citation {
					t.Fatalf("incorrect preset provenance: %+v", base)
				}
			}
		})
	}
}
