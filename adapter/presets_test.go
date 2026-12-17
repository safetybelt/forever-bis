package adapter

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckoutCommit(t *testing.T) {
	const commit = "123456789abc0123456789abcdef0123456789ab"
	const version = "v1.0.0-20261206000000-123456789abc"
	t.Run("verified release tag", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), commit)
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".forever-bis-tag"), []byte("v1.0.79\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if got, err := checkoutCommit(dir, "v1.0.79"); got != commit || err != nil {
			t.Fatalf("verified tag = %q, %v", got, err)
		}
		if _, err := checkoutCommit(dir, "v1.0.78"); err == nil {
			t.Fatal("accepted the wrong release tag")
		}
	})
	for _, tc := range []struct {
		name, dir string
	}{
		{"matching", commit},
		{"short", commit[:12]},
		{"non-hex", commit[:39] + "g"},
		{"mismatched prefix", "0" + commit[1:]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := checkoutCommit(filepath.Join("cache", tc.dir), version)
			if tc.dir == commit {
				if err != nil || got != commit {
					t.Fatalf("checkoutCommit = %q, %v, want %q, nil", got, err, commit)
				}
			} else if err == nil || !strings.Contains(err.Error(), "run make setup") {
				t.Fatalf("checkoutCommit = %q, %v, want an error advising make setup", got, err)
			}
		})
	}
}
