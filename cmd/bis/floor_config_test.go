package main

import (
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func gitFixture(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestFloorConfigUsesRunCommit(t *testing.T) {
	t.Chdir(t.TempDir())
	gitFixture(t, "init", "-q")
	if err := os.MkdirAll("config/scenarios", 0755); err != nil {
		t.Fatal(err)
	}
	const file = "config/scenarios/hunter.json"
	const weave = `{"builds":[{"id":"survival-weave","tps_rule":"melee_110"}]}`
	write := func(rule string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(rule+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(weave)
	gitFixture(t, "add", "config")
	gitFixture(t, "-c", "user.name=fixture", "-c", "user.email=fixture@example.test", "-c", "commit.gpgsign=false", "commit", "-qm", "freeze DPS configuration")
	commit := gitFixture(t, "rev-parse", "HEAD")
	configFiles := os.DirFS("config")
	frozen, err := floorConfig(configFiles, commit)
	if err != nil {
		t.Fatal(err)
	}
	write(strings.Replace(weave, "melee_110", "ranged_130", 1))
	if _, err := floorConfig(configFiles, commit); err == nil {
		t.Fatal("accepted changed working-tree tps_rule")
	}
	data, err := fs.ReadFile(frozen, "scenarios/hunter.json")
	if err != nil || strings.TrimSpace(string(data)) != weave {
		t.Fatalf("frozen rule changed: %s, %v", data, err)
	}
	for _, invalid := range []string{"", "HEAD", strings.Repeat("0", 40)} {
		if _, err := floorConfig(configFiles, invalid); err == nil {
			t.Fatalf("accepted unavailable run revision %q", invalid)
		}
	}
}
