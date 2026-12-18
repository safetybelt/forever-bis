package adapter

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/wowsims/forever/sim/core/proto"
	pb "google.golang.org/protobuf/proto"
)

func TestPoolDatabaseRejectsInvalidSplit(t *testing.T) {
	pin, err := PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	const mainFile = "assets/database/db.bin"
	const leftoverFile = "assets/database/leftover_db.bin"
	files := fstest.MapFS{}
	for name, counts := range map[string][2]int{mainFile: {7894, 248}, leftoverFile: {3724, 20}} {
		data, err := fs.ReadFile(pin.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		db := &ItemDatabase{}
		if err := pb.Unmarshal(data, db); err != nil {
			t.Fatal(err)
		}
		if got := [2]int{len(db.Items), len(db.Enchants)}; got != counts {
			t.Fatalf("%s item and enchant counts = %v, want %v", name, got, counts)
		}
		files[name] = &fstest.MapFile{Data: data}
	}
	checkError := func(want string) {
		t.Helper()
		db, err := (Presets{FS: files}).PoolDatabase(nil)
		if db != nil || err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("got database=%t error=%v, want error containing %q", db != nil, err, want)
		}
	}
	for _, name := range []string{mainFile, leftoverFile} {
		saved := files[name]
		delete(files, name)
		checkError(name)
		files[name] = &fstest.MapFile{Data: []byte{0xff}}
		checkError("decode " + strings.TrimPrefix(name, "assets/database/"))
		files[name] = saved
	}
	for _, kind := range []string{"item", "enchant"} {
		db := &ItemDatabase{}
		if err := pb.Unmarshal(files[leftoverFile].Data, db); err != nil {
			t.Fatal(err)
		}
		// Preserve all IDs and record counts. Only the payload differs.
		if kind == "item" {
			db.Items[0].Name += " changed"
		} else {
			db.Enchants[0].Name += " changed"
		}
		data, err := pb.Marshal(db)
		if err != nil {
			t.Fatal(err)
		}
		saved := files[leftoverFile]
		files[leftoverFile] = &fstest.MapFile{Data: data}
		checkError(kind + " records differ")
		files[leftoverFile] = saved
	}
}

func TestItemAppearancePriority(t *testing.T) {
	main := &ItemDatabase{Items: []*GearItem{{Id: 1, Icon: "main"}, {Id: 2}, {Id: 3}, {Id: 4}}, ItemIcons: []*proto.IconData{{Id: 1, Icon: "table"}, {Id: 2, Icon: "table"}}}
	leftover := &ItemDatabase{Items: []*GearItem{{Id: 1, Icon: "leftover"}, {Id: 2, Icon: "leftover"}, {Id: 3, Icon: "leftover"}}, ItemIcons: []*proto.IconData{{Id: 4, Icon: "extra_icon"}}}
	art := itemAppearances(main, leftover)
	for id, icon := range map[int32]string{1: "main", 2: "table", 3: "leftover", 4: "extra_icon"} {
		if art[id].Icon != icon {
			t.Errorf("item %d: icon %q, want %q", id, art[id].Icon, icon)
		}
	}
	for q, name := range []string{"poor", "common", "uncommon", "rare", "epic", "legendary", "artifact", "heirloom"} {
		if got := Appearance(&GearItem{Quality: proto.ItemQuality(q)}).Quality; got != name {
			t.Errorf("quality %d: %q, want %q", q, got, name)
		}
	}
}

func TestPinnedItemAppearance(t *testing.T) {
	pin, err := PinnedPresets()
	if err != nil {
		t.Fatal(err)
	}
	db, err := pin.PoolDatabase(nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[int32]ItemAppearance{226829: {"epic", "inv_helmet_41"}, 252483: {"epic", ""}}
	for _, item := range db.Items {
		if expected, ok := want[item.GetId()]; ok {
			if got := Appearance(item); got != expected {
				t.Errorf("%s: got %+v, want %+v", item.GetName(), got, expected)
			}
			delete(want, item.GetId())
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing pinned items: %v", want)
	}
}
