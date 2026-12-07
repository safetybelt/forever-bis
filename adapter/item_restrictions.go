package adapter

import (
	"fmt"
	"go/ast"
	"strings"

	"github.com/wowsims/forever/sim/core/proto"
)

type Faction string

const (
	Alliance Faction = "Alliance"
	Horde    Faction = "Horde"
)

func ItemFaction(item *GearItem) Faction {
	switch item.GetFactionRestriction() {
	case proto.UIItem_FACTION_RESTRICTION_ALLIANCE_ONLY:
		return Alliance
	case proto.UIItem_FACTION_RESTRICTION_HORDE_ONLY:
		return Horde
	default:
		return ""
	}
}

func ItemProfession(item *GearItem) string {
	profession := item.GetRequiredProfession()
	if profession == proto.Profession_ProfessionUnknown {
		return ""
	}
	return profession.String()
}

// The pinned generated set registration carries the profession for the bonus.
func parseProfessionSet(call *ast.CallExpr) (int32, string, error) {
	if len(call.Args) >= 3 {
		id, isLiteral := call.Args[0].(*ast.BasicLit)
		profession, isSelector := call.Args[2].(*ast.SelectorExpr)
		if isLiteral && isSelector {
			name := strings.TrimPrefix(profession.Sel.Name, "Profession_")
			if value := proto.Profession_value[name]; value != 0 && name != profession.Sel.Name {
				setID, err := positiveID(id.Value)
				return setID, name, err
			}
		}
	}
	return 0, "", fmt.Errorf("unrecognized profession item set registration")
}
