package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yottadynamics/yottacode/internal/config"
	"github.com/yottadynamics/yottacode/internal/skills"
)

// isolateSkillsEnv points HOME/YOTTACODE_HOME at a temp dir and chdirs into a
// fresh project cwd, returning (home, cwd).
func isolateSkillsEnv(t *testing.T) (string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("YOTTACODE_HOME", home)
	t.Setenv("HOME", home)
	cwd := t.TempDir()
	prev, _ := os.Getwd()
	if err := os.Chdir(cwd); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(prev) })
	return home, cwd
}

func writeSrcSkill(t *testing.T, slug, body string) string {
	t.Helper()
	src := t.TempDir()
	doc := "---\nname: " + slug + "\ndescription: scope test skill\nlicense: MIT\n---\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return src
}

// When both scopes point to the same directory, only the explicit flag
// tells check and update to enforce project source approval.
func TestSkillsCLI_ProjectRefreshRequiresSourceApproval(t *testing.T) {
	_, cwd := isolateSkillsEnv(t)
	t.Setenv("YOTTACODE_HOME", filepath.Join(cwd, ".yottacode"))
	const name = "teamskill"
	src := writeSrcSkill(t, name, "Installed body")
	if out, err := runSkillsCmd(t, "install", src); err != nil {
		t.Fatalf("user install: %v\n%s", err, out)
	}

	for _, tt := range []struct {
		args    []string
		want    string
		wantErr bool
	}{
		{[]string{"check", name}, "ok", false},
		{[]string{"check", "--project", name}, "unapproved-source", false},
		{[]string{"check", "--remote", "--project", name}, "no matching project source approval", false},
		{[]string{"update", "--dry-run", name}, "unchanged", false},
		{[]string{"update", "--dry-run", "--project", name}, "no matching project source approval", true},
	} {
		out, err := runSkillsCmd(t, tt.args...)
		if (err != nil) != tt.wantErr || !strings.Contains(out, tt.want) {
			t.Errorf("%v: err=%v, output=%q, want %q (error=%t)", tt.args, err, out, tt.want, tt.wantErr)
		}
	}

	// An explicit project install records approval even at the shared path.
	if out, err := runSkillsCmd(t, "install", "--project", "--force", src); err != nil {
		t.Fatalf("project install: %v\n%s", err, out)
	}
	if out, err := runSkillsCmd(t, "update", "--dry-run", "--project", name); err != nil || !strings.Contains(out, "unchanged") {
		t.Fatalf("approved project update: err=%v, output=%q", err, out)
	}

	// Project uninstall must revoke that approval, not just remove the files.
	if out, err := runSkillsCmd(t, "uninstall", "--project", name); err != nil {
		t.Fatalf("project uninstall: %v\n%s", err, out)
	}
	if out, err := runSkillsCmd(t, "install", src); err != nil {
		t.Fatalf("user reinstall: %v\n%s", err, out)
	}
	if out, err := runSkillsCmd(t, "check", "--project", name); err != nil || !strings.Contains(out, "unapproved-source") {
		t.Fatalf("project check after uninstall: err=%v, output=%q", err, out)
	}
}

func TestSkillsCLI_ProjectInstallAndUninstall(t *testing.T) {
	home, cwd := isolateSkillsEnv(t)
	src := writeSrcSkill(t, "teamskill", "Body")

	out, err := runSkillsCmd(t, "install", "--project", src)
	if err != nil {
		t.Fatalf("install --project: %v\n%s", err, out)
	}
	if !strings.Contains(out, "project scope") {
		t.Errorf("output should mention project scope: %q", out)
	}
	projDir := filepath.Join(cwd, ".yottacode", "skills", "teamskill")
	if _, err := os.Stat(filepath.Join(projDir, "SKILL.md")); err != nil {
		t.Fatalf("project skill not written: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "skills", "teamskill")); !os.IsNotExist(err) {
		t.Error("project install leaked into the user dir")
	}

	// The default (user-only) uninstall refuses to touch a project skill.
	if _, err := runSkillsCmd(t, "uninstall", "teamskill"); err == nil {
		t.Fatal("uninstall without --project must not remove a project skill")
	}
	if _, err := os.Stat(projDir); err != nil {
		t.Fatalf("project skill was removed by a user-scope uninstall: %v", err)
	}
	cfg, err := config.LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Skills.Approvals) != 1 || len(cfg.Skills.DefaultOn) != 0 {
		t.Fatalf("expected a scoped project approval: %+v", cfg.Skills)
	}
	if err := skills.EnableDefaultOn("teamskill"); err != nil {
		t.Fatal(err)
	}
	if out, err := runSkillsCmd(t, "uninstall", "--project", "teamskill"); err != nil {
		t.Fatalf("uninstall --project: %v\n%s", err, out)
	}
	if _, err := os.Stat(projDir); !os.IsNotExist(err) {
		t.Error("project skill still on disk")
	}
	cfg, err = config.LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Skills.Approvals) != 0 || !slices.Contains(cfg.Skills.DefaultOn, "teamskill") {
		t.Errorf("project uninstall removed global default_on entry: %v", cfg.Skills.DefaultOn)
	}
}

func TestSkillsCLI_ListScopeEnabledJSON(t *testing.T) {
	_, _ = isolateSkillsEnv(t)
	if out, err := runSkillsCmd(t, "install", writeSrcSkill(t, "usr-one", "Body")); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if out, err := runSkillsCmd(t, "install", "--project", writeSrcSkill(t, "prj-one", "Body")); err != nil {
		t.Fatalf("install --project: %v\n%s", err, out)
	}
	// Local installs auto-enable; turn the project one off to exercise --enabled.
	if _, err := runSkillsCmd(t, "disable", "prj-one"); err != nil {
		t.Fatal(err)
	}

	out, err := runSkillsCmd(t, "list", "--json")
	if err != nil {
		t.Fatalf("list --json: %v\n%s", err, out)
	}
	var all []skills.InventoryEntry
	if err := json.Unmarshal([]byte(out), &all); err != nil {
		t.Fatalf("not valid JSON: %v\n%s", err, out)
	}
	byName := map[string]skills.InventoryEntry{}
	for _, e := range all {
		byName[e.Name] = e
	}
	if e := byName["usr-one"]; e.Scope != skills.ScopeUser || !e.Enabled || e.Status != "ok" {
		t.Errorf("usr-one = %+v", e)
	}
	if e := byName["prj-one"]; e.Scope != skills.ScopeProject || e.Enabled || e.Status != "ok" {
		t.Errorf("prj-one = %+v", e)
	}

	out, err = runSkillsCmd(t, "list", "--scope", "project", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var proj []skills.InventoryEntry
	_ = json.Unmarshal([]byte(out), &proj)
	if len(proj) != 1 || proj[0].Name != "prj-one" {
		t.Errorf("--scope project = %+v", proj)
	}

	out, _ = runSkillsCmd(t, "list", "--enabled", "--json")
	var en []skills.InventoryEntry
	_ = json.Unmarshal([]byte(out), &en)
	for _, e := range en {
		if !e.Enabled {
			t.Errorf("--enabled returned a disabled skill: %+v", e)
		}
	}
	if len(en) != 1 || en[0].Name != "usr-one" {
		t.Errorf("--enabled = %+v", en)
	}

	if _, err := runSkillsCmd(t, "list", "--scope", "bogus"); err == nil {
		t.Error("invalid --scope should fail")
	}

	// Plain output (non-TTY here) is header-less: one row per skill.
	out, _ = runSkillsCmd(t, "list", "--scope", "user")
	if strings.Contains(out, "NAME") || !strings.Contains(out, "usr-one") {
		t.Errorf("plain list output = %q", out)
	}
}

func TestSkillsCLI_UpdateDryRunAndCheckRemote(t *testing.T) {
	home, _ := isolateSkillsEnv(t)
	src := writeSrcSkill(t, "movable", "v1")
	if out, err := runSkillsCmd(t, "install", src); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	root := filepath.Join(home, "skills")
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	installed := filepath.Join("movable", "SKILL.md")
	original, lock := read(installed), read(skills.LockfileName)
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"),
		[]byte("---\nname: movable\ndescription: scope test skill\nlicense: MIT\n---\nv2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := runSkillsCmd(t, "check", "--remote")
	if err != nil || !strings.Contains(out, "movable") || !strings.Contains(out, "update available") {
		t.Fatalf("check --remote: err=%v out=%q", err, out)
	}
	out, _ = runSkillsCmd(t, "check")
	if strings.Contains(out, "update available") {
		t.Errorf("offline check must not report upstream state: %q", out)
	}

	const preview = "--- installed/SKILL.md\n+++ staged/SKILL.md"
	out, err = runSkillsCmd(t, "update", "--dry-run")
	if err != nil || !strings.Contains(out, "update-available") || strings.Contains(out, preview) {
		t.Fatalf("update --dry-run: err=%v out=%q", err, out)
	}
	out, err = runSkillsCmd(t, "update", "movable", "--dry-run", "--diff")
	if err != nil || !strings.Contains(out, "movable  update-available\nSKILL.md:\n"+preview) ||
		!strings.Contains(out, "\n- \"v1\"\n+ \"v2\"\n") {
		t.Fatalf("update --dry-run --diff: err=%v out=%q", err, out)
	}
	for _, args := range [][]string{{"--diff"}, {"--dry-run=false", "--diff"}} {
		if _, err := runSkillsCmd(t, append([]string{"update"}, args...)...); err == nil || !strings.Contains(err.Error(), "--diff requires --dry-run") {
			t.Errorf("update %v: expected flag dependency error, got %v", args, err)
		}
	}
	if got := read(installed); got != original {
		t.Errorf("preview or rejected update changed the install: %q", got)
	}
	if got := read(skills.LockfileName); got != lock {
		t.Errorf("preview or rejected update changed the lockfile: %q", got)
	}

	if out, err = runSkillsCmd(t, "update"); err != nil || !strings.Contains(out, "updated") {
		t.Fatalf("update: err=%v out=%q", err, out)
	}
	out, err = runSkillsCmd(t, "update", "--dry-run", "--diff")
	if err != nil || !strings.Contains(out, "unchanged") || strings.Contains(out, preview) {
		t.Errorf("post-update dry-run --diff: err=%v out=%q", err, out)
	}
}

func TestSkillsCLI_LegacyFingerprintRequiresReinstall(t *testing.T) {
	home, _ := isolateSkillsEnv(t)
	const name = "legacy"
	src := writeSrcSkill(t, name, "Original body")
	if out, err := runSkillsCmd(t, "install", src); err != nil {
		t.Fatalf("install: err=%v out=%q", err, out)
	}
	root := filepath.Join(home, "skills")
	lf, err := skills.LoadLockfile(root)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := lf.Get(name)
	if !ok {
		t.Fatal("installed skill missing from lockfile")
	}
	currentHash := entry.Hash
	entry.Hash = "sha256:" + strings.Repeat("0", 64)
	lf.Set(entry)
	if err := lf.Save(root); err != nil {
		t.Fatal(err)
	}
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	installed := filepath.Join(name, "SKILL.md")
	original, lock := read(installed), read(skills.LockfileName)
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"), []byte(strings.Replace(original, "Original body", "New body", 1)), 0o600); err != nil {
		t.Fatal(err)
	}

	const guidance = "review the source and reinstall to record a new baseline"
	for _, args := range [][]string{{"check", name}, {"check", "--remote", name}} {
		out, err := runSkillsCmd(t, args...)
		if err != nil || !strings.Contains(out, guidance) || strings.Contains(out, "update available") {
			t.Errorf("%v: err=%v out=%q", args, err, out)
		}
	}
	for _, args := range [][]string{
		{"update", name},
		{"update", "--force", name},
		{"update", "--dry-run", "--diff", "--force", name},
	} {
		out, err := runSkillsCmd(t, args...)
		if err == nil || !strings.Contains(err.Error(), "skill update failed for "+name) || !strings.Contains(out, guidance) {
			t.Errorf("%v: err=%v out=%q", args, err, out)
		}
	}
	if read(installed) != original || read(skills.LockfileName) != lock {
		t.Fatal("check or update changed the installed skill or the legacy lockfile")
	}

	if out, err := runSkillsCmd(t, "install", "--force", src); err != nil {
		t.Fatalf("explicit reinstall: err=%v out=%q", err, out)
	}
	lf, err = skills.LoadLockfile(root)
	if err != nil {
		t.Fatal(err)
	}
	if fresh, ok := lf.Get(name); !ok || !strings.HasPrefix(fresh.Hash, "sha256-v2:") || fresh.Hash == currentHash {
		t.Fatalf("explicit reinstall did not record the new fingerprint: %+v", fresh)
	}
	if out, err := runSkillsCmd(t, "check", name); err != nil || !strings.Contains(out, name+"  ok") {
		t.Fatalf("check after reinstall: err=%v out=%q", err, out)
	}
}

func TestSkillsCLI_UpdateDiffHelp(t *testing.T) {
	out, err := runSkillsCmd(t, "update", "--help")
	if err != nil || !strings.Contains(out, "--diff requires --dry-run") {
		t.Fatalf("update --help: err=%v out=%q", err, out)
	}
}

func TestSkillsCLI_ShowDetailsAndScripts(t *testing.T) {
	_, _ = isolateSkillsEnv(t)
	src := writeSrcSkill(t, "detailed", "Body text")
	if err := os.MkdirAll(filepath.Join(src, "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "scripts", "run.sh"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := runSkillsCmd(t, "install", src)
	if err != nil || !strings.Contains(out, "scripts/run.sh") {
		t.Fatalf("install should list shipped scripts: err=%v out=%q", err, out)
	}
	out, err = runSkillsCmd(t, "show", "detailed")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"License: MIT", "Scripts: scripts/run.sh", "Body text"} {
		if !strings.Contains(out, want) {
			t.Errorf("show output missing %q: %q", want, out)
		}
	}
}

func TestSkillsCLI_UninstallScrubsDefaultOn(t *testing.T) {
	_, _ = isolateSkillsEnv(t)
	if out, err := runSkillsCmd(t, "install", writeSrcSkill(t, "scrubme", "Body")); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if out, err := runSkillsCmd(t, "list", "--enabled"); err != nil || !strings.Contains(out, "scrubme") {
		t.Fatalf("local install should be enabled: err=%v out=%q", err, out)
	}
	if _, err := runSkillsCmd(t, "uninstall", "scrubme"); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(cfg.Skills.DefaultOn, "scrubme") {
		t.Errorf("default_on still references the removed skill: %v", cfg.Skills.DefaultOn)
	}
}
