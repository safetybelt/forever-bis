package adapter

import (
	"reflect"
	"testing"
	"testing/fstest"
)

func TestKnownIssues(t *testing.T) {
	p := Presets{FS: fstest.MapFS{
		"spec.ts": {Data: []byte(`export const spec = {
    knownIssues: [
        'The APL isn\'t final.', // Keep the upstream wording.
        "Use \"Configurable\", if needed.",
    ],
};`)},
		"empty.ts":       {Data: []byte("  knownIssues: [],\n")},
		"unsupported.ts": {Data: []byte("  knownIssues: [issueLink],\n")},
	}}
	issues, err := p.KnownIssues("spec.ts")
	if want := []string{"The APL isn't final.", `Use "Configurable", if needed.`}; err != nil || !reflect.DeepEqual(issues, want) {
		t.Fatalf("known issues = %q, %v; want %q", issues, err, want)
	}
	if issues, err := p.KnownIssues("empty.ts"); err != nil || len(issues) != 0 {
		t.Fatalf("empty known issues = %q, %v", issues, err)
	}
	if _, err := p.KnownIssues("unsupported.ts"); err == nil {
		t.Fatal("accepted unsupported issue expression")
	}
}
