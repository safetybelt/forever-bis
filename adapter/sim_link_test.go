package adapter

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"io"
	"strings"
	"testing"

	"github.com/wowsims/forever/sim/core"
	"github.com/wowsims/forever/sim/core/proto"
	pb "google.golang.org/protobuf/proto"
)

func TestSimLinkEncodesFinalTankRequest(t *testing.T) {
	p := &proto.Player{Race: proto.Race_RaceOrc, Class: proto.Class_ClassWarrior,
		Profession1: proto.Profession_Engineering, Profession2: proto.Profession_Blacksmithing,
		TalentsString: "-5", Rotation: &proto.APLRotation{Type: proto.APLRotation_TypeAPL},
		Equipment:   &EquipmentSpec{Items: make([]*ItemSpec, Ranged+1)},
		Consumables: &Consumables{MhImbueId: core.DenseWeightstoneID, OhImbueId: core.DenseWeightstoneID},
		Spec:        &proto.Player_ProtectionWarrior{ProtectionWarrior: &proto.ProtectionWarrior{}},
	}
	p.Equipment.Items[MainHand] = &ItemSpec{Id: 10828, RandomSuffix: 13104, Enchant: 1900}
	settings := &Settings{Player: p, Encounter: &Encounter{Duration: 180},
		Tanks:     []*proto.UnitReference{{Type: proto.UnitReference_Player}},
		RaidBuffs: &RaidBuffs{ArcaneIntellect: true}, PartyBuffs: &PartyBuffs{BloodPact: true}, Debuffs: &Debuffs{SunderArmor: true}}
	checkRequestUnchanged(t, settings)
	link, err := SimLink("ui/specs/warrior/protection", settings)
	if err != nil {
		t.Fatal(err)
	}
	hash, ok := strings.CutPrefix(link, "https://wowsims.com/forever/warrior/protection/#")
	if !ok {
		t.Fatal("wrong simulator link")
	}
	compressed, err := base64.StdEncoding.DecodeString(hash)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	var got Settings
	if err := pb.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	want := pb.CloneOf(settings)
	want.ApiVersion = core.GetCurrentProtoVersion()
	want.Player.Consumables.MhImbueId = core.DenseSharpeningStoneID
	want.Player.Consumables.OhImbueId = 0
	if !pb.Equal(&got, want) {
		t.Fatalf("decoded settings differ from tank setup: %v", &got)
	}
}
