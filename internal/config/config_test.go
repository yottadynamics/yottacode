package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yottadynamics/yottacode/internal/tui/themes"
)

func TestDefault_IsValid(t *testing.T) {
	if err := Validate(Default()); err != nil {
		t.Fatalf("Default config should validate: %v", err)
	}
}

func TestDefaultsTOML_RoundTripsToDefault(t *testing.T) {
	// Writing the documented defaults to disk and reading them back
	// should reproduce Default() exactly. This guards against the
	// docstring drifting from the in-memory defaults.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(DefaultsTOML), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Default()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Load(DefaultsTOML) = %+v, want %+v", got, want)
	}
}

func TestLoad_MissingFileReturnsDefaults(t *testing.T) {
	dir := t.TempDir()
	cfg, err := Load(filepath.Join(dir, "does-not-exist.toml"))
	if err != nil {
		t.Fatalf("missing file should be soft, got %v", err)
	}
	if !reflect.DeepEqual(cfg, Default()) {
		t.Errorf("missing file should return defaults; got %+v", cfg)
	}
}

func TestDefault_SandboxUsesNamedDefaultImage(t *testing.T) {
	if got := Default().Sandbox.Image; got != DefaultSandboxImage {
		t.Fatalf("Default().Sandbox.Image = %q, want %q", got, DefaultSandboxImage)
	}
	if got := Default().Sandbox.DocumentsImage; got != DefaultSandboxDocumentsImage {
		t.Fatalf("Default().Sandbox.DocumentsImage = %q, want %q", got, DefaultSandboxDocumentsImage)
	}
	if !strings.Contains(DefaultSandboxImage, "yottacode-sandbox") {
		t.Fatalf("DefaultSandboxImage = %q, want official yottacode sandbox image", DefaultSandboxImage)
	}
}

func TestDefault_SandboxUsesHostNetwork(t *testing.T) {
	// Host networking is the intentional default: it shares the host's network
	// stack directly, so whatever network-layer policy the host/organization
	// already enforces (transparent proxy, firewall) already covers sandboxed
	// commands for free. An in-house egress allowlist was considered and
	// declined for exactly this reason (see roadmap/sandbox-podman.md).
	if got := Default().Sandbox.Network; got != "host" {
		t.Fatalf("Default().Sandbox.Network = %q, want host", got)
	}
}

func TestDefault_SandboxUsesNamedDiskQuota(t *testing.T) {
	if got := Default().Sandbox.Disk; got != DefaultSandboxDisk {
		t.Fatalf("Default().Sandbox.Disk = %d, want %d", got, DefaultSandboxDisk)
	}
}

func TestLoad_RejectsNegativeSandboxDisk(t *testing.T) {
	src := `[sandbox]
backend = "podman"
disk = -1
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatal("expected negative sandbox.disk to fail")
	}
	if !strings.Contains(err.Error(), "sandbox.disk") {
		t.Fatalf("error should mention sandbox.disk, got %v", err)
	}
}

func TestDefault_SandboxUsesDefaultDNS(t *testing.T) {
	if !reflect.DeepEqual(Default().Sandbox.DNS, DefaultSandboxDNS) {
		t.Fatalf("Default().Sandbox.DNS = %v, want %v", Default().Sandbox.DNS, DefaultSandboxDNS)
	}
}

func TestLoad_SandboxDNS(t *testing.T) {
	src := `[sandbox]
backend = "podman"
dns = ["1.1.1.1", "2606:4700:4700::1111"]
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := []string{"1.1.1.1", "2606:4700:4700::1111"}
	if !reflect.DeepEqual(cfg.Sandbox.DNS, want) {
		t.Fatalf("Sandbox.DNS = %v, want %v", cfg.Sandbox.DNS, want)
	}
}

func TestLoad_RejectsInvalidSandboxDNS(t *testing.T) {
	for _, dns := range []string{"", "localhost", "1.2.3.999"} {
		src := `[sandbox]
backend = "podman"
dns = ["` + dns + `"]
`
		_, err := Load(writeFile(t, src))
		if err == nil {
			t.Fatalf("expected invalid sandbox.dns %q to fail", dns)
		}
		if !strings.Contains(err.Error(), "sandbox.dns") {
			t.Fatalf("error should mention sandbox.dns, got %v", err)
		}
	}
}

func TestLoad_SandboxEnvPassthrough(t *testing.T) {
	src := `[sandbox]
backend = "podman"
env_passthrough = ["GITHUB_TOKEN", "NPM_TOKEN"]
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := []string{"GITHUB_TOKEN", "NPM_TOKEN"}
	if !reflect.DeepEqual(cfg.Sandbox.EnvPassthrough, want) {
		t.Fatalf("Sandbox.EnvPassthrough = %v, want %v", cfg.Sandbox.EnvPassthrough, want)
	}
}

// TestLoad_RejectsInvalidSandboxEnvPassthrough guards a real injection
// surface, not just cosmetic validation: internal/sandbox's exec wrapper
// interpolates each name directly into a shell script to re-expose a
// mounted podman secret as an env var (see config.validEnvVarName's doc
// comment), so a name outside the bare POSIX env-var shape must be
// rejected at config load rather than reaching that interpolation.
func TestLoad_RejectsInvalidSandboxEnvPassthrough(t *testing.T) {
	for _, name := range []string{"", "FOO BAR", "FOO=BAR", "FOO;rm -rf /", "1FOO", "FOO-BAR"} {
		src := `[sandbox]
backend = "podman"
env_passthrough = ["` + strings.ReplaceAll(name, `"`, `\"`) + `"]
`
		_, err := Load(writeFile(t, src))
		if err == nil {
			t.Fatalf("expected invalid sandbox.env_passthrough entry %q to fail", name)
		}
		if !strings.Contains(err.Error(), "sandbox.env_passthrough") {
			t.Fatalf("error should mention sandbox.env_passthrough, got %v", err)
		}
	}
}

func TestLoad_AppliesOverrides(t *testing.T) {
	src := `
[context]
warn_threshold = 0.5
auto_threshold = 0.9
	compaction_threshold = 0.6
	compaction_target_ratio = 0.25

[retrieval]
top_k = 5
`
	path := writeFile(t, src)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Context.WarnThreshold != 0.5 {
		t.Errorf("warn = %.2f, want 0.5", cfg.Context.WarnThreshold)
	}
	if cfg.Context.AutoThreshold != 0.9 {
		t.Errorf("auto = %.2f, want 0.9", cfg.Context.AutoThreshold)
	}
	if cfg.Context.CompactionThreshold != 0.6 {
		t.Errorf("compaction = %.2f, want 0.6", cfg.Context.CompactionThreshold)
	}
	if cfg.Context.CompactionTargetRatio != 0.25 {
		t.Errorf("target_ratio = %.2f, want 0.25", cfg.Context.CompactionTargetRatio)
	}
	if cfg.Retrieval.TopK != 5 {
		t.Errorf("top_k = %d, want 5", cfg.Retrieval.TopK)
	}
}

// TestLoad_SandboxRejectsMissingResourceLimits pins the sandbox's resource
// contract: enabling podman without concrete cgroup limits must fail at config
// load, not reach NewPodmanSandbox as --memory= / --cpus=0 / --pids-limit=0.
func TestLoad_SandboxRejectsMissingResourceLimits(t *testing.T) {
	for _, src := range []string{
		`[sandbox]
backend = "podman"
memory = ""`,
		`[sandbox]
backend = "podman"
cpus = 0`,
		`[sandbox]
backend = "podman"
pids_limit = 0`,
		`[sandbox]
backend = "podman"
documents_image = ""`,
	} {
		if _, err := Load(writeFile(t, src)); err == nil {
			t.Fatalf("expected podman sandbox with missing/zero limit to fail load: %s", src)
		}
	}
}

func TestLoad_RejectsOutOfRangeThreshold(t *testing.T) {
	src := `[context]
warn_threshold = 1.5
auto_threshold = 0.9`
	path := writeFile(t, src)
	_, err := Load(path)
	if err == nil {
		t.Fatalf("expected error for out-of-range threshold; got nil")
	}
	if !strings.Contains(err.Error(), "out of range") {
		t.Errorf("error should mention out of range; got %q", err)
	}
}

// TestLoad_ParsesSkillsDefaultOn locks the [skills] block schema.
// Without this test, a TOML-tag typo on DefaultOn would silently
// keep the field empty and the seeding logic in tui/run.go would
// quietly fall back to the default-off behavior — undetectable from
// the outside.
func TestLoad_ParsesSkillsDefaultOn(t *testing.T) {
	src := `
[skills]
default_on = ["test-driven-development", "diagnose"]
`
	path := writeFile(t, src)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	got := cfg.Skills.DefaultOn
	want := []string{"test-driven-development", "diagnose"}
	if len(got) != len(want) {
		t.Fatalf("default_on = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestLoad_RejectsWarnAboveAuto(t *testing.T) {
	src := `[context]
warn_threshold = 0.9
auto_threshold = 0.7`
	path := writeFile(t, src)
	_, err := Load(path)
	if err == nil {
		t.Fatalf("expected error when warn > auto")
	}
}

// TestLoad_CompactionThresholdIsParsedButUnvalidated pins the deliberate
// backward-compat shape of ContextConfig.CompactionThreshold: the in-loop
// compaction trigger is now derived automatically from auto_threshold (see
// tui.deriveCompactionThreshold) rather than exposed as its own knob — the
// right absolute value depends on per-model window accuracy and per-session
// tool-schema overhead, neither visible to a user. The key stays parseable,
// including values the old range check would have rejected (e.g. 1.2), so
// an existing config.toml that still sets it doesn't hard-fail on load;
// nothing reads the parsed value.
func TestLoad_CompactionThresholdIsParsedButUnvalidated(t *testing.T) {
	for _, src := range []string{
		`[context]
warn_threshold = 0.5
auto_threshold = 0.85
compaction_threshold = 0.70`,
		`[context]
warn_threshold = 0.5
auto_threshold = 0.85
compaction_threshold = 0.90`,
		`[context]
warn_threshold = 0.5
auto_threshold = 0.85
compaction_threshold = 1.2`,
		`[context]
warn_threshold = 0.5
auto_threshold = 0.85
compaction_threshold = -1`,
	} {
		if _, err := Load(writeFile(t, src)); err != nil {
			t.Errorf("unexpected error for legacy compaction_threshold value: %v\nsrc:\n%s", err, src)
		}
	}
}

func TestLoad_RejectsOutOfRangeCompactionTargetRatio(t *testing.T) {
	src := `[context]
warn_threshold = 0.5
auto_threshold = 0.85
compaction_target_ratio = 0.90`
	if _, err := Load(writeFile(t, src)); err == nil {
		t.Fatal("expected error for out-of-range compaction_target_ratio")
	}
}

func TestLoad_UnknownKeyErrors(t *testing.T) {
	src := `[context]
mystery_key = 1`
	path := writeFile(t, src)
	_, err := Load(path)
	if err == nil {
		t.Fatalf("expected error for unknown key")
	}
	if !strings.Contains(err.Error(), "mystery_key") {
		t.Errorf("error should mention the unknown key; got %q", err)
	}
}

func TestLoad_UnknownSectionErrors(t *testing.T) {
	src := `[wrong_section]
foo = 1`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatalf("expected error for unknown section")
	}
}

func TestLoad_AcceptsCommentsAndBlankLines(t *testing.T) {
	src := `
# top-level comment
[context]
# inline section
warn_threshold = 0.4   # trailing comment
auto_threshold = 0.8
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Context.WarnThreshold != 0.4 {
		t.Errorf("warn = %.2f, want 0.4", cfg.Context.WarnThreshold)
	}
}

func TestEnsureDefault_CreatesFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	out, err := EnsureDefault(path)
	if err != nil {
		t.Fatalf("EnsureDefault: %v", err)
	}
	if out != path {
		t.Errorf("EnsureDefault returned %q, want %q", out, path)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(body), "warn_threshold") {
		t.Errorf("default file should contain documented keys; got %q", string(body))
	}
}

func TestEnsureDefault_DoesNotOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	original := "# my custom file\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := EnsureDefault(path); err != nil {
		t.Fatalf("EnsureDefault: %v", err)
	}
	body, _ := os.ReadFile(path)
	if string(body) != original {
		t.Errorf("EnsureDefault should not overwrite existing file; got %q", string(body))
	}
}

func TestLoad_AppliesRetrievalOverrides(t *testing.T) {
	src := `
[retrieval]
enabled = false
top_k = 25
min_score = 0.15
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Retrieval.Enabled {
		t.Errorf("retrieval.enabled = true, want false")
	}
	if cfg.Retrieval.TopK != 25 {
		t.Errorf("retrieval.top_k = %d, want 25", cfg.Retrieval.TopK)
	}
	if cfg.Retrieval.MinScore != 0.15 {
		t.Errorf("retrieval.min_score = %.3f, want 0.15", cfg.Retrieval.MinScore)
	}
}

func TestLoad_RejectsOutOfRangeRetrievalMinScore(t *testing.T) {
	src := `[retrieval]
min_score = 1.5`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatalf("expected error for retrieval.min_score > 1")
	}
	if !strings.Contains(err.Error(), "min_score") {
		t.Errorf("error should mention min_score; got %q", err)
	}
}

func TestRetrieval_SemanticWeightDefaultAndOverride(t *testing.T) {
	// Default is 0.4 (the 60/40 BM25/cosine split).
	if got := Default().Retrieval.SemanticWeight; got != 0.4 {
		t.Errorf("Default semantic_weight = %.3f, want 0.4", got)
	}
	// Unset in config → keeps the default (Load decodes onto Default()).
	cfg, err := Load(writeFile(t, "[retrieval]\ntop_k = 5\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Retrieval.SemanticWeight != 0.4 {
		t.Errorf("unset semantic_weight = %.3f, want default 0.4", cfg.Retrieval.SemanticWeight)
	}
	// Explicitly set 0.0 (pure BM25) → applied, NOT treated as unset.
	cfg, err = Load(writeFile(t, "[retrieval]\nsemantic_weight = 0.0\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Retrieval.SemanticWeight != 0.0 {
		t.Errorf("explicit semantic_weight=0.0 = %.3f, want 0.0", cfg.Retrieval.SemanticWeight)
	}
}

func TestLoad_RejectsOutOfRangeSemanticWeight(t *testing.T) {
	_, err := Load(writeFile(t, "[retrieval]\nsemantic_weight = 1.5\n"))
	if err == nil {
		t.Fatalf("expected error for retrieval.semantic_weight > 1")
	}
	if !strings.Contains(err.Error(), "semantic_weight") {
		t.Errorf("error should mention semantic_weight; got %q", err)
	}
}

func TestLoad_RejectsNegativeTopK(t *testing.T) {
	src := `[retrieval]
top_k = -1`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatalf("expected error for negative top_k")
	}
}

func TestSessionRecall_Defaults(t *testing.T) {
	sr := Default().Retrieval.SessionRecall
	if !sr.Auto {
		t.Error("session_recall.auto default = false, want true (on with opt-out)")
	}
	if sr.Scope != "project" {
		t.Errorf("session_recall.scope default = %q, want project", sr.Scope)
	}
	if sr.TopK != 3 || sr.MinScore != 0.6 || sr.MaxBytes != 2000 {
		t.Errorf("session_recall defaults = {TopK:%d MinScore:%.2f MaxBytes:%d}, want {3 0.6 2000}",
			sr.TopK, sr.MinScore, sr.MaxBytes)
	}
	// The documented embedded config must parse and preserve the defaults.
	cfg, err := Load(writeFile(t, DefaultsTOML))
	if err != nil {
		t.Fatalf("Load(DefaultsTOML): %v", err)
	}
	if !cfg.Retrieval.SessionRecall.Auto || cfg.Retrieval.SessionRecall.Scope != "project" {
		t.Errorf("DefaultsTOML session_recall = %+v, want auto+project", cfg.Retrieval.SessionRecall)
	}
}

func TestSessionRecall_EmptyScopeDefaultsAndExplicitAuto(t *testing.T) {
	// Section present without scope → coerced to project.
	cfg, err := Load(writeFile(t, "[retrieval.session_recall]\ntop_k = 5\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Retrieval.SessionRecall.Scope != "project" {
		t.Errorf("empty scope = %q, want project", cfg.Retrieval.SessionRecall.Scope)
	}
	// Explicit auto=false is honored (not treated as unset).
	cfg, err = Load(writeFile(t, "[retrieval.session_recall]\nauto = false\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Retrieval.SessionRecall.Auto {
		t.Error("explicit auto=false not honored")
	}
}

func TestSessionRecall_RejectsBadScopeAndMinScore(t *testing.T) {
	if _, err := Load(writeFile(t, "[retrieval.session_recall]\nscope = \"galaxy\"\n")); err == nil {
		t.Error("expected error for invalid session_recall.scope")
	}
	if _, err := Load(writeFile(t, "[retrieval.session_recall]\nmin_score = 1.5\n")); err == nil {
		t.Error("expected error for out-of-range session_recall.min_score")
	}
}

func TestLoad_ParsesProvidersWithModels(t *testing.T) {
	src := `
[active]
provider = "anthropic"
model    = "claude-sonnet-4-6"

[[providers]]
name          = "anthropic"
kind          = "anthropic"
base_url      = "https://api.anthropic.com"
api_key_env   = "ANTHROPIC_API_KEY"
default_model = "claude-sonnet-4-6"

  [[providers.models]]
  name           = "claude-opus-4-7"
  tier           = "expensive"
  context_window = 200000

  [[providers.models]]
  name = "claude-sonnet-4-6"
  tier = "balanced"

[[providers]]
name = "ollama"
kind = "ollama"
base_url = "http://localhost:11434/v1"

  [[providers.models]]
  name = "llama3.1:8b"
  tier = "cheap"
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Providers) != 2 {
		t.Fatalf("want 2 providers, got %d", len(cfg.Providers))
	}
	a := cfg.Providers[0]
	if a.Name != "anthropic" || a.Kind != "anthropic" {
		t.Errorf("first provider = %+v", a)
	}
	if len(a.Models) != 2 {
		t.Errorf("want 2 anthropic models, got %d", len(a.Models))
	}
	if a.Models[0].Tier != "expensive" || a.Models[0].ContextWindow != 200000 {
		t.Errorf("opus tier/window = %+v", a.Models[0])
	}
	if cfg.Active.Provider != "anthropic" || cfg.Active.Model != "claude-sonnet-4-6" {
		t.Errorf("active = %+v", cfg.Active)
	}
	if p := cfg.FindProvider("ollama"); p == nil || p.Models[0].Name != "llama3.1:8b" {
		t.Errorf("FindProvider(ollama) = %+v", p)
	}
}

func TestLoad_ParsesAndValidatesProviderHeaders(t *testing.T) {
	src := `
[[providers]]
name = "openrouter"
kind = "openai-compatible"
base_url = "https://openrouter.ai/api/v1"
[providers.headers]
HTTP-Referer = "https://yottacode.ai"
X-OpenRouter-Title = "yottacode"
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Providers[0].Headers["HTTP-Referer"]; got != "https://yottacode.ai" {
		t.Fatalf("HTTP-Referer = %q", got)
	}

	for _, tc := range []struct {
		name  string
		value string
		want  string
	}{
		{name: "blank name", value: "ok", want: "header name is required"},
		{name: "invalid name", value: "ok", want: "invalid header name"},
		{name: "invalid value", value: "line\nbreak", want: "invalid value"},
		{name: "duplicate name", value: "ok", want: "duplicate header names"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg.Providers[0].Headers = map[string]string{" ": tc.value}
			if tc.name == "invalid name" {
				cfg.Providers[0].Headers = map[string]string{"Bad Header": tc.value}
			}
			if tc.name == "invalid value" {
				cfg.Providers[0].Headers = map[string]string{"X-Test": tc.value}
			}
			if tc.name == "duplicate name" {
				cfg.Providers[0].Headers = map[string]string{"X-Test": tc.value, "x-test": tc.value}
			}
			if err := Validate(cfg); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestProviderKindForModel(t *testing.T) {
	cfg := Config{
		Active: Active{Provider: "codex"},
		Providers: []Provider{
			// Namesake collision: the API-key provider also lists the
			// active provider's model.
			{Name: "api-openai", Kind: "openai", Models: []Model{{Name: "gpt-5.5"}}},
			{Name: "codex", Kind: "openai-auth", DefaultModel: "gpt-5.5"},
			{Name: "local", Kind: "ollama", DefaultModel: "qwen3.5:9b"},
		},
	}

	// The active provider wins the namesake collision.
	if got := cfg.ProviderKindForModel("gpt-5.5"); got != "openai-auth" {
		t.Errorf("collision: got %q, want openai-auth", got)
	}
	// A non-active provider that explicitly names the model.
	if got := cfg.ProviderKindForModel("qwen3.5:9b"); got != "ollama" {
		t.Errorf("listed elsewhere: got %q, want ollama", got)
	}
	// A model no entry names (openai-auth's scanned set, ollama's local
	// tags) falls back to the active provider's kind.
	if got := cfg.ProviderKindForModel("gpt-5.4-mini"); got != "openai-auth" {
		t.Errorf("unlisted: got %q, want active kind openai-auth", got)
	}
	if got := cfg.ProviderKindForModel(""); got != "" {
		t.Errorf("empty model: got %q, want empty", got)
	}

	// Without an active provider there is no fallback kind.
	cfg.Active.Provider = ""
	if got := cfg.ProviderKindForModel("gpt-5.4-mini"); got != "" {
		t.Errorf("no active provider: got %q, want empty", got)
	}
	// …but explicit listings still resolve.
	if got := cfg.ProviderKindForModel("gpt-5.5"); got != "openai" {
		t.Errorf("no active provider, listed: got %q, want openai", got)
	}
}

func TestContextWindowOverride(t *testing.T) {
	cfg := Config{
		Active: Active{Provider: "primary"},
		Providers: []Provider{
			{
				Name: "primary",
				Models: []Model{
					{Name: "deepseek-v4-flash", ContextWindow: 128_000},
					{Name: "no-window-model"}, // ContextWindow defaults to 0
				},
			},
			{
				Name: "secondary",
				Models: []Model{
					// Name collision with the active provider — the active
					// provider's entry must win.
					{Name: "deepseek-v4-flash", ContextWindow: 64_000},
					{Name: "other-model", ContextWindow: 32_000},
				},
			},
		},
	}

	cases := []struct {
		model string
		want  int
	}{
		{"deepseek-v4-flash", 128_000}, // active provider wins on collision
		{"other-model", 32_000},        // only under a non-active provider, still resolves
		{"no-window-model", 0},         // listed but context_window unset
		{"nonexistent", 0},             // not listed anywhere
		{"", 0},                        // empty model name
	}
	for _, c := range cases {
		if got := cfg.ContextWindowOverride(c.model); got != c.want {
			t.Errorf("ContextWindowOverride(%q) = %d, want %d", c.model, got, c.want)
		}
	}
}

func TestLoad_RejectsInlineAPIKey(t *testing.T) {
	src := `
[[providers]]
name = "anthropic"
kind = "anthropic"
base_url = "https://api.anthropic.com"
api_key = "sk-ant-DO-NOT-DO-THIS"
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatalf("expected refusal of inline api_key")
	}
	if !strings.Contains(err.Error(), "api_key") || !strings.Contains(err.Error(), ".env") {
		t.Errorf("error should point at api_key + .env, got %q", err)
	}
}

func TestLoad_RejectsInvalidTier(t *testing.T) {
	src := `
[[providers]]
name = "anthropic"
kind = "anthropic"
base_url = "https://api.anthropic.com"

  [[providers.models]]
  name = "claude-opus-4-7"
  tier = "premium"
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatalf("expected error for invalid tier")
	}
	if !strings.Contains(err.Error(), "tier") {
		t.Errorf("error should mention tier, got %q", err)
	}
}

func TestLoad_RejectsInvalidKind(t *testing.T) {
	src := `
[[providers]]
name = "weird"
kind = "made-up"
base_url = "https://example.com"
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatalf("expected error for invalid kind")
	}
}

func TestLoad_RejectsActiveProviderNotConfigured(t *testing.T) {
	src := `
[active]
provider = "ghost"

[[providers]]
name = "anthropic"
kind = "anthropic"
base_url = "https://api.anthropic.com"
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatalf("expected error when active.provider points to nothing")
	}
	if !strings.Contains(err.Error(), "ghost") {
		t.Errorf("error should mention the missing name, got %q", err)
	}
}

// Legacy single-`model` configs must keep working: after Load, both
// Active.Model and Active.DefaultModel reflect the same value so
// existing callers (cli.Resolve, tui /model handler) read the right
// thing without migration.
func TestLoad_LegacyActiveModelAliasesIntoDefaultModel(t *testing.T) {
	src := `
[active]
provider = "anthropic"
model    = "claude-sonnet-4-6"

[[providers]]
name = "anthropic"
kind = "anthropic"
base_url = "https://api.anthropic.com"

  [[providers.models]]
  name = "claude-sonnet-4-6"
  tier = "balanced"
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Active.Model != "claude-sonnet-4-6" || cfg.Active.DefaultModel != "claude-sonnet-4-6" {
		t.Errorf("Active = %+v; want both Model and DefaultModel = claude-sonnet-4-6", cfg.Active)
	}
}

// New configs should set default_model directly. Active.Model still
// mirrors it post-normalize so older readers see the same value.
func TestLoad_NewActiveDefaultModelNormalizes(t *testing.T) {
	src := `
[active]
provider      = "anthropic"
default_model = "claude-sonnet-4-6"

[[providers]]
name = "anthropic"
kind = "anthropic"
base_url = "https://api.anthropic.com"

  [[providers.models]]
  name = "claude-sonnet-4-6"
  tier = "balanced"
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Active.DefaultModel != "claude-sonnet-4-6" {
		t.Errorf("DefaultModel = %q; want claude-sonnet-4-6", cfg.Active.DefaultModel)
	}
	if cfg.Active.Model != cfg.Active.DefaultModel {
		t.Errorf("Active.Model %q should mirror DefaultModel %q", cfg.Active.Model, cfg.Active.DefaultModel)
	}
}

// When both keys are set on disk, default_model wins — that's the
// migration path: the user has moved to the new key and the legacy
// `model` line is stale.
func TestLoad_BothActiveKeysPreferDefaultModel(t *testing.T) {
	src := `
[active]
provider      = "anthropic"
model         = "stale-name"
default_model = "claude-sonnet-4-6"

[[providers]]
name = "anthropic"
kind = "anthropic"
base_url = "https://api.anthropic.com"

  [[providers.models]]
  name = "claude-sonnet-4-6"
  tier = "balanced"
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Active.DefaultModel != "claude-sonnet-4-6" || cfg.Active.Model != "claude-sonnet-4-6" {
		t.Errorf("default_model should win; Active = %+v", cfg.Active)
	}
}

// Free-form providers (Models[] empty — Ollama, NVIDIA NIM, custom
// proxies) skip the catalog membership check. The catalog gets filled
// by live /models fetch at runtime, so a config-time strict check
// would refuse otherwise-valid setups.
func TestLoad_AcceptsFreeFormProviderWithUnknownActiveModel(t *testing.T) {
	src := `
[active]
provider      = "ollama"
default_model = "llama3.1:8b"

[[providers]]
name = "ollama"
kind = "ollama"
base_url = "http://localhost:11434/v1"
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Active.DefaultModel != "llama3.1:8b" {
		t.Errorf("free-form default_model dropped; Active = %+v", cfg.Active)
	}
}

// Free-form providers (NVIDIA NIM, Ollama, custom proxies) carry no
// up-front catalog. The user can still set a default_model — the
// runtime fills the catalog via /v1/models or /api/tags. A strict
// membership check at load time would refuse otherwise-valid setups
// (this caused the "default_model 'X' is not in models" error users
// hit when adding NVIDIA NIM via the picker).
func TestLoad_AcceptsFreeFormProviderDefaultModelWithEmptyCatalog(t *testing.T) {
	src := `
[[providers]]
name = "nvidia-nim"
kind = "openai-compatible"
base_url = "https://integrate.api.nvidia.com/v1"
api_key_env = "NVIDIA_API_KEY"
default_model = "nvidia/nemotron-3-super-120b-a12b"
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	p := cfg.FindProvider("nvidia-nim")
	if p == nil || p.DefaultModel != "nvidia/nemotron-3-super-120b-a12b" {
		t.Errorf("expected free-form default_model preserved; got %+v", p)
	}
}

func TestLoad_AcceptsAccountDiscoveredDefaultOutsideStaleConfigCatalog(t *testing.T) {
	for _, kind := range []string{"openai-auth", "copilot"} {
		t.Run(kind, func(t *testing.T) {
			src := fmt.Sprintf(`
[active]
provider = %q
default_model = "newly-discovered-model"

[[providers]]
name = %q
kind = %q
base_url = "https://example.test"
default_model = "old-model"

  [[providers.models]]
  name = "old-model"
`, kind, kind, kind)
			cfg, err := Load(writeFile(t, src))
			if err != nil {
				t.Fatalf("Load should trust the account auth cache over stale config models: %v", err)
			}
			if cfg.Active.DefaultModel != "newly-discovered-model" {
				t.Fatalf("Active.DefaultModel = %q", cfg.Active.DefaultModel)
			}
		})
	}
}

func TestLoad_RejectsDefaultModelNotInList(t *testing.T) {
	src := `
[[providers]]
name = "anthropic"
kind = "anthropic"
base_url = "https://api.anthropic.com"
default_model = "claude-undefined"

  [[providers.models]]
  name = "claude-opus-4-7"
  tier = "expensive"
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatalf("expected error when default_model is not in models")
	}
}

func TestLoad_RejectsDuplicateProviderNames(t *testing.T) {
	src := `
[[providers]]
name = "anthropic"
kind = "anthropic"
base_url = "https://api.anthropic.com"

[[providers]]
name = "anthropic"
kind = "openai-compatible"
base_url = "https://other.example"
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatalf("expected error for duplicate provider name")
	}
}

func TestLoad_ParsesRouterBlock(t *testing.T) {
	src := `
[router]
enabled    = true
policy     = "fallback-chain"
candidates = ["anthropic:claude-haiku-4-5", "openai:gpt-4o"]

[[providers]]
name          = "anthropic"
kind          = "anthropic"
base_url      = "https://api.anthropic.com"
default_model = "claude-haiku-4-5"

  [[providers.models]]
  name = "claude-haiku-4-5"
  tier = "cheap"

[[providers]]
name          = "openai"
kind          = "openai"
base_url      = "https://api.openai.com/v1"
default_model = "gpt-4o"

  [[providers.models]]
  name = "gpt-4o"
  tier = "balanced"
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Router.Enabled {
		t.Errorf("router.enabled = false, want true")
	}
	if cfg.Router.Policy != "fallback-chain" {
		t.Errorf("router.policy = %q, want fallback-chain", cfg.Router.Policy)
	}
	if got := len(cfg.Router.Candidates); got != 2 {
		t.Fatalf("router.candidates len = %d, want 2", got)
	}

	resolved, err := cfg.ResolveCandidates()
	if err != nil {
		t.Fatalf("ResolveCandidates: %v", err)
	}
	if len(resolved) != 2 {
		t.Fatalf("resolved len = %d, want 2", len(resolved))
	}
	if resolved[0].Provider.Name != "anthropic" || resolved[0].Model != "claude-haiku-4-5" || resolved[0].Tier != "cheap" {
		t.Errorf("first resolved = %+v", resolved[0])
	}
	if resolved[1].Provider.Name != "openai" || resolved[1].Model != "gpt-4o" || resolved[1].Tier != "balanced" {
		t.Errorf("second resolved = %+v", resolved[1])
	}
}

func TestLoad_RouterCandidateWithoutModelUsesDefault(t *testing.T) {
	src := `
[router]
enabled    = true
candidates = ["anthropic"]

[[providers]]
name          = "anthropic"
kind          = "anthropic"
base_url      = "https://api.anthropic.com"
default_model = "claude-sonnet-4-6"

  [[providers.models]]
  name = "claude-sonnet-4-6"
  tier = "balanced"
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	resolved, err := cfg.ResolveCandidates()
	if err != nil {
		t.Fatalf("ResolveCandidates: %v", err)
	}
	if resolved[0].Model != "claude-sonnet-4-6" {
		t.Errorf("expected fallback to default_model, got %q", resolved[0].Model)
	}
}

// TestLoad_RouterUnknownProviderLoadsButFailsToResolve locks in the fix
// for a lockout bug shared with the advisor/implementer pair (see
// internal/config/router_routing_test.go's
// TestRouter_UnresolvableChainEntryLoadsButFailsToResolve): a candidate
// naming a provider that's since been deleted must not fail config.Load
// — every command calls Load/LoadDefault, so that would brick the whole
// app over environment drift outside the [router] block. The failure now
// surfaces at ResolveCandidates, which agentruntime.Build treats as a
// recoverable warning.
func TestLoad_RouterUnknownProviderLoadsButFailsToResolve(t *testing.T) {
	src := `
[router]
enabled    = true
candidates = ["ghost:some-model"]

[[providers]]
name          = "anthropic"
kind          = "anthropic"
base_url      = "https://api.anthropic.com"
default_model = "claude-sonnet-4-6"

  [[providers.models]]
  name = "claude-sonnet-4-6"
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load must succeed despite the unresolvable candidate: %v", err)
	}
	if _, err := cfg.ResolveCandidates(); err == nil {
		t.Fatal("expected ResolveCandidates to fail when a candidate names a missing provider")
	} else if !strings.Contains(err.Error(), "ghost") {
		t.Errorf("error should mention provider name %q, got %q", "ghost", err)
	}
}

// TestLoad_RouterCandidatesWithOneBadEntryKeepsTheGoodOnes is the
// candidates-router counterpart of
// internal/config/router_routing_test.go's
// TestRouter_ChainWithBadFallbackKeepsGoodPrimary: candidates ARE a
// failover list, so one stale entry among several must not discard every
// other still-usable one.
func TestLoad_RouterCandidatesWithOneBadEntryKeepsTheGoodOnes(t *testing.T) {
	src := `
[router]
enabled    = true
candidates = ["anthropic:claude-sonnet-4-6", "ghost:some-model"]

[[providers]]
name          = "anthropic"
kind          = "anthropic"
base_url      = "https://api.anthropic.com"
default_model = "claude-sonnet-4-6"

  [[providers.models]]
  name = "claude-sonnet-4-6"
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	resolved, err := cfg.ResolveCandidates()
	if len(resolved) != 1 || resolved[0].Model != "claude-sonnet-4-6" {
		t.Fatalf("resolved = %+v, want the good candidate to survive despite the bad one (err=%v)", resolved, err)
	}
	if err == nil {
		t.Error("expected a non-nil error describing the dropped candidate, even though one still resolved")
	}
}

// TestLoad_RouterUnknownModelLoadsButFailsToResolve is the single-model
// counterpart of TestLoad_RouterUnknownProviderLoadsButFailsToResolve.
func TestLoad_RouterUnknownModelLoadsButFailsToResolve(t *testing.T) {
	src := `
[router]
enabled    = true
candidates = ["anthropic:claude-undefined"]

[[providers]]
name          = "anthropic"
kind          = "anthropic"
base_url      = "https://api.anthropic.com"
default_model = "claude-sonnet-4-6"

  [[providers.models]]
  name = "claude-sonnet-4-6"
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load must succeed despite the unresolvable model: %v", err)
	}
	if _, err := cfg.ResolveCandidates(); err == nil {
		t.Fatal("expected ResolveCandidates to fail when a candidate names a missing model")
	} else if !strings.Contains(err.Error(), "claude-undefined") {
		t.Errorf("error should mention model name, got %q", err)
	}
}

func TestLoad_RejectsRouterInvalidPolicy(t *testing.T) {
	src := `
[router]
enabled    = true
policy     = "magic-router"
candidates = ["anthropic"]

[[providers]]
name          = "anthropic"
kind          = "anthropic"
base_url      = "https://api.anthropic.com"
default_model = "claude-sonnet-4-6"

  [[providers.models]]
  name = "claude-sonnet-4-6"
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatal("expected error for invalid policy")
	}
	if !strings.Contains(err.Error(), "policy") {
		t.Errorf("error should mention policy, got %q", err)
	}
}

func TestLoad_RejectsRouterEmptyCandidates(t *testing.T) {
	src := `
[router]
enabled = true

[[providers]]
name          = "anthropic"
kind          = "anthropic"
base_url      = "https://api.anthropic.com"
default_model = "claude-sonnet-4-6"

  [[providers.models]]
  name = "claude-sonnet-4-6"
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatal("expected error when router enabled with no candidates")
	}
}

// TestLoad_RouterCandidateWithoutDefaultModelLoadsButFailsToResolve: same
// graceful-degrade treatment as the other router resolvability tests
// above — a bare candidate needing a provider default_model that isn't
// set is a resolve-time failure, not a load-time one.
func TestLoad_RouterCandidateWithoutDefaultModelLoadsButFailsToResolve(t *testing.T) {
	src := `
[router]
enabled    = true
candidates = ["anthropic"]

[[providers]]
name     = "anthropic"
kind     = "anthropic"
base_url = "https://api.anthropic.com"

  [[providers.models]]
  name = "claude-sonnet-4-6"
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load must succeed despite the missing default_model: %v", err)
	}
	if _, err := cfg.ResolveCandidates(); err == nil {
		t.Fatal("expected ResolveCandidates to fail when a bare candidate has no default_model")
	}
}

func TestLoad_RouterDisabledIgnoresMisconfiguration(t *testing.T) {
	// When router.enabled = false, the rest of the block is descriptive
	// only. A dangling candidate or invalid policy must not fail load.
	src := `
[router]
enabled    = false
policy     = "magic-router"
candidates = ["ghost:something"]

[[providers]]
name          = "anthropic"
kind          = "anthropic"
base_url      = "https://api.anthropic.com"
default_model = "claude-sonnet-4-6"

  [[providers.models]]
  name = "claude-sonnet-4-6"
`
	if _, err := Load(writeFile(t, src)); err != nil {
		t.Errorf("expected disabled router to skip validation, got %v", err)
	}
}

func TestLoad_ParsesRouterHealthFields(t *testing.T) {
	src := `
[router]
enabled                  = true
candidates               = ["anthropic"]
health_window_seconds    = 30
health_failure_threshold = 5

[[providers]]
name          = "anthropic"
kind          = "anthropic"
base_url      = "https://api.anthropic.com"
default_model = "claude-haiku-4-5"

  [[providers.models]]
  name = "claude-haiku-4-5"
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Router.HealthWindowSeconds != 30 {
		t.Errorf("health_window_seconds = %d, want 30", cfg.Router.HealthWindowSeconds)
	}
	if cfg.Router.HealthFailureThreshold != 5 {
		t.Errorf("health_failure_threshold = %d, want 5", cfg.Router.HealthFailureThreshold)
	}
}

func TestLoad_RejectsNegativeHealthFields(t *testing.T) {
	for _, bad := range []string{
		`health_window_seconds    = -1`,
		`health_failure_threshold = -1`,
	} {
		src := `
[router]
enabled    = true
candidates = ["anthropic"]
` + bad + `

[[providers]]
name          = "anthropic"
kind          = "anthropic"
base_url      = "https://api.anthropic.com"
default_model = "claude-haiku-4-5"

  [[providers.models]]
  name = "claude-haiku-4-5"
`
		if _, err := Load(writeFile(t, src)); err == nil {
			t.Errorf("expected error for negative value; src had: %s", bad)
		}
	}
}

func TestParseCandidate(t *testing.T) {
	tests := []struct {
		in           string
		wantProvider string
		wantModel    string
		wantErr      bool
	}{
		{"anthropic", "anthropic", "", false},
		{"anthropic:claude-haiku-4-5", "anthropic", "claude-haiku-4-5", false},
		{"  anthropic : claude-opus  ", "anthropic", "claude-opus", false},
		{"", "", "", true},
		{":model", "", "", true},
		{"provider:", "", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			p, m, err := ParseCandidate(tt.in)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if p != tt.wantProvider || m != tt.wantModel {
				t.Errorf("ParseCandidate(%q) = (%q, %q), want (%q, %q)",
					tt.in, p, m, tt.wantProvider, tt.wantModel)
			}
		})
	}
}

func TestLoad_ParsesMCPServers(t *testing.T) {
	src := `
[[mcp_servers]]
name    = "filesystem"
command = "npx"
args    = ["-y", "@modelcontextprotocol/server-filesystem", "/tmp/scratch"]

[[mcp_servers]]
name     = "memory"
command  = "npx"
args     = ["-y", "@modelcontextprotocol/server-memory"]
env      = { MEMORY_FILE = "$HOME/memory.json" }
disabled = false
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.MCPServers) != 2 {
		t.Fatalf("want 2 MCP servers, got %d", len(cfg.MCPServers))
	}
	fs := cfg.MCPServers[0]
	if fs.Name != "filesystem" || fs.Command != "npx" {
		t.Errorf("filesystem entry = %+v", fs)
	}
	if len(fs.Args) != 3 || fs.Args[2] != "/tmp/scratch" {
		t.Errorf("filesystem args = %+v", fs.Args)
	}
	mem := cfg.MCPServers[1]
	if mem.Env["MEMORY_FILE"] != "$HOME/memory.json" {
		t.Errorf("memory env preserves $VAR raw form; got %+v", mem.Env)
	}
}

func TestLoad_RejectsMCPInvalidName(t *testing.T) {
	for _, bad := range []string{"Filesystem", "1bad", "has space", "name!", ""} {
		src := `
[[mcp_servers]]
name    = "` + bad + `"
command = "npx"
`
		if _, err := Load(writeFile(t, src)); err == nil {
			t.Errorf("expected error for invalid MCP name %q", bad)
		}
	}
}

func TestLoad_RejectsMCPDuplicateName(t *testing.T) {
	src := `
[[mcp_servers]]
name    = "fs"
command = "npx"

[[mcp_servers]]
name    = "fs"
command = "uvx"
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatal("expected error for duplicate MCP name")
	}
	if !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("error should mention duplicate; got %q", err)
	}
}

func TestLoad_RejectsMCPEmptyCommand(t *testing.T) {
	src := `
[[mcp_servers]]
name    = "fs"
command = ""
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatal("expected error for empty MCP command")
	}
	if !strings.Contains(err.Error(), "command") {
		t.Errorf("error should mention command; got %q", err)
	}
}

func TestLoad_ParsesMCPHTTPAndSSEServers(t *testing.T) {
	src := `
[[mcp_servers]]
name      = "docs-http"
transport = "http"
url       = "https://example.com/mcp"

[mcp_servers.headers]
Authorization = "Bearer secret"

[[mcp_servers]]
name      = "docs-sse"
transport = "sse"
url       = "https://example.com/mcp/sse"
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.MCPServers) != 2 {
		t.Fatalf("want 2 MCP servers, got %d", len(cfg.MCPServers))
	}
	httpSrv := cfg.MCPServers[0]
	if httpSrv.Transport != "http" || httpSrv.URL != "https://example.com/mcp" {
		t.Errorf("http entry = %+v", httpSrv)
	}
	if httpSrv.Headers["Authorization"] != "Bearer secret" {
		t.Errorf("http entry headers = %+v", httpSrv.Headers)
	}
	sseSrv := cfg.MCPServers[1]
	if sseSrv.Transport != "sse" || sseSrv.URL != "https://example.com/mcp/sse" {
		t.Errorf("sse entry = %+v", sseSrv)
	}
}

func TestLoad_RejectsMCPHTTPMissingURL(t *testing.T) {
	src := `
[[mcp_servers]]
name      = "docs"
transport = "http"
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatal("expected error for http transport with no url")
	}
	if !strings.Contains(err.Error(), "url") {
		t.Errorf("error should mention url; got %q", err)
	}
}

func TestLoad_RejectsMCPUnknownTransport(t *testing.T) {
	src := `
[[mcp_servers]]
name      = "docs"
transport = "carrier-pigeon"
url       = "https://example.com/mcp"
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatal("expected error for unknown transport value")
	}
	if !strings.Contains(err.Error(), "transport") {
		t.Errorf("error should mention transport; got %q", err)
	}
}

func TestLoad_ParsesMCPOAuthServer(t *testing.T) {
	src := `
[[mcp_servers]]
name                = "gmail"
transport           = "http"
url                 = "https://gmailmcp.googleapis.com/mcp/v1"
auth                = "oauth"
oauth_client_id     = "$GOOGLE_MCP_CLIENT_ID"
oauth_client_secret = "$GOOGLE_MCP_CLIENT_SECRET"
oauth_scopes        = ["https://www.googleapis.com/auth/gmail.readonly"]
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.MCPServers) != 1 {
		t.Fatalf("want 1 MCP server, got %d", len(cfg.MCPServers))
	}
	s := cfg.MCPServers[0]
	if s.Auth != "oauth" {
		t.Errorf("Auth = %q, want %q", s.Auth, "oauth")
	}
	if s.OAuthClientID != "$GOOGLE_MCP_CLIENT_ID" {
		t.Errorf("OAuthClientID = %q", s.OAuthClientID)
	}
	if s.OAuthClientSecret != "$GOOGLE_MCP_CLIENT_SECRET" {
		t.Errorf("OAuthClientSecret = %q", s.OAuthClientSecret)
	}
	if len(s.OAuthScopes) != 1 || s.OAuthScopes[0] != "https://www.googleapis.com/auth/gmail.readonly" {
		t.Errorf("OAuthScopes = %v", s.OAuthScopes)
	}
}

func TestLoad_RejectsMCPOAuthMissingClientID(t *testing.T) {
	src := `
[[mcp_servers]]
name      = "gmail"
transport = "http"
url       = "https://gmailmcp.googleapis.com/mcp/v1"
auth      = "oauth"
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatal("expected error for auth=oauth with no oauth_client_id")
	}
	if !strings.Contains(err.Error(), "oauth_client_id") {
		t.Errorf("error should mention oauth_client_id; got %q", err)
	}
}

func TestLoad_RejectsMCPOAuthOverSSE(t *testing.T) {
	src := `
[[mcp_servers]]
name            = "gmail"
transport       = "sse"
url             = "https://gmailmcp.googleapis.com/mcp/v1"
auth            = "oauth"
oauth_client_id = "cid"
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatal("expected error for auth=oauth over sse transport")
	}
	if !strings.Contains(err.Error(), "sse") {
		t.Errorf("error should mention sse; got %q", err)
	}
}

func TestLoad_RejectsMCPAuthOverStdio(t *testing.T) {
	src := `
[[mcp_servers]]
name    = "fs"
command = "npx"
auth    = "static-header"
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatal("expected error for auth set on a stdio server")
	}
}

func TestLoad_RejectsMCPUnknownAuth(t *testing.T) {
	src := `
[[mcp_servers]]
name      = "docs"
transport = "http"
url       = "https://example.com/mcp"
auth      = "carrier-pigeon"
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatal("expected error for unknown auth value")
	}
	if !strings.Contains(err.Error(), "auth") {
		t.Errorf("error should mention auth; got %q", err)
	}
}

func TestLoad_RejectsMCPUnknownKey(t *testing.T) {
	src := `
[[mcp_servers]]
name    = "fs"
command = "npx"
trnsport = "stdio"
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatal("expected error for misspelled MCP key (trnsport)")
	}
}

func TestLoad_MCPServersOptional(t *testing.T) {
	cfg, err := Load(writeFile(t, ``))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.MCPServers) != 0 {
		t.Errorf("empty file should yield no MCP servers; got %d", len(cfg.MCPServers))
	}
}

func TestLoad_MCPPolicyDefaults(t *testing.T) {
	cfg, err := Load(writeFile(t, ``))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.MCP.ApprovalMode != MCPApprovalAsk {
		t.Errorf("default approval_mode = %q, want %q", cfg.MCP.ApprovalMode, MCPApprovalAsk)
	}
	if got := cfg.MCPMaxResultBytes(); got != DefaultMCPMaxResultBytes {
		t.Errorf("default MCPMaxResultBytes() = %d, want %d", got, DefaultMCPMaxResultBytes)
	}
	if got := cfg.MCPCallTimeout(); got != DefaultMCPCallTimeoutSeconds {
		t.Errorf("default MCPCallTimeout() = %d, want %d", got, DefaultMCPCallTimeoutSeconds)
	}
}

func TestLoad_ParsesMCPPolicy(t *testing.T) {
	src := `
[mcp]
approval_mode        = "allow-readonly"
trust_annotations     = ["filesystem", "memory"]
call_timeout_seconds  = 30
max_result_bytes      = 8192
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.MCP.ApprovalMode != MCPApprovalAllowReadonly {
		t.Errorf("approval_mode = %q, want %q", cfg.MCP.ApprovalMode, MCPApprovalAllowReadonly)
	}
	if len(cfg.MCP.TrustAnnotations) != 2 || cfg.MCP.TrustAnnotations[0] != "filesystem" {
		t.Errorf("trust_annotations = %+v", cfg.MCP.TrustAnnotations)
	}
	if got := cfg.MCPCallTimeout(); got != 30 {
		t.Errorf("MCPCallTimeout() = %d, want 30", got)
	}
	if got := cfg.MCPMaxResultBytes(); got != 8192 {
		t.Errorf("MCPMaxResultBytes() = %d, want 8192", got)
	}
	if !cfg.MCP.TrustsAnnotations("filesystem") {
		t.Error("TrustsAnnotations(filesystem) = false, want true under allow-readonly")
	}
	if cfg.MCP.TrustsAnnotations("github") {
		t.Error("TrustsAnnotations(github) = true, want false (not in trust_annotations)")
	}
}

func TestLoad_RejectsMCPInvalidApprovalMode(t *testing.T) {
	src := `
[mcp]
approval_mode = "trust-everything"
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatal("expected error for invalid approval_mode")
	}
	if !strings.Contains(err.Error(), "approval_mode") {
		t.Errorf("error should mention approval_mode; got %q", err)
	}
}

func TestLoad_RejectsMCPNegativeCallTimeout(t *testing.T) {
	src := `
[mcp]
call_timeout_seconds = -1
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatal("expected error for negative call_timeout_seconds")
	}
	if !strings.Contains(err.Error(), "call_timeout_seconds") {
		t.Errorf("error should mention call_timeout_seconds; got %q", err)
	}
}

func TestLoad_RejectsMCPMaxResultBytesTooSmall(t *testing.T) {
	src := `
[mcp]
max_result_bytes = 100
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatal("expected error for max_result_bytes below the 4096 floor")
	}
	if !strings.Contains(err.Error(), "max_result_bytes") {
		t.Errorf("error should mention max_result_bytes; got %q", err)
	}
}

func TestLoad_MCPMaxResultBytesZeroMeansDefault(t *testing.T) {
	src := `
[mcp]
max_result_bytes = 0
`
	cfg, err := Load(writeFile(t, src))
	if err != nil {
		t.Fatalf("Load: %v (zero should fall through to the default, not be rejected)", err)
	}
	if got := cfg.MCPMaxResultBytes(); got != DefaultMCPMaxResultBytes {
		t.Errorf("MCPMaxResultBytes() = %d, want default %d", got, DefaultMCPMaxResultBytes)
	}
}

func TestLoad_RejectsMCPTrustAnnotationsInvalidName(t *testing.T) {
	src := `
[mcp]
trust_annotations = ["Not-Valid!"]
`
	_, err := Load(writeFile(t, src))
	if err == nil {
		t.Fatal("expected error for invalid trust_annotations server name")
	}
	if !strings.Contains(err.Error(), "trust_annotations") {
		t.Errorf("error should mention trust_annotations; got %q", err)
	}
}

func writeFile(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

// TestLoad_MemoryFinalTurnOnQuit locks the [memory] block schema and its
// default-on behavior: absent section keeps the default (true), an
// explicit false disables, and the key survives a Render round-trip —
// encodeTunables must include [memory] or a picker/wizard save would
// silently drop the user's opt-out from disk.
func TestLoad_MemoryFinalTurnOnQuit(t *testing.T) {
	if !Default().Memory.FinalTurnOnQuit {
		t.Fatalf("final_turn_on_quit should default to true")
	}

	cfg, err := Load(writeFile(t, "[context]\nwarn_threshold = 0.5\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Memory.FinalTurnOnQuit {
		t.Errorf("absent [memory] section should keep the default (true)")
	}

	cfg, err = Load(writeFile(t, "[memory]\nfinal_turn_on_quit = false\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Memory.FinalTurnOnQuit {
		t.Errorf("explicit final_turn_on_quit = false should disable")
	}

	// Render → Load round-trip preserves the opt-out.
	cfg2, err := Load(writeFile(t, Render(cfg)))
	if err != nil {
		t.Fatalf("Load(Render): %v", err)
	}
	if cfg2.Memory.FinalTurnOnQuit {
		t.Errorf("Render must persist [memory] — opt-out lost in round-trip:\n%s", Render(cfg))
	}
}

// TestLoad_MemoryCaptureReminderEveryTurns locks the periodic capture
// reminder cadence. The load-bearing case is explicit 0: it means DISABLED,
// so it must survive both Load and a Render round-trip rather than being
// coerced back to the default the way an absent key is.
func TestLoad_MemoryCaptureReminderEveryTurns(t *testing.T) {
	if got := Default().Memory.CaptureReminderEveryTurns; got != 6 {
		t.Fatalf("capture_reminder_every_turns should default to 6, got %d", got)
	}

	cfg, err := Load(writeFile(t, "[context]\nwarn_threshold = 0.5\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Memory.CaptureReminderEveryTurns != 6 {
		t.Errorf("absent [memory] section should keep the default 6, got %d", cfg.Memory.CaptureReminderEveryTurns)
	}

	cfg, err = Load(writeFile(t, "[memory]\ncapture_reminder_every_turns = 3\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Memory.CaptureReminderEveryTurns != 3 {
		t.Errorf("explicit cadence = %d, want 3", cfg.Memory.CaptureReminderEveryTurns)
	}

	off, err := Load(writeFile(t, "[memory]\ncapture_reminder_every_turns = 0\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if off.Memory.CaptureReminderEveryTurns != 0 {
		t.Errorf("explicit 0 must stay 0 (disabled), got %d", off.Memory.CaptureReminderEveryTurns)
	}
	roundTripped, err := Load(writeFile(t, Render(off)))
	if err != nil {
		t.Fatalf("Load(Render): %v", err)
	}
	if roundTripped.Memory.CaptureReminderEveryTurns != 0 {
		t.Errorf("Render round-trip resurrected the reminder: got %d, want 0:\n%s",
			roundTripped.Memory.CaptureReminderEveryTurns, Render(off))
	}

	if _, err := Load(writeFile(t, "[memory]\ncapture_reminder_every_turns = -1\n")); err == nil {
		t.Error("negative cadence should be rejected")
	}
}

// NO_COLOR (https://no-color.org/) selects the monochrome theme, but
// only when the user hasn't configured one — explicit configuration
// overrides the env var, exactly as the convention specifies, and an
// empty value does not count as set.
func TestThemeName_HonorsNoColorEnv(t *testing.T) {
	dir := t.TempDir()

	t.Setenv("NO_COLOR", "1")
	cfg, err := Load(filepath.Join(dir, "missing.toml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Theme.Name != "no-color" {
		t.Errorf("NO_COLOR set + no config: theme = %q, want no-color", cfg.Theme.Name)
	}

	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("[theme]\nname = \"nord\"\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Theme.Name != "nord" {
		t.Errorf("explicit [theme] must override NO_COLOR; got %q", cfg.Theme.Name)
	}

	t.Setenv("NO_COLOR", "")
	cfg, err = Load(filepath.Join(dir, "missing.toml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Theme.Name != themes.DefaultName {
		t.Errorf("empty NO_COLOR must not trigger monochrome; got %q", cfg.Theme.Name)
	}
}

// TestSubagentMaxConcurrent mirrors the existing SubagentSessionTokenBudget
// resolver's contract: <=0 (unset, or an invalid negative/zero override)
// falls through to the conservative default rather than disabling the cap.
func TestSubagentMaxConcurrent(t *testing.T) {
	cases := []struct {
		name string
		set  int
		want int
	}{
		{"unset falls through to default", 0, DefaultMaxConcurrentSubagents},
		{"negative falls through to default", -3, DefaultMaxConcurrentSubagents},
		{"positive override wins", 16, 16},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Config{Subagents: SubagentsConfig{MaxConcurrentSubagents: tc.set}}
			if got := c.SubagentMaxConcurrent(); got != tc.want {
				t.Errorf("SubagentMaxConcurrent() = %d, want %d", got, tc.want)
			}
		})
	}
}

// TestLoad_ParsesSubagentsMaxConcurrent is the config-file round-trip: the
// TOML key must actually reach SubagentsConfig.MaxConcurrentSubagents.
func TestLoad_ParsesSubagentsMaxConcurrent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("[subagents]\nmax_concurrent_subagents = 12\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Subagents.MaxConcurrentSubagents != 12 {
		t.Errorf("Subagents.MaxConcurrentSubagents = %d, want 12", cfg.Subagents.MaxConcurrentSubagents)
	}
	if got := cfg.SubagentMaxConcurrent(); got != 12 {
		t.Errorf("SubagentMaxConcurrent() = %d, want 12", got)
	}
}

func TestDefaultMediaMaxThreadsIsDesktopSafe(t *testing.T) {
	if DefaultMediaMaxThreads != 2 {
		t.Fatalf("DefaultMediaMaxThreads = %d, want desktop-safe default 2", DefaultMediaMaxThreads)
	}
}

func TestMediaMaxThreads(t *testing.T) {
	cases := []struct {
		name string
		set  int
		want int
	}{
		{"unset falls through to default", 0, DefaultMediaMaxThreads},
		{"negative falls through to default", -3, DefaultMediaMaxThreads},
		{"positive override wins", 8, 8},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Config{Media: MediaConfig{MaxThreads: tc.set}}
			if got := c.MediaMaxThreads(); got != tc.want {
				t.Errorf("MediaMaxThreads() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestMediaRenderTimeoutSeconds(t *testing.T) {
	cases := []struct {
		name string
		set  int
		want int
	}{
		{"unset falls through to default", 0, DefaultMediaRenderTimeoutSeconds},
		{"negative falls through to default", -3, DefaultMediaRenderTimeoutSeconds},
		{"positive override wins", 60, 60},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Config{Media: MediaConfig{RenderTimeoutSeconds: tc.set}}
			if got := c.MediaRenderTimeoutSeconds(); got != tc.want {
				t.Errorf("MediaRenderTimeoutSeconds() = %d, want %d", got, tc.want)
			}
		})
	}
}

// TestLoad_ParsesMediaConfig is the config-file round-trip: the [media]
// TOML keys must actually reach MediaConfig and survive a config save
// (see encodeTunables' trimmed struct in render.go) — the resource-bound
// fix for ffmpeg starving the desktop under CPU/IO contention only works
// if a user's [media] block isn't silently dropped by the config wizard.
func TestLoad_ParsesMediaConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("[media]\nmax_threads = 6\nrender_timeout_seconds = 120\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.MediaMaxThreads(); got != 6 {
		t.Errorf("MediaMaxThreads() = %d, want 6", got)
	}
	if got := cfg.MediaRenderTimeoutSeconds(); got != 120 {
		t.Errorf("MediaRenderTimeoutSeconds() = %d, want 120", got)
	}
	body := Render(cfg)
	if !strings.Contains(body, "[media]") || !strings.Contains(body, "max_threads = 6") {
		t.Errorf("Render(cfg) dropped the [media] section:\n%s", body)
	}
}
