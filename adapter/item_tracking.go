package adapter

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	firstSeenFile   = "assets/database/item_first_seen.json"
	missingFile     = "ui/sim/constants/missing_effects_auto_gen.ts"
	manualProcsFile = "sim/common/forever/stat_bonus_procs_auto_gen.go"
	manualSetsFile  = "sim/common/forever/item_sets_auto_gen.go"
	manualMarker    = "TODO: Manual implementation required"
)

type ItemTracking struct {
	FirstSeen      map[int32]time.Time
	Missing        map[int32]bool
	MissingSets    map[int32]bool
	SetProfessions map[int32]string
	SetBonusPieces map[int32]int
}

// TrackItems reads item and set notices from the same pin as the item database.
func (p Presets) TrackItems() (ItemTracking, error) {
	firstSeen, err := readFirstSeen(p.FS)
	if err != nil {
		return ItemTracking{}, err
	}
	data, err := fs.ReadFile(p.FS, missingFile)
	if err != nil {
		return ItemTracking{}, err
	}
	items, err := missingIDs(string(data), "MISSING_ITEM_EFFECTS")
	if err != nil {
		return ItemTracking{}, fmt.Errorf("%s: %w", missingFile, err)
	}
	sets, err := missingIDs(string(data), "MISSING_SET_BONUSES")
	if err != nil {
		return ItemTracking{}, fmt.Errorf("%s: %w", missingFile, err)
	}
	if err := addManualProcs(p.FS, items); err != nil {
		return ItemTracking{}, err
	}
	pieces := make(map[int32]int)
	professions, err := readSets(p.FS, sets, pieces)
	if err != nil {
		return ItemTracking{}, err
	}
	return ItemTracking{
		FirstSeen: firstSeen, Missing: items, MissingSets: sets,
		SetProfessions: professions, SetBonusPieces: pieces,
	}, nil
}

func readFirstSeen(files fs.FS) (map[int32]time.Time, error) {
	data, err := fs.ReadFile(files, firstSeenFile)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ID        int32 `json:"id"`
		Effect    int32 `json:"effect"`
		Spell     int32 `json:"spell"`
		FirstSeen int64 `json:"firstSeen"`
	}
	if err := json.Unmarshal(data, &rows); err != nil {
		return nil, fmt.Errorf("%s: %w", firstSeenFile, err)
	}
	if rows == nil {
		return nil, fmt.Errorf("%s: expected an array", firstSeenFile)
	}
	stamps := make(map[int32]time.Time, len(rows))
	for _, row := range rows {
		// Enchant stamps share this file but do not describe item IDs.
		if row.ID == 0 && row.Effect > 0 && row.Spell >= 0 && row.FirstSeen > 0 {
			continue
		}
		if _, exists := stamps[row.ID]; exists || row.ID <= 0 || row.FirstSeen <= 0 {
			return nil, fmt.Errorf("%s: invalid or duplicate stamp for item %d", firstSeenFile, row.ID)
		}
		stamps[row.ID] = time.Unix(row.FirstSeen, 0)
	}
	return stamps, nil
}

var mapKey = regexp.MustCompile(`(?m)^\t\[\r?\n\t\t([0-9]+),`)

func missingIDs(data, name string) (map[int32]bool, error) {
	body, err := generatedTSBlock(data, name, "([", "])")
	if err != nil {
		return nil, err
	}
	matches := mapKey.FindAllStringSubmatch(body, -1)
	entryCount := strings.Count(strings.ReplaceAll(body, "\r\n", "\n"), "\n\t[\n")
	if len(matches) != entryCount || strings.TrimSpace(body) != "" && entryCount == 0 {
		return nil, fmt.Errorf("unrecognized %s entries", name)
	}
	ids := make(map[int32]bool)
	for _, match := range matches {
		id, err := positiveID(match[1])
		if err != nil {
			return nil, err
		}
		ids[id] = true
	}
	return ids, nil
}

// Only the generated data declarations are read. Their TypeScript is never run.
func generatedTSBlock(data, name, open, close string) (string, error) {
	_, rest, found := strings.Cut(data, "export const "+name)
	header, body, _ := strings.Cut(rest, "\n")
	if !found || (!strings.HasPrefix(header, " =") && !strings.HasPrefix(header, ":")) || !strings.HasSuffix(strings.TrimSpace(header), open) {
		return "", fmt.Errorf("unrecognized %s declaration", name)
	}
	block, _, found := strings.Cut("\n"+body, "\n"+close)
	if !found {
		return "", fmt.Errorf("unterminated %s declaration", name)
	}
	return block, nil
}

var itemVariant = regexp.MustCompile(`\bItemID:\s*([0-9]+),`)
var commentedSet = regexp.MustCompile(`\bNewParsed(?:Profession)?ItemSet\(\s*([0-9]+),`)

func addManualProcs(files fs.FS, items map[int32]bool) error {
	data, err := fs.ReadFile(files, manualProcsFile)
	if err != nil {
		return err
	}
	file, err := parser.ParseFile(token.NewFileSet(), manualProcsFile, data, parser.ParseComments)
	if err != nil {
		return err
	}
	for _, comment := range file.Comments {
		body := comment.Text()
		if !strings.Contains(body, manualMarker) {
			continue
		}
		matches := itemVariant.FindAllStringSubmatch(body, -1)
		if len(matches) == 0 {
			return fmt.Errorf("%s: manual item effect has no item IDs", manualProcsFile)
		}
		for _, match := range matches {
			id, err := positiveID(match[1])
			if err != nil {
				return err
			}
			items[id] = true
		}
	}
	return nil
}

func readSets(files fs.FS, sets map[int32]bool, pieces map[int32]int) (map[int32]string, error) {
	data, err := fs.ReadFile(files, manualSetsFile)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, manualSetsFile, data, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	var calls []*ast.CallExpr
	professions := make(map[int32]string)
	for node := range ast.Preorder(file) {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			continue
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			continue
		}
		switch selector.Sel.Name {
		case "NewParsedProfessionItemSet":
			id, profession, err := parseProfessionSet(call)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", fset.Position(call.Pos()), err)
			}
			professions[id] = profession
			calls = append(calls, call)
		case "NewParsedItemSet":
			calls = append(calls, call)
		}
	}
	for _, call := range calls {
		id, minimum, err := minimumSetBonus(call)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", fset.Position(call.Pos()), err)
		}
		if minimum != 0 && (pieces[id] == 0 || minimum < pieces[id]) {
			pieces[id] = minimum
		}
	}
	for _, comment := range file.Comments {
		body := comment.Text()
		if !strings.Contains(body, manualMarker) {
			continue
		}
		if match := commentedSet.FindStringSubmatch(body); match != nil {
			id, err := positiveID(match[1])
			if err != nil {
				return nil, err
			}
			sets[id] = true
			continue
		}
		var id int32
		for _, call := range calls {
			if call.Pos() < comment.Pos() && comment.End() < call.End() && len(call.Args) != 0 {
				if literal, ok := call.Args[0].(*ast.BasicLit); ok {
					id, err = positiveID(literal.Value)
					if err != nil {
						return nil, err
					}
				}
				break
			}
		}
		if id == 0 {
			return nil, fmt.Errorf("%s: manual set bonus has no set ID", fset.Position(comment.Pos()))
		}
		sets[id] = true
	}
	return professions, nil
}

func minimumSetBonus(call *ast.CallExpr) (int32, int, error) {
	if len(call.Args) < 4 {
		return 0, 0, fmt.Errorf("expected a set id and bonus table")
	}
	idLiteral, idOK := call.Args[0].(*ast.BasicLit)
	if !idOK {
		return 0, 0, fmt.Errorf("unrecognized set id")
	}
	id, err := positiveID(idLiteral.Value)
	if err != nil {
		return 0, 0, err
	}
	arg := call.Args[len(call.Args)-1]
	if ident, ok := arg.(*ast.Ident); ok && ident.Name == "nil" {
		return id, 0, nil
	}
	table, ok := arg.(*ast.CompositeLit)
	if !ok {
		return 0, 0, fmt.Errorf("unrecognized bonus table for set %d", id)
	}
	var minimum int
	for _, element := range table.Elts {
		row, ok := element.(*ast.KeyValueExpr)
		if !ok {
			return 0, 0, fmt.Errorf("unrecognized bonus for set %d", id)
		}
		countLiteral, ok := row.Key.(*ast.BasicLit)
		if !ok {
			return 0, 0, fmt.Errorf("unrecognized piece count for set %d", id)
		}
		count, err := positiveID(countLiteral.Value)
		if err != nil {
			return 0, 0, err
		}
		if minimum == 0 || int(count) < minimum {
			minimum = int(count)
		}
	}
	return id, minimum, nil
}

func positiveID(raw string) (int32, error) {
	id, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("invalid upstream ID %q", raw)
	}
	return int32(id), nil
}
