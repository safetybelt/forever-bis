package adapter

import (
	"fmt"
	"io/fs"
	"slices"

	pb "google.golang.org/protobuf/proto"
)

// PoolDatabase returns main-database gear and enchants, plus explicitly
// included leftover items. Keep the simulator's full auxiliary tables for
// resolving sources and suffixes, including those of an overridden item.
func (p Presets) PoolDatabase(include map[int32]bool) (*ItemDatabase, error) {
	db, _, err := p.PoolDatabaseWithCooldowns(include)
	return db, err
}

// PoolDatabaseWithCooldowns returns cooldowns from main-database records only.
func (p Presets) PoolDatabaseWithCooldowns(include map[int32]bool) (*ItemDatabase, map[int32]int32, error) {
	mainDB, err := p.readDatabase("db.bin")
	if err != nil {
		return nil, nil, err
	}
	leftover, err := p.readDatabase("leftover_db.bin")
	if err != nil {
		return nil, nil, err
	}
	db := LoadItemDatabase()
	if !sameRecords(db.Items, mainDB.Items, leftover.Items, (*GearItem).GetId) {
		return nil, nil, fmt.Errorf("db.bin and leftover_db.bin item records differ from upstream database.Load()")
	}
	if !sameRecords(db.Enchants, mainDB.Enchants, leftover.Enchants, (*Enchant).GetEffectId) {
		return nil, nil, fmt.Errorf("db.bin and leftover_db.bin enchant records differ from upstream database.Load()")
	}
	db.Items = mainDB.Items
	for _, item := range leftover.Items {
		if include[item.GetId()] {
			db.Items = append(db.Items, item)
		}
	}
	art := itemAppearances(mainDB, leftover)
	for _, item := range db.Items {
		item.Icon = art[item.GetId()].Icon
	}
	db.Enchants = mainDB.Enchants
	cooldowns := map[int32]int32{}
	for _, item := range mainDB.Items {
		if seconds := TrinketCooldownSeconds(item); seconds > 0 {
			cooldowns[item.Id] = seconds
		}
	}
	return db, cooldowns, nil
}

// Compare complete records with multiplicity. Several distinct enchants can
// share an effect ID, including across the two files.
func sameRecords[T pb.Message](loaded, mainRows, leftover []T, id func(T) int32) bool {
	if len(loaded) != len(mainRows)+len(leftover) {
		return false
	}
	byID := make(map[int32][]T, len(loaded))
	for _, row := range loaded {
		key := id(row)
		byID[key] = append(byID[key], row)
	}
	for _, rows := range [][]T{mainRows, leftover} {
		for _, row := range rows {
			key := id(row)
			matches := byID[key]
			i := slices.IndexFunc(matches, func(other T) bool { return pb.Equal(row, other) })
			if i < 0 {
				return false
			}
			byID[key] = slices.Delete(matches, i, i+1)
		}
	}
	return true
}

// ProfileDatabase reads the encounter and consumable tables from this checkout.
// Include both databases, as the simulator does for profile inputs.
func (p Presets) ProfileDatabase() (*ItemDatabase, error) {
	profiles := new(ItemDatabase)
	for _, name := range []string{"db.bin", "leftover_db.bin"} {
		db, err := p.readDatabase(name)
		if err != nil {
			return nil, err
		}
		profiles.Encounters = append(profiles.Encounters, db.Encounters...)
		profiles.Consumables = append(profiles.Consumables, db.Consumables...)
	}
	return profiles, nil
}

func (p Presets) readDatabase(name string) (*ItemDatabase, error) {
	data, err := fs.ReadFile(p.FS, "assets/database/"+name)
	if err != nil {
		return nil, err
	}
	db := &ItemDatabase{}
	if err := pb.Unmarshal(data, db); err != nil {
		return nil, fmt.Errorf("decode %s: %w", name, err)
	}
	return db, nil
}
