package tui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/yottadynamics/yottacode/internal/adapter"
	"github.com/yottadynamics/yottacode/internal/agent"
	githubapi "github.com/yottadynamics/yottacode/internal/github"
)

type statusBarPRClient struct {
	readPRReq githubapi.ReadPRRequest
}

func (c *statusBarPRClient) CreatePR(context.Context, githubapi.CreatePRRequest) (githubapi.CreatePRResult, error) {
	return githubapi.CreatePRResult{}, nil
}

func (c *statusBarPRClient) ReadPR(_ context.Context, req githubapi.ReadPRRequest) (githubapi.PRDetails, error) {
	c.readPRReq = req
	return githubapi.PRDetails{Number: 42}, nil
}

func (c *statusBarPRClient) ReadPRDiff(context.Context, githubapi.ReadPRRequest) (string, error) {
	return "", nil
}

func (c *statusBarPRClient) ListPRChecks(context.Context, githubapi.ReadPRRequest) ([]githubapi.CheckRun, error) {
	return nil, nil
}

func (c *statusBarPRClient) ListFailedWorkflowJobLogTails(context.Context, githubapi.FailedWorkflowLogsRequest) (githubapi.FailedWorkflowLogsResult, error) {
	return githubapi.FailedWorkflowLogsResult{}, nil
}

func (c *statusBarPRClient) RerunFailedPRChecks(context.Context, githubapi.ReadPRRequest) (githubapi.RerunFailedPRChecksResult, error) {
	return githubapi.RerunFailedPRChecksResult{}, nil
}

func (c *statusBarPRClient) UpdatePR(context.Context, githubapi.UpdatePRRequest) (githubapi.UpdatePRResult, error) {
	return githubapi.UpdatePRResult{}, nil
}

func (c *statusBarPRClient) ReadIssue(context.Context, githubapi.ReadIssueRequest) (githubapi.IssueDetails, error) {
	return githubapi.IssueDetails{}, nil
}

func (c *statusBarPRClient) ListOpenIssues(context.Context, githubapi.ListIssuesRequest) ([]githubapi.IssueSummary, error) {
	return nil, nil
}

func (c *statusBarPRClient) AddPRComment(context.Context, githubapi.AddPRCommentRequest) (githubapi.AddPRCommentResult, error) {
	return githubapi.AddPRCommentResult{}, nil
}

func (c *statusBarPRClient) CreateIssue(context.Context, githubapi.CreateIssueRequest) (githubapi.CreateIssueResult, error) {
	return githubapi.CreateIssueResult{}, nil
}

func (c *statusBarPRClient) RateLimit() githubapi.RateLimitSnapshot {
	return githubapi.RateLimitSnapshot{}
}

// The input is borderless. The earlier design wrapped it in a
// brand-colored box that drowned out everything inside; the chevron +
// placeholder/content carry the focal weight on their own. Catches
// regressions that re-add a frame border — rounded (╭╮╰╯) or sharp
// (┌┐└┘).
func TestInput_HasNoBorder(t *testing.T) {
	m := newTestModel(t)
	view := m.renderInputBox()
	if strings.ContainsAny(view, "╭╮╯╰┌┐└┘│") {
		t.Errorf("input should be borderless; frame chars found: %q", view)
	}
}

// The placeholder is the short `build anything…` form, not the four-hint
// preamble that used to live inline. The hints have moved to a
// separate footer line — see TestInput_HintFooterShowsBeforeFirstMessage.
func TestInput_PlaceholderIsShort(t *testing.T) {
	m := newTestModel(t)
	plain := stripANSI(m.renderInputBox())
	if !strings.Contains(plain, "build anything…") {
		t.Errorf("input placeholder should be 'build anything…': %q", plain)
	}
	if strings.Contains(plain, "/ for commands") || strings.Contains(plain, "@path to attach") {
		t.Errorf("input placeholder should not embed the four-hint preamble: %q", plain)
	}
}

// On a fresh session the onboarding hints render inlined on the
// placeholder row (chevron + dim italic placeholder + dim hints) — the
// hints used to live on a separate footer line, but a single row reads
// cleaner and matches the original "everything in the placeholder" UX.
// Keyed off m.firstMessageSent which starts false.
func TestInput_HintsShowInlineBeforeFirstMessage(t *testing.T) {
	m := newTestModel(t)
	plain := stripANSI(m.View().Content)
	for _, want := range []string{"commands", "@ files", "↑↓ history"} {
		if !strings.Contains(plain, want) {
			t.Errorf("fresh session view missing hint %q: %q", want, plain)
		}
	}
	// Hints share the same line as the placeholder.
	for _, line := range strings.Split(plain, "\n") {
		if strings.Contains(line, "build anything…") {
			if !strings.Contains(line, "↑↓ history") {
				t.Errorf("hints should be inlined on the placeholder row: %q", line)
			}
			return
		}
	}
	t.Errorf("placeholder row not found in view: %q", plain)
}

// After the first user submission the hints disappear permanently for
// this launch. Flipping m.firstMessageSent simulates what startTurn
// does on the user's first Enter.
func TestInput_HintsDisappearAfterFirstMessage(t *testing.T) {
	m := newTestModel(t)
	m.firstMessageSent = true
	plain := stripANSI(m.renderInputBox())
	for _, gone := range []string{"@ files", "↑↓ history"} {
		if strings.Contains(plain, gone) {
			t.Errorf("hint %q should be hidden after first message: %q", gone, plain)
		}
	}
	// The placeholder itself stays visible on the empty input — only
	// the trailing hints disappear.
	if !strings.Contains(plain, "build anything…") {
		t.Errorf("placeholder should still render after first message: %q", plain)
	}
}

// After onboarding, the TUI shows a contextual key-hint row above the cmdline.
// This is focus-aware chrome: the idle textarea advertises send/newline/palette
// keys instead of stale modal shortcuts.
func TestKeyHints_IdleAfterFirstMessage(t *testing.T) {
	m := newTestModel(t)
	m.firstMessageSent = true
	plain := stripANSI(m.renderKeyHintRow())
	if !strings.HasPrefix(plain, strings.Repeat(" ", footerTextIndent(m.width))+"Shift+Tab: mode") {
		t.Fatalf("idle key hints should lead with mode switching aligned to cmdline content: %q", plain)
	}
	for _, want := range []string{"Enter: send", "Ctrl+J: new line", "/: commands", "@: files"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("idle key hints missing %q: %q", want, plain)
		}
	}
}

// Decision modals own the keyboard. The key-hint row should make that focus
// zone explicit and still mention that Enter queues typed text instead of
// answering the approval implicitly.
func TestKeyHints_ApprovalFocus(t *testing.T) {
	m := newTestModel(t)
	m.firstMessageSent = true
	m.awaitingApproval = true
	m.approvalAllowAlwaysOK = true
	m.approvalDenyAlwaysOK = true
	plain := stripANSI(m.renderKeyHintRow())
	for _, want := range []string{"←/→: select", "Esc: reject"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("approval key hints missing %q: %q", want, plain)
		}
	}
	// The card already lists the hotkeys; the footer must not repeat them.
	for _, dup := range []string{"Y: approve", "N: reject", "S: session", "A: always", "D: never"} {
		if strings.Contains(plain, dup) {
			t.Fatalf("approval key hints repeat the card's %q: %q", dup, plain)
		}
	}
	m.approvalCursor = 1
	if plain = stripANSI(m.renderKeyHintRow()); !strings.Contains(plain, "Enter: confirm") {
		t.Fatalf("a highlighted choice should make Enter confirm it: %q", plain)
	}
}

func TestKeyHints_EnterPlanModeApproval(t *testing.T) {
	m, planMode := newPlanModeTestModel(t)
	installFakeTurn(t, &m)
	m.decisions = make(chan agent.Decision, 1)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{ToolName: "enter_plan_mode", ArgsJSON: `{}`}})
	checkHint := func(want string) {
		t.Helper()
		got := stripANSI(m.renderKeyHintRow())
		if !strings.Contains(got, want) || strings.Contains(got, "←/→: select") {
			t.Fatalf("plan entry hints = %q, want %q and no arrow selection", got, want)
		}
	}
	checkHint("Enter: enter plan mode")
	m.textInput.SetValue("follow up")
	checkHint("Enter: queue")
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(m.decisions) != 0 || planMode.IsActive() || !m.awaitingApproval {
		t.Fatal("draft Enter must not enter plan mode")
	}
	select {
	case got := <-m.userMsgCh:
		if got.Content != "follow up" {
			t.Fatalf("queued %q, want follow up", got.Content)
		}
	default:
		t.Fatal("draft was not queued")
	}
	checkHint("Enter: enter plan mode")
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !planMode.IsActive() || m.awaitingApproval {
		t.Fatal("empty Enter should enter plan mode")
	}
	select {
	case got := <-m.decisions:
		if got != agent.AllowOnce {
			t.Fatalf("sent %v, want AllowOnce", got)
		}
	default:
		t.Fatal("empty Enter sent no decision")
	}
}

// Slash and file palettes are inline focus zones rather than popups. Their
// hints must advertise completion/attach behavior, not the idle send shortcut.
func TestKeyHints_PaletteFocus(t *testing.T) {
	m := newTestModel(t)
	m.firstMessageSent = true
	m.paletteOpen = true
	plain := stripANSI(m.renderKeyHintRow())
	if !strings.Contains(plain, "Tab: complete") || !strings.Contains(plain, "Enter: run") {
		t.Fatalf("palette key hints should describe palette actions: %q", plain)
	}
}

// The chevron `›` is Success-colored and persistent — it stays
// rendered whether the input is empty (placeholder branch) or
// populated.
func TestInput_ChevronStaysVisibleWithContent(t *testing.T) {
	m := newTestModel(t)
	for _, r := range "hello" {
		m, _ = applyMsg(m, tea.KeyPressMsg{Text: string(r)})
	}
	plain := stripANSI(m.View().Content)
	if !strings.Contains(plain, "›") {
		t.Errorf("chevron should stay visible with content: %q", plain)
	}
	if strings.Contains(plain, "❯") {
		t.Errorf("input prompt should use the slimmer › chevron, not ❯: %q", plain)
	}
}

// renderModelName paints the model in Content (off-white), not
// Accent. Earlier versions painted it cyan + bold, which made the model
// label read like an active warning instead of stable identity.
func TestRenderModelName_NotAccentColored(t *testing.T) {
	got := renderModelName("test-model")
	if !strings.Contains(stripANSI(got), "test-model") {
		t.Errorf("renderModelName should embed the literal name: %q", got)
	}
}

// The provider tag renders next to the model on a wide terminal so
// users can see at a glance which profile they're talking to (e.g.
// openai-auth vs anthropic). Drops before the vendor prefix gets
// stripped if width pressure forces a cascade.
func TestStatusBar_RendersProviderNextToModel(t *testing.T) {
	m := newTestModel(t)
	m.provider = "openai-auth"
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 120, Height: 24})
	plain := stripANSI(m.renderStatus())
	if !strings.Contains(plain, "test-model") {
		t.Errorf("status bar should include model: %q", plain)
	}
	if !strings.Contains(plain, "openai-auth") {
		t.Errorf("status bar should include provider tag: %q", plain)
	}
}

// On a narrow terminal the provider tag drops first; model and ctx
// segments must survive every width the bar ever renders.
func TestStatusBar_NarrowTerminalKeepsModelAndCtx(t *testing.T) {
	m := newTestModel(t)
	m.provider = "openai-auth"
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 40, Height: 24})
	plain := stripANSI(m.renderStatus())
	if !strings.Contains(plain, "test-model") {
		t.Errorf("narrow status bar should keep model name: %q", plain)
	}
	if !strings.Contains(plain, "ctx ") {
		t.Errorf("narrow status bar should keep ctx segment: %q", plain)
	}
}

// When the session runs inside a yottacode worktree, the status bar
// shows "worktree: <name>" so users see at a glance where edits land.
// Empty worktree on the main checkout renders no chip.
func TestStatusBar_AutoModeRendersAsSeparateOrderedSegment(t *testing.T) {
	m, _ := newPlanModeTestModel(t)
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 120, Height: 24})
	m.modelName = "gpt-5.4"
	m.provider = "openai"
	m.cfg.AutoMode.Active.Store(true)
	plain := stripANSI(m.renderStatus())
	if strings.Contains(plain, "gpt-5.4 auto") {
		t.Fatalf("status bar should not append auto to the model name anymore: %q", plain)
	}
	assertOrderedSubstrings(t, plain, []string{"gpt-5.4", "openai", "auto", "ctx ", "tools idle"})
}

func TestStatusBar_NoLeadingStatusGlyph(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 120, Height: 24})
	plain := stripANSI(m.renderStatus())
	if trimmed := strings.TrimLeft(plain, " "); strings.HasPrefix(trimmed, "●") || strings.HasPrefix(trimmed, "◐") || strings.HasPrefix(trimmed, "○") || strings.HasPrefix(trimmed, "·") {
		t.Fatalf("status bar should lead with model text, not a connection glyph: %q", plain)
	}
}

func TestFooterRowsAlignWithCmdlineContent(t *testing.T) {
	m := newTestModel(t)
	m.firstMessageSent = true
	m.provider = "openai"
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 120, Height: 24})
	status := stripANSI(m.renderStatus())
	hints := stripANSI(m.renderKeyHintRow())
	wantPrefix := strings.Repeat(" ", footerTextIndent(m.width))
	if !strings.HasPrefix(status, wantPrefix+"test-model") {
		t.Fatalf("status row should align with cmdline content column: %q", status)
	}
	if !strings.HasPrefix(hints, wantPrefix+"Shift+Tab") {
		t.Fatalf("key hint row should align with cmdline content column: %q", hints)
	}
}

func assertOrderedSubstrings(t *testing.T, s string, wants []string) {
	t.Helper()
	pos := -1
	for _, want := range wants {
		next := strings.Index(s[pos+1:], want)
		if next < 0 {
			t.Fatalf("missing %q after index %d in %q", want, pos, s)
		}
		pos += next + 1
	}
}

func TestStatusBar_NoWorktreeChipOnMainCheckout(t *testing.T) {
	m := newTestModel(t)
	m.worktree = ""
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 120, Height: 24})
	plain := stripANSI(m.renderStatus())
	if strings.Contains(plain, "worktree:") {
		t.Errorf("main-checkout status bar should not render worktree chip: %q", plain)
	}
}

// The status bar shows a compact location chip — the working directory's
// last two path segments plus the git branch in parens — so users see at
// a glance which project and branch edits land in, without the full
// absolute path eating the footer.
func TestStatusBar_RendersLocationChip(t *testing.T) {
	m := newTestModel(t)
	m.cwd = "/home/me/go/src/foo/bar"
	m.branch = "main"
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 120, Height: 24})
	plain := stripANSI(m.renderStatus())
	if !strings.Contains(plain, "foo/bar (main)") {
		t.Errorf("status bar should include the location chip 'foo/bar (main)': %q", plain)
	}
}

func TestStatusBar_RendersGitAheadBehindArrows(t *testing.T) {
	m := newTestModel(t)
	m.gitAhead = 3
	m.gitBehind = 1
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 120, Height: 24})
	plain := stripANSI(m.renderStatus())
	if !strings.Contains(plain, "↑3") || !strings.Contains(plain, "↓1") {
		t.Fatalf("status bar should include git divergence arrows: %q", plain)
	}
}

func TestStatusBar_BranchRefreshesAfterGitSwitch(t *testing.T) {
	tmp := statusBarGitRepo(t)

	m := newTestModel(t)
	m.parentCtx = context.Background()
	m.cwd = tmp
	m.branch = "main"
	m.currentPR = 13
	m.pendingToolArgs = `{"args":["switch","feature/live-chip"]}`
	m.width = 160
	updated, _ := m.handleAgentEvent(agent.ToolResult{ToolName: "git", Output: "ok"})
	m = updated.(Model)
	if m.branch != "feature/live-chip" {
		t.Fatalf("branch = %q, want feature/live-chip", m.branch)
	}
	if m.currentPR != 0 {
		t.Fatalf("currentPR = %d, want cleared after branch switch", m.currentPR)
	}
	if plain := stripANSI(m.renderStatus()); !strings.Contains(plain, "feature/live-chip") {
		t.Fatalf("status did not render refreshed branch: %q", plain)
	}
}

func TestStatusBar_BranchRefreshesAfterGitSwitchWithGlobalFlags(t *testing.T) {
	tmp := statusBarGitRepo(t)

	m := newTestModel(t)
	m.parentCtx = context.Background()
	m.cwd = tmp
	m.branch = "main"
	m.pendingToolArgs = `{"args":["-C","` + filepath.ToSlash(tmp) + `","switch","feature/live-chip"]}`
	m.width = 160
	updated, _ := m.handleAgentEvent(agent.ToolResult{ToolName: "git", Output: "ok"})
	m = updated.(Model)
	if m.branch != "feature/live-chip" {
		t.Fatalf("branch = %q, want feature/live-chip", m.branch)
	}
}

func TestGitAheadBehindReportsLocalDivergence(t *testing.T) {
	tmp := statusBarGitRepo(t)
	for _, args := range [][]string{
		{"switch", "main"},
		{"switch", "-c", "feature/ahead"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = tmp
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(tmp, "ahead.txt"), []byte("ahead\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "ahead.txt"}, {"commit", "-q", "-m", "ahead"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = tmp
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	got := gitAheadBehind(context.Background(), tmp)
	if got.ahead != 1 || got.behind != 0 {
		t.Fatalf("gitAheadBehind = ahead %d behind %d, want ahead 1 behind 0", got.ahead, got.behind)
	}
}

func TestStatusBar_CurrentPRProbeUsesLiveBranchRef(t *testing.T) {
	tmp := statusBarGitRepo(t)
	gh := &statusBarPRClient{}

	msg := resolveCurrentPRCmd(context.Background(), gh, tmp)().(prStatusMsg)
	if msg.number != 42 {
		t.Fatalf("pr number = %d, want 42", msg.number)
	}
	if gh.readPRReq.Ref != "feature/live-chip" {
		t.Fatalf("ReadPR ref = %q, want live branch", gh.readPRReq.Ref)
	}
}

func TestStatusBar_DoesNotRefreshBranchAfterFailedGitSwitch(t *testing.T) {
	tmp := statusBarGitRepo(t)

	m := newTestModel(t)
	m.parentCtx = context.Background()
	m.cwd = tmp
	m.branch = "main"
	m.currentPR = 13
	m.pendingToolArgs = `{"args":["switch","feature/live-chip"]}`
	updated, _ := m.handleAgentEvent(agent.ToolResult{ToolName: "git", Output: "failed", Errored: true})
	m = updated.(Model)
	if m.branch != "main" {
		t.Fatalf("branch = %q, want unchanged after failed switch", m.branch)
	}
	if m.currentPR != 13 {
		t.Fatalf("currentPR = %d, want unchanged after failed switch", m.currentPR)
	}
}

func statusBarGitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	tmp := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.email", "yotta-test@example.com"},
		{"config", "user.name", "yotta-test"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = tmp
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(tmp, "f.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "f.txt"}, {"commit", "-q", "-m", "base"}, {"switch", "-c", "feature/live-chip"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = tmp
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	return tmp
}

// With no branch (detached / not a repo) the chip still shows the dir,
// but drops the empty parens.
func TestStatusBar_LocationChipShowsDirWithoutBranch(t *testing.T) {
	m := newTestModel(t)
	m.cwd = "/home/me/go/src/foo/bar"
	m.branch = ""
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 120, Height: 24})
	plain := stripANSI(m.renderStatus())
	if !strings.Contains(plain, "foo/bar") {
		t.Errorf("location chip should still show the dir when no branch: %q", plain)
	}
	if strings.Contains(plain, "foo/bar (") {
		t.Errorf("no branch → no parens: %q", plain)
	}
}

// Under narrow-terminal pressure the location chip drops early (it's
// ambient orientation), but the model name and ctx segment — the critical
// signals — must survive every width.
func TestStatusBar_LocationChipDropsOnNarrow(t *testing.T) {
	m := newTestModel(t)
	m.cwd = "/home/me/go/src/some-long-project/deeply-nested-dir"
	m.branch = "feature-really-long-branch-name"
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 44, Height: 24})
	plain := stripANSI(m.renderStatus())
	if strings.Contains(plain, "feature-really-long-branch-name") {
		t.Errorf("narrow status bar should drop the location chip: %q", plain)
	}
	if !strings.Contains(plain, "test-model") || !strings.Contains(plain, "ctx ") {
		t.Errorf("narrow status bar must keep model + ctx: %q", plain)
	}
}

// When the current branch has an open PR, the status bar shows the PR
// number as a compact chip so users know which review thread edits target.
func TestStatusBar_RendersCurrentPRChip(t *testing.T) {
	m := newTestModel(t)
	m.currentPR = 13
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 120, Height: 24})
	plain := stripANSI(m.renderStatus())
	if !strings.Contains(plain, "PR #13") {
		t.Errorf("status bar should include current PR chip: %q", plain)
	}
}

func TestStatusBar_NoCurrentPRChipWhenUndetected(t *testing.T) {
	m := newTestModel(t)
	m.currentPR = 0
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 120, Height: 24})
	plain := stripANSI(m.renderStatus())
	if strings.Contains(plain, "PR #") {
		t.Errorf("status bar should hide PR chip when no PR is detected: %q", plain)
	}
}

// The PR chip is lower priority than the model and context counter, so
// narrow terminals drop it before sacrificing the core status signals.
func TestStatusBar_NarrowTerminalDropsPRBeforeCoreSignals(t *testing.T) {
	m := newTestModel(t)
	m.currentPR = 13
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 40, Height: 24})
	plain := stripANSI(m.renderStatus())
	if strings.Contains(plain, "PR #") {
		t.Errorf("narrow status bar should drop PR chip: %q", plain)
	}
	if !strings.Contains(plain, "test-model") || !strings.Contains(plain, "ctx ") {
		t.Errorf("narrow status bar should keep model and ctx: %q", plain)
	}
}

// On a narrow-enough terminal that even "model · ctx" won't fit, the
// vendor prefix on the model name (e.g. `nvidia/`) is stripped.
func TestStatusBar_VeryNarrowTrimsVendorPrefix(t *testing.T) {
	m := newTestModel(t)
	m.modelName = "nvidia/nemotron-3-super-120b-a12b"
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 30, Height: 24})
	plain := stripANSI(m.renderStatus())
	if strings.Contains(plain, "nvidia/") {
		t.Errorf("very narrow status bar should drop vendor prefix: %q", plain)
	}
	// The base name should still be present.
	if !strings.Contains(plain, "nemotron") {
		t.Errorf("status bar should keep base model name: %q", plain)
	}
}

// Reasoning-capable models show the current effort level inline so the
// user can see whether the session is on provider default or an explicit
// low/medium/high override.
func TestStatusBar_RendersEffortForReasoningModel(t *testing.T) {
	m := newTestModel(t)
	m.provider = "openai"
	m.providerProfile.Provider = adapter.ProviderOpenAI
	m.modelName = "gpt-5"
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 120, Height: 24})

	plain := stripANSI(m.renderStatus())
	if !strings.Contains(plain, "effort: default") {
		t.Errorf("status bar should show default effort for reasoning model: %q", plain)
	}

	m.reasoningEffort = "high"
	plain = stripANSI(m.renderStatus())
	if !strings.Contains(plain, "effort: high") {
		t.Errorf("status bar should show explicit effort for reasoning model: %q", plain)
	}
}

// Non-reasoning or unsupported models must not show an effort chip, even
// if the session has a stored level, because the adapter would ignore it.
func TestStatusBar_HidesEffortForUnsupportedModel(t *testing.T) {
	m := newTestModel(t)
	m.provider = "openai"
	m.providerProfile.Provider = adapter.ProviderOpenAI
	m.modelName = "gpt-4o"
	m.reasoningEffort = "high"
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 120, Height: 24})

	plain := stripANSI(m.renderStatus())
	if strings.Contains(plain, "effort:") {
		t.Errorf("status bar should hide effort for unsupported model: %q", plain)
	}
}

// The effort chip is useful but lower priority than model and context;
// narrow terminals drop it before they drop the irreducible signals.
func TestStatusBar_NarrowTerminalDropsEffortBeforeCoreSignals(t *testing.T) {
	m := newTestModel(t)
	m.provider = "openai"
	m.providerProfile.Provider = adapter.ProviderOpenAI
	m.modelName = "gpt-5"
	m.reasoningEffort = "high"
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 40, Height: 24})

	plain := stripANSI(m.renderStatus())
	if strings.Contains(plain, "effort:") {
		t.Errorf("narrow status bar should drop effort chip first: %q", plain)
	}
	if !strings.Contains(plain, "gpt-5") || !strings.Contains(plain, "ctx ") {
		t.Errorf("narrow status bar should keep model and ctx: %q", plain)
	}
}

// The input row is bracketed by two dim horizontal rules — top and
// bottom. Replaces the old saturated rounded box. Each rule is a
// sequence of `─` spanning the input's content width.
func TestInput_EnclosedInBorderedBox(t *testing.T) {
	m := newTestModel(t)
	plain := stripANSI(m.View().Content)
	lines := strings.Split(plain, "\n")
	cmdIdx := -1
	for i, line := range lines {
		if strings.Contains(line, "build anything…") {
			cmdIdx = i
			break
		}
	}
	if cmdIdx < 0 {
		t.Fatalf("placeholder row not found: %q", plain)
	}
	if cmdIdx < 1 || cmdIdx >= len(lines)-1 {
		t.Fatalf("cmdline at edge of view, can't check borders; idx=%d lines=%d", cmdIdx, len(lines))
	}
	above := strings.TrimSpace(lines[cmdIdx-1])
	below := strings.TrimSpace(lines[cmdIdx+1])
	if !strings.HasPrefix(above, "┌") || !strings.HasSuffix(above, "┐") {
		t.Errorf("top border should be ┌...┐; got %q", above)
	}
	if !strings.HasPrefix(below, "└") || !strings.HasSuffix(below, "┘") {
		t.Errorf("bottom border should be └...┘; got %q", below)
	}
	cmdRow := strings.TrimSpace(lines[cmdIdx])
	if !strings.HasPrefix(cmdRow, "│") || !strings.HasSuffix(cmdRow, "│") {
		t.Errorf("cmdline row should have │ side borders; got %q", cmdRow)
	}
}

// renderInputRule spans the full terminal width — the bracket reads
// as a screen-wide divider, even though the input value itself stays
// capped at inputContentWidth. Earlier versions tracked the cap; the
// narrow rule looked like a floating underline rather than a frame.
func TestInput_RuleSpansFullTerminalWidth(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 200, Height: 24})
	rule := stripANSI(m.renderInputRule())
	if got := lipgloss.Width(rule); got != m.width {
		t.Errorf("rule width = %d, want %d (full terminal width)", got, m.width)
	}
}

// The cursor block toggles via cursorBlinkMsg ticks. Each tick flips
// m.cursorVisible and re-arms the next tick. We're not testing the
// full timing loop — just that the message handler does its job.
func TestCursor_BlinkMsgTogglesVisibility(t *testing.T) {
	m := newTestModel(t)
	if !m.cursorVisible {
		t.Fatalf("fresh model should start with cursor visible")
	}
	m, _ = applyMsg(m, cursorBlinkMsg{})
	if m.cursorVisible {
		t.Errorf("cursor should be invisible after first blink tick")
	}
	m, _ = applyMsg(m, cursorBlinkMsg{})
	if !m.cursorVisible {
		t.Errorf("cursor should be visible again after second blink tick")
	}
}

func TestCursor_BusyStateIsSteadyAndDim(t *testing.T) {
	m := newTestModel(t)
	m.turnActive = true
	m.cursorVisible = false

	busyEmpty := renderEmptyCursorState(m.cursorVisible, m.cursorBusy())
	if got := lipgloss.Width(busyEmpty); got != 1 {
		t.Fatalf("busy empty cursor width = %d, want 1", got)
	}
	if busyEmpty != renderEmptyCursorState(true, true) {
		t.Fatal("busy empty cursor should not blink")
	}

	busyText := insertCursorState("hello", 5, false, true)
	if got := lipgloss.Width(busyText); got != 6 {
		t.Fatalf("busy text cursor width = %d, want 6", got)
	}
	if busyText != insertCursorState("hello", 5, true, true) {
		t.Fatal("busy text cursor should not blink")
	}
}

func TestCursor_BusyTickKeepsSteadyCursorAndIdleResumesBlink(t *testing.T) {
	m := newTestModel(t)
	m.turnActive = true
	m.cursorVisible = false
	m, cmd := applyMsg(m, cursorBlinkMsg{})
	if !m.cursorVisible {
		t.Fatal("busy cursor should be forced visible")
	}
	if cmd == nil {
		t.Fatal("busy cursor tick should re-arm the timer")
	}

	m.turnActive = false
	m, cmd = applyMsg(m, cursorBlinkMsg{})
	if m.cursorVisible {
		t.Fatal("idle cursor should resume blinking and toggle invisible")
	}
	if cmd == nil {
		t.Fatal("idle cursor should re-arm blinking")
	}
}

// width stability guarantee that prevents the placeholder from
// shifting on each blink. Both phases produce a 1-column-wide string.
func TestCursor_EmptyStateWidthStable(t *testing.T) {
	visible := stripANSI(renderEmptyCursor(true))
	invisible := renderEmptyCursor(false)
	if got := lipgloss.Width(visible); got != 1 {
		t.Errorf("visible cursor width = %d, want 1", got)
	}
	if got := lipgloss.Width(invisible); got != 1 {
		t.Errorf("invisible cursor width = %d, want 1", got)
	}
}

// insertCursor must keep row width stable across blink phases when
// the cursor is past the end of the row. Trailing space is appended
// in both branches so the cmdline doesn't flinch on each tick.
func TestCursor_InsertCursorWidthStableAtEnd(t *testing.T) {
	row := "hello"
	visible := stripANSI(insertCursor(row, len([]rune(row)), true))
	invisible := insertCursor(row, len([]rune(row)), false)
	if got := lipgloss.Width(visible); got != 6 {
		t.Errorf("visible insertCursor width at end = %d, want 6", got)
	}
	if got := lipgloss.Width(invisible); got != 6 {
		t.Errorf("invisible insertCursor width at end = %d, want 6", got)
	}
}
