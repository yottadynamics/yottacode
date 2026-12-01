package tui

import (
	"strings"
	"testing"

	"github.com/yottadynamics/yottacode/internal/agentruntime"
	"github.com/yottadynamics/yottacode/internal/cli"
	"github.com/yottadynamics/yottacode/internal/config"
)

// /provider must mark the provider the session is RUNNING on, not the saved
// [active].provider, which advisor routing can leave pointing elsewhere.
func TestOpenProviderPicker_MarksRunningProfile(t *testing.T) {
	seedRoleSwitchConfig(t) // [active].provider is empty; providers anthropic + openai
	cfg := config.Default()
	cfg.Active.Provider = "openai"
	cfg.Providers = []config.Provider{
		{Name: "openai", Kind: "openai", BaseURL: "https://api.openai.com/v1", DefaultModel: "gpt-4o-mini", Models: []config.Model{{Name: "gpt-4o-mini"}}},
		{Name: "anthropic", Kind: "anthropic", BaseURL: "https://api.anthropic.com", DefaultModel: "claude-opus-4-6", Models: []config.Model{{Name: "claude-opus-4-6"}}},
	}
	if err := config.Save(cfg, ""); err != nil {
		t.Fatal(err)
	}

	m := Model{activeProfile: "anthropic"}
	m.openProviderPicker()
	if got := m.providerPicker.activeProvider; got != "anthropic" {
		t.Fatalf("picker active = %q, want the running profile anthropic", got)
	}

	m = Model{} // no running profile known: fall back to saved [active]
	m.openProviderPicker()
	if got := m.providerPicker.activeProvider; got != "openai" {
		t.Fatalf("fallback picker active = %q, want openai", got)
	}
}

// Profiles that share a base URL (the NIM ones) must not be confused with the
// saved [active].provider when the session runs on a different profile.
func TestProviderProfileForModel_PrefersRunningProfile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.Default()
	cfg.Active.Provider = "nim-a"
	cfg.Providers = []config.Provider{
		{Name: "nim-a", Kind: "openai-compatible", BaseURL: "https://nim.example/v1", DefaultModel: "m-a", Models: []config.Model{{Name: "m-a"}}},
		{Name: "nim-b", Kind: "openai-compatible", BaseURL: "https://nim.example/v1", DefaultModel: "m-b", Models: []config.Model{{Name: "m-b"}}},
	}
	if err := config.Save(cfg, ""); err != nil {
		t.Fatal(err)
	}
	m := Model{baseURL: "https://nim.example/v1", activeProfile: "nim-b"}
	if got := m.providerProfileForModel().Name; got != "nim-b" {
		t.Fatalf("picker profile = %q, want running profile nim-b", got)
	}
	m.activeProfile = ""
	if got := m.providerProfileForModel().Name; got != "nim-a" {
		t.Fatalf("fallback profile = %q, want saved active nim-a", got)
	}
}

func TestRunningProfileName(t *testing.T) {
	cfg := config.Default()
	cfg.Active.Provider = "nvidia-nim"
	if got := (Model{activeProfile: "openai-auth"}).runningProfileName(cfg); got != "openai-auth" {
		t.Fatalf("got %q", got)
	}
	if got := (Model{}).runningProfileName(cfg); got != "nvidia-nim" {
		t.Fatalf("got %q", got)
	}
}

func TestStartupProfile(t *testing.T) {
	cfg := config.Default()
	cfg.Active.Provider = "nvidia-nim"
	rt := &agentruntime.Runtime{}
	if got := startupProfile(rt, cfg); got != "nvidia-nim" {
		t.Fatalf("no runtime profile: got %q, want saved active nvidia-nim", got)
	}
	rt.ChatOptions.Provider = "openai-auth"
	if got := startupProfile(rt, cfg); got != "openai-auth" {
		t.Fatalf("runtime profile: got %q, want openai-auth", got)
	}
	if got := startupProfile(nil, cfg); got != "nvidia-nim" {
		t.Fatalf("nil runtime: got %q", got)
	}
}

func TestAdoptRuntimeConnection(t *testing.T) {
	opts := cli.ChatOptions{Model: "keep", BaseURL: "https://nim", APIKey: "nim-key", Provider: "nvidia-nim", ProviderKind: "openai-compatible", Headers: map[string]string{"Stale": "x"}}
	resolved := cli.ChatOptions{BaseURL: "https://chatgpt", APIKey: "", Provider: "openai-auth", ProviderKind: "openai-auth", Headers: map[string]string{"X": "y"}}
	got := adoptRuntimeConnection(opts, resolved)
	if got.BaseURL != "https://chatgpt" || got.APIKey != "" || got.Provider != "openai-auth" || got.ProviderKind != "openai-auth" || got.Headers["X"] != "y" || len(got.Headers) != 1 {
		t.Fatalf("connection not adopted: %+v", got)
	}
	if got.Model != "keep" {
		t.Fatalf("unrelated option changed: %+v", got)
	}
}

// `/model list` must show the provider the session runs on, not the saved
// [active].provider that advisor routing can leave pointing elsewhere.
func TestCmdModelList_ShowsRunningProfile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.Default()
	cfg.Active.Provider = "nim-a"
	cfg.Providers = []config.Provider{
		{Name: "nim-a", Kind: "openai-compatible", BaseURL: "https://a.example/v1", DefaultModel: "model-from-a"},
		{Name: "nim-b", Kind: "openai-compatible", BaseURL: "https://b.example/v1", DefaultModel: "model-from-b"},
	}
	if err := config.Save(cfg, ""); err != nil {
		t.Fatal(err)
	}
	m := Model{activeProfile: "nim-b", modelName: "model-from-b", transcript: &strings.Builder{}}
	m, _ = cmdModel(m, []string{"list"})
	out := m.transcript.String()
	if !strings.Contains(out, "model-from-b") || strings.Contains(out, "model-from-a") {
		t.Fatalf("/model list should show the running profile nim-b only, got:\n%s", out)
	}
}
