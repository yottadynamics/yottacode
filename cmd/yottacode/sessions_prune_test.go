package main

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func ageSessionFile(t *testing.T, id string, days int) string {
	t.Helper()
	home, _ := os.UserHomeDir()
	p := filepath.Join(home, ".yottacode", "sessions", id+".json")
	mt := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatal(err)
	}
	return p
}

func runSessions(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := newCLI()
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(append([]string{"sessions"}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func TestSessionsPrune_DryRunThenYesKeepsNamed(t *testing.T) {
	seeds := seedSessions(t) // seeds[0] is named "alpha", seeds[1] is unnamed
	named := ageSessionFile(t, seeds[0].ID, 200)
	unnamed := ageSessionFile(t, seeds[1].ID, 200)

	out, err := runSessions(t, "prune", "--older-than", "90d")
	if err != nil {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "dry run: would delete 1 file") || !strings.Contains(out, "kept 1 named") {
		t.Errorf("dry-run summary wrong:\n%s", out)
	}
	for _, p := range []string{named, unnamed} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("dry run must not delete %s", filepath.Base(p))
		}
	}

	out, err = runSessions(t, "prune", "--older-than", "90d", "--yes")
	if err != nil {
		t.Fatalf("--yes: %v\n%s", err, out)
	}
	if !strings.Contains(out, "deleted 1 file") {
		t.Errorf("summary wrong:\n%s", out)
	}
	if _, err := os.Stat(unnamed); !os.IsNotExist(err) {
		t.Errorf("unnamed old session should be deleted")
	}
	if _, err := os.Stat(named); err != nil {
		t.Errorf("named session must be kept: %v", err)
	}

	if _, err := runSessions(t, "prune", "--older-than", "90d", "--yes", "--include-named"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(named); !os.IsNotExist(err) {
		t.Errorf("--include-named should delete the named session")
	}
}

func TestSessionsPrune_RecentSessionsUntouched(t *testing.T) {
	seeds := seedSessions(t)
	out, err := runSessions(t, "prune", "--older-than", "30d", "--yes", "--include-named")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "nothing older than") {
		t.Errorf("want nothing-to-do message:\n%s", out)
	}
	home, _ := os.UserHomeDir()
	for _, s := range seeds {
		if _, err := os.Stat(filepath.Join(home, ".yottacode", "sessions", s.ID+".json")); err != nil {
			t.Errorf("fresh session %s deleted", s.ID)
		}
	}
}

func TestSessionsPrune_RejectsBadAge(t *testing.T) {
	seedSessions(t)
	for _, args := range [][]string{
		{"prune"},
		{"prune", "--older-than", "0d"},
		{"prune", "--older-than", "1h"}, // below the 24h floor
		{"prune", "--older-than", "-5d"},
		{"prune", "--older-than", "banana"},
	} {
		if out, err := runSessions(t, append(args, "--yes")...); err == nil {
			t.Errorf("%v should fail; got:\n%s", args, out)
		}
	}
}

// formatBytes must never panic, however large the input: a plan's aggregate
// size is an int64 and the unit table has to cover all of it.
func TestFormatBytes(t *testing.T) {
	for in, want := range map[int64]string{
		0:               "0 B",
		1023:            "1023 B",
		1024:            "1.0 KiB",
		5 * 1024 * 1024: "5.0 MiB",
		1 << 40:         "1.0 TiB",
		1 << 50:         "1.0 PiB",
		3 << 50:         "3.0 PiB",
		1 << 60:         "1.0 EiB",
		math.MaxInt64:   "8.0 EiB",
	} {
		if got := formatBytes(in); got != want {
			t.Errorf("formatBytes(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestParseAge(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"90d": 90 * 24 * time.Hour, "2w": 14 * 24 * time.Hour, "72h": 72 * time.Hour, " 7d ": 7 * 24 * time.Hour,
	} {
		if got, err := parseAge(in); err != nil || got != want {
			t.Errorf("parseAge(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "d", "0d", "-1d", "1.5d", "abc", "10x"} {
		if _, err := parseAge(in); err == nil {
			t.Errorf("parseAge(%q) should fail", in)
		}
	}
}
