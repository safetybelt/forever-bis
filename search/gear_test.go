package search

import (
	"testing"

	"github.com/safetybelt/forever-bis/adapter"
	"github.com/safetybelt/forever-bis/pool"
)

func TestProfessionsFollowItemsAndActiveSet(t *testing.T) {
	tailor, _ := adapter.ParseProfession("Tailoring")
	engineer, _ := adapter.ParseProfession("Engineering")
	miner, _ := adapter.ParseProfession("Mining")
	smith, _ := adapter.ParseProfession("Blacksmithing")
	original := professions{engineer, miner}
	full := pool.Pool{BySlot: map[adapter.ItemSlot][]*pool.Item{}, SetBonusPieces: map[int32]int{7: 3}}
	var gear loadout
	for i := range 5 {
		row := &pool.Item{Gear: &adapter.GearItem{Id: int32(i + 1), SetId: 7, SetName: "Bloodvine Garb"}}
		r := pool.Restriction{Kind: pool.ProfessionRestriction, Profession: tailor.String(), SetID: 7}
		if i >= 3 {
			row.Gear.SetId, row.Gear.SetName = 0, ""
			r.SetID = 0
			r.Profession = []string{engineer.String(), smith.String()}[i-3]
		}
		row.Restrictions = []pool.Restriction{r}
		full.BySlot[adapter.ItemSlot(i)] = []*pool.Item{row}
		gear[i] = piece{ItemKey: row.Key()}
	}
	e := fixtureEngine(t, full, nil)
	c := e.all
	if _, ok := c.professions(gear, original); ok {
		t.Fatal("accepted three required professions")
	}
	if _, err := c.pruningStart(withGear(e.base, gear, original)); err == nil {
		t.Fatal("accepted pruning gear requiring three professions")
	}
	gear[4] = piece{}
	if pair, ok := c.professions(gear, original); !ok || pair != (professions{engineer, tailor}) {
		t.Fatalf("profession set and required item: %v, %t", pair, ok)
	}
	if c.legal(gear, bonusLimit{"Bloodvine Garb", 3}) {
		t.Fatal("without-set search accepted the forbidden bonus")
	}
	gear[2] = piece{}
	if pair, ok := c.professions(gear, original); !ok || pair != original {
		t.Fatalf("inactive set changed professions: %v, %t", pair, ok)
	}
	if !c.legal(gear, bonusLimit{"Bloodvine Garb", 3}) {
		t.Fatal("without-set search rejected legal partial set")
	}
}
