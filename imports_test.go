package foundation_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Parse imports directly so the rule covers tests and platform-tagged sources too.
func TestUpstreamImportsStayInAdapter(t *testing.T) {
	const upstream = "github.com/wowsims/forever"
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == ".git" || entry.Name() == "vendor" || entry.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" || filepath.Dir(path) == "adapter" {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range file.Imports {
			name, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err
			}
			if name == upstream || strings.HasPrefix(name, upstream+"/") {
				t.Errorf("%s imports %s outside adapter", path, name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
