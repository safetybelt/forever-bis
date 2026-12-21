package adapter

import (
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"

	"github.com/wowsims/forever/sim/core/proto"
	"github.com/wowsims/forever/sim/siml"
	"google.golang.org/protobuf/encoding/protojson"
	pb "google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

type (
	Settings     = proto.IndividualSimSettings
	Encounter    = proto.Encounter
	Target       = proto.Target
	HealingModel = proto.HealingModel
	RaidBuffs    = proto.RaidBuffs
	PartyBuffs   = proto.PartyBuffs
	PlayerBuffs  = proto.IndividualBuffs
	Debuffs      = proto.Debuffs
	Consumables  = proto.ConsumesSpec
	Race         = proto.Race
)

// Presets reads data files from one pinned upstream checkout.
type Presets struct {
	fs.FS
	Commit   string
	prepared fs.FS
	names    func() (*siml.Names, error)
}

func PinnedPresets() (Presets, error) {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path == "github.com/wowsims/forever" && dep.Replace != nil && filepath.IsAbs(dep.Replace.Path) {
				commit, err := checkoutCommit(dep.Replace.Path, dep.Version)
				if err != nil {
					return Presets{}, err
				}
				return OpenPreparedPresets(os.DirFS(filepath.Dir(dep.Replace.Path)), commit)
			}
		}
	}
	return Presets{}, fmt.Errorf("pinned Forever checkout unavailable: run make setup and build with .build/go.work")
}

// OpenPreparedPresets opens the commit-named checkout installed atomically by
// make prepare. The same cache can hold presets from earlier simulator builds.
func OpenPreparedPresets(cache fs.FS, commit string) (Presets, error) {
	if _, err := hex.DecodeString(commit); len(commit) != 40 || err != nil || strings.ToLower(commit) != commit {
		return Presets{}, fmt.Errorf("invalid upstream commit %q", commit)
	}
	info, err := fs.Stat(cache, commit)
	if err != nil {
		return Presets{}, fmt.Errorf("open prepared upstream checkout %s: %w", commit, err)
	}
	if !info.IsDir() {
		return Presets{}, fmt.Errorf("upstream checkout %s is not a directory", commit)
	}
	files, err := fs.Sub(cache, commit)
	if err != nil {
		return Presets{}, err
	}
	// SIML's default names are embedded in the linked simulator. Use the
	// table from the same checkout as the rotation and its transitive imports.
	names := sync.OnceValues(func() (*siml.Names, error) {
		table, err := fs.ReadFile(files, "sim/siml/names.json")
		if err != nil {
			return nil, err
		}
		return siml.ParseNames(table)
	})
	return Presets{FS: files, Commit: commit, prepared: cache, names: names}, nil
}

// AtCommit selects the run's preset data independently of the linked simulator.
func (p Presets) AtCommit(commit string) (Presets, error) {
	if commit != "" && commit == p.Commit {
		return p, nil
	}
	if p.prepared == nil {
		return Presets{}, fmt.Errorf("missing prepared upstream checkout %q", commit)
	}
	return OpenPreparedPresets(p.prepared, commit)
}

func checkoutCommit(path, version string) (string, error) {
	// make setup names the checkout directory after the full pinned commit.
	commit := filepath.Base(path)
	if _, err := hex.DecodeString(commit); err != nil || len(commit) != 40 {
		return "", fmt.Errorf("upstream checkout %q does not identify the full commit for %s: run make setup", path, version)
	}
	if !strings.HasSuffix(version, "-"+commit[:12]) {
		tag, err := os.ReadFile(filepath.Join(path, ".forever-bis-tag"))
		if err != nil || strings.TrimSpace(string(tag)) != version {
			return "", fmt.Errorf("upstream checkout %q does not match %s: run make setup", path, version)
		}
	}
	return commit, nil
}

// Read returns settings from a complete setup or a gear or APL fragment. Files
// includes the requested path and every transitive SIML use, in read order.
func (p Presets) Read(name string) (settings *Settings, files []string, err error) {
	open := func(file string) ([]byte, error) {
		if !strings.HasPrefix(file, "ui/specs/") || !fs.ValidPath(file) {
			return nil, fmt.Errorf("invalid upstream preset path %q", file)
		}
		data, err := fs.ReadFile(p.FS, file)
		if err == nil {
			files = append(files, file)
		}
		return data, err
	}
	data, err := open(name)
	if err != nil {
		return nil, nil, err
	}
	if strings.HasSuffix(name, ".siml") {
		loadNames := p.names
		if loadNames == nil {
			loadNames = siml.DefaultNames
		}
		names, err := loadNames()
		if err != nil {
			return nil, nil, fmt.Errorf("load SIML names at %s: %w", p.Commit, err)
		}
		file, err := siml.Parse(name, data, names, open)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", name, err)
		}
		return file.Settings, files, nil
	}
	var message pb.Message
	switch {
	case strings.HasSuffix(name, ".gear.json"):
		message = &proto.EquipmentSpec{}
	case strings.HasSuffix(name, ".apl.json"):
		message = &proto.APLRotation{}
	case strings.HasSuffix(name, ".build.json"):
		message = &Settings{}
	default:
		return nil, nil, fmt.Errorf("unsupported upstream preset %q", name)
	}
	if err := protojson.Unmarshal(data, message); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", name, err)
	}
	return siml.SettingsOf(message), files, nil
}

func ParseRace(name string) (Race, bool) {
	value, ok := proto.Race_value[name]
	return Race(value), ok && value != 0
}

// EncounterPreset reads the shared target and tank healing model from the shipped database.
func EncounterPreset(db *ItemDatabase, path string) (*Target, *HealingModel, error) {
	for _, preset := range db.GetEncounters() {
		if preset.Path == path && len(preset.Targets) == 1 && preset.Targets[0].GetTarget() != nil && preset.HealingModel != nil {
			return pb.CloneOf(preset.Targets[0].Target), pb.CloneOf(preset.HealingModel), nil
		}
	}
	return nil, nil, fmt.Errorf("missing boss or healing model in encounter preset %q", path)
}

func HasSoloTank(settings *Settings) bool {
	tanks := settings.GetTanks()
	return len(tanks) == 1 && tanks[0].GetType() == proto.UnitReference_Player && tanks[0].GetIndex() == 0
}

// CheckConsumables rejects IDs outside the simulator's consumable catalog.
func CheckConsumables(consumes *Consumables, knownIDs map[int32]bool) error {
	var invalid error
	check := func(field protoreflect.FieldDescriptor, id protoreflect.Value) bool {
		if !knownIDs[int32(id.Int())] {
			invalid = fmt.Errorf("%s: unknown consumable ID %d", field.JSONName(), id.Int())
		}
		return invalid == nil
	}
	consumes.ProtoReflect().Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		if !field.IsList() {
			return check(field, value)
		}
		list := value.List()
		for i := range list.Len() {
			if !check(field, list.Get(i)) {
				return false
			}
		}
		return true
	})
	return invalid
}

// SoloRaidRequest turns resolved scenario settings into the normal raid sim input.
func SoloRaidRequest(settings *Settings, iterations int32) *RaidSimRequest {
	return &RaidSimRequest{
		Raid: &proto.Raid{
			Parties: []*proto.Party{{Players: []*proto.Player{settings.Player}, Buffs: settings.PartyBuffs}},
			Buffs:   settings.RaidBuffs, Debuffs: settings.Debuffs, Tanks: settings.Tanks,
		},
		Encounter: settings.Encounter, SimOptions: &proto.SimOptions{Iterations: iterations},
	}
}

func CheckPlayer(settings *Settings, spec, class string) error {
	player := settings.GetPlayer()
	if player == nil || player.GetRace() == proto.Race_RaceUnknown || player.GetClass().String() != class ||
		len(player.GetEquipment().GetItems()) == 0 || player.GetTalentsString() == "" {
		return fmt.Errorf("incomplete %s player: expected %s, race, gear and talents", spec, class)
	}
	return checkSpec(player, spec)
}

func checkSpec(player *proto.Player, spec string) error {
	message := player.ProtoReflect()
	field := message.WhichOneof(message.Descriptor().Oneofs().ByName("spec"))
	if field == nil || string(field.Name()) != spec {
		return fmt.Errorf("expected player spec %s, found %v", spec, field)
	}
	return nil
}

// ApplyBuild copies the talent allocation and spec options of an alternate
// upstream build. That file may omit common settings such as the default race.
func ApplyBuild(dest, build *Settings, spec string) error {
	player := build.GetPlayer()
	if player.GetTalentsString() == "" {
		return fmt.Errorf("expected talents for %s", spec)
	}
	if err := checkSpec(player, spec); err != nil {
		return err
	}
	variant := pb.CloneOf(player)
	dest.Player.TalentsString = variant.TalentsString
	dest.Player.Spec = variant.Spec
	return nil
}

// SetAPL selects the authored action list. Some legacy APL JSON files omit type.
func SetAPL(dest, source *Settings) error {
	rotation := source.GetPlayer().GetRotation()
	if rotation.GetType() == proto.APLRotation_TypeSimple || len(rotation.GetPriorityList()) == 0 {
		return fmt.Errorf("rotation has no APL priority list")
	}
	dest.Player.Rotation = pb.CloneOf(rotation)
	dest.Player.Rotation.Type = proto.APLRotation_TypeAPL
	dest.Player.Rotation.Simple = nil
	return nil
}

// SetAPLBoolean applies a preset's rotation option to its authored APL.
func SetAPLBoolean(settings *Settings, name string, enabled bool) error {
	for _, variable := range settings.GetPlayer().GetRotation().GetValueVariables() {
		if variable.Name != name {
			continue
		}
		value := variable.GetValue().GetConst()
		if value == nil || (value.Val != "true" && value.Val != "false") {
			return fmt.Errorf("APL variable %q is not a boolean constant", name)
		}
		value.Val = strconv.FormatBool(enabled)
		return nil
	}
	return fmt.Errorf("missing APL boolean variable %q", name)
}
