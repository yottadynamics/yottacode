package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yottadynamics/yottacode/internal/skills"
)

func setupScopedSkillsCLI(t *testing.T) (userRoot, projectRoot string) {
	t.Helper()
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("YOTTACODE_HOME", home)
	t.Chdir(cwd)
	return filepath.Join(home, "skills"), skills.ProjectSkillsDir(cwd)
}

func runScopedSkillsCLI(t *testing.T, args ...string) (stdout, stderr string) {
	t.Helper()
	cmd := newCLI()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(args)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("%v: %v\nstdout: %s\nstderr: %s", args, err, &out, &errOut)
	}
	return out.String(), errOut.String()
}

func installScopedSkillsFixture(t *testing.T, slug string, project bool) {
	t.Helper()
	src := t.TempDir()
	doc := "---\nname: " + slug + "\ndescription: scope fixture\n---\nFixture body.\n"
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"skills", "install"}
	if project {
		args = append(args, "--project")
	}
	runScopedSkillsCLI(t, append(args, src)...)
}

func scopedSkillsJSON(t *testing.T, stdout string) []skills.InventoryEntry {
	t.Helper()
	var rows []skills.InventoryEntry
	if err := json.Unmarshal([]byte(stdout), &rows); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	return rows
}

func TestSkillsCLI_ListShadowedDefinitions(t *testing.T) {
	userRoot, projectRoot := setupScopedSkillsCLI(t)
	const slug = "brainstorming" // Also bundled.
	installScopedSkillsFixture(t, slug, false)
	installScopedSkillsFixture(t, slug, true)
	userPath := filepath.Join(userRoot, slug, "SKILL.md")
	if err := os.WriteFile(userPath, []byte("---\nname: "+slug+"\ndescription: edited user copy\n---\nEdited body.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		label, filter, path, status string
		scope                       skills.Scope
		enabled                     bool
	}{
		{"effective", "", filepath.Join(projectRoot, slug, "SKILL.md"), "ok", skills.ScopeProject, true},
		{"user", "user", userPath, "modified", skills.ScopeUser, false},
		{"project", "project", filepath.Join(projectRoot, slug, "SKILL.md"), "ok", skills.ScopeProject, true},
		{"bundled", "bundled", "embed:builtins/" + slug + "/SKILL.md", "", skills.ScopeBuiltin, false},
	} {
		t.Run(tt.label, func(t *testing.T) {
			args := []string{"skills", "list", "--json"}
			if tt.filter != "" {
				args = append(args, "--scope", tt.filter)
			}
			stdout, stderr := runScopedSkillsCLI(t, args...)
			rows := scopedSkillsJSON(t, stdout)
			if row := findInventoryRow(rows, slug); row == nil || row.Scope != tt.scope ||
				row.Path != tt.path || row.Status != tt.status || row.Enabled != tt.enabled || stderr != "" {
				t.Fatalf("rows = %+v, stderr = %q", rows, stderr)
			}
		})
	}
}

func findInventoryRow(rows []skills.InventoryEntry, name string) *skills.InventoryEntry {
	for i := range rows {
		if rows[i].Name == name {
			return &rows[i]
		}
	}
	return nil
}

func TestSkillsCLI_ProjectInventoryRejectsAliasedStateDir(t *testing.T) {
	_, projectRoot := setupScopedSkillsCLI(t)
	state := filepath.Dir(projectRoot)
	t.Setenv("YOTTACODE_HOME", state) // Same lexical skills directory in both scopes.
	target := t.TempDir()
	targetSkills := filepath.Join(target, "skills")
	if err := os.MkdirAll(filepath.Join(targetSkills, "sample"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetSkills, "sample", "SKILL.md"), []byte(sampleSkillBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetSkills, skills.LockfileName), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, state); err != nil {
		t.Fatal(err)
	}

	stdout, stderr := runScopedSkillsCLI(t, "skills", "list", "--scope", "project", "--json")
	if rows := scopedSkillsJSON(t, stdout); len(rows) != 0 || !strings.Contains(stderr, "not a real directory") || strings.Contains(stderr, "parse skill lockfile") {
		t.Fatalf("project inventory followed the state alias: rows=%+v, stderr=%q", rows, stderr)
	}
	stdout, stderr = runScopedSkillsCLI(t, "skills", "list", "--scope", "user", "--json")
	if row := findInventoryRow(scopedSkillsJSON(t, stdout), "sample"); row == nil || row.Scope != skills.ScopeUser || !strings.Contains(stderr, "parse skill lockfile") {
		t.Fatalf("user inventory should accept the configured home alias: row=%+v, stderr=%q", row, stderr)
	}
}

func TestSkillsCLI_ListLockfileWarnings(t *testing.T) {
	userRoot, _ := setupScopedSkillsCLI(t)
	installScopedSkillsFixture(t, "user-skill", false)
	installScopedSkillsFixture(t, "project-skill", true)
	lockPath := filepath.Join(userRoot, skills.LockfileName)
	if err := os.WriteFile(lockPath, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout, stderr := runScopedSkillsCLI(t, "skills", "list", "--json", "--enabled")
	rows := scopedSkillsJSON(t, stdout)
	if len(rows) != 2 || rows[0].Name != "project-skill" || rows[0].Status != "ok" ||
		rows[1].Name != "user-skill" || rows[1].Status != "" {
		t.Errorf("rows = %+v; a broken lockfile should leave status unknown only for its own scope", rows)
	}
	if !strings.Contains(stderr, "warning: user skills: parse skill lockfile") || !strings.Contains(stderr, lockPath) {
		t.Errorf("stderr = %q; want a warning identifying the broken lockfile", stderr)
	}

	stdout, stderr = runScopedSkillsCLI(t, "skills", "list", "--scope", "project", "--json")
	rows = scopedSkillsJSON(t, stdout)
	if len(rows) != 1 || rows[0].Name != "project-skill" || rows[0].Status != "ok" || stderr != "" {
		t.Errorf("project listing: rows = %+v, stderr = %q", rows, stderr)
	}

	// A directory at the lockfile path forces a read error even as root.
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(lockPath, 0o700); err != nil {
		t.Fatal(err)
	}
	stdout, stderr = runScopedSkillsCLI(t, "skills", "list", "--scope", "user", "--json")
	rows = scopedSkillsJSON(t, stdout)
	if len(rows) != 1 || rows[0].Name != "user-skill" || rows[0].Status != "" ||
		!strings.Contains(stderr, "warning: user skills: read skill lockfile") || !strings.Contains(stderr, lockPath) {
		t.Errorf("user listing with unreadable lockfile: rows = %+v, stderr = %q", rows, stderr)
	}
}

func TestSkillsCLI_UninstallScopeCompletion(t *testing.T) {
	userRoot, _ := setupScopedSkillsCLI(t)
	installScopedSkillsFixture(t, "shared-skill", false)
	installScopedSkillsFixture(t, "shared-skill", true)
	installScopedSkillsFixture(t, "user-only", false)
	installScopedSkillsFixture(t, "project-only", true)
	// Completion should work even when inventory cannot report user drift.
	if err := os.WriteFile(filepath.Join(userRoot, skills.LockfileName), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		label string
		args  []string
		want  []string
	}{
		{"user", []string{""}, []string{"shared-skill\tuser", "user-only\tuser", ":4"}},
		{"project", []string{"--project", ""}, []string{"project-only\tproject", "shared-skill\tproject", ":4"}},
		{"prefix", []string{"sha"}, []string{"shared-skill\tuser", ":4"}},
		{"argument supplied", []string{"shared-skill", ""}, []string{":4"}},
	} {
		t.Run(tt.label, func(t *testing.T) {
			stdout, _ := runScopedSkillsCLI(t, append([]string{"__complete", "skills", "uninstall"}, tt.args...)...)
			if got := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n"); !slices.Equal(got, tt.want) {
				t.Fatalf("completion = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSkillsCLI_ProjectActivationDoesNotInheritLegacy(t *testing.T) {
	_, root := setupScopedSkillsCLI(t)
	const name = "brainstorming"
	if err := skills.EnableDefaultOn(name); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, name, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("---\nname: "+name+"\ndescription: project definition\n---\n"+body+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	assert := func(want bool) {
		t.Helper()
		out, _ := runScopedSkillsCLI(t, "skills", "list", "--scope", "project", "--enabled", "--json")
		if (findInventoryRow(scopedSkillsJSON(t, out), name) != nil) != want {
			t.Fatalf("enabled = %s, want %t", out, want)
		}
	}
	write("first")
	assert(false)
	runScopedSkillsCLI(t, "skills", "enable", name)
	assert(true)
	write("same-name replacement")
	assert(false)
	runScopedSkillsCLI(t, "skills", "disable", name)
	write("first")
	assert(false)
	out, _ := runScopedSkillsCLI(t, "skills", "list", "--scope", "bundled", "--enabled", "--json")
	if findInventoryRow(scopedSkillsJSON(t, out), name) == nil {
		t.Fatal("project disable modified bundled legacy default")
	}
}
