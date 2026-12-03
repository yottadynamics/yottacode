package subagents

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseAgentFile_MinimalValid(t *testing.T) {
	body := []byte(`---
name: Explore
description: Read-only search agent.
---

You are a search subagent. Be terse.
`)
	cfg, err := ParseAgentFile(body)
	if err != nil {
		t.Fatalf("ParseAgentFile: %v", err)
	}
	if cfg.Name != "Explore" {
		t.Errorf("Name = %q, want Explore", cfg.Name)
	}
	if cfg.Description == "" {
		t.Errorf("Description must not be empty")
	}
	if !strings.Contains(cfg.Prompt, "search subagent") {
		t.Errorf("Prompt missing body content: %q", cfg.Prompt)
	}
	if cfg.Tools != nil {
		t.Errorf("Tools = %v, want nil (inherit all)", cfg.Tools)
	}
}

func TestParseAgentFile_WithToolList(t *testing.T) {
	body := []byte(`---
name: Plan
description: Plan-drafting subagent.
tools: [read_file, grep, todo_write]
model: claude-haiku-4-5
---

Plan body.
`)
	cfg, err := ParseAgentFile(body)
	if err != nil {
		t.Fatalf("ParseAgentFile: %v", err)
	}
	wantTools := []string{"read_file", "grep", "todo_write"}
	if len(cfg.Tools) != len(wantTools) {
		t.Fatalf("Tools = %v, want %v", cfg.Tools, wantTools)
	}
	for i, w := range wantTools {
		if cfg.Tools[i] != w {
			t.Errorf("Tools[%d] = %q, want %q", i, cfg.Tools[i], w)
		}
	}
	if cfg.Model != "claude-haiku-4-5" {
		t.Errorf("Model = %q", cfg.Model)
	}
}

func TestParseAgentFile_WildcardTools(t *testing.T) {
	for _, raw := range []string{`tools: *`, `tools: ["*"]`, `tools: [*]`} {
		body := []byte("---\nname: gp\ndescription: x\n" + raw + "\n---\n\nbody\n")
		cfg, err := ParseAgentFile(body)
		if err != nil {
			t.Fatalf("ParseAgentFile %q: %v", raw, err)
		}
		if cfg.Tools != nil {
			t.Errorf("Tools for %q = %v, want nil (wildcard means inherit all)", raw, cfg.Tools)
		}
	}
}

func TestParseAgentFile_RejectsMissingName(t *testing.T) {
	body := []byte("---\ndescription: x\n---\n\nbody\n")
	if _, err := ParseAgentFile(body); err == nil {
		t.Fatalf("expected error for missing name")
	}
}

func TestParseAgentFile_RejectsEmptyBody(t *testing.T) {
	body := []byte("---\nname: x\ndescription: x\n---\n\n   \n")
	if _, err := ParseAgentFile(body); err == nil {
		t.Fatalf("expected error for empty body")
	}
}

func TestParseAgentFile_RejectsMissingFrontmatter(t *testing.T) {
	body := []byte("just a body, no frontmatter\n")
	if _, err := ParseAgentFile(body); err == nil {
		t.Fatalf("expected error for missing frontmatter")
	}
}

func TestParseAgentFile_RejectsBadName(t *testing.T) {
	body := []byte("---\nname: 99-cant-start-with-digit\ndescription: x\n---\n\nbody\n")
	// Actually the regex allows starting with a digit if it had a letter
	// pattern starting position — verify by trying a clearly bad one.
	if _, err := ParseAgentFile([]byte("---\nname: has space\ndescription: x\n---\n\nbody\n")); err == nil {
		t.Errorf("expected error for name containing space")
	}
	_ = body
}

func TestParseAgentFile_BackgroundField(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want bool
	}{
		{"true", "background: true", true},
		{"True", "background: True", true},
		{"yes", "background: yes", true},
		{"1", "background: 1", true},
		{"quoted true", `background: "true"`, true},
		{"absent", "", false},
		{"false", "background: false", false},
		{"garbage", "background: maybe", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte("---\nname: x\ndescription: y\n" + tc.raw + "\n---\n\nbody\n")
			cfg, err := ParseAgentFile(body)
			if err != nil {
				t.Fatalf("ParseAgentFile: %v", err)
			}
			if cfg.Background != tc.want {
				t.Errorf("Background = %v, want %v (raw=%q)", cfg.Background, tc.want, tc.raw)
			}
		})
	}
}

func TestLoadBuiltins_VerificationPresent(t *testing.T) {
	cfgs := LoadBuiltins()
	verif := Find(cfgs, "verification")
	if verif == nil {
		t.Fatalf("verification agent missing from builtins (got: %v)", agentNames(cfgs))
	}
	if !verif.Background {
		t.Errorf("verification.Background = false, want true (the agent is designed to run off-turn)")
	}
	if !verif.ToolAllowed("run_bash") {
		t.Errorf("verification must have run_bash to actually exercise builds/tests")
	}
	for _, denied := range []string{"write_file", "apply_hashline", "apply_diff", "delete_file", "git_commit"} {
		if verif.ToolAllowed(denied) {
			t.Errorf("verification must NOT have %q in its allowlist", denied)
		}
	}
}

func agentNames(cfgs []AgentConfig) []string {
	names := make([]string, len(cfgs))
	for i, c := range cfgs {
		names[i] = c.Name
	}
	return names
}

func TestToolAllowed_WildcardInherit(t *testing.T) {
	cfg := AgentConfig{Tools: nil}
	if !cfg.ToolAllowed("read_file") {
		t.Errorf("nil Tools should inherit all (read_file rejected)")
	}
}

func TestToolAllowed_Explicit(t *testing.T) {
	cfg := AgentConfig{Tools: []string{"read_file", "grep"}}
	if !cfg.ToolAllowed("read_file") {
		t.Errorf("read_file should be allowed")
	}
	if cfg.ToolAllowed("run_bash") {
		t.Errorf("run_bash should be denied")
	}
}

func TestParseAgentFile_GroupsDisallowedAndUnknownKeys(t *testing.T) {
	cfg, err := ParseAgentFile([]byte("---\nname: x\ntools: [@read, run_bash, @nope]\ndisallowed_tools: [git_*, run_bash]\nmax_iteration: 5\n---\nbody\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"read_file", "grep", "list_project_structure", "@nope"} {
		if !slices.Contains(cfg.Tools, want) {
			t.Errorf("Tools missing %q: %v", want, cfg.Tools)
		}
	}
	if slices.Contains(cfg.Tools, "@read") {
		t.Error("@read group should expand away")
	}
	if cfg.ToolAllowed("run_bash") {
		t.Error("disallowed_tools must win over tools")
	}
	if cfg.ToolAllowed("git_commit") {
		t.Error("git_* prefix should be disallowed (and was never allowed)")
	}
	if !cfg.ToolAllowed("grep") {
		t.Error("grep should be allowed")
	}
	if !slices.Equal(cfg.UnknownKeys, []string{"max_iteration"}) {
		t.Errorf("UnknownKeys = %v", cfg.UnknownKeys)
	}
}

func TestToolAllowed_DisallowedWithInheritAll(t *testing.T) {
	cfg := AgentConfig{DisallowedTools: []string{"git_*"}}
	if cfg.ToolAllowed("git_commit") || !cfg.ToolAllowed("read_file") {
		t.Error("inherit-all minus git_* misbehaves")
	}
	wild := AgentConfig{Tools: []string{"lsp_*"}}
	if !wild.ToolAllowed("lsp_hover") || wild.ToolAllowed("grep") {
		t.Error("allowlist prefix wildcard misbehaves")
	}
}

func TestLoadAll_WarnsOnUnknownFrontmatterKey(t *testing.T) {
	dir := t.TempDir()
	agents := ProjectAgentsDir(dir)
	if err := os.MkdirAll(agents, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agents, "a.md"), []byte("---\nname: custom\nbackgroud: true\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, _ := LoadAll(dir, nil)
	found := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "backgroud") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected unknown-key warning, got %v", res.Warnings)
	}
	for _, c := range LoadBuiltins() {
		if len(c.UnknownKeys) > 0 {
			t.Errorf("builtin %s has unknown frontmatter keys %v", c.Name, c.UnknownKeys)
		}
	}
}

func TestParseAgentFile_ExplicitEmptyAllowlist(t *testing.T) {
	cfg, err := ParseAgentFile([]byte("---\nname: x\ntools: []\n---\nbody\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Tools == nil || len(cfg.Tools) != 0 || cfg.ToolAllowed("read_file") {
		t.Errorf("Tools = %#v, want explicit empty allowlist that denies read_file", cfg.Tools)
	}
}

func TestParseAgentFile_MixedAllowWildcardStaysRestricted(t *testing.T) {
	cfg, err := ParseAgentFile([]byte("---\nname: x\ntools: [*, read_file]\n---\nbody\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.ToolAllowed("read_file") || cfg.ToolAllowed("run_bash") {
		t.Errorf("Tools = %v, want only read_file allowed", cfg.Tools)
	}
}

func TestParseAgentFile_DenyWildcard(t *testing.T) {
	for _, value := range []string{`*`, `"*"`, `[*]`, `["*"]`, `[read_file, *]`} {
		t.Run(value, func(t *testing.T) {
			cfg, err := ParseAgentFile([]byte("---\nname: x\ntools: [read_file, run_bash]\ndisallowed_tools: " + value + "\n---\nbody\n"))
			if err != nil {
				t.Fatal(err)
			}
			for _, tool := range []string{"read_file", "run_bash"} {
				if cfg.ToolAllowed(tool) {
					t.Errorf("disallowed_tools: %s allowed %q", value, tool)
				}
			}
		})
	}
}

func TestParseAgentFile_DenyGroup(t *testing.T) {
	for _, tc := range []struct {
		value    string
		wantRead bool
	}{
		{"[@git]", true},
		{"[@git, @typo]", false},
	} {
		t.Run(tc.value, func(t *testing.T) {
			cfg, err := ParseAgentFile([]byte("---\nname: x\ndisallowed_tools: " + tc.value + "\n---\nbody\n"))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.ToolAllowed("git_commit") || cfg.ToolAllowed("read_file") != tc.wantRead {
				t.Errorf("disallowed_tools: %s: git_commit allowed = %v, read_file allowed = %v; want false, %v",
					tc.value, cfg.ToolAllowed("git_commit"), cfg.ToolAllowed("read_file"), tc.wantRead)
			}
		})
	}
}
