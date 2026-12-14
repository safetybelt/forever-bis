package adapter

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"strings"

	"github.com/wowsims/forever/sim/core"
	pb "google.golang.org/protobuf/proto"
)

// SimLink exports the player after the same equipment and consumable adjustments
// as a final measurement. Deterministic encoding keeps cached reruns byte-identical.
func SimLink(directory string, settings *Settings) (string, error) {
	req := loadoutRequest(settings, settings.Player.Equipment, 0)
	party := req.Raid.Parties[0]
	payload := &Settings{
		ApiVersion: core.GetCurrentProtoVersion(),
		Player:     party.Players[0], PartyBuffs: party.Buffs,
		RaidBuffs: req.Raid.Buffs, Debuffs: req.Raid.Debuffs,
		Tanks: req.Raid.Tanks, Encounter: req.Encounter,
	}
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
