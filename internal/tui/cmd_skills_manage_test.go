package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yottadynamics/yottacode/internal/agent"
	"github.com/yottadynamics/yottacode/internal/config"
	"github.com/yottadynamics/yottacode/internal/skills"
)

// TestSkillsSlash_EnableDisable covers the picker-free enablement path:
// /skills enable flips the live SkillTool and persists to default_on,
// /skills disable undoes both, and an unknown name is rejected without
// touching config.
func TestSkillsSlash_EnableDisable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("YOTTACODE_HOME", home)
	t.Setenv("HOME", home)

	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"), []byte(sampleSkillBody), 0o600); err != nil {
		t.Fatal(err)
	}
	m := newTestModel(t)
	m.skillTool = &agent.SkillTool{All: nil}
	m.skillTool.SetEnabled(map[string]bool{})
	m, _ = m.runSlash("/skills install " + src)
	// Start from a known-off state regardless of install auto-enable.
	m, _ = m.runSlash("/skills disable slash-sample")
	if m.skillTool.IsEnabled("slash-sample") {
		t.Fatal("disable did not turn the skill off for the session")
	}

	m, _ = m.runSlash("/skills enable slash-sample")
	if !m.skillTool.IsEnabled("slash-sample") {
		t.Fatal("enable did not turn the skill on for the session")
	}
	cfg, err := config.LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	if !skills.IsActive(m.cwd, *skills.Find(m.skillTool.All, "slash-sample"), cfg.Skills) {
		t.Fatalf("enable did not persist approval: %+v", cfg.Skills)
	}

	m, _ = m.runSlash("/skills disable slash-sample")
	cfg, _ = config.LoadDefault()
	if skills.IsActive(m.cwd, *skills.Find(m.skillTool.All, "slash-sample"), cfg.Skills) {
		t.Fatalf("disable did not revoke approval: %+v", cfg.Skills)
	}

	before := m.transcript.String()
	m, _ = m.runSlash("/skills enable no-such-skill")
	if !strings.Contains(m.transcript.String()[len(before):], "no skill named no-such-skill") {
		t.Error("expected unknown-skill error")
	}
	cfg, _ = config.LoadDefault()
	if slices.Contains(cfg.Skills.DefaultOn, "no-such-skill") {
		t.Error("unknown name must not be persisted")
	}
}

// TestSkillsSlash_NewAndValidate scaffolds a skill from the TUI, confirms the
// registry picks it up, and checks validate reports ok / a parse error.
func TestSkillsSlash_NewAndValidate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("YOTTACODE_HOME", home)
	t.Setenv("HOME", home)

	m := newTestModel(t)
	m.skillTool = &agent.SkillTool{All: nil}

	m, _ = m.runSlash("/skills new my-new-skill")
	if skills.Find(m.skillTool.All, "my-new-skill") == nil {
		t.Fatal("new did not register the scaffolded skill")
	}
	dir := filepath.Join(home, "skills", "my-new-skill")

	before := m.transcript.String()
	m, _ = m.runSlash("/skills validate " + dir)
	if !strings.Contains(m.transcript.String()[len(before):], ": ok (my-new-skill") {
		t.Errorf("expected ok; got %q", m.transcript.String()[len(before):])
	}

	bad := filepath.Join(t.TempDir(), "SKILL.md")
	if err := os.WriteFile(bad, []byte("no frontmatter"), 0o600); err != nil {
		t.Fatal(err)
	}
	before = m.transcript.String()
	m, _ = m.runSlash("/skills validate " + bad)
	if !strings.Contains(m.transcript.String()[len(before):], "missing frontmatter") {
		t.Errorf("expected parse error; got %q", m.transcript.String()[len(before):])
	}

	before = m.transcript.String()
	m, _ = m.runSlash("/skills new My_Bad")
	if !strings.Contains(m.transcript.String()[len(before):], "invalid slug") {
		t.Error("expected invalid-slug error")
	}
}

// The unknown-subcommand hint must list every subcommand the dispatcher
// accepts, so users can discover them from a typo.
func TestSkillsSlash_UnknownSubcommandListsAll(t *testing.T) {
	m := newTestModel(t)
	m.skillTool = &agent.SkillTool{All: nil}
	before := m.transcript.String()
	m, _ = m.runSlash("/skills nope")
	out := m.transcript.String()[len(before):]
	for _, want := range []string{"list", "catalog refresh", "enable", "disable", "new", "validate"} {
		if !strings.Contains(out, want) {
			t.Errorf("hint missing %q: %s", want, out)
		}
	}
}
