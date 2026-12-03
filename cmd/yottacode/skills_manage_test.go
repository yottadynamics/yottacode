package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yottadynamics/yottacode/internal/config"
	"github.com/yottadynamics/yottacode/internal/skills"
)

// TestSkillsCLI_EnableDisable verifies enable/disable round-trip through
// config.toml's [skills] default_on, that enable rejects unknown names without
// persisting anything, and that disable can scrub a stale entry.
func TestSkillsCLI_EnableDisable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("YOTTACODE_HOME", home)
	t.Setenv("HOME", home)
	prev, _ := os.Getwd()
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(prev) })

	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"), []byte(sampleSkillBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runSkillsCmd(t, "install", src); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if out, err := runSkillsCmd(t, "disable", "sample"); err != nil {
		t.Fatalf("disable: %v\n%s", err, out)
	}
	assertEnabled := func(want bool) {
		t.Helper()
		out, err := runSkillsCmd(t, "list", "--scope", "user", "--json")
		if err != nil {
			t.Fatal(err)
		}
		if row := findInventoryRow(scopedSkillsJSON(t, out), "sample"); row == nil || row.Enabled != want {
			t.Fatalf("sample activation = %+v, want %t", row, want)
		}
	}
	assertEnabled(false)
	out, err := runSkillsCmd(t, "enable", "sample")
	if err != nil || !strings.Contains(out, "enabled sample") {
		t.Fatalf("enable: err=%v out=%q", err, out)
	}
	assertEnabled(true)
	if _, err := runSkillsCmd(t, "disable", "sample"); err != nil {
		t.Fatal(err)
	}
	if _, err := runSkillsCmd(t, "enable", "sample", "ghost"); err == nil {
		t.Fatal("enable with an unknown name should fail")
	}
	assertEnabled(false)

	// Stale entries can be scrubbed even though the skill isn't loaded.
	if err := skills.EnableDefaultOn("gone"); err != nil {
		t.Fatal(err)
	}
	if _, err := runSkillsCmd(t, "disable", "gone"); err != nil {
		t.Fatalf("disable stale: %v", err)
	}
	cfg, _ := config.LoadDefault()
	if slices.Contains(cfg.Skills.DefaultOn, "gone") {
		t.Fatalf("stale entry not scrubbed: %v", cfg.Skills.DefaultOn)
	}
}
