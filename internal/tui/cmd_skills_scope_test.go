package tui

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yottadynamics/yottacode/internal/agent"
	"github.com/yottadynamics/yottacode/internal/config"
	"github.com/yottadynamics/yottacode/internal/skills"
)

func writeTUISrcSkill(t *testing.T, slug, body string) string {
	t.Helper()
	src := t.TempDir()
	doc := "---\nname: " + slug + "\ndescription: tui scope test\nlicense: MIT\n---\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return src
}

func newScopedSkillsModel(t *testing.T) (Model, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("YOTTACODE_HOME", home)
	t.Setenv("HOME", home)
	m := newTestModel(t)
	m.skillTool = &agent.SkillTool{All: nil}
	m.skillTool.SetEnabled(map[string]bool{})
	return m, home
}

func TestSkillsSlash_ProjectRefreshRequiresSourceApproval(t *testing.T) {
	m, _ := newScopedSkillsModel(t)
	t.Setenv("YOTTACODE_HOME", filepath.Join(m.cwd, ".yottacode"))
	const name = "teamskill"
	m, _ = m.runSlash("/skills install " + writeTUISrcSkill(t, name, "Installed body"))

	for _, tt := range []struct {
		command, want string
		async         bool
	}{
		{"check " + name, "ok", false},
		{"check --project " + name, "unapproved-source", false},
		{"check --remote --project " + name, "no matching project source approval", true},
		{"update --dry-run " + name, "unchanged", true},
		{"update --dry-run --project " + name, "no matching project source approval", true},
	} {
		before := m.transcript.Len()
		next, cmd := m.runSlash("/skills " + tt.command)
		if tt.async {
			if cmd == nil {
				t.Fatalf("%s: expected an asynchronous report", tt.command)
			}
			next, _ = applyMsg(next, cmd())
		}
		m = next
		if out := m.transcript.String()[before:]; !strings.Contains(out, tt.want) {
			t.Errorf("%s: output=%q, want %q", tt.command, out, tt.want)
		}
	}
}

// /skills install --project writes under <cwd>/.yottacode/skills, the
// registry (loaded from m.cwd) picks it up, and uninstall needs the same
// flag to remove it without changing global default_on.
func TestSkillsSlash_ProjectInstallUninstall(t *testing.T) {
	m, home := newScopedSkillsModel(t)
	src := writeTUISrcSkill(t, "teamskill", "Body")

	m, _ = m.runSlash("/skills install --project " + src)
	projDir := filepath.Join(m.cwd, ".yottacode", "skills", "teamskill")
	if _, err := os.Stat(filepath.Join(projDir, "SKILL.md")); err != nil {
		t.Fatalf("project skill not written: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "skills", "teamskill")); !os.IsNotExist(err) {
		t.Error("project install leaked into the user dir")
	}
	sk := skills.Find(m.skillTool.All, "teamskill")
	if sk == nil || sk.Source != skills.ScopeProject {
		t.Fatalf("registry should hold a project-scope skill, got %+v", sk)
	}

	before := m.transcript.String()
	m, _ = m.runSlash("/skills uninstall teamskill")
	if !strings.Contains(m.transcript.String()[len(before):], "no user skill named") {
		t.Errorf("user-scope uninstall of a project skill should fail: %q", m.transcript.String()[len(before):])
	}
	if _, err := os.Stat(projDir); err != nil {
		t.Fatal("project skill must survive a user-scope uninstall")
	}

	if err := skills.EnableDefaultOn("teamskill"); err != nil {
		t.Fatal(err)
	}
	m, _ = m.runSlash("/skills uninstall teamskill --project")
	if _, err := os.Stat(projDir); !os.IsNotExist(err) {
		t.Error("--project uninstall left the directory")
	}
	if skills.Find(m.skillTool.All, "teamskill") != nil {
		t.Error("registry still lists the removed skill")
	}
	cfg, err := config.LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cfg.Skills.DefaultOn, "teamskill") {
		t.Errorf("project uninstall removed global default_on entry: %v", cfg.Skills.DefaultOn)
	}
}

// Uninstalling a skill that still exists in another scope must keep its
// default_on entry — the name remains valid.
func TestSkillsSlash_UninstallKeepsDefaultOnWhenShadowed(t *testing.T) {
	m, _ := newScopedSkillsModel(t)
	m, _ = m.runSlash("/skills install " + writeTUISrcSkill(t, "dual", "user copy"))
	m, _ = m.runSlash("/skills install --project " + writeTUISrcSkill(t, "dual", "project copy"))
	if err := skills.EnableDefaultOn("dual"); err != nil {
		t.Fatal(err)
	}
	m, _ = m.runSlash("/skills uninstall dual --project")
	if sk := skills.Find(m.skillTool.All, "dual"); sk == nil || sk.Source != skills.ScopeUser {
		t.Fatalf("user-scope copy should remain loaded, got %+v", sk)
	}
	cfg, err := config.LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cfg.Skills.DefaultOn, "dual") {
		t.Errorf("default_on entry dropped even though the skill still exists: %v", cfg.Skills.DefaultOn)
	}

	m, _ = m.runSlash("/skills uninstall dual")
	if skills.Find(m.skillTool.All, "dual") != nil {
		t.Error("registry still lists the removed user-scope skill")
	}
	cfg, err = config.LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(cfg.Skills.DefaultOn, "dual") {
		t.Errorf("user uninstall did not scrub dangling default_on entry: %v", cfg.Skills.DefaultOn)
	}
}

func TestSkillsSlash_CheckRemoteAndDryRun(t *testing.T) {
	m, home := newScopedSkillsModel(t)
	src := writeTUISrcSkill(t, "movable", "v1")
	m, _ = m.runSlash("/skills install " + src)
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
	loaded := skills.Find(m.skillTool.All, "movable")
	if loaded == nil {
		t.Fatal("installed skill not loaded")
	}
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"),
		[]byte("---\nname: movable\ndescription: tui scope test\nlicense: MIT\n---\nv2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// The network-touching forms run off the UI goroutine: the slash handler
	// returns a command, and the result arrives as a message.
	before := m.transcript.String()
	m, cmd := m.runSlash("/skills check --remote")
	if cmd == nil {
		t.Fatal("check --remote should run asynchronously")
	}
	if strings.Contains(m.transcript.String()[len(before):], "update available") {
		t.Error("result must not appear before the async command completes")
	}
	m, _ = applyMsg(m, cmd())
	if out := m.transcript.String()[len(before):]; !strings.Contains(out, "update available") {
		t.Errorf("check --remote should flag the outdated skill: %q", out)
	}
	before = m.transcript.String()
	m, cmd = m.runSlash("/skills check")
	if cmd != nil {
		t.Error("offline check should stay synchronous")
	}
	if out := m.transcript.String()[len(before):]; strings.Contains(out, "update available") {
		t.Errorf("offline check must not flag upstream drift: %q", out)
	}

	before = m.transcript.String()
	m, cmd = m.runSlash("/skills update --dry-run")
	if cmd == nil {
		t.Fatal("update --dry-run should run asynchronously")
	}
	m, _ = applyMsg(m, cmd())
	const preview = "--- installed/SKILL.md\n+++ staged/SKILL.md"
	if out := m.transcript.String()[len(before):]; !strings.Contains(out, "update-available") || strings.Contains(out, preview) {
		t.Errorf("dry-run output = %q", out)
	}

	before = m.transcript.String()
	m, cmd = m.runSlash("/skills update --diff movable -n")
	if cmd == nil {
		t.Fatal("update -n --diff should run asynchronously")
	}
	if out := m.transcript.String()[len(before):]; strings.Contains(out, "update-available") || strings.Contains(out, preview) {
		t.Errorf("preview appeared before the async command completed: %q", out)
	}
	m, _ = applyMsg(m, cmd())
	out := m.transcript.String()[len(before):]
	if !strings.Contains(out, "movable  update-available\nSKILL.md:\n"+preview) ||
		!strings.Contains(out, "\n- \"v1\"\n+ \"v2\"") {
		t.Errorf("dry-run --diff output = %q", out)
	}
	if got := read(installed); got != original {
		t.Errorf("dry-run modified the install: %q", got)
	}
	if got := read(skills.LockfileName); got != lock {
		t.Errorf("dry-run modified the lockfile: %q", got)
	}
	if skills.Find(m.skillTool.All, "movable") != loaded {
		t.Error("dry-run reloaded the skills registry")
	}
}

func TestSkillsSlash_UpdateDiffHelp(t *testing.T) {
	m, _ := newScopedSkillsModel(t)
	before := m.transcript.String()
	m, cmd := m.runSlash("/skills update --help")
	out := m.transcript.String()[len(before):]
	if cmd != nil || !strings.Contains(out, "usage: /skills update") || !strings.Contains(out, "[--dry-run [--diff]]") {
		t.Errorf("update --help output = %q (command pending: %v)", out, cmd != nil)
	}
}

func TestSkillsSlash_UpdateRejectsInvalidArgs(t *testing.T) {
	for _, tt := range []struct {
		args string
		want string
	}{
		{"--dryrun", `unknown flag "--dryrun"`},
		{"movable --dryrun", `unknown flag "--dryrun"`},
		{"movable -x -n", `unknown flag "-x"`},
		{"movable --force extra", `unexpected argument "extra"`},
		{"--dry-run movable extra", `unexpected argument "extra"`},
		{"movable --diff", `--diff requires --dry-run`},
	} {
		t.Run(tt.args, func(t *testing.T) {
			m, home := newScopedSkillsModel(t)
			src := writeTUISrcSkill(t, "movable", "v1")
			m, _ = m.runSlash("/skills install " + src)
			installed := filepath.Join(home, "skills", "movable", "SKILL.md")
			original, err := os.ReadFile(installed)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(src, "SKILL.md"), bytes.ReplaceAll(original, []byte("v1"), []byte("v2")), 0o600); err != nil {
				t.Fatal(err)
			}

			before := m.transcript.String()
			m, cmd := m.runSlash("/skills update " + tt.args)
			if out := m.transcript.String()[len(before):]; cmd != nil || !strings.Contains(out, tt.want) {
				t.Errorf("want %q without a pending command, got output %q (command pending: %v)", tt.want, out, cmd != nil)
			}
			data, err := os.ReadFile(installed)
			if err != nil || !bytes.Equal(data, original) {
				t.Errorf("installed skill changed after invalid update: %q (err: %v)", data, err)
			}
		})
	}
}

func TestSkillsSlash_InstallReportsScriptsAndShowDetails(t *testing.T) {
	m, _ := newScopedSkillsModel(t)
	src := writeTUISrcSkill(t, "scripted", "Body text")
	if err := os.MkdirAll(filepath.Join(src, "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "scripts", "run.sh"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	before := m.transcript.String()
	m, _ = m.runSlash("/skills install " + src)
	if out := m.transcript.String()[len(before):]; !strings.Contains(out, "scripts/run.sh") {
		t.Errorf("install should list shipped scripts: %q", out)
	}
	before = m.transcript.String()
	m, _ = m.runSlash("/skills show scripted")
	out := m.transcript.String()[len(before):]
	for _, want := range []string{"License: MIT", "Scripts: scripts/run.sh", "Body text"} {
		if !strings.Contains(out, want) {
			t.Errorf("show output missing %q: %q", want, out)
		}
	}
}

func TestSkillsPickerDoesNotCarryProjectApprovalAcrossRescan(t *testing.T) {
	m, _ := newScopedSkillsModel(t)
	withOfficialCatalogStub(t, []skills.Skill{{Name: "brainstorming", Source: skills.ScopeOfficial}})
	m, _ = m.runSlash("/skills install --project " + writeTUISrcSkill(t, "brainstorming", "approved copy"))
	if !m.skillTool.IsEnabled("brainstorming") || m.findSlash("brainstorming") == nil {
		t.Fatal("project install not active")
	}
	m.openSkillsPicker()
	p := m.skillsPicker
	p.tab = catalogTabCustom
	if rows := p.visibleRows(); len(rows) != 1 || rows[0].Source != skills.ScopeProject {
		t.Fatalf("custom rows: %+v", rows)
	}
	path := skills.Find(m.skills, "brainstorming").SourcePath
	if err := os.WriteFile(path, []byte("---\nname: brainstorming\ndescription: new description\n---\nreplacement body\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, _ = rescanLocalSkillsFromPicker(m, p)
	if p.enabled["brainstorming"] || m.skillTool.IsEnabled("brainstorming") || m.findSlash("brainstorming") != nil {
		t.Fatal("replacement inherited picker, tool, or slash activation")
	}
	m, _ = commitSkillsPicker(m, p)
	if m.skillTool.IsEnabled("brainstorming") {
		t.Fatal("closing picker approved a replacement without a toggle")
	}
}

func TestSkillsTUIUninstallPreservesUnknownConfig(t *testing.T) {
	m, _ := newScopedSkillsModel(t)
	m, _ = m.runSlash("/skills install " + writeTUISrcSkill(t, "removable", "body"))
	if !m.skillTool.IsEnabled("removable") {
		t.Fatal("fixture failed to activate")
	}
	path, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("\n[future]\noption = ['preserve-me']\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	m, _ = m.runSlash("/skills uninstall removable")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "preserve-me") || strings.Contains(string(body), "removable") || skills.Find(m.skills, "removable") != nil {
		t.Fatalf("uninstall did not cleanly preserve config: %s", body)
	}
}

func TestSkillsPickerRejectsResourceChangeBeforeCommit(t *testing.T) {
	m, _ := newScopedSkillsModel(t)
	withOfficialCatalogStub(t, nil)
	m, _ = m.runSlash("/skills install --project " + writeTUISrcSkill(t, "pending", "body"))
	m, _ = m.runSlash("/skills disable pending")
	m.openSkillsPicker()
	p := m.skillsPicker
	p.enabled["pending"] = true
	if err := os.WriteFile(filepath.Join(skills.Find(m.skills, "pending").Dir, "resource"), []byte("new bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, _ = commitSkillsPicker(m, p)
	if m.skillTool.IsEnabled("pending") || !strings.Contains(p.status, "changed on disk") {
		t.Fatalf("changed bundle should need review before enabling; status = %q", p.status)
	}
}

func TestSkillsExternalForceInstallDisablesEvenLegacyDefault(t *testing.T) {
	m, _ := newScopedSkillsModel(t)
	const name = "brainstorming"
	if err := skills.EnableDefaultOn(name); err != nil {
		t.Fatal(err)
	}
	m = reloadSkillsRegistry(m)
	if !m.skillTool.IsEnabled(name) {
		t.Fatal("fixture did not enable bundled skill")
	}
	server := newFakeCodeloadForTUI(t, map[string]string{
		"skills/brainstorming/SKILL.md": "---\nname: brainstorming\ndescription: remote replacement\n---\nNew instructions.\n",
	})
	defer server.Close()
	t.Setenv("YOTTACODE_GITHUB_CODELOAD_URL", server.URL)
	m, _ = m.runSlash("/skills install --force owner/repo/skills/brainstorming")
	if sk := skills.Find(m.skills, name); sk == nil || sk.Source != skills.ScopeUser || m.skillTool.IsEnabled(name) {
		t.Fatal("external user install inherited bundled/legacy enablement")
	}
	m, _ = m.runSlash("/skills enable " + name)
	if !m.skillTool.IsEnabled(name) {
		t.Fatal("explicit approval did not reach tool")
	}
	m, _ = m.runSlash("/skills install --force owner/repo/skills/brainstorming")
	m = reloadSkillsRegistry(m)
	if m.skillTool.IsEnabled(name) {
		t.Fatal("identical external reinstall kept approval")
	}
	m, _ = m.runSlash("/skills uninstall " + name)
	if sk := skills.Find(m.skills, name); sk == nil || sk.Source != skills.ScopeBuiltin || !m.skillTool.IsEnabled(name) {
		t.Fatal("user uninstall did not restore the separately enabled bundled skill")
	}
}
