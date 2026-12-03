package skills

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/yottadynamics/yottacode/internal/config"
)

// TestEnableDefaultOn verifies the CLI-install-enables-for-next-session
// path: adds a name, is idempotent on repeat, and merges (sorted) rather
// than clobbering an existing list. Uses a sandboxed HOME so it can never
// touch the real ~/.yottacode/config.toml.
func TestEnableDefaultOn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	if err := EnableDefaultOn("brainstorming"); err != nil {
		t.Fatalf("enable: %v", err)
	}
	cfg, err := config.LoadDefault()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got := cfg.Skills.DefaultOn; len(got) != 1 || got[0] != "brainstorming" {
		t.Fatalf("default_on = %v, want [brainstorming]", got)
	}

	// Repeat call is a no-op, not a duplicate entry.
	if err := EnableDefaultOn("brainstorming"); err != nil {
		t.Fatalf("enable (repeat): %v", err)
	}
	// A second name merges alongside the first instead of replacing it.
	if err := EnableDefaultOn("ansible-automation"); err != nil {
		t.Fatalf("enable (second name): %v", err)
	}
	cfg, err = config.LoadDefault()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	want := []string{"ansible-automation", "brainstorming"}
	got := cfg.Skills.DefaultOn
	if len(got) != len(want) {
		t.Fatalf("default_on = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("default_on = %v, want %v", got, want)
		}
	}
}

func TestDisableDefaultOn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	// Missing entry / empty config is a no-op, not an error.
	if err := DisableDefaultOn("ghost"); err != nil {
		t.Fatalf("disable (absent): %v", err)
	}
	path, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("disable (absent) should leave config missing, stat error: %v", err)
	}
	for _, n := range []string{"a-skill", "b-skill"} {
		if err := EnableDefaultOn(n); err != nil {
			t.Fatal(err)
		}
	}
	if err := DisableDefaultOn("a-skill"); err != nil {
		t.Fatalf("disable: %v", err)
	}
	cfg, err := config.LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Skills.DefaultOn; len(got) != 1 || got[0] != "b-skill" {
		t.Fatalf("default_on = %v, want [b-skill]", got)
	}
	if err := DisableDefaultOn("b-skill"); err != nil {
		t.Fatal(err)
	}
	cfg, err = config.LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Skills.DefaultOn; len(got) != 0 {
		t.Fatalf("default_on = %v, want no enabled skills", got)
	}
}

func TestDefaultOnPreservesUnrelatedSettings(t *testing.T) {
	const original = `future_top_level = "keep me"

[active]
provider = "local"
model = "test-model"

[[providers]]
name = "local"
kind = "ollama"
base_url = "http://localhost:11434"
future_provider_option = true

[providers.headers]
"X-Test" = "header"

[[providers.models]]
name = "test-model"
future_model_option = ["one", "two"]

[skills]
default_on = ["old", "keep", "old"]
future_skill_option = "keep me too"

[skills.future_nested]
threshold = 0.5

[future.options]
"quoted.key" = { value = 123, empty = [] }
inline_tables = [{ name = "one", nested = [{ value = 1 }] }, { name = "two" }]

[[future.entries]]
name = "first"
[future.entries.options]
value = true

[[future.entries]]
name = "second"
[future.entries.options]
value = false
`
	path := writeDefaultOnConfig(t, original)
	decode := func(body string) map[string]any {
		t.Helper()
		var doc map[string]any
		if _, err := toml.Decode(body, &doc); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	want := decode(original)
	wantSkills := want["skills"].(map[string]any)
	check := func(names ...any) string {
		t.Helper()
		body := readDefaultOnConfig(t, path)
		wantSkills["default_on"] = names
		if got := decode(body); !reflect.DeepEqual(got, want) {
			t.Fatalf("config after update:\n%s\nwant default_on = %v and all other settings unchanged", body, names)
		}
		return body
	}

	if err := EnableDefaultOn("old"); err != nil {
		t.Fatal(err)
	}
	if got := readDefaultOnConfig(t, path); got != original {
		t.Fatal("enabling an already-listed skill rewrote the config")
	}
	if err := EnableDefaultOn("added"); err != nil {
		t.Fatal(err)
	}
	check("added", "keep", "old", "old")
	if err := DisableDefaultOn("old"); err != nil {
		t.Fatal(err)
	}
	body := check("added", "keep")
	if err := DisableDefaultOn("old"); err != nil {
		t.Fatal(err)
	}
	if got := readDefaultOnConfig(t, path); got != body {
		t.Fatal("disabling an absent skill rewrote the config")
	}
}

func TestDefaultOnKeepsExistingKeySpelling(t *testing.T) {
	path := writeDefaultOnConfig(t, `"Skills"."Default_On" = ["keep"]`)
	if err := EnableDefaultOn("added"); err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if _, err := toml.DecodeFile(path, &doc); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"Skills": map[string]any{"Default_On": []any{"added", "keep"}}}
	if !reflect.DeepEqual(doc, want) {
		t.Fatalf("config = %#v, want %#v", doc, want)
	}
}

func TestDefaultOnRejectsInvalidConfigWithoutWriting(t *testing.T) {
	for _, original := range []string{
		"[skills\n",
		"skills = false\n",
		"[skills]\ndefault_on = [1]\n",
		"[skills]\ndefault_on = 'name'\n",
	} {
		t.Run(original, func(t *testing.T) {
			path := writeDefaultOnConfig(t, original)
			if err := EnableDefaultOn("name"); err == nil {
				t.Fatal("enable accepted invalid config")
			}
			if err := DisableDefaultOn("name"); err == nil {
				t.Fatal("disable accepted invalid config")
			}
			if got := readDefaultOnConfig(t, path); got != original {
				t.Fatalf("invalid config rewritten: %q", got)
			}
		})
	}
}

func writeDefaultOnConfig(t *testing.T, body string) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	path, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readDefaultOnConfig(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestProjectActivationBindsCheckoutDefinitionAndScope(t *testing.T) {
	home, project, other := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("YOTTACODE_HOME", home)
	const name = "brainstorming"
	source := writeSkillSrc(t, name, "same body")
	install := func(cwd string, scope Scope) Skill {
		t.Helper()
		res, err := Install(InstallOptions{Source: source, Scope: scope, Cwd: cwd})
		if err != nil {
			t.Fatal(err)
		}
		return res.Skill
	}
	user := install(project, ScopeUser)
	a := install(project, ScopeProject)
	b := install(other, ScopeProject)
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(project, alias); err != nil {
		t.Fatal(err)
	}
	if err := EnableDefaultOn(name); err != nil {
		t.Fatal(err)
	}
	load := func() config.SkillsConfig {
		t.Helper()
		prefs, err := config.LoadSkillPreferences()
		if err != nil {
			t.Fatal(err)
		}
		return prefs
	}
	builtin := *Find(LoadBuiltins(), name)
	if p := load(); IsActive(project, a, p) || !IsActive(project, user, p) || !IsActive(project, builtin, p) {
		t.Fatal("legacy names must activate only user and bundled definitions")
	}
	if err := SetActivation(alias, []ActivationChange{{Skill: &a, On: true}}); err != nil {
		t.Fatal(err)
	}
	if p := load(); !IsActive(project, a, p) || !IsActive(alias, a, p) || IsActive(other, b, p) {
		t.Fatal("approval did not follow only the canonical checkout")
	}
	if err := os.WriteFile(filepath.Join(a.Dir, "asset.txt"), []byte("added resource"), 0o600); err != nil {
		t.Fatal(err)
	}
	if IsActive(project, a, load()) {
		t.Fatal("resource change inherited approval")
	}
	if err := SetActivation(project, []ActivationChange{{Skill: &a, On: true}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.SourcePath, []byte("---\nname: brainstorming\ndescription: replacement\n---\nNew body.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	newSet, err := LoadAll(project, nil)
	if err != nil {
		t.Fatal(err)
	}
	if IsActive(project, *Find(newSet.Skills, name), load()) || IsActive(project, a, load()) {
		t.Fatal("replacement or stale definition inherited approval")
	}
}
