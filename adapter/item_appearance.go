package adapter

import "strings"

type ItemAppearance struct {
	Quality string `json:"quality"`
	Icon    string `json:"icon"`
}

func Appearance(item *GearItem) ItemAppearance {
	quality := strings.ToLower(strings.TrimPrefix(item.GetQuality().String(), "ItemQuality"))
	if quality == "junk" {
		quality = "poor"
	}
	return ItemAppearance{quality, item.GetIcon()}
}

// Apply the lowest-priority source first. An absent icon never hides a fallback.
func itemAppearances(main, leftover *ItemDatabase) map[int32]ItemAppearance {
	art := make(map[int32]ItemAppearance)
	for _, db := range []*ItemDatabase{leftover, main} {
		for _, icon := range db.GetItemIcons() {
			if icon.GetIcon() != "" {
				a := art[icon.GetId()]
				a.Icon = icon.GetIcon()
				art[icon.GetId()] = a
			}
		}
		for _, item := range db.GetItems() {
			a := Appearance(item)
			if a.Icon == "" {
				a.Icon = art[item.GetId()].Icon
			}
			art[item.GetId()] = a
		}
	}
	return art
}

// ItemAppearances supplies display fields for comparisons with pre-v6 runs.
func (p Presets) ItemAppearances() (map[int32]ItemAppearance, error) {
	main, err := p.readDatabase("db.bin")
	if err != nil {
		return nil, err
	}
	leftover, err := p.readDatabase("leftover_db.bin")
	if err != nil {
		return nil, err
	}
	return itemAppearances(main, leftover), nil
}
