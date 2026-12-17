package search

import (
	"compress/zlib"
	"encoding/base64"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/config"
	pb "google.golang.org/protobuf/proto"
)

// Verify the serialized links at the point the direct and composed fixture runs publish.
func checkPublishedLinks(t *testing.T, result *Result, scenario config.Scenario) {
	t.Helper()
	check := func(set Set, build, race string) {
		t.Helper()
		prefix := "https://wowsims.com/forever/" + strings.TrimPrefix(scenario.UpstreamDirectory, "ui/specs/") + "/#"
		hash, ok := strings.CutPrefix(set.WowsimsLink, prefix)
		if !ok {
			t.Fatalf("wrong simulator for %s/%s", scenario.Spec, build)
		}
		got := decodeSimLink(t, hash)
		idx := slices.IndexFunc(scenario.Builds, func(b config.TalentBuild) bool { return b.ID == build })
		want := scenario.Builds[idx].Settings
		gear, err := loadoutFromSet(set)
		if err != nil {
			t.Fatal(err)
		}
		player := got.GetPlayer()
		if player.GetRace().String() != race || !pb.Equal(gear.equipment(), player.GetEquipment()) || player.GetTalentsString() != want.Player.TalentsString || !pb.Equal(player.GetRotation(), want.Player.Rotation) || !pb.Equal(got.Encounter, want.Encounter) {
			t.Fatalf("%s/%s/%s: decoded link differs from published setup", scenario.Spec, build, race)
		}
	}
	check(result.Best, result.Build, result.Race)
	for _, tie := range result.Ties {
		check(tie, result.Build, result.Race)
	}
	for _, row := range result.Without {
		check(row.Best, result.Build, result.Race)
	}
	for _, row := range result.Builds {
		check(row.Best, row.ID, result.Race)
		for _, w := range row.Without {
			check(w.Best, row.ID, result.Race)
		}
	}
	for _, row := range result.Races {
		check(row.Gear, result.Build, row.Race)
	}
	if r := result.OtherRace; r != nil {
		check(r.Best, r.Build, r.Race)
		for _, tie := range r.Ties {
			check(tie, r.Build, r.Race)
		}
		for _, w := range r.Without {
			check(w.Best, r.Build, r.Race)
		}
	}
}

func decodeSimLink(t *testing.T, hash string) *adapter.Settings {
	t.Helper()
	reader, err := zlib.NewReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(hash)))
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	var got adapter.Settings
	if err := pb.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	return &got
}
