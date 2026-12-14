package adapter

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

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
	for _, name := range []string{mainFile, leftoverFile} {
		data, err := fs.ReadFile(pin.FS, name)
		if err != nil {
			t.Fatal(err)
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
