package wizard

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	copilotauth "github.com/yottadynamics/yottacode/internal/auth/copilot"
	openaiauth "github.com/yottadynamics/yottacode/internal/auth/openai"
	"github.com/yottadynamics/yottacode/internal/catalog"
	"github.com/yottadynamics/yottacode/internal/config"
	"github.com/yottadynamics/yottacode/internal/providerops"
	"github.com/yottadynamics/yottacode/internal/tui/themes"
)

// stepID enumerates the wizard's screens. Order matters: stepBack /
// stepNext use it to navigate. Sub-loops (per-provider config) are
// driven by configCursor inside the model, not new step values.
type stepID int

const (
	stepWelcome stepID = iota
	stepProviders
	stepConfigure // loops over enabled providers
	stepActive
	stepRouter
	stepMemorySearch
	stepReview
	stepWriting
	// stepOpenAIAuthLogin runs the inline OAuth flow when the user
	// picked openai-auth. Sits between stepWriting and stepDone — the
	// config has already been written; the wizard just needs to drive
	// the browser sign-in before declaring success. Skipped entirely
	// when openai-auth wasn't picked.
	stepOpenAIAuthLogin
	// stepOpenAIAuthScan runs after a successful OAuth login: it
	// probes each candidate model against the codex backend and
	// persists the OK list to ~/.yottacode/auth/openai-auth-models.json.
	// The picker and adapter both read that file, so the scan is what
	// makes the provider usable in the very first session.
	stepOpenAIAuthScan
	// stepCopilotLogin runs the device code flow when the user
	// picked copilot. Sits between stepWriting and stepDone.
	stepCopilotLogin
	stepDone
)

// stepLabels are the short titles shown in the header.
var stepLabels = map[stepID]string{
	stepWelcome:         "Welcome",
	stepProviders:       "Pick providers",
	stepConfigure:       "Configure provider",
	stepActive:          "Default assistant",
	stepRouter:          "Router",
	stepMemorySearch:    "Semantic memory search (optional)",
	stepReview:          "Review",
	stepWriting:         "Writing",
	stepOpenAIAuthLogin: "Browser sign-in",
	stepOpenAIAuthScan:  "Discovering models",
	stepDone:            "Done",
}

// Only count setup screens. The router picker is opt-in; an existing
// router block is preserved on a normal rerun without showing the picker.
func (m wizardModel) stepProgress() (number, total int) {
	total = 6
	if m.opts.EnableRouter {
		total++
	}
	switch m.step {
	case stepWelcome, stepProviders, stepConfigure, stepActive:
		number = int(m.step) + 1
	case stepRouter:
		if m.opts.EnableRouter {
			number = 5
		}
	case stepMemorySearch:
		number = total - 1
	case stepReview:
		number = total
	}
	return number, total
}

// providerInputs holds the per-provider state collected on the
// stepConfigure screen.
type providerInputs struct {
	entry       CatalogEntry
	key         textinput.Model
	baseURL     textinput.Model
	project     textinput.Model
	customModel textinput.Model
	// curatedModels is the embedded catalog for curated kinds
	// (anthropic/openai/gemini/xai). Empty when the kind isn't curated
	// or the catalog hasn't been refreshed yet — in either case the
	// wizard falls back to the customModel textinput. modelCursor
	// indexes into this slice when non-empty.
	curatedModels []catalog.Model
	modelCursor   int
	chosenModel   string // resolved model id (free-form text or catalog entry)
	envHas        bool   // key already present in env
	skipKey       bool   // user explicitly skipped (chose to use env later)
	configured    bool   // user has finished the configure screen for this entry,
	// or it was auto-marked from env detection / Ollama probe.
	// Drives the ✓ marker on the provider list and is the
	// inclusion test for activeChoices / assemblePlan.
	validation ValidationResult
	validating bool
	field      int // 0=key/family, 1=baseURL (custom/vertex only), 2=model
	// vertexFamily stores the Gemini/Claude choice for the combined
	// Google Vertex AI setup row. The selected family rewrites entry to
	// the concrete provider kind before config is assembled.
	vertexFamily VertexFamily
}

func (in providerInputs) hasAssistant() bool {
	return in.configured && strings.TrimSpace(in.chosenModel) != "" && !isEmbeddingModel(in.chosenModel)
}

// wizardModel is the Bubbletea state. Keeps every screen's data so
// users can navigate back without losing their work.
type wizardModel struct {
	ctx context.Context

	opts                Options
	envSnap             EnvSnapshot
	ollamaProbe         OllamaProbeResult
	existingCfg         bool // ~/.yottacode/config.toml exists
	keepForcedRetrieval bool // existing config could be read before a forced replacement

	step stepID

	// Provider list cursor. Ranges over [0, len(Catalog)] — index
	// len(Catalog) addresses the "Continue →" sentinel row at the
	// bottom of the list which advances to stepActive.
	providerCursor int

	// inputs is one slot per Catalog entry, pre-built at construction
	// time. We used to build it lazily after a multi-select commit,
	// but the new flow is "Enter on row → drop directly into
	// configure," which requires the input state to exist as soon as
	// the user lands on the provider list. configIdx is the catalog
	// index of the provider currently being edited (when on
	// stepConfigure) — same index space as inputs.
	configIdx int
	inputs    []providerInputs

	// Active selection.
	activeCursor int

	// Router.
	routerEnabled bool
	routerPolicy  string
	routerCursor  int // 0 = no, 1 = fallback-chain, 2 = cheap-first

	// Review.
	reviewCursor int

	// Global.
	width, height int
	palette       themes.Palette
	styles        wizardStyles
	// A manual page offset lasts until the next step/input/navigation key.
	pageOffset int
	manualPage bool
	spin       spinner.Model
	err        error
	notice     string
	finalPlan  Plan
	outcome    WriteOutcome
	aborted    bool

	// openai-auth inline OAuth state. Set in writeDoneMsg when
	// openai-auth was picked, cleared after openAIAuthDoneMsg fires.
	openAIAuthPending *openaiauth.PendingLogin
	openAIAuthURL     string // displayed during the wait for fallback
	openAIAuthErr     error

	// openai-auth post-login model scan state.
	// openAIAuthAccessToken/openAIAuthChatGPTAccountID are forwarded
	// from the login Wait result to the scan cmd so the scanner
	// doesn't have to re-load the token store. openAIAuthModels is
	// the discovered set on success; openAIAuthScanErr captures any
	// failure for the stepDone view.
	openAIAuthAccessToken      string
	openAIAuthChatGPTAccountID string
	openAIAuthModels           []string
	openAIAuthScanErr          error

	copilotUserCode  string
	copilotVerifyURI string
	copilotErr       error

	// Optional search setup. A detected model is not added to the plan
	// until the user chooses it.
	embedCursor        int
	embedModelPicker   bool
	embedConfirm       bool
	embedConsentOption int
	savedEmbedModel    string
	embedPulling       bool
	embedChosenModel   string // selected or successfully pulled
	ollamaProbing      bool
}

// runInteractive opens the Bubbletea program and translates its
// terminal Plan into the on-disk write. The interactive path's
// output (post-write summary) is consistent with the
// non-interactive path so users see the same "wrote /path" lines.
func runInteractive(ctx context.Context, opts Options) (Plan, WriteOutcome, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := newWizardModel(ctx, opts)
	// Alt-screen mode is now set declaratively in View() (v.AltScreen
	// = true) rather than as a NewProgram option. The post-write
	// summary still goes to the regular terminal buffer because Run()
	// prints it after the program exits.
	prog := tea.NewProgram(m)
	final, err := prog.Run()
	if err != nil {
		return Plan{}, WriteOutcome{}, fmt.Errorf("wizard: tui: %w", err)
	}
	wm, ok := final.(wizardModel)
	if !ok {
		return Plan{}, WriteOutcome{}, errors.New("wizard: unexpected model type")
	}
	if wm.aborted {
		return Plan{}, WriteOutcome{}, errAborted
	}
	if wm.err != nil {
		return Plan{}, WriteOutcome{}, wm.err
	}
	// OAuth rollback can change the active selection after the write.
	if wm.openAIAuthErr != nil && wm.finalPlan.ActiveProvider == "openai-auth" {
		wm.finalPlan.ActiveProvider, wm.finalPlan.ActiveModel = "", ""
	}
	return wm.finalPlan, wm.outcome, nil
}

// errAborted is the sentinel for Ctrl+C / ESC aborts. Surfaced as a
// clean exit (status 1) by the cobra command.
var errAborted = errors.New("wizard aborted")

func newWizardModel(ctx context.Context, opts Options) wizardModel {
	envSnap := SnapshotEnv()
	probe := ProbeOllama(ctx, "")
	return buildWizardModel(ctx, opts, envSnap, probe, curatedAssistantModels)
}

func buildWizardModel(ctx context.Context, opts Options, envSnap EnvSnapshot, probe OllamaProbeResult, models func(string) []catalog.Model) wizardModel {
	exists := false
	if opts.ConfigPath != "" {
		if _, err := os.Stat(opts.ConfigPath); err == nil {
			exists = true
		}
	}

	cfg := config.Default()
	var savedConfigOK bool
	if exists {
		var err error
		cfg, err = config.Load(opts.ConfigPath)
		savedConfigOK = err == nil
	}
	palette := themes.MustGet(strings.TrimSpace(cfg.Theme.Name))
	styles := newWizardStyles(palette, true)
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = styles.progress

	m := wizardModel{
		ctx:          ctx,
		opts:         opts,
		envSnap:      envSnap,
		ollamaProbe:  probe,
		existingCfg:  exists,
		step:         stepWelcome,
		spin:         sp,
		palette:      palette,
		styles:       styles,
		routerCursor: 1, // fallback-chain default
		routerPolicy: "fallback-chain",
	}

	if savedConfigOK {
		m.savedEmbedModel = cfg.Retrieval.EmbeddingModel
		m.keepForcedRetrieval = opts.Force
	}
	if opts.RouterPolicy == "cheap-first" {
		m.routerCursor = 2
	}

	// Pre-build inputs for every catalog entry. The new flow has the
	// user land on the provider list and press Enter to drop directly
	// into a configure screen, so the per-provider input state must
	// exist before they make a choice.
	//
	// Note: providers are NOT auto-marked configured even when their
	// API key is in env or Ollama is reachable. ✓ exclusively means
	// "the user has explicitly walked through this provider's
	// configure screen." Auto-marking confused users — they'd see ✓
	// before doing anything, hit Enter+ESC, and think the navigation
	// selected the provider. The env badge ([$ANTHROPIC_API_KEY]) and
	// ollama probe badge ([N models]) carry the "detected" signal;
	// ✓ carries the "explicitly chosen" signal. Two badges, two
	// concepts.
	m.inputs = make([]providerInputs, len(Catalog))
	for i, e := range Catalog {
		m.inputs[i] = m.newProviderInputsWithModels(e, models)
	}

	// --provider list (interactive) just hints at where to put the
	// initial cursor. Pre-config rules above still apply; this flag is
	// most useful for non-interactive runs where buildPlanFromOptions
	// reads it directly.
	if len(opts.Providers) > 0 {
		first := strings.TrimSpace(opts.Providers[0])
		for i, e := range Catalog {
			if e.Name == first {
				m.providerCursor = i
				break
			}
		}
	} else {
		// Position cursor on the first provider that still needs
		// attention — saves the user a keystroke when the env already
		// pre-configured the leading entries.
		for i, in := range m.inputs {
			if !in.configured {
				m.providerCursor = i
				break
			}
		}
	}

	return m
}

// Init starts the spinner ticker for the live validation glyph and
// warms the models.dev cache in the background. The warm matters
// here: stepConfigure reads catalog.Curated synchronously when
// building the Gemini model picker, and on a fresh install (no disk
// cache yet) a cold read could block the UI on the one-shot network
// fetch. Warming at Init makes that read an in-memory hit by the
// time the user reaches the configure step; offline, the embedded
// snapshot floor keeps the picker populated either way.
func (m wizardModel) Init() tea.Cmd {
	return tea.Batch(
		m.spin.Tick,
		tea.RequestBackgroundColor,
		func() tea.Msg { catalog.WarmModelsDev(); return nil },
	)
}

// validationDoneMsg is sent when an async key validation completes.
type validationDoneMsg struct {
	provider string
	result   ValidationResult
}

// writeDoneMsg is sent after the write phase completes.
type writeDoneMsg struct {
	outcome WriteOutcome
	err     error
}

// openAIAuthURLReadyMsg is sent by the StartLogin cmd once the
// callback server is listening + the auth URL is built. The wait
// hasn't started yet; the model uses this to render the URL for
// fallback display before dispatching the blocking Wait cmd.
type openAIAuthURLReadyMsg struct {
	pending *openaiauth.PendingLogin
	err     error
}

// openAIAuthDoneMsg is sent by the Wait cmd when the user finishes
// the browser flow (or it fails / times out). On success the token
// has already been persisted to ~/.yottacode/auth/openai-auth.json
// and accessToken is forwarded to the scan cmd.
type openAIAuthDoneMsg struct {
	err              error
	accessToken      string
	chatgptAccountID string
}

// openAIAuthScanDoneMsg is sent by the scan cmd after the post-login
// model probe completes. On success the per-user model list has been
// written to ~/.yottacode/auth/openai-auth-models.json; on failure
// the file (if any) is untouched and err carries the cause.
type openAIAuthScanDoneMsg struct {
	models []string
	err    error
}

// pickedOpenAIAuth reports whether one of the user's selected
// providers is openai-auth — driver for the post-write OAuth jump.
func pickedOpenAIAuth(choices [][2]string) bool {
	for _, c := range choices {
		if c[0] == "openai-auth" {
			return true
		}
	}
	return false
}

func pickedCopilot(choices [][2]string) bool {
	for _, c := range choices {
		if c[0] == "copilot-auth" {
			return true
		}
	}
	return false
}

// embedPullDoneMsg is sent when the async Ollama pull for an embedding
// model completes.
type embedPullDoneMsg struct {
	model string
	err   error
}

// ollamaProbeDoneMsg reports the result of refreshing the Ollama model list.
type ollamaProbeDoneMsg struct {
	result OllamaProbeResult
}

// copilotDeviceCodeMsg is sent once the device code is obtained.
type copilotDeviceCodeMsg struct {
	dc  copilotauth.DeviceCode
	err error
}

// copilotAuthDoneMsg is sent when the user completes device auth.
type copilotAuthDoneMsg struct {
	err error
}

func startCopilotLoginCmd(ctx context.Context) tea.Cmd {
	return func() tea.Msg {
		dc, err := copilotauth.RequestDeviceCode(ctx, nil, "")
		return copilotDeviceCodeMsg{dc: dc, err: err}
	}
}

func pollCopilotLoginCmd(ctx context.Context, dc copilotauth.DeviceCode) tea.Cmd {
	return func() tea.Msg {
		token, err := copilotauth.PollForToken(ctx, nil, "", dc)
		if err != nil {
			return copilotAuthDoneMsg{err: err}
		}
		storePath, err := copilotauth.DefaultStorePath()
		if err != nil {
			return copilotAuthDoneMsg{err: fmt.Errorf("resolve store path: %w", err)}
		}
		ts := copilotauth.TokenSet{GitHubToken: token}
		if err := copilotauth.Save(storePath, ts); err != nil {
			return copilotAuthDoneMsg{err: fmt.Errorf("save token: %w", err)}
		}
		ct, err := copilotauth.FetchCopilotToken(ctx, nil, token)
		if err != nil {
			return copilotAuthDoneMsg{err: fmt.Errorf("verify Copilot: %w", err)}
		}
		_, _ = copilotauth.FetchAndCacheModels(ctx, ct)
		return copilotAuthDoneMsg{err: nil}
	}
}

func (m wizardModel) viewCopilotLogin() string {
	var b strings.Builder
	b.WriteString("\n  ")
	b.WriteString(m.spin.View())
	b.WriteString(" ")
	b.WriteString(m.styles.selected.Render("waiting for device code authorization"))
	b.WriteString("\n\n")
	if m.copilotUserCode != "" {
		b.WriteString("  ")
		b.WriteString(m.styles.hint.Render("Open " + m.copilotVerifyURI + " and enter code:"))
		b.WriteString("\n  ")
		b.WriteString(m.styles.path.Render(m.copilotUserCode))
		b.WriteString("\n")
	}
	return b.String()
}

// startOpenAIAuthLoginCmd prepares the OAuth flow: starts the loopback
// listener, builds the auth URL,
// best-effort launches the browser. On success returns a
// PendingLogin in openAIAuthURLReadyMsg so the wizard can render
// the URL while the user is signing in. On failure (port bind
// failure, PKCE generation failure, etc.) the err field is set
// and the wizard surfaces it on stepDone.
func startOpenAIAuthLoginCmd(ctx context.Context) tea.Cmd {
	return func() tea.Msg {
		pending, err := openaiauth.StartLogin(ctx, openaiauth.LoginOptions{})
		return openAIAuthURLReadyMsg{pending: pending, err: err}
	}
}

// viewOpenAIAuthLogin renders the in-progress OAuth wait screen.
// Shows the auth URL so the user can copy-paste it if the browser
// launcher silently failed (headless box, missing $DISPLAY, etc.).
// Spinner ticks live; the wait blocks in waitOpenAIAuthLoginCmd
// until the callback fires.
func (m wizardModel) viewOpenAIAuthLogin() string {
	var b strings.Builder
	w := lineWidthFor(m.width)
	b.WriteString("\n  ")
	b.WriteString(m.spin.View())
	b.WriteString(" ")
	b.WriteString(m.styles.selected.Render("waiting for browser sign-in"))
	b.WriteString("\n\n")
	b.WriteString("  ")
	b.WriteString(m.styles.hint.Render(truncate("A browser window should have opened to OpenAI. Sign in there.", w-2)))
	b.WriteString("\n")
	if m.openAIAuthURL != "" {
		b.WriteString("\n  ")
		b.WriteString(m.styles.hint.Render("If it didn't, paste this URL into your browser:"))
		b.WriteString("\n")
		// Keep the complete URL visible. Wrapping at rune boundaries makes
		// terminal selection copy the full value instead of copying a
		// display-truncated URL with an ellipsis.
		for _, line := range wrapURL(m.openAIAuthURL, w-2) {
			b.WriteString("  ")
			b.WriteString(m.styles.path.Render(line))
			b.WriteString("\n")
		}
	}
	return b.String()
}

// waitOpenAIAuthLoginCmd blocks on the user's browser sign-in and
// persists the resulting token to the default store on success.
// Failures (timeout, state mismatch, network error during the code
// exchange) come back via openAIAuthDoneMsg's err field. The access
// token is forwarded so the follow-up scan doesn't have to re-load
// the token store.
func waitOpenAIAuthLoginCmd(ctx context.Context, pending *openaiauth.PendingLogin) tea.Cmd {
	return func() tea.Msg {
		ts, err := pending.Wait(ctx)
		if err != nil {
			return openAIAuthDoneMsg{err: err}
		}
		path, err := openaiauth.DefaultStorePath()
		if err != nil {
			return openAIAuthDoneMsg{err: fmt.Errorf("resolve token store path: %w", err)}
		}
		if err := openaiauth.Save(path, ts); err != nil {
			return openAIAuthDoneMsg{err: fmt.Errorf("save tokens: %w", err)}
		}
		return openAIAuthDoneMsg{err: nil, accessToken: ts.AccessToken, chatgptAccountID: ts.ChatGPTAccountID}
	}
}

// scanOpenAIAuthCmd runs the post-login model scan. Failures don't
// touch the existing models file (if any); the caller surfaces the
// error on stepDone so the user knows to retry login.
func scanOpenAIAuthCmd(ctx context.Context, accessToken, chatgptAccountID string) tea.Cmd {
	return func() tea.Msg {
		models, err := openaiauth.ScanAndPersist(ctx, accessToken, chatgptAccountID)
		return openAIAuthScanDoneMsg{models: models, err: err}
	}
}

// rollbackOpenAIAuth removes any openai-auth provider from the just-
// written config so a cancelled or failed OAuth flow doesn't leave a
// broken profile on disk. The wizard writes everything in one shot
// before OAuth runs (multi-provider semantics — anthropic+openai-auth
// must persist anthropic even if openai-auth fails), so we treat the
// failure as a rollback instead of deferring like the TUI's
// commitProviderAddNow path. Same primitive (providerops.Remove) the
// TUI's persist-on-failure path uses — the abstraction is one layer
// down, in providerops.
//
// When [active] pointed at the openai-auth profile, providerops.Remove
// already clears it; the user lands on a config with no active and
// the welcome message on next run prompts them to pick. Errors during
// rollback are silently swallowed — the OAuth failure is the primary
// signal; stacking a rollback error would just confuse the user.
func (m *wizardModel) rollbackOpenAIAuth() {
	if !m.outcome.WroteConfig || m.outcome.ConfigPath == "" {
		return
	}
	cfg, err := config.Load(m.outcome.ConfigPath)
	if err != nil {
		return
	}
	dropped := false
	for {
		idx := -1
		for i, p := range cfg.Providers {
			if p.Kind == "openai-auth" {
				idx = i
				break
			}
		}
		if idx < 0 {
			break
		}
		updated, err := providerops.Remove(cfg, cfg.Providers[idx].Name)
		if err != nil {
			return
		}
		cfg = updated
		dropped = true
	}
	if !dropped {
		return
	}
	_ = config.Save(cfg, m.outcome.ConfigPath)
}

// viewOpenAIAuthScan renders the in-progress scan screen: the OAuth
// flow has completed, the token is persisted, and the wizard is
// probing each candidate model against the codex backend.
func (m wizardModel) viewOpenAIAuthScan() string {
	var b strings.Builder
	w := lineWidthFor(m.width)
	b.WriteString("\n  ")
	b.WriteString(m.spin.View())
	b.WriteString(" ")
	b.WriteString(m.styles.selected.Render("scanning available models"))
	b.WriteString("\n\n")
	b.WriteString("  ")
	b.WriteString(m.styles.hint.Render(truncate("Probing each candidate against the ChatGPT backend so the picker shows what your account actually supports. Takes a few seconds.", w-2)))
	b.WriteString("\n")
	return b.String()
}

// Update handles every keypress. We dispatch to per-step handlers so
// each screen owns its own keys and the function stays scannable.
func (m wizardModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.manualPage = false
		for i := range m.inputs {
			m.inputs[i].resize(inputWidthFor(m.width))
		}
		return m, nil
	case tea.BackgroundColorMsg:
		if msg.Color != nil {
			m.styles = newWizardStyles(m.palette, msg.IsDark())
			m.spin.Style = m.styles.progress
			for i := range m.inputs {
				m.inputs[i].setStyles(m.styles.inputStyles())
			}
		}
		return m, nil
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	case validationDoneMsg:
		for i := range m.inputs {
			if m.inputs[i].entry.Name == msg.provider {
				m.inputs[i].validating = false
				m.inputs[i].validation = msg.result
				// Surface a top-level confirmation banner on success so
				// it's unmistakable even after the user has advanced
				// past the key field. Cleared when leaving the provider
				// or starting a new validation. Failures stay on the
				// per-field glyph (validationGlyph) — a top banner for
				// every fail would shout, and the user is going to see
				// the ✗ next to the input anyway.
				if msg.result.Status == ValidationOK {
					m.notice = "✓ " + msg.provider + " key valid"
				}
				break
			}
		}
		return m, nil
	case writeDoneMsg:
		m.outcome = msg.outcome
		m.err = msg.err
		// If the write failed or openai-auth isn't on the picked list,
		// jump straight to stepDone like before. Otherwise route through
		// the inline OAuth flow before declaring success — the user
		// just authorized us in their head; finishing without the
		// browser sign-in would leave a half-configured provider.
		if msg.err == nil && pickedOpenAIAuth(m.activeChoices()) {
			m.step = stepOpenAIAuthLogin
			return m, startOpenAIAuthLoginCmd(m.ctx)
		}
		if msg.err == nil && pickedCopilot(m.activeChoices()) {
			m.step = stepCopilotLogin
			return m, startCopilotLoginCmd(m.ctx)
		}
		m.step = stepDone
		return m, tea.Quit
	case openAIAuthURLReadyMsg:
		if msg.err != nil {
			m.openAIAuthErr = msg.err
			// Apply already wrote the openai-auth profile to disk
			// before this step ran; roll it back so a port-bind /
			// browser-launch failure doesn't leave a broken profile
			// the user can't easily clean up. Same primitive
			// (providerops.Remove) the TUI's persist-on-failure path
			// uses — applied here as post-hoc rollback because the
			// wizard's batch write semantics make pure deferral
			// awkward.
			m.rollbackOpenAIAuth()
			m.step = stepDone
			return m, tea.Quit
		}
		m.openAIAuthPending = msg.pending
		m.openAIAuthURL = msg.pending.AuthURL
		return m, waitOpenAIAuthLoginCmd(m.ctx, msg.pending)
	case openAIAuthDoneMsg:
		m.openAIAuthErr = msg.err
		m.openAIAuthPending = nil
		// On login failure, skip the scan — there's nothing to scan
		// against. Otherwise transition to the scan step and dispatch
		// the scan cmd before declaring done.
		if msg.err != nil {
			// See URL-ready branch above: roll back the openai-auth
			// profile from the just-written config so a cancelled
			// sign-in doesn't leave the wizard's output broken. The
			// user gets a working config without openai-auth and the
			// review screen shows the failure so they know to retry.
			m.rollbackOpenAIAuth()
			m.step = stepDone
			return m, tea.Quit
		}
		m.openAIAuthAccessToken = msg.accessToken
		m.openAIAuthChatGPTAccountID = msg.chatgptAccountID
		m.step = stepOpenAIAuthScan
		return m, scanOpenAIAuthCmd(m.ctx, msg.accessToken, msg.chatgptAccountID)
	case openAIAuthScanDoneMsg:
		m.openAIAuthModels = msg.models
		m.openAIAuthScanErr = msg.err
		m.openAIAuthAccessToken = ""
		m.openAIAuthChatGPTAccountID = ""
		m.step = stepDone
		return m, tea.Quit
	case embedPullDoneMsg:
		if m.step != stepMemorySearch || !m.embedPulling {
			return m, nil
		}
		m.embedPulling = false
		if msg.err != nil {
			m.err = errors.New("Download failed; check Ollama and retry")
			return m, nil
		}
		m.embedChosenModel = msg.model
		m.ollamaProbe.Models = append(m.ollamaProbe.Models, msg.model)
		return m.enterReview(), nil
	case ollamaProbeDoneMsg:
		m.ollamaProbing = false
		if m.step == stepConfigure && m.configIdx < len(m.inputs) && m.inputs[m.configIdx].entry.Kind == "ollama" {
			m.ollamaProbe = msg.result
			m.err = nil
			cmd := m.focusActiveConfigField()
			return m, cmd
		}
		return m, nil
	case copilotDeviceCodeMsg:
		if msg.err != nil {
			m.copilotErr = msg.err
			m.step = stepDone
			return m, tea.Quit
		}
		m.copilotUserCode = msg.dc.UserCode
		m.copilotVerifyURI = msg.dc.VerificationURI
		return m, pollCopilotLoginCmd(m.ctx, msg.dc)
	case copilotAuthDoneMsg:
		m.copilotErr = msg.err
		m.step = stepDone
		return m, tea.Quit
	case tea.PasteMsg:
		m.manualPage = false
		// v2 delivers bracketed pastes as their own message type rather
		// than folding them into KeyPressMsg like v1's Paste-flagged
		// runes did — this wizard's Update never gained a case for it,
		// so a paste into the key/baseURL/project/model field was
		// silently dropped. Only stepConfigure has free-text fields.
		if m.step == stepConfigure {
			return m.updateConfigurePaste(msg)
		}
		return m, nil

	case tea.KeyPressMsg:
		switch msg.String() {
		case "pgup":
			return m.pageBody(-1), nil
		case "pgdown":
			return m.pageBody(1), nil
		}
		m.manualPage = false
		// Global keys.
		switch msg.String() {
		case "ctrl+c":
			m.aborted = true
			if m.openAIAuthPending != nil {
				// Release the loopback listener so the port frees
				// before exit.
				m.openAIAuthPending.Close()
				m.openAIAuthPending = nil
			}
			return m, tea.Quit
		case "esc":
			if m.step == stepWelcome {
				m.aborted = true
				return m, tea.Quit
			}
			// During inline OAuth or the post-login scan, esc is a
			// no-op — going back would tear down the listener (or
			// abandon a partial scan) without giving the user a
			// recovery path. Ctrl-C cancels cleanly.
			if m.step == stepOpenAIAuthLogin || m.step == stepOpenAIAuthScan || m.step == stepCopilotLogin {
				return m, nil
			}
			return m.goBack(), nil
		}
		switch m.step {
		case stepWelcome:
			return m.updateWelcome(msg)
		case stepProviders:
			return m.updateProviders(msg)
		case stepConfigure:
			return m.updateConfigure(msg)
		case stepActive:
			return m.updateActive(msg)
		case stepRouter:
			return m.updateRouter(msg)
		case stepMemorySearch:
			return m.updateMemorySearch(msg)
		case stepReview:
			return m.updateReview(msg)
		}
	}
	return m, nil
}

// goBack moves the step pointer one screen earlier. Empty
// implementation for stepConfigure: it walks the per-provider sub-
// loop backwards before crossing back to stepProviders.
func (m wizardModel) goBack() wizardModel {
	m.err = nil
	m.notice = ""
	switch m.step {
	case stepProviders:
		m.step = stepWelcome
	case stepConfigure:
		// Return to the provider list with the cursor on the row the
		// user was just editing — preserves orientation across the
		// back-and-forth pattern that's now the dominant flow.
		m.providerCursor = m.configIdx
		m.step = stepProviders
	case stepActive:
		// Was: step back into the last per-provider config screen via
		// the old enabledOrder loop. The new flow has no such loop;
		// the natural back step is the provider list itself.
		m.step = stepProviders
	case stepRouter:
		m.step = stepActive
	case stepMemorySearch:
		if m.embedPulling {
			return m
		}
		if m.embedConfirm || m.embedModelPicker {
			return m.backFromModelPicker()
		}
		m.step = stepActive
		if m.opts.EnableRouter {
			m.step = stepRouter
		}
	case stepReview:
		return m.enterMemorySearch()
	}
	return m
}

// =============================================================================
// stepWelcome
// =============================================================================

func (m wizardModel) updateWelcome(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter":
		// Cursor placement is handled in newWizardModel (first row
		// that still needs attention) and preserved across goBack —
		// nothing to do here besides the step transition.
		m.step = stepProviders
	}
	return m, nil
}

func (m wizardModel) viewWelcome() string {
	var b strings.Builder
	w := lineWidthFor(m.width)
	bulletW := w - 6 // leading "    → "
	b.WriteString("\n  " + truncate("Set up an AI coding assistant.", w-2) + "\n\n")
	for _, line := range []string{
		"Connect a provider: sign in, use an API key, or run Ollama locally.",
		"Choose the chat model that will answer and help with code.",
		keywordSearchDefault,
		"Semantic search also matches notes by meaning.",
	} {
		if bulletW > 0 {
			b.WriteString("    " + m.styles.progress.Render("→") + " " +
				strings.ReplaceAll(ansi.Wrap(line, bulletW, ""), "\n", "\n      ") + "\n")
		}
	}

	hasOllama := m.ollamaProbe.Reachable
	hasEnv := len(m.envSnap.SuggestedProviders) > 0
	if hasOllama || m.existingCfg || hasEnv {
		b.WriteString("\n  " + m.styles.heading.Render("Detected") + "\n")
		// labelW = visual width reserved for the row label so the
		// detail column lines up across rows. "existing config" is
		// the longest label at 15 runes; pad to 17 for breathing room.
		const labelW = 17
		row := func(glyph lipgloss.Style, mark, label, detail string) {
			pad := ""
			if visW := lipgloss.Width(label); visW < labelW {
				pad = strings.Repeat(" ", labelW-visW)
			}
			prefix := "    " + glyph.Render(mark) + "  " + label + pad + "  "
			budget := w - lipgloss.Width(prefix)
			b.WriteString(prefix + truncate(detail, budget) + "\n")
		}
		if hasOllama {
			detail := ollamaOrigin(m.ollamaProbe.BaseURL)
			detail += fmt.Sprintf(" · %d chat / %d search models",
				len(m.ollamaProbe.assistantModels()), len(DetectEmbeddingModels(m.ollamaProbe.Models)))
			row(m.styles.ok, "✓", "ollama running", detail)
		}
		if m.existingCfg {
			row(m.styles.warn, "◐", "existing config", "tunables preserved · providers merged")
		}
		if hasEnv {
			row(m.styles.ok, "✓", "env keys", strings.Join(m.envSnap.SuggestedProviders, ", "))
		}
	}
	return b.String()
}

// =============================================================================
// stepProviders — pick a provider to configure (no multi-select)
// =============================================================================
//
// Cursor index space is [0, len(Catalog)] — index len(Catalog) is the
// "Continue →" sentinel row at the bottom of the list. Enter on a
// catalog row drops directly into that provider's configure screen;
// Enter on Continue advances to stepActive. Replaces the old
// space/checkbox + commit-batch flow whose two-state UX (cursor vs.
// selection) repeatedly tripped users into pressing Enter expecting
// "select this" and getting "commit and advance."

const continueRowIdx = -1 // sentinel returned by cursorTarget for the Continue row

// cursorTarget returns the catalog index the cursor points at, or
// continueRowIdx (-1) when the cursor is on the Continue sentinel.
func (m wizardModel) cursorTarget() int {
	if m.providerCursor >= len(Catalog) {
		return continueRowIdx
	}
	return m.providerCursor
}

func (m wizardModel) updateProviders(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	maxCursor := len(Catalog) // includes Continue row at the bottom
	switch msg.String() {
	case "up", "k":
		if m.providerCursor > 0 {
			m.providerCursor--
		}
	case "down", "j":
		if m.providerCursor < maxCursor {
			m.providerCursor++
		}
	case "enter":
		if m.cursorTarget() == continueRowIdx {
			if len(m.activeChoices()) == 0 {
				m.err = errors.New("configure a provider with a chat model first")
				return m, nil
			}
			m.err = nil
			m.activeCursor = 0
			m.step = stepActive
			return m, nil
		}
		// Drop directly into configure for the cursor's provider.
		m.err = nil
		m.notice = ""
		m.configIdx = m.cursorTarget()
		// Reset the field cursor each time we re-enter so the user
		// always lands on the meaningful first field. fieldKind()
		// will skip the key field automatically when it's pre-filled
		// from env.
		m.inputs[m.configIdx].field = 0
		m.step = stepConfigure
		// Focus the right field on entry. Returned cmd is the
		// cursor-blink ticker — required for the input to render a
		// cursor and (via Update's focus gate) accept keys.
		focusCmd := m.focusActiveConfigField()
		return m, focusCmd
	}
	return m, nil
}

func (m wizardModel) viewProviders() stepBody {
	var b stepBody
	w := lineWidthFor(m.width)
	indent := "  "
	if w < 24 {
		indent = ""
	}
	rowW := w - 2*len(indent)
	header := "Enter to configure; ✓ means ready."
	b.WriteString("\n" + indent + m.styles.hint.Render(truncate(header, rowW)) + "\n\n")
	nameW := 0
	for _, e := range Catalog {
		nameW = max(nameW, lipgloss.Width(e.Name))
	}
	for i, e := range Catalog {
		ready := i < len(m.inputs) && m.inputs[i].hasAssistant()
		badge := ""
		badgeStyle := m.styles.muted
		if e.Name == "ollama" {
			badge = "[not running]"
			if m.ollamaProbe.Reachable {
				badge = fmt.Sprintf("[%d chat]", len(m.ollamaProbe.assistantModels()))
				badgeStyle = m.styles.ok
			}
		}

		// Reserve separate cursor and readiness columns so focus never
		// hides which providers are ready or shifts the text.
		cursor := " "
		focused := i == m.providerCursor
		if focused {
			b.markFocus()
			cursor = m.styles.ok.Render("❯")
		}
		marker := " "
		if ready {
			marker = m.styles.ok.Render("✓")
		}
		contentW := rowW - 4 // cursor and readiness columns
		if contentW <= 0 {
			b.WriteString(cursor)
			if ready && rowW >= 3 {
				b.WriteString(" " + marker)
			}
			b.WriteString("\n")
			continue
		}
		prefix := indent + cursor + " " + marker + " "
		name := truncate(e.Name, contentW)
		gap := nameW - lipgloss.Width(name) + 2
		descW := contentW - nameW - 2
		if badge != "" {
			badgeW := lipgloss.Width(badge)
			switch {
			case descW >= badgeW+3: // leave room for a description and separator
				descW -= badgeW + 1
			case contentW >= lipgloss.Width(name)+badgeW+1:
				descW = 0 // at narrow widths, keep the status next to the name
			default:
				badge = ""
			}
		}
		desc := ""
		if descW > 0 {
			desc = strings.Repeat(" ", gap) + truncate(e.Note, descW)
		}
		if badge != "" {
			badge = " " + badge
		}

		row := ""
		if focused {
			row = m.styles.optionSelected.Width(contentW).Render(name + desc + badge)
		} else {
			if ready {
				name = m.styles.selected.Render(name)
			}
			row = name + m.styles.muted.Render(desc) + badgeStyle.Render(badge)
		}
		b.WriteString(prefix + row + "\n")
	}
	// Continue remains a separate action below the catalog.
	b.WriteString("\n")
	n := len(m.activeChoices())
	contLabel := "Continue → (choose a chat model first)"
	contStyle := m.styles.dim
	if n > 0 {
		contStyle = m.styles.selected
		contLabel = fmt.Sprintf("Continue →  (%d %s ready)", n, pluralProviders(n))
		if lipgloss.Width(contLabel) > rowW-2 {
			contLabel = fmt.Sprintf("Continue → %d ready", n)
		}
	}
	// Continue can receive focus even before a provider is ready.
	cursor := " "
	contLabel = truncate(contLabel, rowW-2)
	if m.providerCursor == len(Catalog) {
		b.markFocus()
		cursor = m.styles.ok.Render("❯")
		if rowW > 2 {
			contLabel = m.styles.optionSelected.Width(rowW - 2).Render(contLabel)
		}
	} else {
		contLabel = contStyle.Render(contLabel)
	}
	b.WriteString(indent + cursor + " " + contLabel + "\n")
	return b
}

// pluralProviders formats the provider count on the Continue row.
func pluralProviders(n int) string {
	if n == 1 {
		return "provider"
	}
	return "providers"
}

// =============================================================================
// stepConfigure — per-provider key + model
// =============================================================================

func (m wizardModel) newProviderInputs(e CatalogEntry) providerInputs {
	return m.newProviderInputsWithModels(e, curatedAssistantModels)
}

func (m wizardModel) newProviderInputsWithModels(e CatalogEntry, models func(string) []catalog.Model) providerInputs {
	in := providerInputs{
		entry: e,
	}
	in.envHas = e.APIKeyEnv != "" && m.envSnap.Present[e.APIKeyEnv]
	in.field = 0

	w := inputWidthFor(m.width)

	in.key = textinput.New()
	in.key.Placeholder = "paste API key (input hidden)"
	in.key.EchoMode = textinput.EchoPassword
	in.key.EchoCharacter = '•'
	in.key.CharLimit = 256
	in.key.SetWidth(w)

	in.baseURL = textinput.New()
	in.baseURL.Placeholder = "https://your-endpoint/v1"
	in.baseURL.CharLimit = 256
	in.baseURL.SetWidth(w)

	in.project = textinput.New()
	in.project.Placeholder = "your-gcp-project-id"
	in.project.CharLimit = 128
	in.project.SetWidth(w)

	in.customModel = textinput.New()
	in.customModel.Placeholder = FreeFormModelPlaceholder(e.Name)
	in.customModel.CharLimit = 128
	in.customModel.SetWidth(w)
	in.setStyles(m.styles.inputStyles())

	// Pre-fill model defaults for free-form providers where we have a
	// reasonable starting tag — saves the user from typing one out
	// when they just want to accept defaults. Ollama gets the first
	// probed model (a real local model the user definitely has).
	// openai-auth gets gpt-5.5 (the canonical default — every ChatGPT
	// account, including free, has it; the post-login scan will
	// discover the rest of the user's allow-list and the picker will
	// show the full set on next session). For "custom" we have no
	// idea what their endpoint exposes, so we stay silent.
	//
	// nvidia-nim is deliberately NOT pre-filled. NIM API keys minted
	// at build.nvidia.com are commonly scoped to a single model —
	// silently auto-accepting our suggested default would steer
	// users into a 404 when their key wasn't minted for the model
	// we picked. The suggestion is still visible via the
	// FreeFormModelPlaceholder placeholder set above, so the user
	// knows what to type, but the empty-model guard in the save
	// handler forces an explicit pick.
	switch {
	case e.Kind == "ollama" && m.ollamaProbe.Reachable:
		if ids := m.ollamaProbe.assistantModels(); len(ids) > 0 {
			in.customModel.SetValue(ids[0])
			in.chosenModel = ids[0]
		}
	case e.Kind == "openai-auth":
		const openAIAuthDefault = "gpt-5.5"
		in.customModel.SetValue(openAIAuthDefault)
		in.chosenModel = openAIAuthDefault
	case e.Kind == "copilot":
		const copilotDefault = "claude-haiku-4.5"
		in.customModel.SetValue(copilotDefault)
		in.chosenModel = copilotDefault
	}
	// For curated kinds (anthropic/openai/gemini/xai), source the
	// model list from the curated catalog — the embedded
	// catalog.gen.json, augmented for Gemini from the local models.dev
	// snapshot so the picker offers newly published IDs even when the
	// generated catalog lags. Empty when the maintainer hasn't run
	// `go run ./cmd/yotta-models refresh` yet — in that case we
	// fall back to the free-form textinput so the wizard remains
	// usable without a populated catalog.
	//
	// openai-auth is curated but its model list is per-user and only
	// populated after the post-login scan — so the catalog is
	// intentionally empty here. We deliberately skip Curated() so the
	// UI renders the textinput (pre-filled with gpt-5.5) plus the
	// "discovered after sign-in" hint instead of the misleading
	// "yotta-models refresh" suggestion.
	if catalog.IsCuratedKind(e.Kind) && e.Kind != "openai-auth" && e.Kind != "copilot" {
		in.curatedModels = models(e.Kind)
		if len(in.curatedModels) > 0 {
			in.chosenModel = in.curatedModels[0].ID
		}
	}
	return in
}

// FreeFormModelPlaceholder picks the model-tag hint the textinput
// shows for free-form providers. The default tag shape varies by
// vendor — Anthropic uses "claude-<family>-<version>", OpenAI uses
// flat "gpt-X" / "o-N", Google uses "gemini-<gen>-<size>", Ollama
// uses "<family>:<size>", NIM uses "<org>/<model>". A single shared
// example would mislead more than half. The strings are recent
// shapes, not endorsements — the Note for each provider points to
// the live docs so users get current model names without us
// curating a stale list. Exported so internal/tui/provider_picker.go
// can reuse the same hints in the /provider Add form.
func FreeFormModelPlaceholder(name string) string {
	switch name {
	case "anthropic":
		return "claude-sonnet-4-6"
	case "openai":
		return "gpt-4o"
	case "gemini":
		return "gemini-2.5-flash"
	case "xai":
		return "grok-4.20-0309-non-reasoning"
	case "ollama":
		return "llama3.1:8b"
	case "nvidia-nim":
		return "nvidia/nemotron-3-super-120b-a12b"
	case "copilot-auth":
		return "claude-haiku-4.5"
	case "vertex-claude":
		// Vertex qualifies Claude ids with a version suffix; the bare id
		// is not servable.
		return "claude-sonnet-4-5@20250929"
	case "vertex-gemini":
		// The adapter also accepts bare gemini-* for older configs and
		// normalizes it at request time.
		return "google/gemini-2.5-pro"
	case "custom":
		return "your-model-name"
	}
	return "model tag"
}

// configHeading builds the per-provider configure header.
func (m wizardModel) configHeading() string {
	if m.configIdx >= len(m.inputs) {
		return "Configure provider"
	}
	in := m.inputs[m.configIdx]
	return fmt.Sprintf("Configure %s  (%d/%d)",
		in.entry.Name, m.configIdx+1, len(m.inputs))
}

// focusActiveConfigField focuses the textinput appropriate for the
// current provider+field combination and returns the cursor-blink
// cmd Focus() yields. Bubbles' textinput.Update is a no-op when
// !focused, so missing this call silently drops every keystroke —
// that's the bug class this function exists to prevent. Callers
// must batch the returned cmd into their tea.Cmd return so the
// cursor renders.
func (m *wizardModel) focusActiveConfigField() tea.Cmd {
	if m.configIdx >= len(m.inputs) {
		return nil
	}
	in := &m.inputs[m.configIdx]
	in.key.Blur()
	in.baseURL.Blur()
	in.project.Blur()
	in.customModel.Blur()
	switch m.fieldKind() {
	case "key":
		return in.key.Focus()
	case "baseURL":
		return in.baseURL.Focus()
	case "project":
		return in.project.Focus()
	case "model":
		// Model pickers drive selection via arrow keys, so no
		// textinput needs focus. Free-form providers still focus
		// customModel so typed model tags are accepted.
		if !m.modelPickerActive(*in) && !m.ollamaNeedsChat(*in) {
			return in.customModel.Focus()
		}
	}
	return nil
}

// fieldKind returns the symbolic kind of the current field, taking
// the provider's nature into account. Custom-baseURL only exists for
// the "custom" entry; key field is suppressed when the provider has
// no APIKeyEnv (Ollama) or the env already has the key.
func (m wizardModel) fieldKind() string {
	if m.configIdx >= len(m.inputs) {
		return ""
	}
	in := m.inputs[m.configIdx]
	switch in.field {
	case 0:
		if isCombinedVertexEntry(in.entry) || in.entry.Kind == "vertex" || in.entry.Kind == "vertex-anthropic" {
			return "family"
		}
		// Providers without API keys usually jump straight to model
		// selection. Vertex is the exception: it has no API key, but
		// the project/location live inside base_url and the catalog
		// entry is only a PROJECT template, so setup must stop on the
		// Base URL field.
		if in.entry.Name == "custom" {
			return "key"
		}
		if in.entry.APIKeyEnv == "" || in.envHas {
			if in.entry.Kind == "vertex" || in.entry.Kind == "vertex-anthropic" {
				return "project"
			}
			if providerNeedsBaseURLInput(in.entry) {
				return "baseURL"
			}
			return "model"
		}
		return "key"
	case 1:
		if in.entry.Name == "custom" {
			return "baseURL"
		}
		if isCombinedVertexEntry(in.entry) || in.entry.Kind == "vertex" || in.entry.Kind == "vertex-anthropic" {
			return "project"
		}
		return "model"
	case 2:
		return "model"
	}
	return ""
}

func (m wizardModel) updateConfigure(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.configIdx >= len(m.inputs) {
		return m, nil
	}
	in := &m.inputs[m.configIdx]
	if in.entry.Kind == "ollama" {
		if msg.String() == "ctrl+r" || (msg.String() == "r" && m.ollamaNeedsChat(*in)) {
			return m.refreshOllama()
		}
		if m.ollamaProbing || m.ollamaNeedsChat(*in) {
			return m, nil
		}
	}
	// When a picker is active (curated cloud providers, or Ollama with
	// detected local models), Down/Up navigate the model list rather
	// than switching wizard fields. Tab/Shift+Tab still switch fields
	// so the user can jump back to key without leaving the screen.
	familyPickerActive := m.familyPickerActive(*in)
	modelPickerActive := m.modelPickerActive(*in)
	switch msg.String() {
	case "tab":
		in.field = nextField(*in)
		return m, m.focusActiveConfigField()
	case "shift+tab":
		in.field = prevField(*in)
		return m, m.focusActiveConfigField()
	case "down":
		if familyPickerActive {
			in.vertexFamily = VertexFamilyClaude
			m.applyVertexFamily(in.vertexFamily)
			return m, nil
		}
		if modelPickerActive {
			if in.modelCursor < len(m.modelPickerIDs(*in))-1 {
				in.modelCursor++
			}
			return m, nil
		}
		in.field = nextField(*in)
		return m, m.focusActiveConfigField()
	case "up":
		if familyPickerActive {
			in.vertexFamily = VertexFamilyGemini
			m.applyVertexFamily(in.vertexFamily)
			return m, nil
		}
		if modelPickerActive {
			if in.modelCursor > 0 {
				in.modelCursor--
			}
			return m, nil
		}
		in.field = prevField(*in)
		return m, m.focusActiveConfigField()
	case "ctrl+s":
		// Skip key for this provider — user expects the key to be
		// in env at runtime even though it isn't right now.
		in.skipKey = true
		in.field = 1
		if in.entry.Name != "custom" && !providerNeedsBaseURLInput(in.entry) {
			in.field = 2
		}
		return m, m.focusActiveConfigField()
	case "enter":
		// Validate before advancing. If on key field, capture key
		// and move to next field. If on last field (model), advance
		// to next provider or step.
		switch m.fieldKind() {
		case "family":
			m.applyVertexFamily(in.vertexFamily)
			m.err = nil
			in.field = 1
			return m, m.focusActiveConfigField()
		case "key":
			if in.entry.APIKeyEnv != "" && !in.envHas && !in.skipKey {
				if strings.TrimSpace(in.key.Value()) == "" {
					m.err = errors.New("API key empty (ctrl+s to skip)")
					return m, nil
				}
			}
			m.err = nil
			in.field = 1
			if in.entry.Name != "custom" && !providerNeedsBaseURLInput(in.entry) {
				in.field = 2 // skip baseURL/project for non-custom providers that do not need it
			}
			focusCmd := m.focusActiveConfigField()
			// Kick off async validation if we got a key. Clear the
			// previous success banner before kicking off — if we don't,
			// the old "✓ key valid" hangs in the chrome while the new
			// key is being checked, which reads like the new key is
			// already approved.
			if v := strings.TrimSpace(in.key.Value()); v != "" && !m.opts.SkipValidation {
				in.validating = true
				in.validation = ValidationResult{}
				m.notice = ""
				provider := in.entry
				return m, tea.Batch(focusCmd, func() tea.Msg {
					res := ValidateKey(m.ctx, provider, v)
					return validationDoneMsg{provider: provider.Name, result: res}
				})
			}
			return m, focusCmd
		case "project":
			project := strings.TrimSpace(in.project.Value())
			if project == "" {
				m.err = errors.New("GCP project ID is required")
				return m, nil
			}
			in.baseURL.SetValue(VertexBaseURL(in.vertexFamily, project))
			m.err = nil
			in.field = 2
			return m, m.focusActiveConfigField()
		case "baseURL":
			if strings.TrimSpace(in.baseURL.Value()) == "" {
				m.err = errors.New("base URL is required")
				return m, nil
			}
			m.err = nil
			in.field = 2
			return m, m.focusActiveConfigField()
		case "model":
			if in.entry.Kind == "vertex" || in.entry.Kind == "vertex-anthropic" {
				project := strings.TrimSpace(in.project.Value())
				if project == "" {
					m.err = errors.New("GCP project ID is required before saving")
					in.field = 1
					return m, m.focusActiveConfigField()
				}
				in.baseURL.SetValue(VertexBaseURL(in.vertexFamily, project))
			}
			// Refuse to mark a provider configured if its API key isn't
			// available somewhere — env, .env via in.key, or explicit
			// Ctrl+S skip. Without this guard the user can Tab past
			// the key field (or have the wizard auto-skip on envHas)
			// and end up with a provider in their config that fails at
			// runtime with a confusing 401. Bounces the cursor back to
			// the key field with an actionable error.
			if in.entry.APIKeyEnv != "" && !in.envHas && !in.skipKey &&
				strings.TrimSpace(in.key.Value()) == "" {
				m.err = errors.New("API key required before saving (ctrl+s to skip and set later)")
				in.field = 0
				return m, m.focusActiveConfigField()
			}
			// Validate model. Providers with a picker commit the
			// highlighted row; everything else takes the textinput value.
			if ids := m.modelPickerIDs(*in); len(ids) > 0 {
				if in.modelCursor < 0 || in.modelCursor >= len(ids) {
					in.modelCursor = 0
				}
				in.chosenModel = ids[in.modelCursor]
			} else {
				name := strings.TrimSpace(in.customModel.Value())
				if name == "" {
					m.err = errors.New("model tag required")
					return m, nil
				}
				if isEmbeddingModel(name) {
					m.err = fmt.Errorf("%q is for search; enter a chat model", name)
					return m, nil
				}
				in.chosenModel = name
			}
			m.err = nil
			// The success banner from this provider's validation is
			// scoped to this provider — drop it before we advance.
			m.notice = ""
			// Mark this provider configured and return to the provider
			// list so the user can pick another or hit Continue. No
			// more auto-advance to the next provider in a hard-coded
			// loop — the user chooses pace and order.
			if in.entry.Kind == "vertex" || in.entry.Kind == "vertex-anthropic" {
				project := strings.TrimSpace(in.project.Value())
				if project == "" {
					m.err = errors.New("GCP project ID is required before saving")
					in.field = 1
					return m, m.focusActiveConfigField()
				}
				in.baseURL.SetValue(VertexBaseURL(in.vertexFamily, project))
			}
			m.inputs[m.configIdx].configured = true

			m.providerCursor = m.configIdx
			m.step = stepProviders
			return m, nil
		}
	}

	// Per-field updates.
	var cmd tea.Cmd
	switch m.fieldKind() {
	case "family":
		switch msg.String() {
		case "left", "h", "up", "k":
			in.vertexFamily = VertexFamilyGemini
			m.applyVertexFamily(in.vertexFamily)
		case "right", "l", "down", "j":
			in.vertexFamily = VertexFamilyClaude
			m.applyVertexFamily(in.vertexFamily)
		}
	case "key":
		in.key, cmd = in.key.Update(msg)
	case "project":
		in.project, cmd = in.project.Update(msg)
	case "baseURL":
		in.baseURL, cmd = in.baseURL.Update(msg)
	case "model":
		// Model pickers handle Up/Down at the top of updateConfigure
		// (so they don't fall through to nextField); j/k vim-style
		// keystrokes still arrive here and drive the cursor too. Free-
		// form providers route everything to customModel.
		if m.modelPickerActive(*in) {
			switch msg.String() {
			case "k":
				if in.modelCursor > 0 {
					in.modelCursor--
				}
			case "j":
				if in.modelCursor < len(m.modelPickerIDs(*in))-1 {
					in.modelCursor++
				}
			}
		} else {
			in.customModel, cmd = in.customModel.Update(msg)
		}
	}
	return m, cmd
}

// updateConfigurePaste forwards a bracketed paste to whichever
// per-provider field currently has focus, mirroring the per-field tail
// of updateConfigure above. Paste carries no navigation semantics (no
// Tab/Enter/model-picker-cursor to intercept), so this is a direct
// handoff to the focused textinput.
func (m wizardModel) updateConfigurePaste(msg tea.PasteMsg) (tea.Model, tea.Cmd) {
	if m.configIdx >= len(m.inputs) {
		return m, nil
	}
	in := &m.inputs[m.configIdx]
	var cmd tea.Cmd
	switch m.fieldKind() {
	case "key":
		in.key, cmd = in.key.Update(msg)
	case "project":
		in.project, cmd = in.project.Update(msg)
	case "baseURL":
		in.baseURL, cmd = in.baseURL.Update(msg)
	case "model":
		if !m.modelPickerActive(*in) && !m.ollamaNeedsChat(*in) && !(in.entry.Kind == "ollama" && m.ollamaProbing) {
			in.customModel, cmd = in.customModel.Update(msg)
		}
	}
	return m, cmd
}

func (m *wizardModel) applyVertexFamily(f VertexFamily) {
	if m.configIdx >= len(m.inputs) {
		return
	}
	in := &m.inputs[m.configIdx]
	in.vertexFamily = f
	entry := f.CatalogEntry()
	in.entry = entry
	in.baseURL.SetValue(VertexBaseURL(f, strings.TrimSpace(in.project.Value())))
	in.curatedModels = nil
	in.modelCursor = 0
	in.chosenModel = ""
	if catalog.IsCuratedKind(entry.Kind) {
		in.curatedModels = curatedAssistantModels(entry.Kind)
		if len(in.curatedModels) > 0 {
			in.chosenModel = in.curatedModels[0].ID
		}
	}
}

func (m wizardModel) familyPickerActive(in providerInputs) bool {
	return m.fieldKind() == "family" && (isCombinedVertexEntry(in.entry) || in.entry.Kind == "vertex" || in.entry.Kind == "vertex-anthropic")
}

// modelPickerActive reports whether the current model field is driven
// by arrow-key selection instead of a textinput. Ollama joins curated
// providers here only when the probe returned concrete local models.
func (m wizardModel) modelPickerActive(in providerInputs) bool {
	return m.fieldKind() == "model" && len(m.modelPickerIDs(in)) > 0
}

// modelPickerIDs returns the model IDs currently shown in the default
// model picker. Curated providers use the catalog; Ollama uses the
// live probe so detected local models are selectable instead of being
// hidden in a passive hint below a free-form input.
func (m wizardModel) modelPickerIDs(in providerInputs) []string {
	if len(in.curatedModels) > 0 {
		ids := make([]string, 0, len(in.curatedModels))
		for _, model := range in.curatedModels {
			ids = append(ids, model.ID)
		}
		return ids
	}
	if in.entry.Kind == "ollama" && m.ollamaProbe.Reachable {
		return m.ollamaProbe.assistantModels()
	}
	return nil
}

func curatedAssistantModels(kind string) []catalog.Model {
	var models []catalog.Model
	for _, model := range catalog.Curated(kind) {
		if !isEmbeddingModel(model.ID) && model.MaxOutput != 1 {
			models = append(models, model)
		}
	}
	return models
}

func (m wizardModel) ollamaNeedsChat(in providerInputs) bool {
	return in.entry.Kind == "ollama" && (!m.ollamaProbe.Reachable || len(m.ollamaProbe.assistantModels()) == 0)
}

func (m wizardModel) refreshOllama() (tea.Model, tea.Cmd) {
	if m.ollamaProbing {
		return m, nil
	}
	m.ollamaProbing = true
	// An explicit recheck invalidates the wizard selection until a model
	// is picked again. Unselected on-disk profiles remain untouched by merge.
	m.inputs[m.configIdx].configured = false
	m.inputs[m.configIdx].modelCursor = 0
	return m, tea.Batch(m.spin.Tick, func() tea.Msg {
		return ollamaProbeDoneMsg{result: ProbeOllama(m.ctx, "")}
	})
}

func effectiveProviderEntry(in providerInputs) CatalogEntry {
	if isCombinedVertexEntry(in.entry) || in.entry.Kind == "vertex" || in.entry.Kind == "vertex-anthropic" {
		return in.vertexFamily.CatalogEntry()
	}
	return in.entry
}

func isCombinedVertexEntry(e CatalogEntry) bool {
	return e.Name == "google-vertex"
}

func providerNeedsBaseURLInput(e CatalogEntry) bool {
	return e.Kind == "vertex" || e.Kind == "vertex-anthropic" || isCombinedVertexEntry(e)
}

func nextField(in providerInputs) int {
	switch in.field {
	case 0:
		if in.entry.Name == "custom" || providerNeedsBaseURLInput(in.entry) {
			return 1
		}
		return 2
	case 1:
		return 2
	case 2:
		return 0
	}
	return 0
}

func prevField(in providerInputs) int {
	switch in.field {
	case 0:
		return 2
	case 1:
		return 0
	case 2:
		if in.entry.Name == "custom" || providerNeedsBaseURLInput(in.entry) {
			return 1
		}
		return 0
	}
	return 0
}

func (m wizardModel) viewConfigure() stepBody {
	if m.configIdx >= len(m.inputs) {
		return stepBody{}
	}
	in := m.inputs[m.configIdx]
	var b stepBody
	w := lineWidthFor(m.width)
	b.WriteString("\n")
	kindLabel := "  " + m.styles.muted.Render("kind:     ")
	b.WriteString(kindLabel + truncate(in.entry.Kind, w-lipgloss.Width(kindLabel)) + "\n")
	urlLabel := "  " + m.styles.muted.Render("base URL: ")
	if in.entry.Name == "custom" {
		b.WriteString(urlLabel + m.styles.dim.Render("(enter below)") + "\n")
	} else {
		baseURL := in.entry.BaseURL
		if in.entry.Kind == "ollama" {
			baseURL = ollamaOrigin(m.ollamaProbe.BaseURL)
			if baseURL == "" {
				baseURL = "(unknown)"
			}
		}
		b.WriteString(urlLabel + m.styles.path.Render(truncate(baseURL, w-lipgloss.Width(urlLabel))) + "\n")
	}
	b.WriteString("\n")

	// Vertex family row.
	if isCombinedVertexEntry(in.entry) || strings.HasPrefix(in.entry.Name, "vertex-") {
		b.WriteString("  " + m.fieldHeading("Model family", m.fieldKind() == "family"))
		b.WriteString("\n")
		families := []VertexFamily{VertexFamilyGemini, VertexFamilyClaude}
		for _, family := range families {
			cursor := "    "
			if m.fieldKind() == "family" && in.vertexFamily == family {
				b.markFocus()
				cursor = "  ▸ "
			}
			label := cursor + family.Label()
			if in.vertexFamily == family {
				label += " ✓"
			}
			style := m.styles.muted
			if m.fieldKind() == "family" && in.vertexFamily == family {
				style = m.styles.selected
			}
			b.WriteString(style.Render(truncate(label, w-2)))
			b.WriteString("\n")
		}
		b.WriteString("  ")
		b.WriteString(m.styles.dim.Render(truncate("↑↓ choose Gemini or Claude; each uses a different Vertex API", w-2)))
		b.WriteString("\n\n")
	}

	// Key row.
	if in.entry.APIKeyEnv != "" {
		b.WriteString("  " + m.fieldHeading("API key", m.fieldKind() == "key"))
		b.WriteString("\n")
		if m.fieldKind() == "key" {
			b.markFocus()
		}
		b.WriteString("  ")
		switch {
		case in.envHas:
			line := "✓ found in env $" + in.entry.APIKeyEnv + " — using as-is"
			b.WriteString(m.styles.ok.Render(truncate(line, w-2)))
		case in.skipKey:
			line := "• skipped — set $" + in.entry.APIKeyEnv + " before launching"
			b.WriteString(m.styles.hint.Render(truncate(line, w-2)))
		default:
			keyView := in.key.View()
			b.WriteString(keyView)
			b.WriteString("  ")
			glyphWidth := w - lipgloss.Width(keyView) - 4
			b.WriteString(m.validationGlyph(in, m.spin.View(), glyphWidth))
		}
		b.WriteString("\n  ")
		b.WriteString(m.styles.dim.Render(truncate("env var: $"+in.entry.APIKeyEnv, w-2)))
		// Provider-specific contextual help on validation failure. NIM
		// keys minted from build.nvidia.com are commonly scoped to a
		// single model, so /chat/completions returns 404 when the key
		// is valid but doesn't include the requested model — and our
		// /v1/models probe sometimes also 404s on those keys. Surface
		// the explanation here at the point of failure rather than as
		// a preemptive warning on the provider-pick screen.
		if in.entry.Name == "nvidia-nim" && in.validation.HTTPStatus == 404 {
			b.WriteString("\n  ")
			b.WriteString(m.styles.dim.Render(truncate("NVIDIA NIM keys are often per-model. Check build.nvidia.com.", w-2)))
		}
		b.WriteString("\n\n")
	}

	// Project row for Vertex. The full base_url is derived from the
	// project id and selected family so users do not have to edit a long
	// endpoint by hand.
	if in.entry.Kind == "vertex" || in.entry.Kind == "vertex-anthropic" {
		b.WriteString("  " + m.fieldHeading("GCP project", m.fieldKind() == "project"))
		b.WriteString("\n")
		if m.fieldKind() == "project" {
			b.markFocus()
		}
		b.WriteString("  " + in.project.View())
		b.WriteString("\n")
		project := strings.TrimSpace(in.project.Value())
		b.WriteString("  ")
		b.WriteString(m.styles.dim.Render(truncate("full URL: "+VertexBaseURL(in.vertexFamily, project), w-2)))
		b.WriteString("\n\n")
	}

	// Custom base URL row. Vertex derives its full URL from the GCP
	// project field above, so users do not edit the raw endpoint.
	if in.entry.Name == "custom" {
		b.WriteString("  " + m.fieldHeading("Base URL", m.fieldKind() == "baseURL"))
		b.WriteString("\n")
		if m.fieldKind() == "baseURL" {
			b.markFocus()
		}
		b.WriteString("  " + in.baseURL.View())
		b.WriteString("\n\n")
	}

	// Model row.
	b.WriteString("  " + m.fieldHeading("Assistant model", m.fieldKind() == "model"))
	b.WriteString("\n")
	if len(in.curatedModels) > 0 {
		// Compute the largest model-name pad that still leaves room
		// for the cursor + capability chips + context-window label on
		// this terminal width. Falls back to 28 (the historic value)
		// on wide terminals and shrinks gracefully on narrow ones —
		// never wider than the longest name in the list.
		nameW := curatedModelNameColumnWidth(in.curatedModels, w)
		for i, model := range in.curatedModels {
			label := truncate(model.Label(), nameW)
			selected := i == in.modelCursor && m.fieldKind() == "model"
			chips := wizardCapChips(model.Capabilities) // plain text already
			ctxLabel := ""
			if model.ContextWindow > 0 {
				ctxLabel = fmt.Sprintf("ctx %dK", model.ContextWindow/1000)
			}
			if selected {
				if w < 32 {
					label = model.Label()
				}
				// Cursor row: plain content, full-row bar.
				content := label
				if pad := nameW - lipgloss.Width(label); pad > 0 {
					content += strings.Repeat(" ", pad)
				}
				if chips != "" {
					content += "  " + chips
				}
				if ctxLabel != "" {
					content += "  " + ctxLabel
				}
				b.markFocus()
				b.WriteString(m.renderRowBar(content) + "\n")
			} else {
				name := lipgloss.NewStyle().Width(nameW).Render(label)
				line := name
				if chips != "" {
					line += "  " + m.styles.muted.Render(chips)
				}
				if ctxLabel != "" {
					line += "  " + m.styles.muted.Render(ctxLabel)
				}
				b.WriteString("  " + truncate(line, lineWidthFor(m.width)) + "\n")
			}
		}
	} else if m.ollamaProbing && in.entry.Kind == "ollama" || m.ollamaNeedsChat(in) {
		status := "No Ollama chat models installed."
		guidance := "Embedding models are for search only."
		if !m.ollamaProbe.Reachable {
			status = "Cannot reach Ollama."
			guidance = "Check OLLAMA_HOST or run ollama serve."
		}
		lines := []string{
			status, guidance,
			"Run: ollama pull llama3.1:8b",
			"Then press r to refresh, or Esc to",
			"choose another provider.",
		}
		if m.ollamaProbing {
			lines = []string{"Checking for chat models…"}
		}
		b.markFocus()
		for _, line := range lines {
			b.WriteString(ansi.Wrap(line, w, "") + "\n")
		}
	} else if ids := m.modelPickerIDs(in); len(ids) > 0 {
		for i, model := range ids {
			selected := i == in.modelCursor && m.fieldKind() == "model"
			label := truncate(model, w-2)
			if selected {
				b.markFocus()
				b.WriteString(m.renderRowBar(label) + "\n")
				continue
			}
			b.WriteString("  " + label + "\n")
		}
	} else {
		if m.fieldKind() == "model" {
			b.markFocus()
		}
		b.WriteString("  " + in.customModel.View())
		switch {
		case in.entry.Kind == "openai-auth":
			b.WriteString("\n  ")
			b.WriteString(m.styles.hint.Render("(your full model list is discovered after browser sign-in below — gpt-5.5 is the universal default)"))
		case in.entry.Kind == "copilot":
			b.WriteString("\n  ")
			b.WriteString(m.styles.hint.Render("(your model list is cached after device code sign-in — run `yottacode copilot-auth login` after setup)"))
		case catalog.IsCuratedKind(in.entry.Kind):
			b.WriteString("\n  ")
			b.WriteString(m.styles.hint.Render("(catalog empty — run `go run ./cmd/yotta-models refresh` to populate)"))
		}
	}
	return b
}

// ---------------------------------------------------------------------------
// stepMemorySearch
// ---------------------------------------------------------------------------

const keywordSearchDefault = "Keyword memory search works by default without Ollama."

const (
	searchEnable = iota
	searchSkip
)

// searchOptions puts the saved model first if it is still installed, then
// prefers recognized local models over any downloads.
func (m wizardModel) searchOptions() []EmbeddingModelInfo {
	if m.ollamaProbe.embeddingEndpoint() == "" {
		return nil
	}
	var options []EmbeddingModelInfo
	saved := strings.TrimSuffix(strings.TrimSpace(m.savedEmbedModel), ":latest")
	if saved != "" {
		for _, name := range m.ollamaProbe.Models {
			if strings.TrimSuffix(strings.TrimSpace(name), ":latest") == saved {
				options = append(options, EmbeddingModelInfo{Name: saved, Desc: "installed"})
				break
			}
		}
	}
	for _, name := range DetectEmbeddingModels(m.ollamaProbe.Models) {
		if len(options) == 0 || options[0].Name != name {
			options = append(options, EmbeddingModelInfo{Name: name, Desc: "installed"})
		}
	}
	if len(options) == 0 {
		return KnownEmbeddingModels
	}
	return options
}

func hasAlternateSearchModels(options []EmbeddingModelInfo) bool {
	return len(options) > 1 && options[0].Size == ""
}

func (m wizardModel) keepsRetrieval() bool {
	return m.existingCfg && (!m.opts.Force || m.keepForcedRetrieval)
}

func (m wizardModel) enterReview() wizardModel {
	m.finalPlan = m.assemblePlan()
	m.reviewCursor = 0
	m.step = stepReview
	return m
}

func (m wizardModel) enterMemorySearch() wizardModel {
	m.step = stepMemorySearch
	m.embedModelPicker = false
	m.embedConfirm = false
	m.embedChosenModel = ""
	m.embedCursor = searchSkip
	m.err = nil
	return m
}

func (m wizardModel) backFromModelPicker() wizardModel {
	m.embedModelPicker = false
	m.embedConfirm = false
	m.embedChosenModel = ""
	m.embedCursor = searchSkip
	m.err = nil
	return m
}

func (m wizardModel) openModelPicker() wizardModel {
	m.embedModelPicker = true
	m.embedCursor = 0 // Back
	return m
}

func (m wizardModel) updateMemorySearch(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.embedPulling {
		return m, nil
	}
	if m.ollamaProbe.embeddingEndpoint() == "" {
		// Skip is the only action, even if the previous focus was on a model.
		m = m.backFromModelPicker()
		if msg.String() == "enter" {
			m.embedChosenModel = ""
			return m.enterReview(), nil
		}
		return m, nil
	}

	options := m.searchOptions()
	if m.embedConfirm {
		switch msg.String() {
		case "up", "k", "shift+tab", "down", "j", "tab":
			m.embedCursor = 1 - m.embedCursor
		case "enter":
			if m.embedCursor == 0 {
				return m.backFromModelPicker(), nil
			}
			l := m.layout()
			if l.bodyTotal > l.bodyRows {
				return m, nil // Do not accept consent with a clipped disclosure.
			}
			option := options[0]
			if m.embedModelPicker {
				option = options[m.embedConsentOption]
			}
			if option.Size == "" {
				m.embedChosenModel = option.Name
				return m.enterReview(), nil
			}
			m.embedPulling = true
			m.err = nil
			baseURL := m.ollamaProbe.embeddingEndpoint()
			return m, tea.Batch(m.spin.Tick, func() tea.Msg {
				err := OllamaPull(m.ctx, baseURL, option.Name)
				return embedPullDoneMsg{model: option.Name, err: err}
			})
		}
		return m, nil
	}
	if !m.embedModelPicker {
		switch msg.String() {
		case "up", "k", "shift+tab":
			m.embedCursor = searchEnable
		case "down", "j", "tab":
			m.embedCursor = searchSkip
		case "m":
			if hasAlternateSearchModels(options) {
				return m.openModelPicker(), nil
			}
		case "enter":
			if m.embedCursor == searchSkip {
				m.embedChosenModel = ""
				return m.enterReview(), nil
			}
			if options[0].Size != "" {
				// Opening setup is not permission to download.
				return m.openModelPicker(), nil
			}
			m.embedConfirm, m.embedCursor = true, 0 // Back is the safe default.
			return m, nil
		}
		return m, nil
	}

	last := len(options) // Row 0 is Back, model choices start at row 1.
	switch msg.String() {
	case "up", "k", "shift+tab":
		m.embedCursor = max(0, m.embedCursor-1)
		m.err = nil
	case "down", "j", "tab":
		m.embedCursor = min(last, m.embedCursor+1)
		m.err = nil
	case "enter":
		if m.embedCursor == 0 {
			return m.backFromModelPicker(), nil
		}
		m.embedConsentOption = m.embedCursor - 1
		m.embedConfirm, m.embedCursor = true, 0
		return m, nil
	}
	return m, nil
}

func (m wizardModel) viewMemorySearch() stepBody {
	var b stepBody
	w := lineWidthFor(m.width)
	line := func(text string) {
		b.WriteString(ansi.Wrap(text, w, "") + "\n")
	}
	endpoint := m.ollamaProbe.embeddingEndpoint()
	if m.embedConfirm && endpoint != "" {
		if m.embedPulling {
			line("Downloading an embedding model…")
			return b
		}
		line("Send prompts and memory notes to Ollama:")
		line(endpoint)
		line("Automatic recall can send past chats for indexing.")
		action := "Allow embeddings"
		if m.embedModelPicker && m.searchOptions()[m.embedConsentOption].Size != "" {
			action = "Allow embeddings and download"
		}
		m.renderMemoryChoices(&b, []string{"Back", action}, m.embedCursor)
		return b
	}
	if endpoint == "" || !m.embedModelPicker {
		skip := "Skip for now (keyword search only)"
		if m.keepsRetrieval() {
			skip = "Skip for now (keep existing settings)"
		}
		if endpoint == "" {
			if origin := ollamaOrigin(m.ollamaProbe.BaseURL); origin != "" {
				line("Ollama destination: " + origin)
			}
			if !m.ollamaProbe.Reachable {
				line("Ollama status: Unreachable")
			} else {
				line("Remote or unverified Ollama: semantic setup deferred.")
				if m.keepsRetrieval() {
					line("Skip keeps existing retrieval settings unchanged.")
				}
			}
			line("To enable semantic search later, install or start Ollama locally, then run /setup in the TUI and restart yottacode.")
			b.WriteString("\n")
			m.renderMemoryChoices(&b, []string{skip}, 0)
			if m.ollamaProbe.BaseURL != "" {
				// Show the destination first, even if Skip is below the fold.
				b.focus = 0
			}
			return b
		}

		line("yottacode searches saved notes by keyword out of the box. Adding a local Ollama embedding model lets it match notes by meaning even when the exact wording differs.")
		b.WriteString("\n")
		status := "Detected locally"
		// Wrap before styling so the marker remains intact on narrow screens.
		wrapped := ansi.Wrap("Ollama status: ● "+status, w, "")
		b.WriteString(strings.Replace(wrapped, "●", m.styles.ok.Render("●"), 1) + "\n\n")
		options := m.searchOptions()
		recommended := options[0]
		detail := "installed, no download"
		if recommended.Size != "" {
			detail = recommended.Size
		}
		action := "Enable semantic search with " + recommended.Name + " (" + detail + ")"
		m.renderMemoryChoices(&b, []string{action, skip}, m.embedCursor)
		return b
	}

	options := m.searchOptions()
	switch {
	case options[0].Size != "":
		line("Choose an embedding model to download for the semantic search.")
	default:
		line("Choose an installed embedding model for the semantic search.")
	}
	labels := []string{"Back"}
	for _, option := range options {
		if option.Size == "" {
			labels = append(labels, "Use "+option.Name+" · installed")
		} else {
			labels = append(labels, "Download "+option.Name+" · "+option.Size+" · "+option.Desc)
		}
	}
	m.renderMemoryChoices(&b, labels, m.embedCursor)
	return b
}

// wizardCapChips renders the "thinking · vision · pdf"-style chip
// row for a curated model. Same semantics as the TUI picker: only
// known-true capabilities are shown; unknown/false stay silent.
func wizardCapChips(c catalog.Capabilities) string {
	parts := make([]string, 0, 5)
	if c.Thinking != nil && *c.Thinking {
		parts = append(parts, "thinking")
	}
	if c.Vision != nil && *c.Vision {
		parts = append(parts, "vision")
	}
	if c.PDF != nil && *c.PDF {
		parts = append(parts, "pdf")
	}
	if c.StructuredOutputs != nil && *c.StructuredOutputs {
		parts = append(parts, "json")
	}
	if c.Tools != nil && *c.Tools {
		parts = append(parts, "tools")
	}
	return strings.Join(parts, " · ")
}

// curatedModelNameColumnWidth picks a column width for the
// model-name cell in the picker. Tries the widest actual label in
// the list, capped at half the available line width so the chip
// and ctx columns still have room. Floor of 12 prevents
// single-char column silliness on extremely narrow terminals.
func curatedModelNameColumnWidth(models []catalog.Model, lineW int) int {
	const floor = 12
	const cap = 28
	widest := 0
	for _, m := range models {
		if len(m.Label()) > widest {
			widest = len(m.Label())
		}
	}
	limit := lineW / 2
	if limit > cap {
		limit = cap
	}
	if widest > limit {
		widest = limit
	}
	if widest < floor {
		widest = floor
	}
	return widest
}

func (m wizardModel) fieldHeading(label string, active bool) string {
	if active {
		return m.styles.selected.Render("▸ " + label)
	}
	return m.styles.muted.Render("  " + label)
}

// validationGlyph renders the key-field's trailing status text,
// clipped to maxWidth visible chars. It sits on the same line as the
// key textinput, which already claims most of the row's width budget
// — an unbounded validation detail (upstream error text especially)
// would push the line past the terminal width and wrap the rest of
// the screen. Truncate the plain label before styling so we never
// slice through an ANSI escape.
func (m wizardModel) validationGlyph(in providerInputs, spinView string, maxWidth int) string {
	if in.validating {
		return m.styles.hint.Render(truncate(spinView+" checking…", maxWidth))
	}
	switch in.validation.Status {
	case ValidationOK:
		// Replace the bare "ok" detail (from ValidateKey) with a label
		// the user can scan. Keep upstream details (e.g. provider-
		// specific notes) when present and non-trivial.
		label := "key valid"
		if d := in.validation.Detail; d != "" && d != "ok" {
			label = "key valid · " + d
		}
		return m.styles.ok.Render(truncate("✓ "+label, maxWidth))
	case ValidationFailed:
		return m.styles.err.Render(truncate("✗ "+in.validation.Detail, maxWidth))
	}
	if in.validation.Detail != "" {
		return m.styles.dim.Render(truncate("· "+in.validation.Detail, maxWidth))
	}
	return m.styles.dim.Render(truncate("  enter validate", maxWidth))
}

// =============================================================================
// stepActive
// =============================================================================

func (m wizardModel) updateActive(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	choices := m.activeChoices()
	switch msg.String() {
	case "up", "k":
		if m.activeCursor > 0 {
			m.activeCursor--
		}
	case "down", "j":
		if m.activeCursor < len(choices)-1 {
			m.activeCursor++
		}
	case "enter":
		if len(choices) == 0 {
			m.err = errors.New("no chat model selected (Esc to configure a provider)")
			return m, nil
		}
		m.err = nil
		if m.opts.EnableRouter {
			m.step = stepRouter
			return m, nil
		}
		return m.enterMemorySearch(), nil
	}
	return m, nil
}

func (m wizardModel) activeChoices() [][2]string {
	out := [][2]string{}
	for _, in := range m.inputs {
		// configured is the inclusion test now — m.inputs is one slot
		// per Catalog entry, so iterating without the filter would
		// surface providers the user hasn't touched.
		if in.hasAssistant() {
			entry := effectiveProviderEntry(in)
			out = append(out, [2]string{entry.Name, in.chosenModel})
		}
	}
	return out
}

func (m wizardModel) viewActive() stepBody {
	choices := m.activeChoices()
	var b stepBody
	w := lineWidthFor(m.width)
	if len(choices) == 0 {
		b.WriteString("\n  No chat model selected.\n  Esc: configure a provider.\n")
		return b
	}
	b.WriteString("\n  " + truncate("Choose the assistant to use when yottacode starts.", w) + "\n\n")
	for i, ch := range choices {
		// Truncate the model tail (which is the variable-length
		// piece) so the line as a whole fits in the budget.
		// Provider names are short (<= 12 chars), so we can cap the
		// model tail at w - 4 - len(provider) - 1 (colon + padding).
		tail := truncate(ch[1], w-4-len(ch[0])-1)
		if i == m.activeCursor {
			b.markFocus()
			b.WriteString(m.renderRowBar(ch[0]+":"+tail) + "\n")
		} else {
			fmt.Fprintf(&b, "  %s%s\n",
				m.styles.selected.Render(ch[0]),
				m.styles.muted.Render(":"+tail))
		}
	}
	return b
}

// =============================================================================
// stepRouter
// =============================================================================

func (m wizardModel) updateRouter(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if m.routerCursor > 0 {
			m.routerCursor--
		}
	case "down", "j":
		if m.routerCursor < 2 {
			m.routerCursor++
		}
	case "enter":
		switch m.routerCursor {
		case 0:
			m.routerEnabled = false
		case 1:
			m.routerEnabled = true
			m.routerPolicy = "fallback-chain"
		case 2:
			m.routerEnabled = true
			m.routerPolicy = "cheap-first"
		}
		if m.routerEnabled && len(m.activeChoices()) < 2 {
			m.err = errors.New("router needs at least two providers")
			return m, nil
		}
		m.err = nil
		return m.enterMemorySearch(), nil
	}
	return m, nil
}

func (m wizardModel) viewRouter() stepBody {
	var b stepBody
	w := lineWidthFor(m.width)
	b.WriteString("\n  " + truncate("Multi-provider router falls through on early failure.", w) + "\n  ")
	b.WriteString(m.styles.hint.Render(truncate("Skip this if you're not sure — you can /provider edit later.", w)))
	b.WriteString("\n\n")
	options := []struct {
		label string
		desc  string
	}{
		{"Off", "single active provider only"},
		{"Fallback chain", "try in declared order; fall through on early failure"},
		{"Cheap first", "sort by tier (cheap → balanced → expensive); fall through on failure"},
	}
	// Pad labels to a fixed column so descriptions line up regardless
	// of which row is the cursor. 2 leading indent + label column +
	// 2-char gap, then description truncated to fit.
	labelW := 0
	for _, o := range options {
		if w := lipgloss.Width(o.label); w > labelW {
			labelW = w
		}
	}
	for i, o := range options {
		pad := strings.Repeat(" ", labelW-lipgloss.Width(o.label))
		descBudget := w - 4 - labelW
		if descBudget < 4 {
			descBudget = 4
		}
		desc := truncate(o.desc, descBudget)
		if i == m.routerCursor {
			b.markFocus()
			b.WriteString(m.renderRowBar(o.label+pad+"  "+desc) + "\n")
		} else {
			// Default-foreground label (bright, like the Welcome page);
			// muted — not dim — description so both stay legible.
			fmt.Fprintf(&b, "  %s%s  %s\n",
				o.label, pad,
				m.styles.muted.Render(desc))
		}
	}
	return b
}

// =============================================================================
// stepReview
// =============================================================================

func (m wizardModel) updateReview(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if m.reviewCursor > 0 {
			m.reviewCursor--
		}
	case "down", "j", "tab":
		if m.reviewCursor < 2 {
			m.reviewCursor++
		}
	case "shift+tab":
		if m.reviewCursor > 0 {
			m.reviewCursor--
		}
	case "y":
		return m.startWrite()
	case "enter":
		switch m.reviewCursor {
		case 0:
			return m.startWrite()
		case 1:
			return m.goBack(), nil
		case 2:
			m.aborted = true
			return m, tea.Quit
		}
	case "n":
		m.aborted = true
		return m, tea.Quit
	case "b":
		return m.goBack(), nil
	}
	return m, nil
}

// startWrite transitions from the review screen to the async disk-write
// phase. It is shared by the legacy y shortcut and the focused action
// picker so both paths run exactly the same write code.
func (m wizardModel) startWrite() (tea.Model, tea.Cmd) {
	m.step = stepWriting
	plan := m.finalPlan
	opts := m.opts
	return m, tea.Batch(m.spin.Tick, func() tea.Msg {
		oc, err := Apply(plan, WriteOptions{
			ConfigPath:   opts.ConfigPath,
			EnvPath:      opts.EnvPath,
			Force:        opts.Force,
			SkipEnvWrite: opts.SkipEnvWrite || plan.SkipEnvWrite,
		})
		return writeDoneMsg{outcome: oc, err: err}
	})
}

func (m wizardModel) viewReview() stepBody {
	var b stepBody
	w, _ := reviewBodySize(m.width)
	plan := m.finalPlan
	const labelWidth = len("Memory search:")
	row := func(label, value string) {
		label += ":"
		indent := "  "
		if w < 8 {
			indent = ""
		}
		prefix := indent + m.styles.muted.Render(label) + strings.Repeat(" ", labelWidth-len(label)+2)
		valueCol := len(indent) + labelWidth + 2
		if w-valueCol < 12 {
			// Stack the value below its label when aligned columns would
			// leave too little room to read it.
			b.WriteString(truncate(indent+m.styles.muted.Render(label), w) + "\n")
			prefix, valueCol = indent, len(indent)
		}
		b.WriteString(prefix + strings.ReplaceAll(ansi.Wrap(value, w-valueCol, ""), "\n", "\n"+strings.Repeat(" ", valueCol)) + "\n")
	}
	b.WriteString(m.styles.heading.Render("Selected Configuration") + "\n")
	row("Assistant", plan.ActiveProvider+" · "+plan.ActiveModel)
	search := "Keyword only (semantic search skipped)"
	if plan.EmbeddingModel != "" {
		search = "Semantic search selected · " + plan.EmbeddingModel
	} else if m.keepsRetrieval() {
		search = "Keep existing settings"
	}
	row("Memory search", search)
	if plan.EnableRouter {
		row("Router", plan.RouterPolicy)
	}
	b.WriteString("\n")

	b.WriteString(m.styles.heading.Render("Changes to Apply") + "\n")
	configAction := "new file"
	if m.existingCfg {
		if m.opts.Force {
			configAction = "back up and replace"
		} else {
			configAction = "merge"
		}
	}
	home, _ := os.UserHomeDir()
	row("Config file", reviewPath(m.opts.ConfigPath, home)+" ("+configAction+")")
	switch {
	case m.opts.SkipEnvWrite || plan.SkipEnvWrite:
		row("API keys", ".env write disabled")
	case len(plan.EnvKeys) > 0:
		row("API keys", reviewPath(m.opts.EnvPath, home)+" (0600)")
	default:
		row("API keys", "No new keys to save")
	}

	b.WriteString("\n")
	for i, label := range []string{"Save and finish", "Back", "Quit without saving"} {
		marker := " "
		label = truncate(label, w-2)
		if i == m.reviewCursor {
			b.markFocus()
			// Match the TUI picker: a green cursor outside the highlighted label.
			marker = m.styles.ok.Render("❯")
			label = m.styles.optionSelected.Render(label)
		}
		b.WriteString(marker + " " + label + "\n")
	}
	return b
}

func reviewPath(path, home string) string {
	// Do not rewrite relative destinations or normalize away components
	// (such as symlink/..) that may affect how the destination resolves.
	if filepath.IsAbs(path) && filepath.IsAbs(home) && filepath.Clean(path) == path {
		if rel, err := filepath.Rel(home, path); err == nil && filepath.IsLocal(rel) {
			return filepath.Join("~", rel)
		}
	}
	return path
}

// =============================================================================
// stepDone
// =============================================================================

func (m wizardModel) viewDoneSummary() string {
	var b strings.Builder
	w := lineWidthFor(m.width)
	b.WriteString("\n  ")
	b.WriteString(m.styles.ok.Render("✓") + " setup complete.\n\n")
	// Each path line is "    • <verb>     → <path>"; the verb +
	// arrow chunk is fixed-width, so the path is the variable
	// piece we truncate. pathBudget = w - prefix length, where
	// prefix is "    • backed up → " (= 19 visible chars; bullet
	// counts as 1).
	const pathPrefix = 19
	if m.outcome.WroteBackup {
		fmt.Fprintf(&b, "    %s backed up → %s\n",
			m.styles.muted.Render("•"),
			m.styles.path.Render(truncate(m.outcome.BackupPath, w-pathPrefix)))
	}
	if m.outcome.WroteConfig {
		fmt.Fprintf(&b, "    %s wrote     → %s\n",
			m.styles.muted.Render("•"),
			m.styles.path.Render(truncate(m.outcome.ConfigPath, w-pathPrefix)))
	}
	if m.outcome.WroteEnv {
		mode := m.styles.dim.Render("(0600)")
		fmt.Fprintf(&b, "    %s wrote     → %s %s\n",
			m.styles.muted.Render("•"),
			m.styles.path.Render(truncate(m.outcome.EnvPath, w-pathPrefix-lipgloss.Width(mode)-1)),
			mode)
		// Tell the user yottacode reads keys from this file
		// automatically. Without this, users assume they need to keep
		// "export ANTHROPIC_API_KEY=…" in their shell rc forever and
		// get a worse story than the wizard set up for them.
		hint := "yottacode reads keys from this file — no need to export them in your shell."
		b.WriteString("      " + m.styles.hint.Render(truncate(hint, w-6)) + "\n")
	}
	// openai-auth runs the OAuth flow inline as stepOpenAIAuthLogin,
	// then a model scan as stepOpenAIAuthScan, before reaching here.
	// Three outcomes drive the summary:
	//   - login failed → tell the user how to retry
	//   - login OK but scan failed → token saved, model list missing
	//   - both OK → list the discovered models
	for _, ch := range m.activeChoices() {
		if ch[0] != "openai-auth" {
			continue
		}
		switch {
		case m.openAIAuthErr != nil:
			b.WriteString("\n  ")
			b.WriteString(m.styles.err.Render("openai-auth sign-in failed: " + m.openAIAuthErr.Error()))
			b.WriteString("\n  ")
			b.WriteString(m.styles.hint.Render("The openai-auth profile was rolled back from "))
			b.WriteString(m.styles.path.Render(m.outcome.ConfigPath))
			b.WriteString(m.styles.hint.Render(" — re-run "))
			b.WriteString(m.styles.selected.Render("yottacode setup"))
			b.WriteString(m.styles.hint.Render(" to retry."))
			b.WriteString("\n")
		case m.openAIAuthScanErr != nil:
			b.WriteString("\n  ")
			b.WriteString(m.styles.ok.Render("✓"))
			b.WriteString(" ")
			b.WriteString(m.styles.hint.Render("signed in — token saved to "))
			b.WriteString(m.styles.path.Render("~/.yottacode/auth/openai-auth.json"))
			b.WriteString("\n  ")
			b.WriteString(m.styles.err.Render("⚠ model scan failed: " + m.openAIAuthScanErr.Error()))
			b.WriteString("\n  ")
			b.WriteString(m.styles.hint.Render("Re-run "))
			b.WriteString(m.styles.selected.Render("yottacode openai-auth login"))
			b.WriteString(m.styles.hint.Render(" to retry; until then the picker shows no models."))
			b.WriteString("\n")
		default:
			b.WriteString("\n  ")
			b.WriteString(m.styles.ok.Render("✓"))
			b.WriteString(" ")
			b.WriteString(m.styles.hint.Render("openai-auth signed in — token saved to "))
			b.WriteString(m.styles.path.Render("~/.yottacode/auth/openai-auth.json"))
			b.WriteString("\n")
			if len(m.openAIAuthModels) > 0 {
				b.WriteString("  ")
				b.WriteString(m.styles.ok.Render("✓"))
				b.WriteString(" ")
				b.WriteString(m.styles.hint.Render(fmt.Sprintf("%d models available: ", len(m.openAIAuthModels))))
				b.WriteString(m.styles.selected.Render(strings.Join(m.openAIAuthModels, ", ")))
				b.WriteString("\n")
			}
		}
		break
	}
	b.WriteString("\n  Launch with: ")
	b.WriteString(m.styles.selected.Render("yottacode"))
	b.WriteString("\n")
	return b.String()
}

// =============================================================================
// Plan assembly
// =============================================================================

// assemblePlan turns the wizard's collected inputs into a Plan ready
// for review and write. Pulls keys into EnvKeys for providers whose
// env wasn't already set; flips skipKey ones into "the user expects
// the key in env later" semantics by leaving them out of EnvKeys.
func (m wizardModel) assemblePlan() Plan {
	choices := m.activeChoices()
	plan := Plan{
		EnvKeys:      map[string]string{},
		SkipEnvWrite: m.opts.SkipEnvWrite,
	}
	for _, in := range m.inputs {
		// inputs spans every catalog entry now; only the configured
		// ones become provider blocks in the plan. Without this filter
		// the wizard would write empty/incomplete entries for every
		// catalog row the user didn't touch.
		if !in.hasAssistant() {
			continue
		}
		entry := effectiveProviderEntry(in)
		if entry.Kind == "ollama" && m.ollamaProbe.BaseURL != "" {
			entry.BaseURL = strings.TrimSuffix(m.ollamaProbe.BaseURL, "/v1") + "/v1"
		}
		pp := PlanProvider{
			Name:         entry.Name,
			Kind:         entry.Kind,
			BaseURL:      entry.BaseURL,
			APIKeyEnv:    entry.APIKeyEnv,
			Headers:      cloneHeaders(entry.Headers),
			DefaultModel: in.chosenModel,
		}
		// Custom and Vertex providers derive their base URL from fields the
		// user controls in setup. Custom uses the raw URL field; Vertex uses
		// the GCP project field plus the selected Gemini/Claude family.
		if (entry.Name == "custom" || entry.Kind == "vertex" || entry.Kind == "vertex-anthropic") && strings.TrimSpace(in.baseURL.Value()) != "" {
			pp.BaseURL = strings.TrimSpace(in.baseURL.Value())
		}
		// pp.Models intentionally not populated. The interactive
		// wizard no longer authors per-provider model lists into
		// config.toml; the curated list lives in
		// internal/catalog/catalog.gen.json and the picker reads it
		// at /model time.
		// Promote env presence.
		pp.EnvAlreadySet = in.envHas
		// Persist key only when the user actually entered one.
		if entry.APIKeyEnv != "" && !in.envHas && !in.skipKey {
			if v := strings.TrimSpace(in.key.Value()); v != "" {
				plan.EnvKeys[entry.APIKeyEnv] = v
			}
		}
		plan.Providers = append(plan.Providers, pp)
	}
	if m.activeCursor >= 0 && m.activeCursor < len(choices) {
		plan.ActiveProvider = choices[m.activeCursor][0]
		plan.ActiveModel = choices[m.activeCursor][1]
	}
	if m.routerEnabled {
		plan.EnableRouter = true
		plan.RouterPolicy = m.routerPolicy
		for _, choice := range choices {
			plan.RouterCandList = append(plan.RouterCandList, choice[0]+":"+choice[1])
		}
	}
	if m.embedChosenModel != "" {
		plan.RetrievalStrategy = "auto"
		plan.EmbeddingModel = m.embedChosenModel
		plan.EmbeddingEndpoint = m.ollamaProbe.embeddingEndpoint()
	} else if m.keepsRetrieval() {
		plan.keepRetrievalOnReplace = m.opts.Force
	} else {
		plan.RetrievalStrategy = "bm25"
	}
	return plan
}

// =============================================================================
// kicked-off-but-unused helpers, kept for future enhancements
// =============================================================================

// asyncTimer is reserved for future per-step time budgets (e.g.
// auto-advance after probe completes). Not currently wired.
func asyncTimer(_ time.Duration, _ tea.Msg) tea.Cmd {
	return nil
}

var _ = asyncTimer

// wrapURL splits a URL into terminal-width lines without changing its bytes.
// Keeping the original URL intact is important because terminal selection is
// the most portable way to copy it across local, SSH, and headless sessions.
func wrapURL(url string, width int) []string {
	if width < 1 {
		return []string{url}
	}
	runes := []rune(url)
	lines := make([]string, 0, (len(runes)+width-1)/width)
	for len(runes) > 0 {
		n := width
		if len(runes) < n {
			n = len(runes)
		}
		lines = append(lines, string(runes[:n]))
		runes = runes[n:]
	}
	return lines
}
