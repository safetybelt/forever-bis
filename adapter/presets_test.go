package adapter

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckoutCommit(t *testing.T) {
	const commit = "123456789abc0123456789abcdef0123456789ab"
	const version = "v1.0.0-20261206000000-123456789abc"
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
