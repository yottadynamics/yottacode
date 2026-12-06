package agentruntime

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/yottadynamics/yottacode/internal/adapter"
	"github.com/yottadynamics/yottacode/internal/agent"
	"github.com/yottadynamics/yottacode/internal/browser"
	"github.com/yottadynamics/yottacode/internal/catalog"
	"github.com/yottadynamics/yottacode/internal/cli"
	"github.com/yottadynamics/yottacode/internal/codemap"
	"github.com/yottadynamics/yottacode/internal/config"
	"github.com/yottadynamics/yottacode/internal/experimental"
	githubapi "github.com/yottadynamics/yottacode/internal/github"
	"github.com/yottadynamics/yottacode/internal/lsp"
	mcppkg "github.com/yottadynamics/yottacode/internal/mcp"
	"github.com/yottadynamics/yottacode/internal/memory"
	"github.com/yottadynamics/yottacode/internal/permissions"
	"github.com/yottadynamics/yottacode/internal/recall"
	"github.com/yottadynamics/yottacode/internal/sandbox"
	"github.com/yottadynamics/yottacode/internal/session"
	"github.com/yottadynamics/yottacode/internal/skills"
	"github.com/yottadynamics/yottacode/internal/subagents"
	"github.com/yottadynamics/yottacode/internal/usercmd"
)

// defaultSystemPrompt is sourced from internal/agent so every caller
// (oneshot, TUI, ACP) shares one base prompt and cannot drift.
const defaultSystemPrompt = agent.DefaultSystemPrompt

// Runtime is everything Builder.Build constructs for one session. Callers
// layer their own presentation-specific state on top: the Bubbletea
// Model/Config (TUI), stdout streaming (oneshot), or ACP protocol
// plumbing (internal/acp). Deliberately excluded (stay caller-specific):
// checkpoints, recall/FTS index, workspace trust, sensitivity posture,
// and the GitHub PR/Issue tool suite — all TUI-interactive or
// ghClient-coupled concerns with no ACP v1 equivalent yet.
type Runtime struct {
	Session *session.Session
	Fresh   bool

	Cfg      agent.LoopConfig
	Registry *agent.Registry

	Permissions   *permissions.Permissions
	AgentTool     *agent.AgentTool
	SubagentTasks *subagents.Registry
	MCPManager    *mcppkg.Manager

	Skills    []skills.Skill
	SkillTool *agent.SkillTool

	LSPManager      *lsp.Manager
	CodeMapProvider codemap.Provider
	// BrowserManager drives the experimental browser_* tools; /browser uses it
	// to inspect and clear the persistent profile.
	BrowserManager *browser.Manager

	Adapter        adapter.Client
	RouterAdapters *cli.RouterAdapters

	// ChatOptions is the live, as-constructed options snapshot Adapter
	// (and RouterAdapters) were built from — mirrors internal/tui's own
	// m.opts. Build seeds it (including any advisor-model override
	// applied to spec.ChatOptions.Model below); RebuildAdapterForEffort
	// mutates ChatOptions.ReasoningEffort and reconstructs every adapter
	// that bakes reasoning effort in at construction time. Session-only —
	// never written back to config.toml.
	ChatOptions cli.ChatOptions

	// RoutingAuto is the session-live mirror of fileCfg.Router.RoutingAuto()
	// at construction, ANDed with the pair having actually resolved —
	// whether subagent dispatch/summarization currently route through
	// RouterAdapters' implementer/advisor pair. A persisted mode="auto"
	// whose pair failed to resolve (see Build's warning) reports false
	// here rather than claiming a toggle that silently does nothing.
	// Distinct from FileCfg.Router.Mode (the on-disk setting Build read
	// once): this field is what SetAdvisorRouting toggles, session-only,
	// matching internal/tui/cmd_router.go's own
	// m.routerMode/RouterModeAuto split between "what's persisted" and
	// "what's live."
	RoutingAuto bool

	// GHClient is the typed GitHub client backing the pr_*/issue_*/
	// git_push composite tools (see Build). Lazy and side-effect-free
	// to construct — the real auth/network cost is paid on first tool
	// call, not here — so every caller gets it unconditionally, same as
	// MCPManager. Exposed on Runtime because TUI's status bar also
	// reads it directly (resolveCurrentPRCmd) for a display-only
	// current-PR lookup that has no ACP equivalent.
	GHClient githubapi.Interface

	// RecallIndex backs the model-callable session_recall tool (see
	// Build) — a full-text/semantic index over every saved session at
	// ~/.yottacode/index.sqlite, shared across every caller (it's one
	// file on disk, not per-session state; SQLite's WAL mode is what
	// makes concurrent handles from oneshot/tui/acp safe at once). Nil
	// when recall.Open fails (non-fatal — see rt.Warnings); callers
	// must Close it themselves when the session ends (TUI's own
	// teardown does this already; CloseSession/Shutdown do it for ACP).
	// Backfilling the corpus (session.List + re-index) stays a
	// TUI-only background job — see internal/tui/run.go — since it's a
	// startup-time catch-up most valuable for the interactive,
	// long-running case; oneshot/ACP sessions still search whatever a
	// prior TUI/backfill run already indexed, they just don't trigger
	// a fresh corpus-wide catch-up themselves.
	RecallIndex *recall.Index

	// Model is the effective model name after Build's own resolution —
	// specifically, when advisor routing is enabled and overrides the
	// requested model, this is the *overridden* name. spec.Model (i.e.
	// spec.ChatOptions.Model) stays whatever the caller originally
	// passed in; callers that display or persist the active model (the
	// TUI's status bar, session bookkeeping) must read this field, not
	// spec.Model, or they'll show a stale name under routing.
	Model string

	PlanMode    *agent.PlanModeState
	AutoMode    *agent.AutoModeState
	YoloMode    *agent.YoloModeState
	LoopControl *agent.LoopControlState

	PlanStore *agent.PlanStore
	CwdRef    *agent.CwdRef

	// CmdSandbox is the optional session-scoped command sandbox backing
	// run_bash and worktree/dispatch sandbox inheritance. Nil preserves
	// HostSandbox behavior.
	CmdSandbox agent.Sandbox

	// SandboxManager owns lazy per-profile containers when sandboxing is enabled.
	SandboxManager *SandboxManager

	FileCfg         config.Config
	ExperimentalSet *experimental.Set
	Mem             memory.Loaded
	EmbedClient     *memory.EmbedClient

	// BaseSystemPrompt is the pre-memory composed prompt (profile framing
	// + skills section). Oneshot and ACP use it for query-aware memory
	// selection; the TUI composes its own head from RawSystemPrompt.
	BaseSystemPrompt string

	// RawSystemPrompt is the base system prompt *before*
	// composeSystemPrompt/appendSkillsSection are applied — opts.
	// SystemPrompt (or defaultSystemPrompt) plus the dispatch addendum,
	// nothing else. TUI needs this raw form, not BaseSystemPrompt: its
	// own per-turn/reload paths (rebuildSystemPromptForTurn,
	// reloadMemoryNow, recomposeSystemPromptWithSkills) call
	// composeSystemPrompt/appendSkillsSection themselves, so handing them
	// the already-composed BaseSystemPrompt would double the profile
	// framing and skills section on every turn.
	RawSystemPrompt string

	// Warnings collects non-fatal construction issues (router degrade,
	// embedding model unreachable, MCP server start failures, unknown
	// experimental flags, skills/subagents load warnings) as pre-formatted
	// lines. The caller decides how to surface them — TUI startup
	// notices, oneshot stderr, an ACP diagnostic message.
	Warnings []string
}

const runtimeSubagentDrainGrace = 5 * time.Second

// Close releases every process/goroutine resource owned by this Runtime.
// It is intentionally safe to call more than once: callers use it from both
// normal session-close paths and error/defer cleanup paths. Persistence stays
// caller-owned because TUI, oneshot, and ACP each have different save gates.
func (rt *Runtime) Close(ctx context.Context) {
	if rt == nil {
		return
	}
	_ = agent.CleanupRegistryTools(ctx, rt.Registry)
	if rt.SubagentTasks != nil {
		if rt.SubagentTasks.CancelAll() > 0 {
			deadline := time.NewTimer(runtimeSubagentDrainGrace)
			defer deadline.Stop()
			tick := time.NewTicker(50 * time.Millisecond)
			defer tick.Stop()
			draining := true
			for draining && rt.SubagentTasks.ActiveTotalCount() > 0 {
				select {
				case <-ctx.Done():
					draining = false
				case <-deadline.C:
					draining = false
				case <-tick.C:
				}
			}
		}
		reclaimCtx, cancel := context.WithTimeout(context.Background(), runtimeSubagentDrainGrace)
		agent.ReclaimEmptyDispatchWorktrees(reclaimCtx, rt.SubagentTasks)
		cancel()
	}
	if rt.CmdSandbox != nil {
		_ = rt.CmdSandbox.Close()
	}
	if rt.MCPManager != nil {
		rt.MCPManager.Stop(ctx)
	}
	if rt.LSPManager != nil {
		rt.LSPManager.CloseAll()
	}
	if rt.RecallIndex != nil {
		_ = rt.RecallIndex.Close()
	}
	if cached, ok := rt.CodeMapProvider.(*codemap.CachedProvider); ok {
		cached.Close()
	}
}

// Builder constructs a Runtime from a SessionSpec. Stateless — safe to
// share across concurrent Build calls (each call only touches its own
// local state and the spec/session it's given).
type Builder struct{}

// NewBuilder returns a Builder. A constructor exists (rather than a bare
// struct literal at call sites) so adding builder-level config later
// (e.g. injected clocks for tests) doesn't churn every caller.
func NewBuilder() *Builder { return &Builder{} }

// Build constructs the full session world: session, memory, adapter,
// router, permissions, registry + tools, MCP, subagents, and the
// LoopConfig ready to hand to agent.Turn. It never calls
// os.Getwd()/os.Chdir() — every constructor here takes spec.Cwd
// explicitly, which is what makes this safe to call concurrently for N
// different sessions with different working directories (see
// SessionSpec.Cwd's doc comment).
func (b *Builder) Build(ctx context.Context, spec SessionSpec) (*Runtime, error) {
	opts := spec.ChatOptions
	cwd := spec.Cwd
	rt := &Runtime{}

	sess, fresh, err := openSession(opts, cwd)
	if err != nil {
		return nil, err
	}
	rt.Session = sess
	rt.Fresh = fresh
	// Derive the Responses-API prompt_cache_key from the session id so
	// every turn of this session shares one server-side cache shard.
	opts.CacheKey = sess.ID

	mem, err := memory.Load(cwd)
	if err != nil {
		return nil, err
	}
	rt.Mem = mem

	fileCfg, err := config.LoadDefault()
	if err != nil {
		return nil, err
	}
	commitTrailer := fileCfg.Attribution.CommitTrailer()
	prFooter := fileCfg.Attribution.PRFooter()
	rt.FileCfg = fileCfg

	embedClient, embedReachable := memory.ResolveEmbedClient(ctx, fileCfg.Retrieval.Strategy, fileCfg.Retrieval.EmbeddingModel, fileCfg.Retrieval.EmbeddingEndpoint)
	if embedClient == nil && embedReachable {
		rt.Warnings = append(rt.Warnings, fmt.Sprintf(
			"memory: embedding model %q not installed — using BM25 (run: ollama pull %s)",
			fileCfg.Retrieval.EmbeddingModel, fileCfg.Retrieval.EmbeddingModel))
	}
	rt.EmbedClient = embedClient

	skillsRes, _ := skills.LoadAll(cwd, usercmd.Reserved)
	for _, w := range skillsRes.Warnings {
		rt.Warnings = append(rt.Warnings, "skills: "+w)
	}
	rt.Skills = skillsRes.Skills
	cwdRef := agent.NewCwdRef(cwd)
	rt.CwdRef = cwdRef
	skillTool := &agent.SkillTool{Cwd: cwdRef}
	prefs, err := config.LoadSkillPreferences()
	if err != nil {
		rt.Warnings = append(rt.Warnings, "skills: read activation preferences: "+err.Error())
		prefs = config.SkillsConfig{}
	}
	skillTool.Replace(cwd, skillsRes.Skills, skills.ActiveSet(cwd, skillsRes.Skills, prefs))
	for _, w := range skills.LegacyWarnings(skillsRes.Skills, prefs) {
		rt.Warnings = append(rt.Warnings, "skills: "+w)
	}

	expSet := experimental.NewSet()
	for name, on := range fileCfg.Experimental {
		if on {
			expSet.Enable(name)
		}
	}
	for _, name := range opts.Experimental {
		expSet.Enable(name)
	}
	for _, unknown := range expSet.UnknownNames() {
		rt.Warnings = append(rt.Warnings, fmt.Sprintf(
			"warning: --experimental %q is not a recognized feature (typo? graduated? see docs/experimental.md)", unknown))
	}
	rt.ExperimentalSet = expSet

	baseSys := opts.SystemPrompt
	if baseSys == "" {
		baseSys = defaultSystemPrompt
	}
	if expSet.IsEnabled(experimental.CodeMap) {
		baseSys += "\n\n" + agent.CodeMapPromptAddendum
	}
	if expSet.IsEnabled(experimental.Dispatch) {
		baseSys += "\n\n" + agent.DispatchPromptAddendum
	}

	// Adapter + router. Neither BuildRouter (the opt-in
	// [router].candidates multi-provider failover feature) nor
	// BuildRouterAdapters (the advisor/implementer task-routing pair) is
	// fatal on failure: a stale or newly-unresolvable reference (a
	// deleted provider, a revoked authentication) must not brick session
	// construction for TUI, run, or ACP — each degrades to a warning and
	// falls back toward the plain adapter, exactly as if that feature
	// were off. This mirrors config.Validate's own choice not to
	// hard-fail config.Load over the same class of error (see its
	// Router.Enabled/RoutingEnabled comments). When routing is off, only
	// attempt the advisor/implementer resolve at all for callers that
	// support flipping it on live (see SupportsLiveRouterToggle) —
	// oneshot has no such toggle, so a leftover/misconfigured pair it
	// will never use shouldn't even be looked at.
	// BuildRouter/BuildRouterAdapters return a non-nil result ALONGSIDE a
	// non-nil error on partial resolution (some candidates/chain entries
	// skipped, but at least one survivor per slot) — that's a warning to
	// surface, not a reason to discard an otherwise-usable router. Only a
	// nil result means nothing there resolved at all.
	var ad adapter.Client
	router, err := cli.BuildRouter(fileCfg, opts)
	if err != nil {
		if router != nil {
			rt.Warnings = append(rt.Warnings, "warning: [router] candidates partially unresolved, continuing with the rest: "+err.Error())
		} else {
			rt.Warnings = append(rt.Warnings, "warning: [router] candidates unresolved, continuing without failover: "+err.Error())
		}
	}
	var routerAdapters *cli.RouterAdapters
	if fileCfg.Router.RoutingEnabled() || spec.SupportsLiveRouterToggle {
		routerAdapters, err = cli.BuildRouterAdapters(fileCfg, opts)
		if err != nil {
			if routerAdapters != nil {
				rt.Warnings = append(rt.Warnings, "warning: [advisor] pair partially unresolved, continuing with the rest: "+err.Error())
			} else {
				rt.Warnings = append(rt.Warnings, "warning: [advisor] pair unresolved, continuing without routing: "+err.Error())
			}
		}
	}
	if fileCfg.Router.RoutingEnabled() && routerAdapters != nil && routerAdapters.Advisor != nil {
		ad = routerAdapters.Advisor
		if routerAdapters.AdvisorModel != "" {
			opts.Model = routerAdapters.AdvisorModel
			// The main conversation now runs on the advisor's provider, so every
			// consumer of opts below (pricing, session record, TUI connection
			// fields, effort rebuilds) must see that provider, not [active]'s.
			adoptProviderProfile(&opts, fileCfg, routerAdapters.AdvisorRef)
		}
	} else if router != nil {
		ad = router
	} else {
		if err := preflight(ctx, adapterConfig(opts, fileCfg)); err != nil {
			return nil, err
		}
		ad = adapter.NewWithConfig(adapterConfig(opts, fileCfg))
	}
	rt.Adapter = ad
	rt.RouterAdapters = routerAdapters
	rt.Model = opts.Model
	rt.ChatOptions = opts
	if rt.Session != nil {
		rt.Session.Provider = opts.Provider
	}
	// Mirrors fileCfg.Router.RoutingAuto() only when the pair actually
	// resolved — persisted mode="auto" with an unresolved pair must report
	// live routing as off, not claim a toggle that silently does nothing
	// (see the warning appended above).
	routingAuto := fileCfg.Router.RoutingAuto() && routerAdapters != nil
	rt.RoutingAuto = routingAuto

	rt.RawSystemPrompt = baseSys
	composedBase := appendSkillsSection(composeSystemPrompt(baseSys, ad.Profile()), skillTool.Active())
	rt.BaseSystemPrompt = composedBase
	// Bodies are re-selected per turn (see Loaded.ForColdStart); rt.Mem
	// keeps the full set for that selection.
	RecomposeSystemPrompt(sess, memory.ComposeSystemPrompt(composedBase, mem.ForColdStart(fileCfg.Retrieval)))

	perms, err := permissions.Load(cwd)
	if err != nil {
		return nil, err
	}
	rt.Permissions = perms

	denyWrites := agent.DefaultDenyPaths(cwd)
	if path, err := config.DefaultPath(); err == nil {
		denyWrites = append(denyWrites, path)
	}
	writeOpts := agent.WritePathOptions{
		Cwd:          cwdRef,
		AllowedPaths: splitCSV(opts.AllowPaths),
		DenyExact:    denyWrites,
	}
	denyReads := agent.DefaultDenyReadPaths(cwd)

	planStore := agent.NewPlanStore()
	if len(sess.Todos) > 0 {
		planStore.Replace(sess.Todos)
	}
	rt.PlanStore = planStore

	planMode := &agent.PlanModeState{}
	autoMode := &agent.AutoModeState{}
	yoloMode := &agent.YoloModeState{}
	loopControl := &agent.LoopControlState{}
	rt.PlanMode, rt.AutoMode, rt.YoloMode, rt.LoopControl = planMode, autoMode, yoloMode, loopControl

	lspManager := lsp.NewManager(0, 0)
	rt.LSPManager = lspManager
	var codeMapProvider codemap.Provider
	if expSet.IsEnabled(experimental.CodeMap) {
		cached := &codemap.CachedProvider{Options: codemap.BuildOptions{Root: cwd, Source: codemap.LSPSource{Manager: lspManager, Servers: fileCfg.LSP.Servers, Root: cwd}}}
		// StartWatch is a soft-failure best-effort call: on any setup problem
		// it silently leaves the provider on its per-call fingerprint-walk
		// fallback, so its error is not worth surfacing as a runtime warning.
		// The watch's own lifetime is independent of this build call's ctx —
		// it runs until rt.Close cancels it via cached.Close below.
		_ = cached.StartWatch(context.Background())
		codeMapProvider = cached
	}
	rt.CodeMapProvider = codeMapProvider

	// Podman command sandbox: enabled by [sandbox].backend = "podman".
	// Manager construction is intentionally cheap
	// and does not require Podman or any image to be present yet. Profile startup
	// failures later fail closed at the tool call that needed the profile; they
	// never fall back to HostSandbox when the user requested isolation.
	//
	// The manager itself is created at startup, but profile containers are lazy:
	// run_bash gets the default image on first use, while document subprocess
	// tools get the documents image only when they need it.
	var cmdSandbox agent.Sandbox
	var sandboxFactory agent.SandboxFactory
	if fileCfg.Sandbox.Backend == "podman" {
		// Best-effort: reclaims yc-* containers left stuck non-running by a
		// crashed or interrupted-teardown prior session (see PruneOrphaned's
		// doc comment for why State, not age, is the safety filter). Errors
		// are swallowed the same way podman.removeContainer's own callers
		// already do for best-effort cleanup elsewhere in this package.
		_ = sandbox.PruneOrphaned(ctx)
		_ = sandbox.PruneOrphanedSecrets(ctx)
		mgr := NewSandboxManager(fileCfg.Sandbox, sess.ID, cwd, podmanSandboxConstructor)
		mgr.SetConfigReloader(config.LoadDefault)
		rt.SandboxManager = mgr
		cmdSandbox = mgr.Handler()
		rt.CmdSandbox = cmdSandbox
		sandboxFactory = func(ctx context.Context, wtDir, taskID string) (agent.Sandbox, error) {
			workerMgr := NewSandboxManager(fileCfg.Sandbox, sess.ID+"-"+taskID, wtDir, podmanSandboxConstructor)
			workerMgr.SetConfigReloader(config.LoadDefault)
			return workerMgr.Handler(), nil
		}
	}

	// browser.NewManager is cheap and side-effect-free — same posture as
	// the ghClient construction below: no process is spawned, no binary
	// discovery happens, until the first browser_* tool call actually
	// needs it (see Manager.ensureLocked).
	browserMgr := browser.NewManager()
	rt.BrowserManager = browserMgr
	if fileCfg.Browser.PersistentProfile {
		if dir, derr := browser.DefaultPersistentProfileDir(); derr == nil {
			if perr := browserMgr.SetPersistentProfile(dir); perr != nil {
				fmt.Fprintf(os.Stderr, "browser: persistent profile unavailable (%v); using a throwaway profile\n", perr)
			}
		}
	}

	reg := agent.NewRegistry()
	rt.Registry = reg
	agent.RegisterCoreCwdTools(reg, cwdRef, agent.CoreToolDeps{
		WriteOpts:              writeOpts,
		DenyReads:              denyReads,
		SupportsImages:         ad.Profile().SupportsImages,
		EnableLSP:              true,
		LSPManager:             lspManager,
		LSPServers:             fileCfg.LSP.Servers,
		LSPDisabled:            fileCfg.LSP.Disabled,
		EnableCodeMap:          expSet.IsEnabled(experimental.CodeMap),
		CodeMapProvider:        codeMapProvider,
		EnableSyntaxRanges:     true,
		AllowPDFIngestion:      true,
		AllowDocxPdfGeneration: true,
		EnableBrowser:          expSet.IsEnabled(experimental.Browser),
		BrowserSession:         browserMgr,
		Sandbox:                cmdSandbox,
		MediaMaxThreads:        fileCfg.MediaMaxThreads(),
		MediaRenderTimeout:     time.Duration(fileCfg.MediaRenderTimeoutSeconds()) * time.Second,
		CommitTrailer:          commitTrailer,
	})

	// Git worktree tools. enter_worktree/exit_worktree call process-global
	// os.Chdir() (see SessionSpec.DisableWorktreeTools) — unsafe for a
	// multi-session-per-process host, so ACP excludes all nine of these.
	if !spec.DisableWorktreeTools {
		reg.Register(&agent.EnterWorktreeTool{Cwd: cwdRef, Sandbox: cmdSandbox})
		reg.Register(&agent.ExitWorktreeTool{Cwd: cwdRef})
		reg.Register(&agent.WorktreeStatusTool{Cwd: cwdRef})
		reg.Register(&agent.GitWorktreeListTool{Cwd: cwdRef})
		reg.Register(&agent.GitWorktreeAddTool{Cwd: cwdRef})
		reg.Register(&agent.GitWorktreeRemoveTool{Cwd: cwdRef})
		reg.Register(&agent.GitWorktreeLockTool{Cwd: cwdRef})
		reg.Register(&agent.GitWorktreeUnlockTool{Cwd: cwdRef})
		reg.Register(&agent.GitWorktreePruneTool{Cwd: cwdRef})
	}

	// Local git-commit-workflow composites — no ghClient/network needed.
	reg.Register(&agent.GitCommitContextTool{Cwd: cwdRef})
	reg.Register(&agent.GitCommitApplyTool{Cwd: cwdRef, Trailer: commitTrailer})

	// GitHub tool suite (PR/Issue composites + git_push). Originally
	// registered TUI-only ("ghClient-coupled, no ACP v1 equivalent
	// yet") — that stopped being true once the bucket-A ACP slash
	// commands (git-push, git-create-pr, git-update-pr,
	// git-create-issue, git-review-pr, git-implement-issue, code-review)
	// shipped assuming these tools exist. NewTypedClient is lazy and
	// side-effect-free (auth/network cost is paid on first real call via
	// sync.Once, not here), so constructing it unconditionally for every
	// caller is safe — same shape as MCPManager below. In-session cache
	// wraps the typed client so duplicate reads within one turn make one
	// API call; writes (CreatePR, UpdatePR, AddPRComment) pass through,
	// and UpdatePR invalidates matching ReadPR entries so the next read
	// sees fresh data.
	ghClient := githubapi.NewCachingClient(githubapi.NewTypedClient(cwd))
	rt.GHClient = ghClient
	reg.Register(&agent.GHPRContextTool{Cwd: cwdRef})
	reg.Register(&agent.GHPRCreateTool{Cwd: cwdRef, GH: ghClient, Footer: prFooter})
	reg.Register(&agent.GHPRReviewContextTool{Cwd: cwdRef, GH: ghClient})
	reg.Register(&agent.PRWatchChecksTool{Cwd: cwdRef, GH: ghClient})
	reg.Register(&agent.PRCheckLogsTool{Cwd: cwdRef, GH: ghClient})
	reg.Register(&agent.PRRerunChecksTool{Cwd: cwdRef, GH: ghClient})
	reg.Register(&agent.CodeReviewContextTool{Cwd: cwdRef})
	reg.Register(&agent.GHPRReadTool{Cwd: cwdRef, GH: ghClient})
	reg.Register(&agent.GHIssueReadTool{Cwd: cwdRef, GH: ghClient})
	reg.Register(&agent.GHIssueListTool{Cwd: cwdRef, GH: ghClient})
	reg.Register(&agent.GHIssueContextTool{Cwd: cwdRef})
	reg.Register(&agent.GHIssueCreateTool{Cwd: cwdRef, GH: ghClient})
	// git_push's GH dependency is only for the best-effort PR-URL
	// lookup after a successful push (GitPushTool tolerates a nil GH —
	// see git_push_workflow.go's PushBranch — but every caller gets the
	// real client now anyway).
	reg.Register(&agent.GitPushTool{Cwd: cwdRef, GH: ghClient})
	reg.Register(&agent.GHPRUpdateTool{Cwd: cwdRef, GH: ghClient, Footer: prFooter})
	reg.Register(&agent.GHPRAddCommentTool{Cwd: cwdRef, GH: ghClient})
	if ad.Profile().Provider == adapter.ProviderOpenAIAuth || !hasBuiltin(ad.Profile().EnabledBuiltinTools, adapter.BuiltinToolWebSearch) {
		// Keep the local fallback registered for openai-auth; its adapter
		// omits this function in native mode and reintroduces it only when
		// the Codex backend rejects hosted web_search.
		reg.Register(&agent.WebSearchTool{})
	}

	// session_recall — searches every saved session's transcript. A
	// failure to open the index is non-fatal, same posture as MCP
	// server start failures: /session_recall just becomes unavailable
	// and the rest of the session runs fine.
	if idx, err := recall.Open(); err == nil {
		rt.RecallIndex = idx
		reg.Register(&agent.SessionRecallTool{Searcher: &recallAdapter{idx: idx}})
	} else {
		rt.Warnings = append(rt.Warnings, "recall: "+err.Error())
	}

	reg.Register(&agent.FetchURLTool{})
	registerMemoryTools(reg, cwdRef, embedClient, fileCfg.Retrieval.Strategy, fileCfg.Retrieval.SemanticWeight, memory.Source{Session: sess.ID})
	reg.Register(&agent.GitTool{Cwd: cwdRef, LSPManager: lspManager})
	reg.Register(&agent.TodoWriteTool{Store: planStore})
	reg.Register(&agent.ExitPlanModeTool{})
	reg.Register(&agent.EnterPlanModeTool{State: planMode})
	loopControlTool := &agent.LoopControlTool{State: loopControl}
	reg.Register(loopControlTool)
	reg.Register(&agent.AskUserQuestionTool{})

	validSubagentTools := reg.Names()
	validSubagentTools[agent.ConsultAdvisorToolName] = true
	subRes, _ := subagents.LoadAll(cwd, validSubagentTools)
	for _, w := range subRes.Warnings {
		rt.Warnings = append(rt.Warnings, "subagents: "+w)
	}
	transcriptDir, _ := subagents.TranscriptDirFor(cwd)
	subagentTasks := subagents.NewRegistry()
	if len(sess.SubagentTasks) > 0 {
		subagentTasks.Import(sess.SubagentTasks)
	}
	rt.SubagentTasks = subagentTasks
	// A --verify loop's stop gate reads this iteration's verification run here.
	loopControlTool.Tasks = subagentTasks

	// Shared across the parent's own tool calls (cfg.MutationLocks below)
	// and every subagent it spawns (agentTool.MutationLocks -> runChild):
	// one instance per session so a foreground subagent racing the parent,
	// or a sibling subagent, on the same file fails fast instead of
	// silently corrupting it. See MutationLockRegistry's doc comment.
	mutationLocks := &agent.MutationLockRegistry{}

	agentTool := &agent.AgentTool{
		Configs:            subRes.Configs,
		Tasks:              subagentTasks,
		Adapter:            ad,
		PricingBaseURL:     opts.BaseURL,
		PricingProvider:    string(ad.Profile().Provider),
		ParentRegistry:     reg,
		ImplementerAdapter: routerImplementer(routerAdapters),
		ImplementerModel:   routerImplementerModel(routerAdapters),
		AdvisorAdapter:     routerAdvisor(routerAdapters),
		AdvisorModel:       routerAdvisorModel(routerAdapters),
		FastAdapter:        routerImplementer(routerAdapters),
		FastModel:          routerImplementerModel(routerAdapters),
		SmartAdapter:       routerAdvisor(routerAdapters),
		SmartModel:         routerAdvisorModel(routerAdapters),
		RouteAuto:          routingAuto,
		ModelResolver:      routerModelResolver(routerAdapters, fileCfg.Router.RoutingEnabled()),
		ResolveWindow: func(model string) int {
			return catalog.ResolveWindowForProvider(fileCfg.ProviderKindForModel(model), model, fileCfg.ContextWindowOverride(model), fileCfg.Context.DefaultWindow)
		},
		Permissions:            perms,
		YoloMode:               yoloMode,
		PlanMode:               planMode,
		AutoMode:               autoMode,
		Cwd:                    cwdRef,
		TranscriptDir:          transcriptDir,
		MaxSessionTokens:       fileCfg.SubagentSessionTokenBudget(),
		MaxConcurrentSubagents: fileCfg.SubagentMaxConcurrent(),
		AllowBackground:        spec.SupportsBackgroundDispatch,
		MutationLocks:          mutationLocks,
	}
	reg.Register(agentTool)
	// Background shell jobs ride on the same task registry and completion
	// callback as background subagents, so they only exist where those do
	// (interactive TUI and ACP; oneshot has nowhere to deliver a completion).
	if spec.SupportsBackgroundDispatch {
		jobs := agent.NewShellJobs(agentTool)
		if t, ok := reg.Get("run_bash"); ok {
			if rb, ok := t.(*agent.RunBashTool); ok {
				rb.Jobs = jobs
			}
		}
		reg.Register(&agent.ProcessTool{Jobs: jobs})
	}
	reg.Register(&agent.GetSubagentResultTool{Tasks: subagentTasks})
	rt.AgentTool = agentTool
	if spec.EnableDeepResearchTool {
		reg.Register(&agent.DeepResearchTool{Agent: agentTool, Cwd: cwdRef})
	}
	dispatchEnabled := expSet.IsEnabled(experimental.Dispatch)
	reg.Register(&agent.DispatchTool{
		Agent:                  agentTool,
		CommitTrailer:          commitTrailer,
		SupportsImages:         ad.Profile().SupportsImages,
		EnableLSP:              true,
		LSPServers:             fileCfg.LSP.Servers,
		LSPDisabled:            fileCfg.LSP.Disabled,
		EnableSyntaxRanges:     true,
		AllowPDFIngestion:      true,
		AllowDocxPdfGeneration: true,
		SupportsBackground:     spec.SupportsBackgroundDispatch,
		Enabled:                dispatchEnabled,
		MaxWorkers:             fileCfg.DispatchMaxWorkers(),
		SandboxFactory:         sandboxFactory,
		MediaMaxThreads:        fileCfg.MediaMaxThreads(),
		MediaRenderTimeout:     time.Duration(fileCfg.MediaRenderTimeoutSeconds()) * time.Second,
	})
	reg.Register(&agent.IntegrateTool{Cwd: cwdRef, Enabled: dispatchEnabled, Tasks: subagentTasks})

	reg.Register(skillTool)
	rt.SkillTool = skillTool

	// MCP: new shared surface (oneshot had none before this extraction).
	// Global servers from config.toml plus session-scoped servers from
	// SessionSpec.MCPServers (ACP's session/new only); a session-scoped
	// entry overrides a global one of the same name. The manager is
	// always constructed; starting it is skipped when the caller wants
	// to do that itself asynchronously (see SessionSpec.DeferMCPStart).
	mcpServers := mergeMCPServers(fileCfg.MCPServers, spec.MCPServers)
	mcpPolicy := mcppkg.Policy{RequireTLS: fileCfg.MCP.RequireTLS, AllowedHosts: fileCfg.MCP.AllowedHosts}
	mcpManager := mcppkg.NewManager(mcpServers, fileCfg.MCPMaxResultBytes(), mcpPolicy)
	if !spec.DeferMCPStart {
		superviseMCPTools(mcpManager, reg)
		startMCPAndRegisterTools(ctx, rt, mcpManager, reg)
	}
	rt.MCPManager = mcpManager

	compactionWindow := catalog.ResolveWindowForProvider(fileCfg.ProviderKindForModel(opts.Model), opts.Model, fileCfg.ContextWindowOverride(opts.Model), fileCfg.Context.DefaultWindow)
	var summarizerWindow int
	if fastModel := routerImplementerModel(routerAdapters); fastModel != "" {
		summarizerWindow = catalog.ResolveWindowForProvider(fileCfg.ProviderKindForModel(fastModel), fastModel, fileCfg.ContextWindowOverride(fastModel), fileCfg.Context.DefaultWindow)
	}
	cfg := agent.LoopConfig{
		Adapter:       ad,
		Registry:      reg,
		Permissions:   perms,
		Cwd:           cwdRef,
		MaxIterations: opts.MaxIterations,
		PlanMode:      planMode,
		AutoMode:      autoMode,
		YoloMode:      yoloMode,
		LoopControl:   loopControl,
		MutationLocks: mutationLocks,
		// Restores wiring the pre-extraction oneshot.go set directly
		// (`BypassPermissions: opts.BypassPermissions`) — Build's own
		// construction never carried it over, silently breaking
		// `yottacode run --yolo` (oneshot has no equivalent of
		// internal/tui/cmd_yolo.go's enterYoloMode compensating call,
		// which only sets YoloMode.Active — a separate, higher-priority
		// bypass path agent/loop.go checks before ever consulting this
		// field; see the mode-priority switch's comment there). Setting
		// both here is harmless for TUI/ACP callers: YoloMode's check
		// runs first and short-circuits before BypassPermissions is
		// ever consulted.
		BypassPermissions: opts.BypassPermissions,
	}
	if compactionWindow > 0 {
		cfg.Compaction = &agent.CompactionConfig{
			Window:           compactionWindow,
			Threshold:        agent.DeriveCompactionThreshold(fileCfg.Context.AutoThreshold),
			TargetRatio:      compactionTargetRatio(fileCfg.Context.CompactionTargetRatio),
			Summarizer:       routerImplementer(routerAdapters),
			SummarizerWindow: summarizerWindow,
			PreCompact:       spec.PreCompact,
		}
	}
	rt.Cfg = cfg

	return rt, nil
}

// startMCPAndRegisterTools starts every configured MCP server and
// registers an agent.MCPTool per descriptor. Non-fatal: a server that
// fails to start or list tools is recorded on rt.Warnings and skipped,
// the way handleMCPStartupDone (internal/tui/cmd_mcp.go) already treats
// TUI's async completion path.
func startMCPAndRegisterTools(ctx context.Context, rt *Runtime, mcpManager *mcppkg.Manager, reg *agent.Registry) {
	for _, res := range mcpManager.Start(ctx) {
		if res.Err != nil {
			rt.Warnings = append(rt.Warnings, fmt.Sprintf("mcp(%s): %v", res.Name, res.Err))
			continue
		}
		client := mcpManager.Client(res.Name)
		if client == nil {
			continue
		}
		listCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		toolDescs, err := client.ListTools(listCtx)
		cancel()
		if err != nil {
			rt.Warnings = append(rt.Warnings, fmt.Sprintf("mcp(%s): list tools: %v", res.Name, err))
			continue
		}
		registerMCPServerTools(reg, res.Name, client, toolDescs)
	}
}

// registerMCPServerTools registers one server's catalog against client.
func registerMCPServerTools(reg *agent.Registry, server string, client mcppkg.Client, descs []mcppkg.ToolDescriptor) {
	for _, td := range descs {
		reg.Register(&agent.MCPTool{
			Server:      server,
			ToolName:    td.Name,
			Desc:        td.Description,
			InputSchema: td.InputSchema,
			ReadOnly:    td.ReadOnlyHint,
			Client:      client,
		})
	}
}

// superviseMCPTools keeps reg in step with a manager that registers its own
// tools (non-TUI sessions): a changed catalog or a reconnect replaces the
// server's tool generation, because registered tools are bound to the client
// they were built from; giving up drops them so the model stops calling a
// server that is gone. The TUI installs its own handler instead.
func superviseMCPTools(mcpManager *mcppkg.Manager, reg *agent.Registry) {
	mcpManager.SetEventHandler(func(ev mcppkg.Event) {
		prefix := "mcp/" + ev.Server + "/"
		switch ev.Kind {
		case mcppkg.EventToolsChanged, mcppkg.EventReconnected:
			reg.DeregisterPrefix(prefix)
			registerMCPServerTools(reg, ev.Server, ev.Client, ev.Tools)
		case mcppkg.EventReconnectGaveUp:
			reg.DeregisterPrefix(prefix)
		}
	})
}

// adoptProviderProfile points opts' provider identity and connection fields at
// the profile named by ref ("<provider>:<model>"). A ref that no longer parses or
// resolves leaves opts untouched, matching the router's own stale-ref tolerance.
func adoptProviderProfile(opts *cli.ChatOptions, fileCfg config.Config, ref string) {
	name, _, err := config.ParseCandidate(ref)
	if err != nil {
		return
	}
	p := fileCfg.FindProvider(name)
	if p == nil {
		return
	}
	opts.Provider = p.Name
	opts.ProviderKind = p.Kind
	opts.BaseURL = p.BaseURL
	opts.Headers = cloneStringMap(p.Headers)
	opts.APIKey = ""
	if p.APIKeyEnv != "" {
		opts.APIKey = os.Getenv(p.APIKeyEnv)
	}
}

func adapterConfig(opts cli.ChatOptions, fileCfg config.Config) adapter.Config {
	maxOutput, supportsThinking := catalog.ReasoningInfo(opts.Model)
	return adapter.Config{
		BaseURL:                opts.BaseURL,
		APIKey:                 opts.APIKey,
		Headers:                cloneStringMap(opts.Headers),
		Model:                  opts.Model,
		ProviderOverride:       adapter.Provider(strings.TrimSpace(opts.ProviderKind)),
		ReasoningEffort:        opts.ReasoningEffort,
		CacheKey:               opts.CacheKey,
		CacheTTL:               fileCfg.Cache.AnthropicTTL,
		ModelMaxOutput:         maxOutput,
		ModelSupportsThinking:  supportsThinking,
		EnableWebSearch:        opts.EnableWebSearch,
		DisableWebSearch:       opts.DisableWebSearch,
		EnableXSearch:          opts.EnableXSearch,
		EnableCodeInterpreter:  opts.EnableCodeInterpreter,
		SearchAllowedDomains:   splitCSV(opts.SearchAllowedDomains),
		SearchExcludedDomains:  splitCSV(opts.SearchExcludedDomains),
		XSearchAllowedHandles:  splitCSV(opts.XSearchAllowedHandles),
		XSearchExcludedHandles: splitCSV(opts.XSearchExcludedHandles),
		XSearchFromDate:        strings.TrimSpace(opts.XSearchFromDate),
		XSearchToDate:          strings.TrimSpace(opts.XSearchToDate),
	}
}

func cloneStringMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]string, len(src))
	for key, value := range src {
		dst[key] = value
	}
	return dst
}

func preflight(ctx context.Context, cfg adapter.Config) error {
	result := adapter.Probe(ctx, cfg)
	if len(result.Issues) == 0 {
		return nil
	}
	return fmt.Errorf("provider preflight failed: %s", strings.Join(result.Issues, "; "))
}

func openSession(opts cli.ChatOptions, cwd string) (*session.Session, bool, error) {
	if opts.Resume != "" {
		s, err := session.Load(opts.Resume)
		if err != nil {
			return nil, false, err
		}
		return s, false, nil
	}
	s, err := session.New(opts.Model, cwd)
	if err != nil {
		return nil, false, err
	}
	s.Worktree = opts.Worktree
	return s, true, nil
}

// RecomposeSystemPrompt replaces the composed system message, or prepends
// it if one is absent. The content, cache boundary and memory attribution
// must travel together.
func RecomposeSystemPrompt(sess *session.Session, prompt adapter.Message) {
	for i := range sess.Messages {
		if sess.Messages[i].Role == adapter.RoleSystem {
			sess.Messages[i] = prompt
			return
		}
	}
	sess.Messages = append([]adapter.Message{prompt}, sess.Messages...)
}

func registerMemoryTools(reg *agent.Registry, cwdRef *agent.CwdRef, embedClient *memory.EmbedClient, strategy string, semanticWeight float64, source memory.Source) {
	reg.Register(&agent.MemorySaveTool{Cwd: cwdRef, Embedder: embedClient, Source: source})
	reg.Register(&agent.MemoryForgetTool{Cwd: cwdRef})
	reg.Register(&agent.MemorySearchTool{Cwd: cwdRef, Embedder: embedClient, Strategy: strategy, SemanticWeight: semanticWeight, SemanticWeightConfigured: true})
	reg.Register(&agent.MemoryAuditTool{Cwd: cwdRef})
	reg.Register(&agent.MemoryCurateApplyTool{Cwd: cwdRef})
	reg.Register(&agent.MemoryArchivePruneTool{Cwd: cwdRef})
	reg.Register(&agent.MemoryGetTool{Cwd: cwdRef})
}

func composeSystemPrompt(base string, profile adapter.ProviderProfile) string {
	if profile.Provider == adapter.ProviderXAI && hasBuiltin(profile.EnabledBuiltinTools, adapter.BuiltinToolXSearch) {
		return base + "\nFor live or current information, use provider-native tools when needed. For X/Twitter posts, users, threads, trends, sentiment, or anything happening on X, use x_search, not web_search. Use web_search only for general web pages, news sites, docs, or pages outside X."
	}
	if hasBuiltin(profile.EnabledBuiltinTools, adapter.BuiltinToolWebSearch) {
		return base + "\nFor live or current information, use the provider-native web_search tool when needed."
	}
	return base + "\nFor live or current information, use fetch_url for specific pages or feeds when needed."
}

func appendSkillsSection(base string, loaded []skills.Skill) string {
	if len(loaded) == 0 {
		return base
	}
	return base + "\n\n# Available skills\n\n" +
		"You have access to reusable capability playbooks (Agent Skills). When a " +
		"user request matches a skill's described scope, invoke it via the `Skill` " +
		"tool (e.g. `Skill(skill=\"<name>\")`); the tool returns the skill's body so " +
		"you can apply it in the current turn. The `Skill` tool's description lists " +
		"every available skill by name and scope — consult that list and only invoke " +
		"a name that appears there.\n"
}

func hasBuiltin(tools []adapter.BuiltinToolKind, want adapter.BuiltinToolKind) bool {
	return slices.Contains(tools, want)
}

func compactionTargetRatio(configured float64) float64 {
	if configured <= 0 {
		return 0.35
	}
	return configured
}

// mergeMCPServers combines the global (config.toml) server list with the
// session-scoped list, session entries overriding global ones of the same
// name.
func mergeMCPServers(global, session []config.MCPServer) []config.MCPServer {
	if len(session) == 0 {
		return global
	}
	byName := make(map[string]config.MCPServer, len(global)+len(session))
	order := make([]string, 0, len(global)+len(session))
	for _, s := range global {
		if _, ok := byName[s.Name]; !ok {
			order = append(order, s.Name)
		}
		byName[s.Name] = s
	}
	for _, s := range session {
		if _, ok := byName[s.Name]; !ok {
			order = append(order, s.Name)
		}
		byName[s.Name] = s
	}
	out := make([]config.MCPServer, 0, len(order))
	for _, name := range order {
		out = append(out, byName[name])
	}
	return out
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// routerImplementer / routerImplementerModel / routerAdvisor /
// routerAdvisorModel / routerModelResolver adapt cli.RouterAdapters to
// the agent.AgentTool/DispatchTool fields, nil-safe when routing is
// disabled. Mirror the TUI's helpers of the same name (internal/tui/run.go).
func routerImplementer(ra *cli.RouterAdapters) agent.Streamer {
	if ra == nil || ra.Implementer == nil {
		return nil
	}
	return ra.Implementer
}

func routerImplementerModel(ra *cli.RouterAdapters) string {
	if ra == nil {
		return ""
	}
	return ra.ImplementerModel
}

func routerAdvisor(ra *cli.RouterAdapters) agent.Streamer {
	if ra == nil || ra.Advisor == nil {
		return nil
	}
	return ra.Advisor
}

func routerAdvisorModel(ra *cli.RouterAdapters) string {
	if ra == nil {
		return ""
	}
	return ra.AdvisorModel
}

func routerResolve(ra *cli.RouterAdapters) func(string) agent.Streamer {
	if ra == nil || ra.Resolve == nil {
		return nil
	}
	return func(model string) agent.Streamer {
		s := ra.Resolve(model)
		if s == nil {
			return nil
		}
		return s
	}
}

func routerModelResolver(ra *cli.RouterAdapters, enabled bool) func(string) agent.Streamer {
	if !enabled {
		return nil
	}
	return routerResolve(ra)
}

// recallAdapter bridges *recall.Index (which returns recall.Hit) to
// agent.RecallSearcher (which expects agent.RecallHit) so the agent
// package stays cycle-free (agent → session → agent would cycle if
// agent imported recall directly). Duplicated from internal/tui/run.go's
// identical private type — this repo's convention is small private
// duplicates over a shared testutil-style package.
type recallAdapter struct{ idx *recall.Index }

func (a *recallAdapter) Search(query string, limit int) ([]agent.RecallHit, error) {
	hits, err := a.idx.Search(query, limit)
	if err != nil {
		return nil, err
	}
	out := make([]agent.RecallHit, len(hits))
	for i, h := range hits {
		out[i] = agent.RecallHit{
			SessionID:   h.SessionID,
			SessionName: h.SessionName,
			Model:       h.Model,
			Created:     h.Created,
			Role:        string(h.Role),
			Snippet:     h.Snippet,
		}
	}
	return out, nil
}
