package adapter

import (
	"bytes"
	"compress/zlib"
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

// ReadSimLink restores the final player and encounter exported with a measured set.
func ReadSimLink(directory, link string) (*Settings, error) {
	encoded, ok := strings.CutPrefix(link, "https://wowsims.com/forever/"+strings.TrimPrefix(directory, "ui/specs/")+"/#")
	if !ok {
		return nil, fmt.Errorf("unexpected sim link for %s", directory)
	}
	r, err := zlib.NewReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(encoded)))
	if err != nil {
		return nil, err
	}
	const limit = 16 << 20
	data, readErr := io.ReadAll(io.LimitReader(r, limit+1))
	if err := errors.Join(readErr, r.Close()); err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, fmt.Errorf("sim link exceeds %d bytes", limit)
	}
	var settings Settings
	if err := pb.Unmarshal(data, &settings); err != nil {
		return nil, err
	}
	return &settings, nil
}
