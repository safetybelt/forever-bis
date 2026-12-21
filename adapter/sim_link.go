package adapter

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/wowsims/forever/sim/core"
	pb "google.golang.org/protobuf/proto"
)

// SimLink exports the player after the same equipment and consumable adjustments
// as a final measurement. Deterministic encoding keeps cached reruns byte-identical.
func SimLink(directory string, settings *Settings) (string, error) {
	payload := simLinkSettings(settings)
	data, err := (pb.MarshalOptions{Deterministic: true}).Marshal(payload)
	if err != nil {
		return "", err
	}
	var compressed bytes.Buffer
	w := zlib.NewWriter(&compressed)
	if _, err := w.Write(data); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	return "https://wowsims.com/forever/" + strings.TrimPrefix(directory, "ui/specs/") + "/#" + base64.StdEncoding.EncodeToString(compressed.Bytes()), nil
}

func simLinkSettings(settings *Settings) *Settings {
	req := loadoutRequest(settings, settings.Player.Equipment, 0)
	party := req.Raid.Parties[0]
	return &Settings{
		ApiVersion: core.GetCurrentProtoVersion(),
		Player:     party.Players[0], PartyBuffs: party.Buffs,
		RaidBuffs: req.Raid.Buffs, Debuffs: req.Raid.Debuffs,
		Tanks: req.Raid.Tanks, Encounter: req.Encounter,
	}
}

// ReadSimLink restores the final player and encounter exported with a measured set.
func ReadSimLink(directory, link string) (*Settings, error) {
	encoded, ok := strings.CutPrefix(link, "https://wowsims.com/forever/"+strings.TrimPrefix(directory, "ui/specs/")+"/#")
	if !ok {
		return nil, fmt.Errorf("link targets a different spec")
	}
	reader, err := zlib.NewReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(encoded)))
	if err != nil {
		return nil, err
	}
	const maxPayload = 16 << 20
	data, readErr := io.ReadAll(io.LimitReader(reader, maxPayload+1))
	closeErr := reader.Close()
	if err := errors.Join(readErr, closeErr); err != nil {
		return nil, err
	}
	if len(data) > maxPayload {
		return nil, fmt.Errorf("sim link exceeds %d bytes", maxPayload)
	}
	var got Settings
	if err := pb.Unmarshal(data, &got); err != nil {
		return nil, err
	}
	return &got, nil
}

// VerifiedSimLinkID compares the decoded export with the expected final setup
// and identifies equivalent setups independently of link compression.
func VerifiedSimLinkID(directory string, settings *Settings, link string) ([32]byte, error) {
	got, err := ReadSimLink(directory, link)
	if err != nil {
		return [32]byte{}, err
	}
	want := simLinkSettings(settings)
	want.Player.Equipment = pb.CloneOf(want.Player.Equipment)
	// Compact exports omit trailing empty slots. They equip the same gear.
	for _, gear := range []*EquipmentSpec{got.GetPlayer().GetEquipment(), want.GetPlayer().GetEquipment()} {
		if gear == nil {
			continue
		}
		for len(gear.Items) > 0 && pb.Size(gear.Items[len(gear.Items)-1]) == 0 {
			gear.Items = gear.Items[:len(gear.Items)-1]
		}
	}
	if !pb.Equal(got, want) {
		return [32]byte{}, fmt.Errorf("linked setup differs from the published row")
	}
	canonical, err := (pb.MarshalOptions{Deterministic: true}).Marshal(want)
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(canonical), nil
}
