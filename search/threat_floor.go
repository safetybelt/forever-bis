package search

import (
	"fmt"
	"slices"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	pb "google.golang.org/protobuf/proto"
)

// DPSLeaderSettings checks the exported player against the selected result
// before its recorded TPS or its settings can supply the floor.
func DPSLeaderSettings(directory string, b config.TalentBuild, race adapter.Race, set Set) (*adapter.Settings, error) {
	g, err := loadoutFromSet(set)
	if err != nil {
		return nil, err
	}
	if g == (loadout{}) || len(set.Professions) > 2 {
		return nil, fmt.Errorf("invalid DPS leader loadout")
	}
	var pair professions
	for i, name := range set.Professions {
		prof, ok := adapter.ParseProfession(name)
		if !ok || prof == 0 || slices.Contains(pair[:i], prof) {
			return nil, fmt.Errorf("invalid DPS leader profession %q", name)
		}
		pair[i] = prof
	}
	settings, err := adapter.ReadSimLink(directory, set.WowsimsLink)
	if err != nil {
		return nil, err
	}
	player := settings.GetPlayer()
	if player == nil || player.Race != race || player.Profession1 != pair[0] || player.Profession2 != pair[1] ||
		len(player.GetEquipment().GetItems()) > len(g) || fromProto(player.Equipment) != g ||
		player.TalentsString != b.Settings.Player.TalentsString || !pb.Equal(player.Rotation, b.Settings.Player.Rotation) || !pb.Equal(settings.Encounter, b.Settings.Encounter) {
		return nil, fmt.Errorf("linked DPS setup differs from %s/%s or its loadout", b.ID, race)
	}
	return settings, nil
}
