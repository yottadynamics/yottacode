package tui

import (
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/yottadynamics/yottacode/internal/adapter"
	"github.com/yottadynamics/yottacode/internal/catalog"
	"github.com/yottadynamics/yottacode/internal/config"
	"github.com/yottadynamics/yottacode/internal/wizard"
)

// cmdModel dispatches /model. The bare invocation opens the picker
// overlay (the new default UX); /model list keeps the flat text dump
// for users who prefer it; /model <name> remains a power-user shortcut
// that switches the active model in one keystroke.
//
//	/model                — open the picker overlay (Phase 1A default)
//	/model list           — flat text list of the active provider's models
//	/model list all       — flat text list of every configured provider
//	/model <name>         — power-user shortcut: switch the default-model
//	                        slot in-place, side-effect-switching the
//	                        active provider when the name belongs to a
//	                        different profile's catalog.
func cmdModel(m Model, args []string) (Model, tea.Cmd) {
	if len(args) == 0 {
		return openPickerForActiveProvider(m)
	}
	if strings.EqualFold(args[0], "list") {
		showAll := len(args) >= 2 && strings.EqualFold(args[1], "all")
		// List the provider the session is running on, which advisor routing can
		// make differ from the saved [active].provider.
		cfg := loadConfigForCommand(m)
		cfg.Active.Provider = m.runningProfileName(cfg)
		m.appendLine(formatModelList(cfg, m.modelName, showAll))
		return m, nil
	}
	return modelShortcutSwitch(m, args[0])
}

// openPickerForActiveProvider is the bare-/model entry point. Picks
// the [[providers]] block matching the session's base_url (or
// synthesizes one for ad-hoc sessions) and kicks off the async
// fetch.
func openPickerForActiveProvider(m Model) (Model, tea.Cmd) {
	provider := m.providerProfileForModel()
	cmd := m.openModelPicker(provider)
	return m, cmd
}

// modelShortcutSwitch is the /model <name> power-user path. Searches
// every configured provider's catalog for the name; switches profile
// + model in one shot when found, falls back to "switch model on the
// current provider" otherwise. Mirrors pre-picker behavior so muscle
// memory keeps working.
func modelShortcutSwitch(m Model, newTag string) (Model, tea.Cmd) {
	previousModel := m.modelName
	cfg := loadConfigForCommand(m)
	newBaseURL := m.baseURL
	newAPIKey := m.apiKey
	newHeaders := cloneHeaders(m.opts.Headers)
	newProvider := m.provider
	newProviderLabel := m.providerLabel
	switchedProfile := ""
	for i := range cfg.Providers {
		p := &cfg.Providers[i]
		if !providerOwnsModel(p, newTag) {
			continue
		}
		if p.BaseURL != "" {
			newBaseURL = p.BaseURL
		}
		newAPIKey = ""
		if p.APIKeyEnv != "" {
			if v := os.Getenv(p.APIKeyEnv); v != "" {
				newAPIKey = v
			}
		}
		newHeaders = cloneHeaders(p.Headers)
		newProvider = p.Kind
		newProviderLabel = wizard.CatalogIdentity(p.Name)
		switchedProfile = p.Name
		break
	}

	// An unrecognized shortcut is only free-form on non-account providers.
	if switchedProfile == "" && catalog.IsAccountDiscoveredKind(newProvider) {
		if err := catalog.ValidateAccountModel(newProvider, newTag); err != nil {
			m.appendLine(styleError.Render(statusLine("model", err.Error())))
			return m, nil
		}
	}
	m.apiKey = newAPIKey
	m.baseURL = newBaseURL
	m.opts.Headers = newHeaders
	m.provider = newProvider
	m.providerLabel = newProviderLabel
	if switchedProfile != "" {
		m.activeProfile = switchedProfile
	}
	acfg := m.adapterConfig(newTag, newBaseURL)
	ad := adapter.NewWithConfig(acfg)
	m.cfg.Adapter = ad
	// Also update the AgentTool's Adapter so subagents inherit the new provider
	if m.subagentTool != nil {
		m.subagentTool.Adapter = ad
	}
	m.providerProfile = ad.Profile()
	m.modelName = newTag
	m.sess.Model = newTag
	syncMainConsultAdvisorTool(&m)
	m, _ = reloadMemoryNow(m, "")
	if switchedProfile != "" && switchedProfile != strings.TrimSpace(m.provider) {
		m.appendLine(styleAuto.Render(statusLine("model", fmt.Sprintf("switched to %s (provider: %s)", newTag, switchedProfile))))
	} else {
		m.appendLine(styleAuto.Render(statusLine("model", fmt.Sprintf("switched to %s", newTag))))
	}
	warnIfEffortNoop(&m, acfg)
	warnIfCacheReset(&m, previousModel, newTag)
	return m, nil
}

// warnIfCacheReset surfaces a status line when a mid-session /model
// switch is about to burn the provider's prompt cache. Every provider
// we support caches by reusing precomputed attention state (KV cache)
// for a stable prompt prefix — Anthropic's explicit cache_control
// breakpoints, OpenAI/Copilot's automatic prefix cache, Gemini's
// implicit/explicit caching, and local Ollama's in-process KV reuse
// all key that state to the specific model's weights. Switching models
// mid-session means the next turn reprocesses the full history against
// a cache that cannot be reused, regardless of which provider is
// active — see yottacode-roadmap/prompt-caching.md. Skipped when the
// session is still fresh (at most the system prompt — matches the
// len(Messages) > 1 idiom used elsewhere for "has this session had a
// turn yet") or when the model tag didn't actually change.
func warnIfCacheReset(m *Model, previousModel, newModel string) {
	if previousModel == "" || previousModel == newModel {
		return
	}
	if m.sess == nil || len(m.sess.Messages) <= 1 {
		return
	}
	m.appendLine(styleMeta.Render("  (mid-session model switch — provider prompt cache resets; next turn reprocesses full history uncached)"))
}

// providerOwnsModel reports whether p offers tag. For OAuth kinds only
// selectable entries in the current account cache count.
// Sources searched, in order: (1) the curated catalog for curated
// kinds (anthropic/openai/gemini/xai — embedded, plus the local
// models.dev snapshot for Gemini), (2) p.Models from config.toml
// (legacy hand-curated lists). Returns false for non-curated kinds
// without an explicit p.Models entry — the shortcut then falls back
// to "switch model on current provider," matching pre-catalog
// muscle memory.
func providerOwnsModel(p *config.Provider, tag string) bool {
	if catalog.IsAccountDiscoveredKind(p.Kind) {
		return catalog.ValidateAccountModel(p.Kind, tag) == nil
	}
	if catalog.IsCurated(*p) {
		for _, m := range catalog.Curated(p.Kind) {
			if m.ID == tag {
				return true
			}
		}
	}
	for _, mm := range p.Models {
		if mm.Name == tag {
			return true
		}
	}
	return false
}
