package skills

import (
	"github.com/yottadynamics/yottacode/internal/config"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeSkillSrc(t *testing.T, slug, body string) string {
	t.Helper()
	src := t.TempDir()
	doc := "---\nname: " + slug + "\ndescription: manage test fixture\n---\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return src
}

func TestInstall_ProjectScope(t *testing.T) {
	home := t.TempDir()
	t.Setenv("YOTTACODE_HOME", home)
	cwd := t.TempDir()
	src := writeSkillSrc(t, "teamskill", "Body")

	res, err := Install(InstallOptions{Source: src, Scope: ScopeProject, Cwd: cwd})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	wantDir := filepath.Join(cwd, ".yottacode", "skills", "teamskill")
	if res.Dir != wantDir {
		t.Fatalf("Dir = %q, want %q", res.Dir, wantDir)
	}
	if res.Skill.Source != ScopeProject {
		t.Errorf("Source = %q, want project", res.Skill.Source)
	}
	if _, err := os.Stat(filepath.Join(home, "skills", "teamskill")); !os.IsNotExist(err) {
		t.Error("project install must not touch the user skills dir")
	}
	lf, err := LoadLockfile(filepath.Join(cwd, ".yottacode", "skills"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := lf.Get("teamskill"); !ok {
		t.Error("project install should record its lockfile entry in the project dir")
	}

	// Loads as project scope and survives the default user-only uninstall.
	loaded, err := LoadAll(cwd, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sk := Find(loaded.Skills, "teamskill"); sk == nil || sk.Source != ScopeProject {
		t.Fatalf("expected project-scope skill, got %+v", sk)
	}
	if _, err := Uninstall("teamskill"); err == nil {
		t.Fatal("default Uninstall must not remove a project skill")
	}
	if _, err := UninstallScoped("teamskill", ScopeProject, cwd); err != nil {
		t.Fatalf("project uninstall: %v", err)
	}
	if _, err := os.Stat(wantDir); !os.IsNotExist(err) {
		t.Error("project uninstall left the directory behind")
	}
	lf, _ = LoadLockfile(filepath.Join(cwd, ".yottacode", "skills"))
	if _, ok := lf.Get("teamskill"); ok {
		t.Error("project uninstall left a lockfile entry")
	}
}

func TestInstall_ScopeValidation(t *testing.T) {
	t.Setenv("YOTTACODE_HOME", t.TempDir())
	src := writeSkillSrc(t, "x-skill", "Body")
	if _, err := Install(InstallOptions{Source: src, Scope: ScopeProject}); err == nil {
		t.Error("project scope without Cwd should fail")
	}
	if _, err := Install(InstallOptions{Source: src, Scope: ScopeBuiltin}); err == nil {
		t.Error("bundled scope should be rejected")
	}
	if _, err := UninstallScoped("x-skill", ScopeBuiltin, ""); err == nil {
		t.Error("bundled uninstall should be rejected")
	}
}

func TestListScripts(t *testing.T) {
	dir := t.TempDir()
	if got := ListScripts(dir); got != nil {
		t.Errorf("no scripts dir: got %v", got)
	}
	if got := ListScripts(""); got != nil {
		t.Errorf("embedded skill: got %v", got)
	}
	for _, rel := range []string{"scripts/run.sh", "scripts/lib/util.py", "references/doc.md"} {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := ListScripts(dir)
	want := []string{"scripts/lib/util.py", "scripts/run.sh"}
	if !slices.Equal(got, want) {
		t.Errorf("ListScripts = %v, want %v", got, want)
	}
}

func TestInstall_ReportsScripts(t *testing.T) {
	src := writeSkillSrc(t, "scripted", "Body")
	if err := os.MkdirAll(filepath.Join(src, "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "scripts", "go.sh"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	res, err := Install(InstallOptions{Source: src, DestRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Scripts, []string{"scripts/go.sh"}) {
		t.Errorf("Scripts = %v", res.Scripts)
	}
}

func TestUpdate_DryRun(t *testing.T) {
	src := writeSkillSrc(t, "drift", "v1")
	dest := t.TempDir()
	if _, err := Install(InstallOptions{Source: src, DestRoot: dest}); err != nil {
		t.Fatal(err)
	}
	lfBefore, _ := LoadLockfile(dest)
	entryBefore, _ := lfBefore.Get("drift")

	// Upstream unchanged.
	res, err := Update(UpdateOptions{DestRoot: dest, DryRun: true})
	if err != nil || len(res) != 1 || res[0].Status != UpdateUnchanged {
		t.Fatalf("unchanged dry-run: err=%v res=%+v", err, res)
	}

	// Upstream changes: dry-run reports it but leaves disk + lockfile alone.
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"),
		[]byte("---\nname: drift\ndescription: manage test fixture\n---\nv2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = Update(UpdateOptions{DestRoot: dest, DryRun: true})
	if err != nil || res[0].Status != UpdateAvailable {
		t.Fatalf("changed dry-run: err=%v res=%+v", err, res)
	}
	data, _ := os.ReadFile(filepath.Join(dest, "drift", "SKILL.md"))
	if !strings.Contains(string(data), "v1") || strings.Contains(string(data), "v2") {
		t.Errorf("dry-run modified the installed skill: %q", data)
	}
	lfAfter, _ := LoadLockfile(dest)
	if entryAfter, _ := lfAfter.Get("drift"); entryAfter != entryBefore {
		t.Errorf("dry-run modified the lockfile: %+v -> %+v", entryBefore, entryAfter)
	}
	entries, _ := os.ReadDir(dest)
	for _, e := range entries {
		if e.Name() != "drift" && e.Name() != LockfileName {
			t.Errorf("dry-run leaked %q into dest", e.Name())
		}
	}

	// A hand-edited install is still protected without --force, even in dry-run.
	if err := os.WriteFile(filepath.Join(dest, "drift", "SKILL.md"),
		[]byte("---\nname: drift\ndescription: manage test fixture\n---\nedited\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, _ = Update(UpdateOptions{DestRoot: dest, DryRun: true})
	if res[0].Status != UpdateSkippedDirty {
		t.Errorf("dirty dry-run status = %q", res[0].Status)
	}

	// A real update afterwards converges: dry-run then says unchanged.
	if _, err := Update(UpdateOptions{DestRoot: dest, Force: true}); err != nil {
		t.Fatal(err)
	}
	res, _ = Update(UpdateOptions{DestRoot: dest, DryRun: true})
	if res[0].Status != UpdateUnchanged {
		t.Errorf("post-update dry-run status = %q", res[0].Status)
	}
}

func TestCheck_Remote(t *testing.T) {
	src := writeSkillSrc(t, "remote-chk", "v1")
	dest := t.TempDir()
	if _, err := Install(InstallOptions{Source: src, DestRoot: dest}); err != nil {
		t.Fatal(err)
	}
	// Offline check never flags outdated.
	local, err := Check(CheckOptions{DestRoot: dest})
	if err != nil || local[0].Outdated {
		t.Fatalf("local check: err=%v %+v", err, local)
	}
	remote, err := Check(CheckOptions{DestRoot: dest, Remote: true})
	if err != nil || remote[0].Outdated || remote[0].RemoteError != "" {
		t.Fatalf("current upstream: err=%v %+v", err, remote)
	}

	if err := os.WriteFile(filepath.Join(src, "SKILL.md"),
		[]byte("---\nname: remote-chk\ndescription: manage test fixture\n---\nv2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	remote, _ = Check(CheckOptions{DestRoot: dest, Remote: true})
	if !remote[0].Outdated || remote[0].Status != CheckOK {
		t.Errorf("expected ok+outdated, got %+v", remote[0])
	}

	// Source disappears: reported as a remote error, not outdated, no failure.
	if err := os.RemoveAll(src); err != nil {
		t.Fatal(err)
	}
	remote, err = Check(CheckOptions{DestRoot: dest, Remote: true})
	if err != nil || remote[0].Outdated || remote[0].RemoteError == "" {
		t.Errorf("expected remote error, got err=%v %+v", err, remote[0])
	}
}

func TestInventory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("YOTTACODE_HOME", home)
	cwd := t.TempDir()

	if _, err := Install(InstallOptions{Source: writeSkillSrc(t, "usr-skill", "Body")}); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(InstallOptions{Source: writeSkillSrc(t, "prj-skill", "Body"), Scope: ScopeProject, Cwd: cwd}); err != nil {
		t.Fatal(err)
	}
	// Hand-edit the user skill so its status flips to modified.
	if err := os.WriteFile(filepath.Join(home, "skills", "usr-skill", "SKILL.md"),
		[]byte("---\nname: usr-skill\ndescription: manage test fixture\n---\nedited\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A hand-authored skill with no lockfile entry is "untracked".
	if _, err := NewSkill(NewSkillOptions{Slug: "hand-made"}); err != nil {
		t.Fatal(err)
	}

	byName := func(entries []InventoryEntry) map[string]InventoryEntry {
		m := map[string]InventoryEntry{}
		for _, e := range entries {
			m[e.Name] = e
		}
		return m
	}

	project, err := LoadScoped(cwd, ScopeProject)
	if err != nil {
		t.Fatal(err)
	}
	id, err := ActivationIdentity(cwd, *Find(project.Skills, "prj-skill"))
	if err != nil {
		t.Fatal(err)
	}
	prefs := config.SkillsConfig{Approvals: []config.SkillApproval{id}}
	all, _, err := Inventory(cwd, InventoryOptions{Preferences: prefs})
	if err != nil {
		t.Fatal(err)
	}
	m := byName(all)
	if e := m["usr-skill"]; e.Scope != ScopeUser || e.Status != "modified" || e.Enabled {
		t.Errorf("usr-skill = %+v", e)
	}
	if e := m["prj-skill"]; e.Scope != ScopeProject || e.Status != "ok" || !e.Enabled {
		t.Errorf("prj-skill = %+v", e)
	}
	if e := m["hand-made"]; e.Status != "untracked" {
		t.Errorf("hand-made = %+v", e)
	}
	// A bundled skill carries no lockfile status.
	var bundled *InventoryEntry
	for i := range all {
		if all[i].Scope == ScopeBuiltin {
			bundled = &all[i]
			break
		}
	}
	if bundled == nil || bundled.Status != "" {
		t.Errorf("bundled entry = %+v", bundled)
	}

	onlyProject, _, _ := Inventory(cwd, InventoryOptions{Scope: ScopeProject})
	if len(onlyProject) != 1 || onlyProject[0].Name != "prj-skill" {
		t.Errorf("scope filter = %+v", onlyProject)
	}
	enabled, _, _ := Inventory(cwd, InventoryOptions{Preferences: prefs, EnabledOnly: true})
	if len(enabled) != 1 || enabled[0].Name != "prj-skill" {
		t.Errorf("enabled filter = %+v", enabled)
	}
}
