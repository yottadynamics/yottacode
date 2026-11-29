package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/yottadynamics/yottacode/internal/adapter"
	"github.com/yottadynamics/yottacode/internal/agent"
	"github.com/yottadynamics/yottacode/internal/permissions"
	"github.com/yottadynamics/yottacode/internal/session"
	"github.com/yottadynamics/yottacode/internal/update"
)

// newTestModel returns a Model with stubbed wiring suitable for unit tests
// that exercise UI mechanics (key handling, rendering, state transitions).
// The adapter is nil — startTurn must not be triggered in these tests.
func newTestModel(t *testing.T) Model {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	sess, err := session.New("test-model", "/cwd")
	if err != nil {
		t.Fatalf("session.New: %v", err)
	}
	cfg := agent.LoopConfig{Registry: agent.NewRegistry(), MaxIterations: 5}
	cwd := t.TempDir()
	// Empty permissions store anchored at the test cwd. Tests that need
	// rules can stuff them in via permissionsLoadHelper or by writing
	// directly to <cwd>/.yottacode/permissions.json before calling Load.
	perms := permissions.LoadEmpty(cwd)
	m := New(context.Background(), Config{
		Cfg:         cfg,
		Session:     sess,
		Permissions: perms,
		ModelName:   "test-model",
		BaseURL:     "http://test/v1",
		Cwd:         cwd,
	})
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	// Turn-end / summarize handlers save in the background; finish those
	// writes before t.TempDir (HOME) is removed. Registered after TempDir, so
	// it runs first.
	t.Cleanup(session.FlushAll)
	return m
}

// applyMsg wraps Update for tests so they don't need to type-assert tea.Model.
func applyMsg(m Model, msg tea.Msg) (Model, tea.Cmd) {
	out, cmd := m.Update(msg)
	return out.(Model), cmd
}

func TestModel_WelcomeEnterActivatesSelectedShortcut(t *testing.T) {
	m := newTestModel(t)
	m.welcomeCursor = int(welcomeHelp)

	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})

	if !m.helpOpen {
		t.Fatalf("Enter on the highlighted welcome action should open help")
	}
	if m.textInput.Value() != "" {
		t.Fatalf("welcome activation should not type into the prompt, got %q", m.textInput.Value())
	}
}

func TestModel_WindowSizeMakesItReady(t *testing.T) {
	m := newTestModel(t)
	if !m.ready {
		t.Errorf("expected ready=true after WindowSizeMsg")
	}
	// m.width is the terminal width minus scrollbackLeftMargin. The margin
	// is 0 (flush-left canvas), so m.width is the full 80 cols newTestModel
	// sends. The subtraction is kept so a future non-zero margin flows
	// through unchanged.
	if want := 80 - scrollbackLeftMargin; m.width != want {
		t.Errorf("model width = %d, want %d (terminal 80 - margin %d)", m.width, want, scrollbackLeftMargin)
	}
}

func TestModel_UpdateCheckDoesNotBlockInit(t *testing.T) {
	m := newTestModel(t)
	ch := make(chan update.Result)
	m.updateCheck = ch

	start := time.Now()
	cmd := m.Init()
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Fatalf("Init blocked on update check for %s", elapsed)
	}
	if cmd == nil {
		t.Fatal("Init should return a batch command that waits asynchronously")
	}
}

func TestWaitForUpdateCheckIgnoresClosedOrCurrentRelease(t *testing.T) {
	closed := make(chan update.Result)
	close(closed)
	if msg := waitForUpdateCheck(closed)(); msg != nil {
		t.Fatalf("closed update channel should produce no message, got %T", msg)
	}

	current := make(chan update.Result, 1)
	current <- update.Result{Current: "0.5.0", Latest: "0.5.0", NewVersion: false}
	close(current)
	if msg := waitForUpdateCheck(current)(); msg != nil {
		t.Fatalf("non-new release should produce no message, got %T", msg)
	}
}

func TestWaitForUpdateCheckDeliversNewRelease(t *testing.T) {
	ch := make(chan update.Result, 1)
	want := update.Result{Current: "0.4.0", Latest: "0.5.0", NewVersion: true}
	ch <- want
	close(ch)

	msg, ok := waitForUpdateCheck(ch)().(updateCheckMsg)
	if !ok {
		t.Fatalf("new release should produce updateCheckMsg, got %T", msg)
	}
	if msg.result != want {
		t.Fatalf("update result = %+v, want %+v", msg.result, want)
	}
}

func TestModel_UpdateCheckResultRendersNotice(t *testing.T) {
	m := newTestModel(t)
	m.transcriptRows = nil
	m.transcript.Reset()

	m, _ = applyMsg(m, updateCheckMsg{result: update.Result{
		Current:    "0.4.0",
		Latest:     "0.5.0",
		URL:        "https://example.test/release",
		NewVersion: true,
	}})

	got := stripANSI(m.transcript.String())
	for _, want := range []string{"⚠ update", "new release", "0.5.0 available", "current 0.4.0", "https://example.test/release"} {
		if !strings.Contains(got, want) {
			t.Fatalf("update notice missing %q in %q", want, got)
		}
	}
}

func TestModel_ViewBeforeReadyDoesNotCrash(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	sess, _ := session.New("m", "/cwd")
	cfg := agent.LoopConfig{Registry: agent.NewRegistry(), MaxIterations: 5}
	m := New(context.Background(), Config{
		Cfg:     cfg,
		Session: sess,
	})
	out := m.View().Content
	if !strings.Contains(out, "initializing") {
		t.Errorf("pre-ready View should say initializing; got %q", out)
	}
}

func TestModel_TerminalTitleIdle(t *testing.T) {
	m := newTestModel(t)
	m.cwd = "/tmp/projects/yottacode"
	m.branch = "feature/title"

	got := m.View().WindowTitle
	if got != "○ · yottacode · feature/title · yottacode" {
		t.Fatalf("terminal title = %q", got)
	}
}

func TestModel_TerminalTitleWorkingUsesLiveFrame(t *testing.T) {
	m := newTestModel(t)
	m.cwd = "/tmp/projects/yottacode"
	m.branch = "feature/title"
	m.turnActive = true
	m.turnStart = time.Now().Add(-275 * time.Millisecond)

	got := m.View().WindowTitle
	if !strings.HasPrefix(got, "◓ · yottacode · feature/title · yottacode") {
		t.Fatalf("terminal title should use second live working frame, got %q", got)
	}
}

func TestModel_TerminalTitleWorkingFallsBackToFirstFrame(t *testing.T) {
	m := newTestModel(t)
	m.cwd = "/tmp/projects/yottacode"
	m.pendingToolName = "run_tests"

	got := m.View().WindowTitle
	if got != "◐ · yottacode · yottacode" {
		t.Fatalf("terminal title = %q", got)
	}
}

func TestModel_TerminalTitleNeedsInputForApproval(t *testing.T) {
	m := newTestModel(t)
	m.cwd = "/tmp/projects/yottacode"
	m.branch = "feature/title"
	m.turnActive = true
	m.awaitingApproval = true

	got := m.View().WindowTitle
	if got != "◆ · yottacode · feature/title · yottacode" {
		t.Fatalf("terminal title = %q", got)
	}
}

func TestModel_TerminalTitleNeedsInputForPathTrust(t *testing.T) {
	m := newTestModel(t)
	m.cwd = "/tmp/projects/yottacode"
	m.awaitingPathTrust = true

	got := m.View().WindowTitle
	if got != "◆ · yottacode · yottacode" {
		t.Fatalf("terminal title = %q", got)
	}
}

func TestModel_TerminalTitleQueuedInput(t *testing.T) {
	m := newTestModel(t)
	m.cwd = "/tmp/projects/yottacode"
	m.branch = "feature/title"
	m.turnActive = true
	m.userMsgCh = make(chan agent.UserMessage, 1)
	m.userMsgCh <- agent.UserMessage{Content: "follow up", Timestamp: time.Now()}

	got := m.View().WindowTitle
	if got != "↵ · yottacode · feature/title · yottacode" {
		t.Fatalf("terminal title = %q", got)
	}
}

func TestModel_TerminalTitlePendingQueuedInput(t *testing.T) {
	m := newTestModel(t)
	m.cwd = "/tmp/projects/yottacode"
	m.pendingInputAfterTurn = agent.UserMessage{Content: "follow up", Timestamp: time.Now()}

	got := m.View().WindowTitle
	if got != "↵ · yottacode · yottacode" {
		t.Fatalf("terminal title = %q", got)
	}
}

func TestModel_TerminalTitleWorktreeWinsOverBranch(t *testing.T) {
	m := newTestModel(t)
	m.cwd = "/tmp/projects/yottacode"
	m.branch = "feature/title"
	m.worktree = "tab-title"

	got := m.View().WindowTitle
	if got != "○ · yottacode · wt:tab-title · yottacode" {
		t.Fatalf("terminal title = %q", got)
	}
}

func TestModel_LargePasteShowsPlaceholderInsteadOfStretchingCmdline(t *testing.T) {
	m := newTestModel(t)
	// Simulate a bracketed paste of a large block — well over the
	// threshold. The visible textarea should show a short marker, not
	// the full content.
	big := strings.Repeat("x", 1000)
	m, _ = applyMsg(m, tea.PasteMsg{Content: big})

	val := m.textInput.Value()
	if strings.Contains(val, "x") && !strings.Contains(val, "Pasted text") {
		// Sanity check — if we see lots of 'x' AND no marker, the
		// paste went in raw.
		if len(val) > 50 {
			t.Errorf("large paste should have been replaced by a marker; got %d chars in input", len(val))
		}
	}
	if !strings.Contains(val, "[Pasted text #1") {
		t.Errorf("expected marker in input, got %q", val)
	}
	if !strings.Contains(val, "1000 bytes") {
		t.Errorf("marker should mention the byte count, got %q", val)
	}
}

func TestModel_SmallPasteGoesInVerbatim(t *testing.T) {
	m := newTestModel(t)
	// Below the threshold — should land in the textarea unchanged.
	small := "hello"
	m, _ = applyMsg(m, tea.PasteMsg{Content: small})
	if got := m.textInput.Value(); got != small {
		t.Errorf("small paste should be inserted verbatim; got %q", got)
	}
	if strings.Contains(m.textInput.Value(), "Pasted text") {
		t.Errorf("small paste should not get a marker")
	}
}

func TestModel_PasteMarkerExpandsOnSubmit(t *testing.T) {
	m := newTestModel(t)
	big := strings.Repeat("y", 500)
	m, _ = applyMsg(m, tea.PasteMsg{Content: big})
	// Expand the markers manually (the same path used on submit).
	expanded := m.expandPastes(m.textInput.Value())
	if !strings.Contains(expanded, big) {
		t.Errorf("expandPastes should restore the original content; got %q", expanded)
	}
}

func TestModel_TypingBuffersInTextInput(t *testing.T) {
	m := newTestModel(t)
	for _, r := range "hello" {
		m, _ = applyMsg(m, tea.KeyPressMsg{Text: string(r)})
	}
	if got := m.textInput.Value(); got != "hello" {
		t.Errorf("textInput value = %q, want 'hello'", got)
	}
}

func TestModel_EnterOnEmptyInputIsNoop(t *testing.T) {
	m := newTestModel(t)
	out, cmd := applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if out.turnActive {
		t.Errorf("empty input should not start a turn")
	}
	if cmd != nil {
		t.Errorf("expected no Cmd from empty submit; got %T", cmd)
	}
}

func TestModel_QuitSlashCommandReturnsQuit(t *testing.T) {
	m := newTestModel(t)
	for _, r := range "/quit" {
		m, _ = applyMsg(m, tea.KeyPressMsg{Text: string(r)})
	}
	_, cmd := applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatalf("expected a tea.Quit Cmd")
	}
	msg := cmd()
	if _, ok := msg.(tea.QuitMsg); !ok {
		t.Errorf("/quit should produce QuitMsg; got %T", msg)
	}
}

func TestModel_CtrlDQuits(t *testing.T) {
	m := newTestModel(t)
	_, cmd := applyMsg(m, tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatalf("Ctrl+D should produce a Cmd")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Errorf("Ctrl+D should QuitMsg")
	}
}

func TestModel_StreamingTokensRenderInTranscript(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{Text: "Hello "}})
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{Text: "world"}})
	v := m.View().Content
	if !strings.Contains(v, "Hello world") {
		t.Errorf("streaming tokens not rendered: %q", v)
	}
}

func TestModel_StreamingBuffersCompletedLinesUntilAssistantMessage(t *testing.T) {
	// Content tokens are provisional until the final assistant message proves
	// they are deliberate prose rather than pre-tool scratch.
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{Text: "line one\nline tw"}})
	if strings.Contains(m.transcript.String(), "line one") {
		t.Errorf("completed line should stay provisional before finalization: %q", m.transcript.String())
	}
	if !strings.Contains(m.View().Content, "line tw") {
		t.Errorf("partial line should be in live footer preview: %q", m.View().Content)
	}
	m, _ = applyMsg(m, agentEventMsg{ev: agent.AssistantMessage{}})
	if !strings.Contains(m.transcript.String(), "line one") || !strings.Contains(m.transcript.String(), "line tw") {
		t.Errorf("finalized assistant prose should flush to scrollback: %q", m.transcript.String())
	}
}

func TestModel_StreamingMultipleNewlinesAtOnce(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{Text: "a\nb\nc"}})
	if strings.Contains(m.transcript.String(), "a\nb") || strings.Contains(m.transcript.String(), "b\nc") {
		t.Errorf("completed lines should stay provisional before finalization: %q", m.transcript.String())
	}
	if !strings.Contains(m.View().Content, "c") {
		t.Errorf("partial 'c' should be in live preview: %q", m.View().Content)
	}
	m, _ = applyMsg(m, agentEventMsg{ev: agent.AssistantMessage{}})
	transcript := m.transcript.String()
	for _, want := range []string{"a", "b", "c"} {
		if !strings.Contains(transcript, want) {
			t.Errorf("scrollback should contain %q after finalization: %q", want, transcript)
		}
	}
}

func TestModel_CommitStreamingFlushesPartialLine(t *testing.T) {
	// At end-of-turn, any trailing partial line in the streaming buffer
	// should be flushed to scrollback by commitStreaming.
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{Text: "no newline at end"}})
	// Partial line not yet in scrollback.
	if strings.Contains(m.transcript.String(), "no newline at end") {
		t.Fatalf("partial line should NOT be in scrollback before commit: %q", m.transcript.String())
	}
	// AssistantMessage triggers commitStreaming.
	m, _ = applyMsg(m, agentEventMsg{ev: agent.AssistantMessage{}})
	if !strings.Contains(m.transcript.String(), "no newline at end") {
		t.Errorf("commit should flush partial line: %q", m.transcript.String())
	}
}

func TestModel_StreamingCodeBlockBuffersUntilClose(t *testing.T) {
	// Content is provisional until AssistantMessage, so even completed prose
	// and code-block lines stay out of scrollback before finalization.
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{
		Text: "Here's some code:\n```go\nfunc main() {}\n",
	}})
	transcript := m.transcript.String()
	if strings.Contains(transcript, "Here's some code:") || strings.Contains(transcript, "func main()") {
		t.Errorf("provisional content should not land in scrollback before finalization: %q", transcript)
	}
	if !strings.Contains(m.View().Content, "func main") {
		t.Errorf("provisional content should remain visible in the live preview: %q", m.View().Content)
	}
}

func TestExpandCodeTabs(t *testing.T) {
	plain := stripANSI(indentCodeBlockLine(expandCodeTabs("\tfmt.Println()")))
	if !strings.Contains(plain, "      fmt.Println()") {
		t.Fatalf("code tabs should expand before printing, got %q", plain)
	}
	if !strings.HasPrefix(plain, "│") {
		t.Fatalf("code block line should include left border, got %q", plain)
	}
}

func TestModel_StreamingCodeBlockEmitsHighlightedAtClose(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{
		Text: "```go\nfunc main() {\n\tfmt.Println(\"Hello, world!\")\n}\n```\n",
	}})
	m, _ = applyMsg(m, agentEventMsg{ev: agent.AssistantMessage{}})
	transcript := m.transcript.String()
	// Highlighting produces ANSI escape codes between tokens, so the
	// raw substring "func main()" won't appear contiguously. Strip
	// ANSI before checking content; check for ANSI presence
	// separately.
	plain := stripANSI(transcript)
	if !strings.Contains(plain, "  func main()") {
		t.Errorf("closed code block should land in scrollback with indent: %q", plain)
	}
	if !strings.Contains(plain, "      fmt.Println") {
		t.Errorf("tab-indented code should expand to spaces under the code block indent: %q", plain)
	}
	if !strings.Contains(plain, "│") {
		t.Errorf("code block should include a left border: %q", plain)
	}
	if strings.Contains(plain, "```") {
		t.Errorf("fence markers should be hidden from scrollback: %q", plain)
	}
	if m.inCodeBlock {
		t.Errorf("closing fence should exit code block state")
	}
}

func TestModel_StreamingCodeBlockShowsLiveFooterNotice(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{
		Text: "```python\nprint('hi')\n",
	}})
	view := m.View().Content
	if !strings.Contains(view, "```python") || !strings.Contains(view, "print('hi')") {
		t.Errorf("footer should show provisional code text before finalization: %q", view)
	}
}

func TestModel_StreamingPreviewCappedToOneRow(t *testing.T) {
	// Long single-line streams must not render past one terminal row in
	// the live footer — Bubbletea's inline renderer counts logical lines,
	// not wrapped rows, so a wrapping live footer leaves ghost rows in
	// scrollback when it shrinks at commit. The preview shows a "…" +
	// trailing slice of the in-flight buffer instead of the full text.
	m := newTestModel(t)
	long := strings.Repeat("a", 500)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{Text: long}})
	preview := m.renderStreamingPreview()
	if preview == "" {
		t.Fatalf("preview should not be empty for a long in-flight buffer")
	}
	width := liveContentWidth(m.width)
	if got := len([]rune(preview)); got > width {
		t.Errorf("preview rune width = %d, want <= %d", got, width)
	}
	if !strings.HasPrefix(preview, "…") {
		t.Errorf("truncated preview should be prefixed with …, got %q", preview)
	}
}

func TestModel_StreamingPreviewShortBufferReturnedVerbatim(t *testing.T) {
	m := newTestModel(t)
	short := "hi there"
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{Text: short}})
	if got := m.renderStreamingPreview(); got != short {
		t.Errorf("short buffer should pass through unchanged, got %q", got)
	}
}

func TestModel_StreamingUnclosedCodeBlockEmitsPlainOnCommit(t *testing.T) {
	// If the model crashes mid-block (no closing fence), commitStreaming
	// should flush the buffered code as plain text, not highlighted —
	// the body is incomplete and highlighting partial code can be
	// misleading.
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{
		Text: "```go\nfunc broken(",
	}})
	m, _ = applyMsg(m, agentEventMsg{ev: agent.AssistantMessage{}})
	transcript := stripANSI(m.transcript.String())
	if !strings.Contains(transcript, "  func broken(") {
		t.Errorf("partial code should still land in scrollback with indent: %q", transcript)
	}
}

func TestModel_StreamingTableBuffersUntilNonTableLine(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{
		Text: "| Col1 | Col2 |\n| --- | --- |\n| val1 | val2 |\nDone.\n",
	}})
	if strings.Contains(m.transcript.String(), "val1") {
		t.Errorf("table body should stay provisional before finalization: %q", m.transcript.String())
	}
	m, _ = applyMsg(m, agentEventMsg{ev: agent.AssistantMessage{}})
	transcript := m.transcript.String()
	if !strings.Contains(stripANSI(transcript), "val1") {
		t.Errorf("table content should land in scrollback after finalization: %q", stripANSI(transcript))
	}
	if m.inTable {
		t.Errorf("model should exit table state after finalization")
	}
}

func TestModel_StreamingTableRenderedThroughGlamour(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{
		Text: "| Name | Age |\n| --- | --- |\n| Alice | 30 |\nDone.\n",
	}})
	m, _ = applyMsg(m, agentEventMsg{ev: agent.AssistantMessage{}})
	plain := stripANSI(m.transcript.String())
	if !strings.Contains(plain, "Alice") {
		t.Errorf("table content words should survive glamour rendering: %q", plain)
	}
	if !strings.Contains(plain, "30") {
		t.Errorf("table data should survive glamour rendering: %q", plain)
	}
}

func TestModel_StreamingTableShowsLiveNotice(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{
		Text: "| H1 | H2 |\n| --- | --- |\n| a | b |\n",
	}})
	view := m.View().Content
	if !strings.Contains(view, "| H1 | H2 |") || !strings.Contains(view, "| a | b |") {
		t.Errorf("footer should show provisional table text before finalization: %q", view)
	}
}

func TestModel_StreamingUnclosedTableRendersOnCommit(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{
		Text: "| X | Y |\n| --- | --- |\n| 1 | 2 |",
	}})
	m, _ = applyMsg(m, agentEventMsg{ev: agent.AssistantMessage{}})
	plain := stripANSI(m.transcript.String())
	if !strings.Contains(plain, "1") || !strings.Contains(plain, "2") {
		t.Errorf("table content should land in scrollback on commit: %q", plain)
	}
	if m.inTable {
		t.Errorf("commit should exit table state")
	}
}

func TestRenderPermissionsOverlayShowsWarnings(t *testing.T) {
	m := newTestModel(t)
	if err := m.perms.AddAllow("Bash(gh *)"); err != nil {
		t.Fatalf("AddAllow Bash: %v", err)
	}
	if err := m.perms.AddAllow("Github(*)"); err != nil {
		t.Fatalf("AddAllow Github: %v", err)
	}
	perms, err := permissions.LoadWithSystemPath(m.cwd, "")
	if err != nil {
		t.Fatalf("Load permissions: %v", err)
	}
	m.perms = perms

	plain := stripANSI(renderPermissionsOverlay(m))
	if !strings.Contains(plain, "Policy warnings") {
		t.Fatalf("expected policy warning section, got %q", plain)
	}
	for _, want := range []string{"Bash(gh *)", "Github(*)"} {
		if !strings.Contains(plain, want) {
			t.Errorf("warning overlay missing %q: %q", want, plain)
		}
	}
}

func TestCmdPermissionsReloadsRulesFromDisk(t *testing.T) {
	m := newTestModel(t)
	dir := filepath.Join(m.cwd, ".yottacode")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("MkdirAll permissions dir: %v", err)
	}
	localPath := filepath.Join(dir, "permissions.local.json")
	if err := os.WriteFile(localPath, []byte(`{"permissions":{"allow":["Bash(gh *)"]}}`), 0o600); err != nil {
		t.Fatalf("seed local permissions: %v", err)
	}

	m, _ = cmdPermissions(m, nil)
	plain := stripANSI(renderPermissionsOverlay(m))
	if !strings.Contains(plain, "Bash(gh *)") {
		t.Fatalf("/permissions should reload newly written local rules, got %q", plain)
	}

	if err := os.WriteFile(localPath, []byte(`{"permissions":{"allow":[]}}`), 0o600); err != nil {
		t.Fatalf("clear local permissions: %v", err)
	}
	m.permissionsOpen = false

	m, _ = cmdPermissions(m, nil)
	plain = stripANSI(renderPermissionsOverlay(m))
	if strings.Contains(plain, "Bash(gh *)") || strings.Contains(plain, "Policy warnings") {
		t.Fatalf("/permissions should reload cleared local rules, got %q", plain)
	}
}

func TestCmdPermissionsKeepsExistingRulesOnReloadError(t *testing.T) {
	m := newTestModel(t)
	if err := m.perms.AddAllow("Bash(gh *)"); err != nil {
		t.Fatalf("AddAllow Bash: %v", err)
	}
	dir := filepath.Join(m.cwd, ".yottacode")
	localPath := filepath.Join(dir, "permissions.local.json")
	if err := os.WriteFile(localPath, []byte(`{"permissions":`), 0o600); err != nil {
		t.Fatalf("write malformed local permissions: %v", err)
	}

	m, _ = cmdPermissions(m, nil)
	plain := stripANSI(m.transcript.String())
	if !strings.Contains(plain, "[permissions] reload:") {
		t.Fatalf("reload error should be surfaced, got %q", plain)
	}
	plain = stripANSI(renderPermissionsOverlay(m))
	if !strings.Contains(plain, "Bash(gh *)") {
		t.Fatalf("reload error should preserve existing in-memory rules, got %q", plain)
	}
}

func TestModel_ApprovalAutoRendersSystemMessage(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalAuto{Source: "auto-mode", Preview: `grep("auto mode" in internal/tui)`}})
	plain := stripANSI(m.transcript.String())
	want := SysMsg(SysSuccess, "auto", `grep("auto mode" in internal/tui)`, "auto-mode")
	if !strings.Contains(plain, want) {
		t.Fatalf("expected auto approval system message %q, got %q", want, plain)
	}
	if strings.Contains(plain, "┌ Auto") || strings.Contains(plain, "└ auto-mode") {
		t.Fatalf("auto approval should not render as a card, got %q", plain)
	}
}

func TestModel_UserMessageAppendedRendersSystemMessage(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.UserMessageAppended{Content: "please update docs too"}})
	plain := stripANSI(m.transcript.String())
	want := SysMsg(SysSuccess, "delivered", "please update docs too")
	if !strings.Contains(plain, want) {
		t.Fatalf("expected delivered system message %q, got %q", want, plain)
	}
}

func TestModel_ContextCompactedRendersSystemMessage(t *testing.T) {
	m := newTestModel(t)
	snap := "/tmp/sess1-pre-summary-20260101-000000.json"
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContextCompacted{Before: 221000, After: 36000, SnapshotPath: snap}})
	plain := stripANSI(m.transcript.String())
	want := "◇ context · compacted · 172% → 28% · full history saved"
	if !strings.Contains(plain, want) {
		t.Fatalf("expected context compaction line %q, got %q", want, plain)
	}
	// The banner must offer a working resume command (previously it
	// suggested a dead "/recall <session-id>" command instead).
	if !strings.Contains(plain, "yottacode sessions resume sess1-pre-summary-20260101-000000") {
		t.Fatalf("expected banner to offer a working resume command, got %q", plain)
	}
	// The full snapshot path (directory + .json) must never leak into
	// scrollback — only the bare resume id (docs/tools.md: "the full
	// snapshot path is intentionally omitted from normal scrollback").
	if strings.Contains(plain, snap) {
		t.Fatalf("full snapshot path must not appear in scrollback, got %q", plain)
	}
}

// TestModel_ContextCompactedIgnoresNonSnapshotPath guards
// snapshotResumeHint's validation: a SnapshotPath that doesn't actually
// look like a compaction snapshot (no session.SnapshotMarker) must not
// produce a bogus, non-functional "sessions resume <garbage>" suggestion.
func TestModel_ContextCompactedIgnoresNonSnapshotPath(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContextCompacted{Before: 221000, After: 36000, SnapshotPath: "/tmp/foo.json"}})
	plain := stripANSI(m.transcript.String())
	if strings.Contains(plain, "sessions resume") {
		t.Fatalf("non-snapshot-shaped path should not produce a resume command, got %q", plain)
	}
}

func TestModel_TableInsideCodeBlockNotIntercepted(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{
		Text: "```\n| Col1 | Col2 |\n| --- | --- |\n| a | b |\n",
	}})
	m, _ = applyMsg(m, agentEventMsg{ev: agent.AssistantMessage{}})
	plain := stripANSI(m.transcript.String())
	if !strings.Contains(plain, "| Col1 | Col2 |") || !strings.Contains(plain, "| a | b |") {
		t.Errorf("table-looking lines inside code block should render as code on finalization: %q", plain)
	}
}

func TestModel_SeparatorOnlyLineDoesNotStartTable(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{
		Text: "|---|---|\n",
	}})
	m, _ = applyMsg(m, agentEventMsg{ev: agent.AssistantMessage{}})
	if m.inTable {
		t.Errorf("separator-only line should not start table state")
	}
	if !strings.Contains(stripANSI(m.transcript.String()), "|---|---|") {
		t.Errorf("separator-only line should emit as prose: %q", stripANSI(m.transcript.String()))
	}
}

func TestModel_UnicodeTableOverflowWrapsInsideCell(t *testing.T) {
	m := newTestModel(t) // width = 80
	line := "  Retrieval / scoring      │ No scoring – entire memory snapshot       │ semantic uses local Ollama embeddings, auto falls back to BM25Top-K"
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{Text: line + "\n"}})
	m, _ = applyMsg(m, agentEventMsg{ev: agent.AssistantMessage{}})
	plain := stripANSI(m.transcript.String())
	if strings.Contains(plain, "\nlocal") || strings.Contains(plain, "\nauto") {
		t.Fatalf("overflow should not be orphaned at column zero: %q", plain)
	}
	if !strings.Contains(plain, "│local") {
		t.Fatalf("overflow should continue inside the last table cell: %q", plain)
	}
	for _, row := range strings.Split(strings.TrimSpace(plain), "\n") {
		if ansi.StringWidth(row) > m.width {
			t.Fatalf("wrapped table row width = %d, want <= %d: %q", ansi.StringWidth(row), m.width, row)
		}
	}
}

func TestModel_LongProseLineWordWraps(t *testing.T) {
	m := newTestModel(t) // width = 80
	long := "Auto-summarization in yottacode operates on the session transcript (the rolling history of user/assistant/tool turns), not on the agent-managed memory files."
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{Text: long + "\nDone.\n"}})
	m, _ = applyMsg(m, agentEventMsg{ev: agent.AssistantMessage{}})
	plain := stripANSI(m.transcript.String())
	if !strings.Contains(plain, "Auto-summarization") {
		t.Errorf("content should be in scrollback: %q", plain)
	}
	if !strings.Contains(plain, "files.") {
		t.Errorf("end of content should be in scrollback: %q", plain)
	}
	// The original line is ~160 chars — wider than the 80-col model.
	// After word-wrapping, each prose line in the scrollback should
	// fit within the terminal width. Find the content block and check.
	found := false
	for _, line := range strings.Split(plain, "\n") {
		if strings.Contains(line, "Auto-summarization") {
			found = true
		}
		if !found {
			continue
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		if len(line) > m.width+2 {
			t.Errorf("wrapped prose line too long (%d > %d): %q", len(line), m.width, line)
		}
		if strings.Contains(line, "Done") {
			break
		}
	}
	if !found {
		t.Errorf("did not find wrapped content in scrollback")
	}
}

func TestTableMetrics_SkipsSeparatorRow(t *testing.T) {
	raw := "| Name | Age |\n| --- | --- |\n| Alice | 30 |"
	cols, width := tableMetrics(raw)
	if cols != 2 {
		t.Errorf("expected 2 columns, got %d", cols)
	}
	// "Alice" = 5, "Age" = 3 → max per-col = [5, 3]
	// total = numCols+1 + 2 + sum(w+2) = 3 + 2 + (5+2) + (3+2) = 17
	if width != 17 {
		t.Errorf("expected idealWidth 17, got %d", width)
	}
}

func TestTableMetrics_DisplayWidthNotByteLength(t *testing.T) {
	// § is 2 bytes but 1 display column; – is 3 bytes but 1 display column
	raw := "| A | B |\n| --- | --- |\n| x§y | a–b |"
	cols, width := tableMetrics(raw)
	if cols != 2 {
		t.Errorf("expected 2 columns, got %d", cols)
	}
	// "x§y" display width = 3, "a–b" display width = 3 → max = [3, 3]
	// total = 3 + 2 + (3+2) + (3+2) = 15
	if width != 15 {
		t.Errorf("expected idealWidth 15, got %d (byte-length bug?)", width)
	}
}

func TestFixTableAlignment_CorrectsMisalignedSeparators(t *testing.T) {
	// Simulate glamour output where one line has a shifted separator.
	lines := []string{
		"  Header   │ Col2    ",
		"  data     │ val     ",
		"  data      │ val    ", // separator shifted right by 1
		"  data     │ val     ",
	}
	fixed := fixTableAlignment(lines)
	// All lines should have │ at the same display position after fixing.
	ref := tableSepDisplayPositions(fixed[0], "│")
	for i, line := range fixed {
		seps := tableSepDisplayPositions(line, "│")
		if len(seps) != len(ref) {
			continue
		}
		for k := range seps {
			if seps[k] != ref[k] {
				t.Errorf("line %d: separator %d at position %d, want %d", i, k, seps[k], ref[k])
			}
		}
	}
}

func TestFixTableAlignment_NoChangeWhenAligned(t *testing.T) {
	lines := []string{
		"  Header │ Col2 ",
		"  data   │ val  ",
		"  more   │ val  ",
	}
	fixed := fixTableAlignment(lines)
	for i, line := range fixed {
		if line != lines[i] {
			t.Errorf("line %d changed when already aligned: %q → %q", i, lines[i], line)
		}
	}
}

func TestModel_BlankLineMidTableDoesNotSplit(t *testing.T) {
	m := newTestModel(t)
	// Stream a table with a blank line between rows. The blank line should not
	// split the table once the deliberate assistant reply finalizes.
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{
		Text: "| A | B |\n| --- | --- |\n| x | y |\n\n| z | w |\nDone.\n",
	}})
	m, _ = applyMsg(m, agentEventMsg{ev: agent.AssistantMessage{}})
	plain := stripANSI(m.transcript.String())
	// Both rows should appear in a single rendered table.
	if !strings.Contains(plain, "x") || !strings.Contains(plain, "z") {
		t.Errorf("both table rows should be in scrollback: %q", plain)
	}
}

func TestFixTableAlignment_PreservesNonTableLines(t *testing.T) {
	lines := []string{
		"",                        // blank
		"  Header │ Col2 │ Col3 ", // 2 separators
		"  data   │ val  │ v2   ", // 2 separators
		"──────┼──────┼──────",    // no │, uses ┼
		"  data   │ val  │ v2   ", // 2 separators
	}
	fixed := fixTableAlignment(lines)
	if fixed[0] != "" {
		t.Errorf("blank line should be preserved: %q", fixed[0])
	}
	if fixed[3] != lines[3] {
		t.Errorf("separator row should be preserved: %q", fixed[3])
	}
}

func TestModel_StreamingDropsAtCommitGlamourReRender(t *testing.T) {
	// Plain text streamed line-by-line is the truth — at commit we
	// should NOT re-emit a glamour-rendered version (would double-paint).
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{Text: "**bold**\n"}})
	m, _ = applyMsg(m, agentEventMsg{ev: agent.AssistantMessage{}})
	transcript := m.transcript.String()
	plain := stripANSI(transcript)
	if strings.Contains(plain, "**") {
		t.Errorf("bold markdown markers should be stripped: %q", plain)
	}
	if !strings.Contains(plain, "bold") {
		t.Errorf("bold text should remain visible: %q", plain)
	}
	// And the scrollback shouldn't contain TWO copies (raw + rendered).
	if strings.Count(plain, "bold") > 1 {
		t.Errorf("expected one copy of 'bold', got duplicated content: %q", plain)
	}
}

func TestModel_ReasoningTokensCountedAndStreamedLive(t *testing.T) {
	// Reasoning streams live in the footer above the input so the user
	// can watch the model think. It also ticks the token counter and
	// the Thinking indicator; it does NOT enter scrollback (the
	// transcript builder), only the in-flight live preview.
	m := newTestModel(t)
	m.turnActive = true
	m.turnStart = time.Now().Add(-2 * time.Second)
	startTokens := m.statsTokens

	m, _ = applyMsg(m, agentEventMsg{ev: agent.ReasoningToken{Text: "lengthy chain of thought"}})

	if m.statsTokens != startTokens+1 {
		t.Errorf("reasoning should count toward stats; got %d", m.statsTokens)
	}
	if !strings.Contains(m.View().Content, "lengthy chain of thought") {
		t.Errorf("reasoning preview should appear live in View: %q", m.View().Content)
	}
	if !strings.Contains(m.View().Content, "thinking") {
		t.Errorf("indicator row should still show 'Thinking…': %q", m.View().Content)
	}
	if strings.Contains(m.transcript.String(), "lengthy chain of thought") {
		t.Errorf("reasoning must NOT enter scrollback (transcript): %q", m.transcript.String())
	}
}

func TestModel_ReasoningPreviewWrapsToTwoUnboxedRows(t *testing.T) {
	m := newTestModel(t)
	m.width = 24
	m.turnActive = true
	m.reasoning.WriteString("alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu nu xi omicron")

	rendered := strings.TrimRight(stripANSI(m.renderReasoningPreview()), "\n")
	lines := strings.Split(rendered, "\n")
	var contentRows []string
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			contentRows = append(contentRows, line)
		}
	}
	if len(contentRows) != 2 {
		t.Fatalf("reasoning preview should render exactly two content rows, got %d rows: %q", len(contentRows), rendered)
	}
	for _, plain := range contentRows {
		if ansi.StringWidth(plain) > liveContentWidth(m.width) {
			t.Fatalf("reasoning row exceeds live width %d: %q", liveContentWidth(m.width), plain)
		}
	}
	if strings.ContainsAny(rendered, "┌┐└┘│─") {
		t.Fatalf("reasoning preview should stay unboxed, got %q", rendered)
	}
	if !strings.HasPrefix(strings.TrimSpace(contentRows[0]), "…") {
		t.Fatalf("truncated reasoning preview should show the latest text with ellipsis, got %q", contentRows[0])
	}
}

func TestModel_ActiveTurnFooterHeightStableAcrossReasoningStream(t *testing.T) {
	m := newTestModel(t)
	m.width = 24
	m.enteredConversation = true // measure the conversation layout consistently, not a hero-then-conversation mismatch
	m.turnActive = true
	m.turnStart = time.Now()

	// The active-turn footer must reserve stable live-preview rows. Without
	// that, preview text appearing or disappearing pushes the cmdline up and
	// down while the model thinks.
	baseHeight := lipgloss.Height(m.View().Content)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ReasoningToken{Text: "short"}})
	if got := lipgloss.Height(m.View().Content); got != baseHeight {
		t.Fatalf("short reasoning changed footer height: got %d, want %d", got, baseHeight)
	}
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ReasoningToken{Text: " alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu nu xi omicron"}})
	if got := lipgloss.Height(m.View().Content); got != baseHeight {
		t.Fatalf("wrapped reasoning changed footer height: got %d, want %d", got, baseHeight)
	}
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{Text: "Answer."}})
	if got := lipgloss.Height(m.View().Content); got != baseHeight {
		t.Fatalf("content transition changed footer height: got %d, want %d", got, baseHeight)
	}
}

func TestModel_ActiveTurnFooterHeightStableForBufferedMarkdown(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
	}{
		{name: "code", text: "```go\nfmt.Println(\"hello\")\n"},
		{name: "table", text: "| H1 | H2 |\n| --- | --- |\n| a | b |\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)
			m.width = 24
			m.enteredConversation = true // measure the conversation layout consistently, not a hero-then-conversation mismatch
			m.turnActive = true
			m.turnStart = time.Now()
			baseHeight := lipgloss.Height(m.View().Content)

			m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{Text: tc.text}})
			if got := lipgloss.Height(m.View().Content); got != baseHeight {
				t.Fatalf("buffered markdown changed footer height: got %d, want %d\n%s", got, baseHeight, stripANSI(m.View().Content))
			}
		})
	}
}

func TestModel_ActiveTurnPreviewRowCapsBufferedNotices(t *testing.T) {
	m := newTestModel(t)
	m.width = 24
	m.turnActive = true
	m.streamingMode = streamContent
	m.inCodeBlock = true
	m.codeBlockLang = "typescript"
	m.codeBlockBuf.WriteString(strings.Repeat("line\n", 20))

	rendered := strings.TrimRight(stripANSI(m.renderActiveTurnPreviewRow()), "\n")
	lines := strings.Split(rendered, "\n")
	var contentRows []string
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			contentRows = append(contentRows, line)
		}
	}
	if len(contentRows) != 1 {
		t.Fatalf("buffered notice should render exactly one content row, got %d rows: %q", len(contentRows), rendered)
	}
	if ansi.StringWidth(contentRows[0]) > liveContentWidth(m.width) {
		t.Fatalf("buffered notice row exceeds live width %d: %q", liveContentWidth(m.width), contentRows[0])
	}
}

func TestModel_ActiveTurnPreviewRowEmptyUntilContent(t *testing.T) {
	m := newTestModel(t)
	m.turnActive = true
	if got := m.renderActiveTurnPreviewRow(); got != "" {
		t.Fatalf("tool-only active turns should not reserve blank LLM preview rows, got %q", stripANSI(got))
	}
}

func TestModel_ReasoningPreviewClearsOnContent(t *testing.T) {
	// Once the model finishes reasoning and starts writing the answer,
	// the live reasoning preview should disappear so the view
	// transitions cleanly from "thinking" to "answering."
	m := newTestModel(t)
	m.turnActive = true
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ReasoningToken{Text: "thinking..."}})
	if !strings.Contains(m.View().Content, "thinking...") {
		t.Fatalf("reasoning preview missing before content: %q", m.View().Content)
	}
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{Text: "Answer."}})
	if strings.Contains(m.View().Content, "thinking...") {
		t.Errorf("reasoning preview should clear when content streams: %q", m.View().Content)
	}
}

func TestModel_ReasoningPreviewClearsOnToolStart(t *testing.T) {
	// If the model reasons then calls a tool, the reasoning preview
	// should clear so the tool-call line in the transcript stands alone.
	m := newTestModel(t)
	m.turnActive = true
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ReasoningToken{Text: "deciding..."}})
	if !strings.Contains(m.View().Content, "deciding...") {
		t.Fatalf("reasoning preview missing before tool call: %q", m.View().Content)
	}
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ToolStart{ToolName: "read_file", Preview: "read_file(x.go)"}})
	if strings.Contains(m.View().Content, "deciding...") {
		t.Errorf("reasoning preview should clear when a tool fires: %q", m.View().Content)
	}
}

func TestModel_ThinkingRowAboveInputWhenActive(t *testing.T) {
	m := newTestModel(t)
	m.enteredConversation = true // thinking row only renders in the conversation layout, not the launch hero
	m.turnActive = true
	m.turnStart = time.Now()
	v := m.View().Content
	if !strings.Contains(v, "thinking") {
		t.Errorf("active turn should show 'Thinking…' indicator: %q", v)
	}
	if !strings.Contains(v, "Ctrl+C to cancel") {
		t.Errorf("thinking row should mention cancel hotkey: %q", v)
	}
	// The textarea (with its placeholder) must remain visible — the user
	// can compose their next message while the agent works.
	if !strings.Contains(v, "build anything") {
		t.Errorf("input row should still be visible during a turn; got %q", v)
	}
	// Verify the Thinking indicator appears BEFORE the input prompt in
	// the rendered output (i.e., above it).
	thinkingIdx := strings.Index(v, "thinking")
	promptIdx := strings.Index(v, "build anything")
	if thinkingIdx >= promptIdx {
		t.Errorf("thinking row should render above input prompt; thinking@%d input@%d", thinkingIdx, promptIdx)
	}
}

func TestModel_TypingAllowedWhileThinking(t *testing.T) {
	m := newTestModel(t)
	m.turnActive = true
	for _, r := range "queued" {
		m, _ = applyMsg(m, tea.KeyPressMsg{Text: string(r)})
	}
	if m.textInput.Value() != "queued" {
		t.Errorf("typing during thinking should accumulate in textarea; got %q", m.textInput.Value())
	}
}

func TestModel_EnterMidTurnQueuesNotSubmits(t *testing.T) {
	// Enter mid-turn queues the message for the loop's next tool round.
	// It must not append a user message directly or cancel the active turn;
	// the actual append happens later via the loop's UserMessages channel.
	m := newTestModel(t)
	m.turnActive = true
	m.turnCancel = func() {}
	m.userMsgCh = make(chan agent.UserMessage, 1)
	for _, r := range "queued" {
		m, _ = applyMsg(m, tea.KeyPressMsg{Text: string(r)})
	}
	beforeMsgs := len(m.sess.Messages)
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(m.sess.Messages) != beforeMsgs {
		t.Errorf("Enter during a turn should not directly append a session message; msgs grew from %d to %d", beforeMsgs, len(m.sess.Messages))
	}
	select {
	case got := <-m.userMsgCh:
		if got.Content != "queued" {
			t.Errorf("queued input = %q, want queued", got.Content)
		}
		if got.Timestamp.IsZero() {
			t.Error("queued input should carry an enqueue timestamp")
		}
	default:
		t.Errorf("Enter during a turn should queue input on userMsgCh")
	}
	if m.textInput.Value() != "" {
		t.Errorf("textarea should clear after queueing; got %q", m.textInput.Value())
	}
}

func TestModel_CtrlDDuringThinkingQuits(t *testing.T) {
	// Reverted policy: Ctrl+D always quits. Trapping the user during a
	// turn was annoying — terminal apps should always honor the quit
	// shortcut.
	m := newTestModel(t)
	m.turnActive = true
	m.turnCancel = func() {}
	_, cmd := applyMsg(m, tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatalf("Ctrl+D during a turn should still produce a Quit cmd")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Errorf("Ctrl+D during a turn should QuitMsg; got %T", cmd())
	}
}

func TestModel_StateChangingSlashDuringThinkingCancelsTurnAndRuns(t *testing.T) {
	// While the agent is mid-turn, a state-changing slash command (one
	// without PreservesTurn) should still work — but cancel the in-flight
	// call first so the agent goroutine doesn't keep scribbling
	// alongside. /sessions is a representative mutator: it can rename,
	// resume, export — definitely a "stop current work, do this" intent.
	m := newTestModel(t)
	m.turnActive = true
	canceled := false
	m.turnCancel = func() { canceled = true }

	for _, r := range "/sessions" {
		m, _ = applyMsg(m, tea.KeyPressMsg{Text: string(r)})
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !canceled {
		t.Errorf("state-changing slash command during turn should cancel the turn first")
	}
}

func TestModel_PreservesTurnSlashDuringThinkingDoesNotCancel(t *testing.T) {
	// Commands marked PreservesTurn (e.g. /subagents, /help, /system,
	// /permissions) are read-only inspections — submitting them during
	// an active turn must NOT cancel the turn, otherwise viewing the
	// status of an in-flight foreground subagent would kill it. The
	// fix that introduced PreservesTurn was prompted by exactly this:
	// opening /subagents during a foreground Agent call cascaded a ctx
	// cancellation down through the parent loop and into the child
	// Turn, leaving the user staring at "runner_canceled (parent-turn-
	// canceled-or-deadline)" in the transcript.
	m := newTestModel(t)
	m.turnActive = true
	canceled := false
	m.turnCancel = func() { canceled = true }

	for _, r := range "/help" {
		m, _ = applyMsg(m, tea.KeyPressMsg{Text: string(r)})
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if canceled {
		t.Errorf("PreservesTurn slash command must NOT cancel the active turn")
	}
	if !m.helpOpen || m.helpPanel == "" {
		t.Errorf("/help should still open its overlay even when the turn is preserved")
	}
}

func TestModel_UnknownSlashCommandDuringThinkingDoesNotCancel(t *testing.T) {
	// Typos on slash commands (e.g. /subagent singular instead of
	// /subagents) must NOT cancel the active turn. The command isn't
	// going to do anything meaningful — it'll just produce an
	// "unknown command" error — so canceling an in-flight foreground
	// subagent over a typo is pure user damage. Regression for the
	// specific case where `/subagent` killed a running subagent
	// before the error message even printed.
	m := newTestModel(t)
	m.turnActive = true
	canceled := false
	m.turnCancel = func() { canceled = true }

	for _, r := range "/subagent" { // typo: missing the trailing s
		m, _ = applyMsg(m, tea.KeyPressMsg{Text: string(r)})
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if canceled {
		t.Errorf("unknown slash command must NOT cancel the active turn (a typo shouldn't kill in-flight work)")
	}
}

func TestModel_RegularMessageMidTurnQueuesForResubmission(t *testing.T) {
	// Non-slash Enter mid-turn must not submit a new session message directly;
	// it queues on userMsgCh so the active turn can consume it at the next tool
	// round without cancelling any in-flight tool call.
	m := newTestModel(t)
	m.turnActive = true
	m.turnCancel = func() {}
	m.userMsgCh = make(chan agent.UserMessage, 1)
	for _, r := range "hello world" {
		m, _ = applyMsg(m, tea.KeyPressMsg{Text: string(r)})
	}
	beforeMsgs := len(m.sess.Messages)
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(m.sess.Messages) != beforeMsgs {
		t.Errorf("regular Enter during a turn should not directly submit")
	}
	select {
	case got := <-m.userMsgCh:
		if got.Content != "hello world" {
			t.Errorf("queued input = %q, want hello world", got.Content)
		}
		if got.Timestamp.IsZero() {
			t.Error("queued input should carry an enqueue timestamp")
		}
	default:
		t.Errorf("regular Enter should queue on userMsgCh")
	}
	if m.textInput.Value() != "" {
		t.Errorf("textarea should clear after queueing; got %q", m.textInput.Value())
	}
}

// When permissions auto-allow a tool call, the [permissions] notice
// should summarize on a single line — the full preview body (file
// content, edit diff, etc.) is about to land in the unified tool card,
// so dumping it here too would just be visual noise. Regression for the
// case where a verbose multi-line preview (write_file's old shape, or
// any future tool that emits embedded content) would dump the entire
// file twice in scrollback.
func TestModel_ApprovalAutoRendersSingleLineSummary(t *testing.T) {
	m := newTestModel(t)
	m.turnActive = true
	multilinePreview := "write_file(main.go, 1234 bytes)\n  │ package main\n  │ \n  │ func main() {}\n"
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalAuto{
		ToolName:   "write_file",
		Preview:    multilinePreview,
		Source:     "permissions",
		RuleSource: "permissions.local.json",
	}})
	v := stripANSI(m.transcript.String())
	want := SysMsgAligned(SysSuccess, "permissions", "allowed by rule", "./.yottacode/permissions.local.json", "write_file(main.go, 1234 bytes)")
	if !strings.Contains(v, want) {
		t.Errorf("expected compact auto-approval system message %q; got %q", want, v)
	}
	if strings.Contains(v, "┌ Allowed by rule") || strings.Contains(v, "└ permissions") {
		t.Errorf("auto-approval line must not render as a card: %q", v)
	}
	if strings.Contains(v, "│ package main") || strings.Contains(v, "func main()") {
		t.Errorf("auto-approval line must not embed the full preview body: %q", v)
	}
}

func TestModel_ToolCallScratchContentNotRendered(t *testing.T) {
	m := newTestModel(t)
	m.transcript.Reset()

	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{Text: "Need maybe inspect files first\n"}})
	m, _ = applyMsg(m, agentEventMsg{ev: agent.AssistantMessage{Message: adapter.Message{
		ToolCalls: []adapter.ToolCall{{ID: "c1", Name: "read_file", ArgsJSON: `{"path":"x.go"}`}},
	}}})
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ToolStart{ToolName: "read_file", Preview: "read_file(x.go)", ArgsJSON: `{"path":"x.go"}`}})
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ToolResult{ToolName: "read_file", Output: "package main\n"}})
	m, _ = applyMsg(m, agentEventMsg{ev: agent.TurnDone{}})

	plain := stripANSI(m.transcript.String())
	if strings.Contains(plain, "Need maybe inspect") {
		t.Fatalf("pre-tool scratch text leaked into transcript: %q", plain)
	}
	if !strings.Contains(plain, "Read(x.go)") || !strings.Contains(plain, "1 line") {
		t.Fatalf("tool card should still render after scratch discard: %q", plain)
	}
}

func TestModel_ApprovalAnswerResumesEventStream(t *testing.T) {
	// Regression test: after the user answers an approval prompt, the
	// model must re-issue waitForEvent so the agent's follow-up events
	// (ToolStart, ToolResult, content tokens, TurnDone) keep flowing into
	// the UI. Without this, approval-gated tools "appeared to do nothing"
	// because the goroutine ran but Bubbletea stopped reading.
	m := newTestModel(t)
	m.turnActive = true
	m.eventsCh = make(chan agent.Event, 4)
	m.decisions = make(chan agent.Decision, 1)
	m.turnErrCh = make(chan error, 1)
	m.awaitingApproval = true
	m.approvalTool = "write_file"

	_, cmd := applyMsg(m, tea.KeyPressMsg{Text: "y"})
	if cmd == nil {
		t.Fatalf("approval answer must return a Cmd that resumes the event pump")
	}
	// Drain the decision the model sent.
	select {
	case d := <-m.decisions:
		if d != agent.AllowOnce {
			t.Errorf("decision = %v, want AllowOnce", d)
		}
	default:
		t.Errorf("expected a decision on the channel")
	}
}

func TestModel_CtrlCDuringThinkingCancelsTurn(t *testing.T) {
	m := newTestModel(t)
	m.turnActive = true
	canceled := false
	m.turnCancel = func() { canceled = true }
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if !canceled {
		t.Errorf("Ctrl+C during a turn should call turnCancel")
	}
}

// TurnDone no longer emits a "run completed in Ns" scrollback footer
// — the duration is shown in the live thinking indicator while the
// turn runs, and (after Phase 4d) in the tool-card headers. Catches a
// regression where someone re-adds the redundant footer.
func TestModel_TurnDoneEmitsNoRunCompletedFooter(t *testing.T) {
	m := newTestModel(t)
	m.turnActive = true
	m.turnStart = time.Now().Add(-7 * time.Second)
	m.transcript.Reset()
	m, _ = applyMsg(m, agentEventMsg{ev: agent.TurnDone{}})
	if strings.Contains(m.transcript.String(), "run completed in") {
		t.Errorf("TurnDone should not emit a 'run completed in ...' footer: %q", m.transcript.String())
	}
}

func TestFormatDuration(t *testing.T) {
	tests := []struct {
		d    time.Duration
		want string
	}{
		{5 * time.Second, "5s"},
		{59 * time.Second, "59s"},
		{60 * time.Second, "1m 00s"},
		{194 * time.Second, "3m 14s"},
		{3661 * time.Second, "1h 01m"},
	}
	for _, c := range tests {
		if got := formatDuration(c.d); got != c.want {
			t.Errorf("formatDuration(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

func TestModel_ApprovalNeededShowsModalAndBlocksInput(t *testing.T) {
	m := newTestModel(t)
	m.decisions = make(chan agent.Decision, 1)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{
		ToolName: "run_bash",
		Preview:  "rm -rf /",
	}})
	if !m.awaitingApproval {
		t.Fatalf("awaitingApproval should be true after ApprovalNeeded")
	}
	v := stripANSI(m.View().Content)
	if !strings.Contains(v, "Approval needed") {
		t.Errorf("approval modal not rendered: %q", v)
	}
	if !strings.Contains(v, "rm -rf /") {
		t.Errorf("preview missing from modal: %q", v)
	}
	// Tool name lives in the header (right side, dim).
	if !strings.Contains(v, "run_bash") {
		t.Errorf("approval header should show the tool name: %q", v)
	}
	// Brackets-first hotkey style.
	if !strings.Contains(v, "[Y]  allow once") || !strings.Contains(v, "[N]  reject") {
		t.Errorf("approval modal should expose [Y]/[N] hotkeys: %q", v)
	}
}

func TestModel_ApprovalKeyPressYesEmitsAllowOnce(t *testing.T) {
	m := newTestModel(t)
	m.decisions = make(chan agent.Decision, 1)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{ToolName: "x", Preview: "p"}})
	m, _ = applyMsg(m, tea.KeyPressMsg{Text: "y"})
	if m.awaitingApproval {
		t.Errorf("modal should clear after y")
	}
	select {
	case d := <-m.decisions:
		if d != agent.AllowOnce {
			t.Errorf("y should send AllowOnce; got %v", d)
		}
	default:
		t.Errorf("expected a Decision on the channel")
	}
}

func TestModel_ApprovalKeyPressAlwaysEmitsAllowAlways(t *testing.T) {
	m := newTestModel(t)
	m.decisions = make(chan agent.Decision, 1)
	// Use a real run_bash call so DeriveAllowRule produces a sensible
	// rule (Bash(echo *)) — required for approvalAllowAlwaysOK to flip
	// true and the [a] keypress to be honored.
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{
		ToolName: "run_bash",
		Preview:  "run_bash: echo hi",
		ArgsJSON: `{"command":"echo hi"}`,
	}})
	m, _ = applyMsg(m, tea.KeyPressMsg{Text: "a"})
	select {
	case d := <-m.decisions:
		if d != agent.AllowAlways {
			t.Errorf("a should send AllowAlways; got %v", d)
		}
	default:
		t.Errorf("expected a Decision on the channel")
	}
}

func TestModel_ApprovalKeyPressAlwaysSuppressedForCompoundBash(t *testing.T) {
	// Compound shell command: DeriveAllowRule returns ok=false, so the
	// modal disables [a] and a keypress is dropped (no Decision sent).
	m := newTestModel(t)
	m.decisions = make(chan agent.Decision, 1)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{
		ToolName: "run_bash",
		Preview:  "run_bash: cd /tmp && rm -rf x",
		ArgsJSON: `{"command":"cd /tmp && rm -rf x"}`,
	}})
	m, _ = applyMsg(m, tea.KeyPressMsg{Text: "a"})
	select {
	case d := <-m.decisions:
		t.Errorf("compound bash should suppress [a]; got %v", d)
	default:
		// Expected: no decision emitted.
	}
}

func TestModel_ApprovalChainedBashOffersAlwaysWithEverySegmentRule(t *testing.T) {
	m := newTestModel(t)
	m.decisions = make(chan agent.Decision, 1)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{
		ToolName: "run_bash",
		Preview:  "run_bash: gofmt -w a.go && go test ./...",
		ArgsJSON: `{"command":"gofmt -w a.go && go test ./..."}`,
	}})
	if !m.approvalAllowAlwaysOK {
		t.Fatal("chained safe bash should offer [A]/[S]")
	}
	if want := "Bash(gofmt *), Bash(go *)"; m.approvalDerivedRule != want {
		t.Errorf("derived rule = %q, want %q", m.approvalDerivedRule, want)
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Text: "a"})
	select {
	case d := <-m.decisions:
		if d != agent.AllowAlways {
			t.Errorf("a should send AllowAlways; got %v", d)
		}
	default:
		t.Error("expected a Decision on the channel")
	}
}

func TestModel_ApprovalWorktreeOffersAlwaysButNotRemove(t *testing.T) {
	m := newTestModel(t)
	m.decisions = make(chan agent.Decision, 1)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{
		ToolName: "enter_worktree", Preview: "enter_worktree", ArgsJSON: `{"name":"feat-a"}`,
	}})
	if !m.approvalAllowAlwaysOK || m.approvalDerivedRule != "Worktree(enter *)" {
		t.Errorf("enter_worktree: ok=%v rule=%q, want Worktree(enter *)", m.approvalAllowAlwaysOK, m.approvalDerivedRule)
	}
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{
		ToolName: "exit_worktree", Preview: "exit_worktree", ArgsJSON: `{"name":"feat-a","cleanup":"remove"}`,
	}})
	if m.approvalAllowAlwaysOK {
		t.Errorf("exit_worktree cleanup=remove must not offer [A]; rule=%q", m.approvalDerivedRule)
	}
}

func TestModel_ApprovalCommitOffersAlwaysOnlyInsideWorktree(t *testing.T) {
	repo := t.TempDir()
	wt := filepath.Join(repo, ".yottacode", "worktrees", "feat-a")
	call := agent.ApprovalNeeded{ToolName: "git_commit", Preview: "git_commit", ArgsJSON: `{"message":"x"}`}

	m := newTestModel(t)
	m.cwd = repo
	m, _ = applyMsg(m, agentEventMsg{ev: call})
	if m.approvalAllowAlwaysOK {
		t.Errorf("commit in the main checkout must not offer [S]/[A]; rule=%q", m.approvalDerivedRule)
	}

	m = newTestModel(t)
	m.cwd = wt
	m, _ = applyMsg(m, agentEventMsg{ev: call})
	if !m.approvalAllowAlwaysOK || m.approvalDerivedRule != "Git(commit * @worktree)" {
		t.Errorf("commit in a worktree: ok=%v rule=%q, want Git(commit * @worktree)", m.approvalAllowAlwaysOK, m.approvalDerivedRule)
	}
}

func TestModel_ApprovalKeyPressNoEmitsDeny(t *testing.T) {
	m := newTestModel(t)
	m.decisions = make(chan agent.Decision, 1)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{ToolName: "x", Preview: "p"}})
	m, _ = applyMsg(m, tea.KeyPressMsg{Text: "n"})
	select {
	case d := <-m.decisions:
		if d != agent.Deny {
			t.Errorf("n should send Deny; got %v", d)
		}
	default:
		t.Errorf("expected a Decision on the channel")
	}
}

func TestModel_TurnEndedClearsStaleApproval(t *testing.T) {
	m := newTestModel(t)
	m.turnActive = true
	m.awaitingApproval = true
	m.approvalTool = "write_file"
	m, _ = applyMsg(m, turnEndedMsg{err: errSentinel})
	if m.awaitingApproval || m.approvalTool != "" {
		t.Fatalf("turn end should clear stale approval modal")
	}
	if strings.Contains(m.transcript.String(), "boom") {
		t.Fatalf("turn terminal error should be emitted through ErrorEvent, not turnEndedMsg: %q", m.transcript.String())
	}
}

// ToolStart now buffers — the unified tool card is emitted on
// ToolResult so the header + body + footer render as one block.
// While buffered, no scrollback is added; the live thinking row
// shows what's happening.
func TestModel_ToolStartBuffersUntilResult(t *testing.T) {
	m := newTestModel(t)
	m.transcript.Reset()
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ToolStart{ToolName: "read_file", Preview: "read_file(x.go)"}})
	if v := m.transcript.String(); strings.Contains(v, "read_file") {
		t.Errorf("ToolStart should not render scrollback before result: %q", v)
	}
	if m.pendingToolName != "read_file" {
		t.Errorf("ToolStart should buffer pendingToolName, got %q", m.pendingToolName)
	}
}

func TestModel_ErrorEventRendersInline(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ErrorEvent{Err: errSentinel}})
	v := m.transcript.String()
	if !strings.Contains(v, "boom") {
		t.Errorf("error not rendered: %q", v)
	}
}

// The status bar carries the model, provider/mode where present, and a
// compact `ctx <used> / <max> (<pct>%)` segment. Cwd, branch, and the
// old "provider=foo" form all used to live here — removed because
// they're set-and-forget keystroke noise. Surface for those lives in
// the welcome card and the slash commands now.
func TestModel_StatusBarShowsModelAndContext(t *testing.T) {
	m := newTestModel(t)
	plain := stripANSI(m.renderStatus())
	if !strings.Contains(plain, "test-model") {
		t.Errorf("status bar missing model name: %q", plain)
	}
	if !strings.Contains(plain, "ctx ") {
		t.Errorf("status bar missing ctx segment: %q", plain)
	}
	if !strings.Contains(plain, "%") {
		t.Errorf("status bar should render a percentage in the ctx segment: %q", plain)
	}
	// Negative invariants — these were removed in earlier passes and
	// should not regress.
	if strings.Contains(plain, "…") {
		t.Errorf("status bar should NOT include the truncated cwd glyph: %q", plain)
	}
	if strings.Contains(plain, "provider=") {
		t.Errorf("status bar should not include the legacy 'provider=' label form: %q", plain)
	}
	if strings.Contains(plain, "ctx=") {
		t.Errorf("status bar should not render the legacy ctx=N/N form: %q", plain)
	}
	for _, glyph := range []string{"█", "░", "▓"} {
		if strings.Contains(plain, glyph) {
			t.Errorf("status bar should not render ctx graph glyph %q: %q", glyph, plain)
		}
	}
}

func TestModel_HeaderShowsBrandingAndVersion(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	sess, _ := session.New("m", "/cwd")
	cfg := agent.LoopConfig{Registry: agent.NewRegistry(), MaxIterations: 5}
	m := New(context.Background(), Config{
		Cfg:       cfg,
		Session:   sess,
		ModelName: "qwen3.5",
		Cwd:       "/some/path",
		Version:   "9.9.9",
	})
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 100, Height: 24})
	// The startup box is launch hero chrome, not transcript content.
	v := m.View().Content
	if !strings.Contains(v, "yottacode") || !strings.Contains(v, "v9.9.9") {
		t.Errorf("startup box missing branding/version: %q", v)
	}
}

// CLI `--resume` builds the Model with a Session that already has a
// message history. The constructor must seed contextTokens from
// that history so the status-bar % is correct on the very first
// frame — without this fix a resumed session reads `ctx 0%` until
// the user fires a turn (which might never happen if they're
// resuming just to re-read scrollback).
func TestModel_NewSeedsContextTokensFromResumedSession(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	sess, _ := session.New("test-model", "/cwd")
	sess.Messages = []adapter.Message{
		{Role: adapter.RoleSystem, Content: "system prompt"},
		{Role: adapter.RoleUser, Content: strings.Repeat("a", 4000)},      // ~1000 tokens
		{Role: adapter.RoleAssistant, Content: strings.Repeat("b", 8000)}, // ~2000 tokens
	}
	cfg := agent.LoopConfig{Registry: agent.NewRegistry(), MaxIterations: 5}
	m := New(context.Background(), Config{
		Cfg: cfg, Session: sess, ModelName: "test-model", Cwd: "/cwd",
	})
	if m.contextTokens == 0 {
		t.Errorf("New() should seed contextTokens from session messages; got 0")
	}
	if m.contextTokens < 2500 {
		t.Errorf("contextTokens (%d) should reflect ~3000-token history", m.contextTokens)
	}
}

func TestModel_SplashShowsProductName(t *testing.T) {
	m := newTestModel(t)
	v := m.View().Content
	if !strings.Contains(v, "yottacode") {
		t.Errorf("startup box should show product name: %q", v)
	}
}

func TestModel_PromptIsChevron(t *testing.T) {
	m := newTestModel(t)
	v := m.View().Content
	if !strings.Contains(v, "›") {
		t.Errorf("input prompt should use › chevron: %q", v)
	}
}

// TestModel_PromptOnlyOnFirstWrappedRow guards against a regression where
// the textarea repeated the "› " prompt on every soft-wrapped row of a
// long unbroken input. The expected behavior: chevron only on the first
// display row, continuations get blank indent.
func TestModel_PromptOnlyOnFirstWrappedRow(t *testing.T) {
	m := newTestModel(t)
	long := strings.Repeat("e", 400)
	m.textInput.SetValue(long)
	m.fitTextareaHeight()
	v := m.renderInputFrame()
	if got := strings.Count(v, "›"); got != 1 {
		t.Errorf("expected exactly 1 › in view for soft-wrapped input, got %d:\n%s", got, v)
	}
}

// TestModel_FitTextareaHeightCountsLogicalLines locks in the contract
// that fitTextareaHeight sizes by logical (\n-separated) lines rather
// than visual wrapped rows. Visual wrapping is painted by
// renderInputBody, not by giving the textarea more rows; counting wrapped
// rows here would add empty padding rows below the cursor on long single
// lines.
func TestModel_FitTextareaHeightCountsLogicalLines(t *testing.T) {
	m := newTestModel(t)
	wrap := m.textInput.Width()
	if wrap < 2 {
		t.Fatalf("textarea width too small to test: %d", wrap)
	}
	// A long unbroken single line stays at height 1 — visual wrapping is
	// the renderer's job, not the textarea's height.
	m.textInput.SetValue(strings.Repeat("e", wrap*3))
	m.fitTextareaHeight()
	if got := m.textInput.Height(); got != 1 {
		t.Errorf("single logical line should keep height=1 regardless of wrap; got %d", got)
	}
	// Two logical lines (one explicit \n) should bump to 2.
	m.textInput.SetValue("first\nsecond")
	m.fitTextareaHeight()
	if got := m.textInput.Height(); got != 2 {
		t.Errorf("two logical lines should give height=2; got %d", got)
	}
}

// TestModel_TypingPastWrapKeepsChevronVisible guards against the
// "first line disappears as I cross the wrap boundary" regression. The
// textarea's internal repositionView (called inside Update) scrolls the
// viewport down when the cursor moves to a row outside the current
// viewport range; SetHeight afterward does not reset YOffset. Without
// pre-growing height before Update, typing one char past the wrap
// boundary scrolled the chevron-bearing row 0 off the top and it stayed
// there until the user typed more chars and triggered a different
// repaint. We simulate one-char-at-a-time typing across the boundary
// and assert the chevron remains in the rendered view at every step.
func TestModel_TypingPastWrapKeepsChevronVisible(t *testing.T) {
	m := newTestModel(t)
	wrap := m.textInput.Width()
	if wrap < 4 {
		t.Fatalf("textarea width too small to test: %d", wrap)
	}
	// Type wrap+5 chars one rune at a time (covers the boundary at
	// rs == wrap and rs == wrap+1 where the bug manifests).
	for i := 0; i < wrap+5; i++ {
		var c tea.Model = m
		c, _ = c.Update(tea.KeyPressMsg{Text: "e"})
		m = c.(Model)
		if !strings.Contains(m.View().Content, "›") {
			t.Fatalf("chevron missing from view after typing char %d (content len=%d, wrap=%d, height=%d)", i+1, i+1, wrap, m.textInput.Height())
		}
	}
}

// TestModel_InputBoxNoPhantomBlankRows guards against a regression where
// the lipgloss frame's Width was equal to the textarea's SetWidth value;
// since lipgloss Width() includes padding while textarea SetWidth() does
// not, the frame's content area was 2 cols too narrow and lipgloss
// soft-wrapped each textarea row, producing blank rows between visible
// content. The fix is to set the box's Width to (terminal width - border)
// so the inside-padding area matches the textarea's output width.
func TestModel_InputBoxNoPhantomBlankRows(t *testing.T) {
	m := newTestModel(t)
	m.textInput.SetValue(strings.Repeat("e", 400))
	m.fitTextareaHeight()
	box := m.renderInputBox()
	rows := strings.Split(box, "\n")
	// Strip border rows (first and last). Each remaining row should
	// contain at least one 'e' — no blank rows in the middle of the
	// content block.
	if len(rows) < 3 {
		t.Fatalf("expected at least 3 rows in box, got %d:\n%s", len(rows), box)
	}
	content := rows[1 : len(rows)-1]
	// Walk content rows; a row counts as "content" if it has an 'e'.
	// Once we've seen a content row, no later row should be blank up
	// until the trailing buffer-fill area.
	sawContent := false
	for i, row := range content {
		hasE := strings.Contains(row, "e")
		if hasE {
			sawContent = true
			continue
		}
		// Blank/empty row encountered. If we've already started seeing
		// content, this would only be acceptable as part of the
		// trailing buffer fill. Look ahead: if any following row has
		// 'e', this is a phantom blank row in the middle of content.
		if sawContent {
			for _, later := range content[i+1:] {
				if strings.Contains(later, "e") {
					t.Errorf("phantom blank row detected between content rows in input box:\n%s", box)
					return
				}
			}
		}
	}
}

func TestModel_AssistantMessageRendersSources(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.AssistantMessage{Message: adapter.Message{
		Citations: []adapter.Citation{
			{Type: "url_citation", Title: "Example", URL: "https://example.com"},
			{Type: "file_citation", Filename: "notes.txt", FileID: "file_123"},
		},
	}}})
	got := m.transcript.String()
	for _, want := range []string{"sources:", "Example (https://example.com)", "notes.txt (file_123)"} {
		if !strings.Contains(got, want) {
			t.Fatalf("transcript missing %q:\n%s", want, got)
		}
	}
}

// Status bar segments are middle-dot separated, not pipe separated.
// Catches a regression to `│` or `|` (table-divider feel) per the
// Phase 3 spec.
func TestModel_StatusBarUsesMiddleDotSeparator(t *testing.T) {
	m := newTestModel(t)
	got := m.renderStatus()
	if !strings.Contains(got, " · ") {
		t.Errorf("status bar should join segments with middle-dot ` · `: %q", got)
	}
	if strings.Contains(got, " │ ") || strings.Contains(got, " | ") {
		t.Errorf("status bar should not contain pipe/box-drawing separators: %q", got)
	}
}

func TestModel_HeaderOmitsBranchWhenEmpty(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	sess, _ := session.New("m", "/cwd")
	cfg := agent.LoopConfig{Registry: agent.NewRegistry()}
	m := New(context.Background(), Config{
		Cfg: cfg, Session: sess,
		Branch: "",
	})
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 100, Height: 24})
	if strings.Contains(m.transcript.String(), "branch=") {
		t.Errorf("startup box should not include 'branch=' when empty")
	}
}

func TestModel_HeaderShowsMemoryWhenLoaded(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	sess, _ := session.New("m", "/cwd")
	cfg := agent.LoopConfig{Registry: agent.NewRegistry()}
	m := New(context.Background(), Config{
		Cfg: cfg, Session: sess,
		MemorySummary: "USER+PROJECT",
	})
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 120, Height: 24})
	if strings.Contains(m.View().Content, "mem=USER+PROJECT") {
		t.Errorf("welcome card should not duplicate memory summary")
	}
}

func TestModel_StatsTokenCounterIncrements(t *testing.T) {
	m := newTestModel(t)
	if m.statsTokens != 0 {
		t.Fatalf("fresh model statsTokens = %d, want 0", m.statsTokens)
	}
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{Text: "a"}})
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{Text: "b"}})
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ReasoningToken{Text: "c"}})
	if m.statsTokens != 3 {
		t.Errorf("statsTokens = %d, want 3", m.statsTokens)
	}
}

func TestModel_StatsToolCounterIncrements(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ToolStart{ToolName: "x", Preview: "x()"}})
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ToolStart{ToolName: "y", Preview: "y()"}})
	if m.statsToolCalls != 2 {
		t.Errorf("statsToolCalls = %d, want 2", m.statsToolCalls)
	}
}

func TestModel_StatusShowsThinkingWhileTurnActive(t *testing.T) {
	m := newTestModel(t)
	m.turnActive = true
	m.turnStart = m.turnStart.Add(-1) // ensure non-zero elapsed
	m.turnTokens = 50
	got := m.renderTurnStatus()
	if !strings.Contains(got, "thinking") {
		t.Errorf("active turn should mention 'Thinking': %q", got)
	}
	if !strings.Contains(got, "tok/s") {
		t.Errorf("active turn should show tok/s: %q", got)
	}
}

func TestModel_TurnStatusShowsElapsedSeconds(t *testing.T) {
	m := newTestModel(t)
	m.turnActive = true
	m.turnStart = time.Now().Add(-7 * time.Second)
	got := m.renderTurnStatus()
	// 7s elapsed should appear in the indicator so the user can see it
	// climbing — that's the reassurance signal during long thinks.
	if !strings.Contains(got, "7s") {
		t.Errorf("elapsed seconds missing: %q", got)
	}
}

func TestModel_TurnStatusEmptyWhenIdle(t *testing.T) {
	m := newTestModel(t)
	if got := m.renderTurnStatus(); got != "" {
		t.Errorf("idle renderTurnStatus should be empty (callers hide it); got %q", got)
	}
}

// The round-trip counter (formerly "step N/M") sits AFTER the elapsed
// seconds and BEFORE the tok/s rate. Order matters: the cluster reads
// as "time spent · how many model round-trips · current throughput"
// left-to-right. A previous version put round before elapsed which
// made the row read as "thinking · round 5/25 · 23s" — fine in
// isolation but inconsistent with how the user thinks about a
// long-running turn (time first, then "where are we" detail).
func TestModel_TurnStatusRoundAppearsAfterElapsed(t *testing.T) {
	m := newTestModel(t)
	m.turnActive = true
	m.turnStart = time.Now().Add(-7 * time.Second)
	m.turnTokens = 50
	m.iterRound = 5
	m.iterMax = 25
	got := stripANSI(m.renderTurnStatus())
	idxElapsed := strings.Index(got, "7s")
	idxRound := strings.Index(got, "round 5/25")
	idxRate := strings.Index(got, "tok/s")
	if idxElapsed < 0 || idxRound < 0 || idxRate < 0 {
		t.Fatalf("missing segment: elapsed=%d round=%d rate=%d in %q", idxElapsed, idxRound, idxRate, got)
	}
	if !(idxElapsed < idxRound && idxRound < idxRate) {
		t.Errorf("expected order elapsed → round → rate, got positions elapsed=%d round=%d rate=%d in %q", idxElapsed, idxRound, idxRate, got)
	}
}

// Round-trip counter renders on iteration 1 too — earlier we
// elided on iter 1 to avoid "flashing meta" on simple turns, but
// the row looked dead during long pre-stream pauses where the
// model is still on its first response. Showing "round 1/25"
// gives the user a "the process is alive and on round 1 of 25"
// reassurance signal during the wait. The elision now only fires
// before IterationStart has run (iterMax == 0).
func TestModel_TurnStatusRoundShowsOnIterationOne(t *testing.T) {
	m := newTestModel(t)
	m.turnActive = true
	m.turnStart = time.Now().Add(-1 * time.Second)
	m.iterRound = 1
	m.iterMax = 25
	got := stripANSI(m.renderTurnStatus())
	if !strings.Contains(got, "round 1/25") {
		t.Errorf("iteration 1 should render 'round 1/25': %q", got)
	}
}

// Before IterationStart fires (iterMax == 0) the round segment
// elides — we'd render "round 0/0" which is meaningless. This
// window is short (the agent's first event of any turn) but the
// guard matters for the pre-event frames.
func TestModel_TurnStatusRoundElidesBeforeIterationStart(t *testing.T) {
	m := newTestModel(t)
	m.turnActive = true
	m.turnStart = time.Now().Add(-1 * time.Second)
	// iterRound and iterMax both 0 — no IterationStart yet.
	got := stripANSI(m.renderTurnStatus())
	if strings.Contains(got, "round ") {
		t.Errorf("pre-IterationStart row should not surface the round counter: %q", got)
	}
}

// Tok/s renders pre-stream too — reads as "0.0 tok/s" until the
// model starts emitting. Same "row looks dead during long pauses"
// fix as the round elision.
func TestModel_TurnStatusTokRateShownPreStream(t *testing.T) {
	m := newTestModel(t)
	m.turnActive = true
	m.turnStart = time.Now().Add(-3 * time.Second)
	m.turnTokens = 0
	got := stripANSI(m.renderTurnStatus())
	if !strings.Contains(got, "0.0 tok/s") {
		t.Errorf("pre-stream row should render '0.0 tok/s': %q", got)
	}
}

// TurnDone leaves a "◦ thought · Ns" footnote in scrollback so the
// user has a quiet receipt of how long the turn took once it ends.
func TestModel_TurnDoneAppendsThoughtForFootnote(t *testing.T) {
	m := newTestModel(t)
	m.turnActive = true
	m.turnStart = time.Now().Add(-7 * time.Second)

	m, _ = applyMsg(m, agentEventMsg{ev: agent.TurnDone{}})

	got := stripANSI(m.transcript.String())
	if !strings.Contains(got, "◦ thought") {
		t.Errorf("TurnDone should append the thought footnote: %q", got)
	}
	if !strings.Contains(got, "7s") {
		t.Errorf("footnote should include the elapsed seconds: %q", got)
	}
	if !strings.Contains(got, time.Now().Format("3:04 PM")) {
		t.Errorf("footnote should include the completion time: %q", got)
	}
	if !strings.HasSuffix(got, "\n\n") {
		t.Errorf("thought footnote should leave a blank spacer after it: %q", got)
	}
}

// Regression: tok/s must keep climbing on a tool-call-only turn where
// the model produces no reasoning summary and no body text — only
// function-call argument deltas. The Responses adapter (gpt-5* at low
// effort) emits StreamProgress heartbeats so the live indicator
// doesn't sit at "0.0 tok/s" the whole turn.
func TestModel_StreamProgressIncrementsTokRate(t *testing.T) {
	m := newTestModel(t)
	m.turnActive = true
	m.turnStart = time.Now().Add(-1 * time.Second)
	m.turnTokens = 0

	for i := 0; i < 5; i++ {
		m, _ = applyMsg(m, agentEventMsg{ev: agent.StreamProgress{}})
	}
	if m.turnTokens != 5 {
		t.Errorf("turnTokens = %d, want 5 (one per StreamProgress)", m.turnTokens)
	}
}

// "step N/M" was the old wording — the user had to ask what it meant.
// Renamed to "round N/M" because "round of model calls" is plain
// English. Guard against a regression to the ambiguous form.
func TestModel_TurnStatusUsesRoundNotStep(t *testing.T) {
	m := newTestModel(t)
	m.turnActive = true
	m.turnStart = time.Now().Add(-1 * time.Second)
	m.iterRound = 3
	m.iterMax = 25
	got := stripANSI(m.renderTurnStatus())
	if !strings.Contains(got, "round 3/25") {
		t.Errorf("counter should read 'round 3/25': %q", got)
	}
	if strings.Contains(got, "step ") {
		t.Errorf("counter should not regress to 'step N/M': %q", got)
	}
}

func TestModel_HistoryUpRecallsPreviousPrompt(t *testing.T) {
	m := newTestModel(t)
	m.recordHistory("first")
	m.recordHistory("second")
	m, ok := m.historyBack()
	if !ok {
		t.Fatalf("historyBack should consume Up")
	}
	if got := m.textInput.Value(); got != "second" {
		t.Errorf("Up #1 should show most recent; got %q", got)
	}
	m, _ = m.historyBack()
	if got := m.textInput.Value(); got != "first" {
		t.Errorf("Up #2 should show older entry; got %q", got)
	}
	// Going further back at the start is a no-op.
	m, _ = m.historyBack()
	if got := m.textInput.Value(); got != "first" {
		t.Errorf("Up at oldest should stay; got %q", got)
	}
}

func TestModel_HistoryDownReturnsToDraft(t *testing.T) {
	m := newTestModel(t)
	m.textInput.SetValue("draft in progress")
	m.recordHistory("entry one")
	m, _ = m.historyBack() // draft saved, shows "entry one"
	if got := m.textInput.Value(); got != "entry one" {
		t.Fatalf("Up should show history; got %q", got)
	}
	m, ok := m.historyForward() // back to draft
	if !ok {
		t.Fatalf("historyForward should consume Down")
	}
	if got := m.textInput.Value(); got != "draft in progress" {
		t.Errorf("Down past most-recent should restore draft; got %q", got)
	}
}

func TestModel_HistoryDedupesAdjacentDuplicates(t *testing.T) {
	m := newTestModel(t)
	m.recordHistory("hello")
	m.recordHistory("hello") // same as previous — should not add
	if got := len(m.inputHistory); got != 1 {
		t.Errorf("adjacent duplicates should not double up; len = %d", got)
	}
}

func TestModel_HistoryEmptyIsNoop(t *testing.T) {
	m := newTestModel(t)
	_, ok := m.historyBack()
	if ok {
		t.Errorf("historyBack with empty history should return false")
	}
}

func TestModel_RecordHistorySkipsEmpty(t *testing.T) {
	m := newTestModel(t)
	m.recordHistory("")
	if len(m.inputHistory) != 0 {
		t.Errorf("empty input should not be recorded")
	}
}

// Up at the first logical line of a multi-line draft must reach history;
// Up while the cursor is on a later logical line must reach the textarea
// (where it moves the cursor up one row instead). This is the regression
// from the "history is broken" report — the dispatcher used to claim
// Up/Down unconditionally, swallowing intra-textarea cursor movement.
func TestModel_HistoryUpRespectsTextareaCursorMidDraft(t *testing.T) {
	m := newTestModel(t)
	m.recordHistory("earlier prompt")
	// Two-line draft. Cursor lands on line 1 (the second line).
	m.textInput.SetValue("line one\nline two")
	if got := m.textInput.Line(); got != 1 {
		t.Fatalf("setup: expected cursor on line 1, got %d", got)
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyUp})
	// History must NOT have replaced the value.
	if got := m.textInput.Value(); got != "line one\nline two" {
		t.Errorf("Up mid-draft should not steal to history; value = %q", got)
	}
	// Now move cursor to the first logical line and try again — Up should
	// claim the keystroke and replace the value with history.
	for m.textInput.Line() > 0 {
		var cmd tea.Cmd
		m.textInput, cmd = m.textInput.Update(tea.KeyPressMsg{Code: tea.KeyUp})
		_ = cmd
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyUp})
	if got := m.textInput.Value(); got != "earlier prompt" {
		t.Errorf("Up at line 0 should recall history; value = %q", got)
	}
}

// Down at the last logical line must reach history (forward); Down on an
// earlier line must reach the textarea so the cursor moves down a row.
func TestModel_HistoryDownRespectsTextareaCursorMidDraft(t *testing.T) {
	m := newTestModel(t)
	m.textInput.SetValue("first line\nsecond line")
	// Move cursor to line 0 (first line) by sending Up through textarea
	// directly so the dispatcher's gating doesn't fire.
	for m.textInput.Line() > 0 {
		var cmd tea.Cmd
		m.textInput, cmd = m.textInput.Update(tea.KeyPressMsg{Code: tea.KeyUp})
		_ = cmd
	}
	// Prime history so historyForward could fire if the gate let it.
	m.recordHistory("scratch")
	m, _ = m.historyBack()                          // index now pointing inside history
	m.textInput.SetValue("first line\nsecond line") // restore the multi-line draft
	for m.textInput.Line() > 0 {                    // re-anchor cursor on line 0
		var cmd tea.Cmd
		m.textInput, cmd = m.textInput.Update(tea.KeyPressMsg{Code: tea.KeyUp})
		_ = cmd
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyDown})
	// History should NOT have replaced the value mid-draft.
	if got := m.textInput.Value(); got != "first line\nsecond line" {
		t.Errorf("Down mid-draft should not steal to history; value = %q", got)
	}
}

// Single-line drafts always satisfy both edge conditions, so history
// keeps working as before for the common case.
func TestModel_HistoryUpStillWorksOnSingleLineDraft(t *testing.T) {
	m := newTestModel(t)
	m.recordHistory("prior")
	m.textInput.SetValue("draft")
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyUp})
	if got := m.textInput.Value(); got != "prior" {
		t.Errorf("single-line Up should reach history; value = %q", got)
	}
}

// Slash invocations get recorded so ↑ recalls them. Without this, users
// could never recall a /provider use foo or /model claude-haiku-4-5
// they ran moments earlier.
func TestModel_SlashCommandIsRecordedInHistory(t *testing.T) {
	m := newTestModel(t)
	// /help is a no-op handler that just appends to the transcript —
	// safe to invoke in tests without a live agent.
	m, _ = m.runSlash("/help")
	if got := len(m.inputHistory); got != 1 {
		t.Fatalf("expected /help to be recorded; history len = %d", got)
	}
	if m.inputHistory[0] != "/help" {
		t.Errorf("history should preserve full slash input; got %q", m.inputHistory[0])
	}
}

// Even an unknown command should be recall-able so the user can fix the
// typo without retyping.
func TestModel_UnknownSlashCommandIsRecorded(t *testing.T) {
	m := newTestModel(t)
	m, _ = m.runSlash("/nosuch arg1")
	if got := len(m.inputHistory); got != 1 || m.inputHistory[0] != "/nosuch arg1" {
		t.Errorf("unknown slash should still record; history = %v", m.inputHistory)
	}
}

func TestModel_TextareaAcceptsCtrlJForNewline(t *testing.T) {
	// We bound textarea.KeyMap.InsertNewline to ctrl+j so plain Enter
	// remains "submit." Type some text, send Ctrl+J, type more, then verify
	// the input value contains a newline.
	m := newTestModel(t)
	for _, r := range "first" {
		m, _ = applyMsg(m, tea.KeyPressMsg{Text: string(r)})
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
	for _, r := range "second" {
		m, _ = applyMsg(m, tea.KeyPressMsg{Text: string(r)})
	}
	got := m.textInput.Value()
	if !strings.Contains(got, "first") || !strings.Contains(got, "second") {
		t.Errorf("input missing typed words: %q", got)
	}
	if !strings.Contains(got, "\n") {
		t.Errorf("Ctrl+J should have inserted a newline; got %q", got)
	}
}

func TestSummarizeToolOutput_FirstLineTruncated(t *testing.T) {
	got := summarizeToolOutput("first line\nsecond line\nthird")
	if got != "first line" {
		t.Errorf("summary = %q, want 'first line'", got)
	}
}

func TestSummarizeToolOutput_LongLineCut(t *testing.T) {
	long := strings.Repeat("x", 250)
	got := summarizeToolOutput(long)
	if !strings.HasSuffix(got, "…") {
		t.Errorf("long line should be truncated with ellipsis; got %q", got)
	}
}

func TestSummarizeToolOutput_EmptyShowsPlaceholder(t *testing.T) {
	got := summarizeToolOutput("")
	if got != "(no output)" {
		t.Errorf("empty output = %q, want '(no output)'", got)
	}
}

func TestRenderAssistantLine_BulletSummaryPreserved(t *testing.T) {
	got := renderAssistantLine("• Edited internal/tui/model.go (+7 -1)")
	plain := stripANSI(got)
	if !strings.Contains(plain, "  •") || !strings.Contains(plain, "Edited") || !strings.Contains(plain, "internal/tui/model.go") {
		t.Errorf("assistant bullet summary should stay structured with indent: %q", plain)
	}
}

func TestRenderAssistantLine_SeparatorPreserved(t *testing.T) {
	got := renderAssistantLine("────────────────────")
	if !strings.Contains(got, "────────────────────") {
		t.Errorf("separator line should remain visible: %q", got)
	}
}

func TestRenderAssistantLine_MarkdownListMarkersPreserved(t *testing.T) {
	for _, line := range []string{"- item", "* item", "1. item"} {
		got := renderAssistantLine(line)
		plain := stripANSI(got)
		if !strings.Contains(plain, "item") || strings.Contains(plain, "- item") || strings.Contains(plain, "* item") || strings.Contains(plain, "1. item") {
			t.Errorf("list line should preserve marker/body with assistant indent: got %q, want %q", plain, "  "+line)
		}
	}
}

func TestRenderAssistantLine_HeadingAndBlockquotePreserved(t *testing.T) {
	heading := stripANSI(renderAssistantLine("## Summary"))
	if !strings.Contains(heading, "  Summary") || strings.Contains(heading, "##") {
		t.Errorf("heading should stay visible with assistant indent: %q", heading)
	}
	quote := stripANSI(renderAssistantLine("> note"))
	if !strings.Contains(quote, "  │ note") {
		t.Errorf("blockquote should render with indented quote bar: %q", quote)
	}
}

// Regression: inlinePathRE used to greedily consume the trailing
// `\x1b[0m` reset of an inline-code-styled segment because its
// `[^\s:;,)\]]+` character class did not exclude the ESC byte. The
// reset's bytes (`[0m`) ended up inside the path replacement and
// surfaced in the terminal as visible literal `[0m` fragments after
// rendered inline code (e.g. "go test ./...[0m passes."). The regex
// now stops at any ESC byte so styled segments stay self-contained.
func TestInlinePathRE_DoesNotConsumeAdjacentAnsiReset(t *testing.T) {
	styled := "Run " + styleInlineCode.Render("go test ./...") + " passes."
	for _, m := range inlinePathRE.FindAllStringIndex(styled, -1) {
		if strings.ContainsRune(styled[m[0]:m[1]], '\x1b') {
			t.Errorf("inlinePathRE crossed an ANSI escape: matched %q",
				strings.ReplaceAll(styled[m[0]:m[1]], "\x1b", "<ESC>"))
		}
	}
}

// A single blank line between two prose paragraphs should render as
// exactly one blank line, not two. The previous version of
// renderAssistantBlock appended "" twice per source blank — a
// blank-line carrier returned (renderedLine="", extraBlank=true) and
// the loop unconditionally appended renderedLine plus another "" for
// the extraBlank flag. Bullet lists in particular ended up with a
// double gap above them, e.g.:
//
//	The project contains the following files:
//	[blank]
//	[blank]            ← bug; this second blank is the duplicate
//	  - go.mod
func TestRenderAssistantBlock_SingleBlankBetweenParagraphsNotDoubled(t *testing.T) {
	src := "The project contains the following files:\n\n- go.mod\n- go.sum\n"
	plain := stripANSI(renderAssistantBlock(src))
	if strings.Contains(plain, "\n\n\n") {
		t.Errorf("source blank lines should not be doubled in rendered output: %q", plain)
	}
	// And confirm we still preserve the single blank — paragraph
	// breaks should survive.
	if !strings.Contains(plain, "files:") || !strings.Contains(plain, "\n\n") {
		t.Errorf("paragraph break should still render as a single blank: %q", plain)
	}
}

// Forced blanks below headings still render — that path uses
// extraBlank=true with a non-empty renderedLine, distinct from the
// blank-source-line case.
func TestRenderAssistantBlock_HeadingStillFollowedByBlank(t *testing.T) {
	src := "## Summary\nbody line\n"
	plain := stripANSI(renderAssistantBlock(src))
	// Heading should be followed by a blank, then the body.
	if !strings.Contains(plain, "Summary") || !strings.Contains(plain, "body line") {
		t.Fatalf("expected heading and body to render: %q", plain)
	}
	idxHeading := strings.Index(plain, "Summary")
	idxBody := strings.Index(plain, "body line")
	between := plain[idxHeading:idxBody]
	if !strings.Contains(between, "\n\n") {
		t.Errorf("heading should be followed by a blank line before the body: %q", between)
	}
}

// Regression: emitAssistantProse used to add an explicit "  " prefix
// to the first line of every paragraph, on top of the 2-space PaddingLeft
// that styleAssistantBody already applies. The result was a 4-space
// indent on paragraph openers and a 2-space indent on continuation
// lines — visually inconsistent. The double-indent is gone now; every
// prose line lands at the same column.
func TestEmitAssistantProse_ParagraphOpenerNotDoubleIndented(t *testing.T) {
	m := newTestModel(t)
	src := "First paragraph line.\nContinuation line.\n\nSecond paragraph opener.\n"
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ContentToken{Text: src}})
	m, _ = applyMsg(m, agentEventMsg{ev: agent.AssistantMessage{}})
	plain := stripANSI(m.transcript.String())
	for _, want := range []string{"  First paragraph line.", "  Continuation line.", "  Second paragraph opener."} {
		if !strings.Contains(plain, want) {
			t.Errorf("expected uniform 2-space indent on %q, transcript: %q", want, plain)
		}
	}
	if strings.Contains(plain, "    First paragraph line.") || strings.Contains(plain, "    Second paragraph opener.") {
		t.Errorf("paragraph opener should not carry a doubled 4-space indent: %q", plain)
	}
}

// System notices like `[queued]`, `[provider]`, `[model]` and
// command-handler error lines carry no intrinsic left padding — on the
// flush-left canvas they sit at column 0, aligned with the startup card
// border and other structural chrome rather than the 2-space prose gutter.
func TestSystemNoticeStyles_NoIntrinsicPadding(t *testing.T) {
	auto := stripANSI(styleAuto.Render("[queued] check"))
	if auto != "[queued] check" {
		t.Errorf("styleAuto should not add intrinsic padding (flush-left at column 0): %q", auto)
	}
	errLine := stripANSI(styleError.Render("[git-commit] failed"))
	if errLine != "[git-commit] failed" {
		t.Errorf("styleError should not add intrinsic padding (flush-left at column 0): %q", errLine)
	}
}

// The scrollback canvas is flush-left: with scrollbackLeftMargin == 0,
// queuePrintln and its flush variant both emit at column 0, aligned with
// the input frame and startup chrome. Both still carry the leading
// \r\x1b[2K clear-line prefix (cursor reset + erase) — the load-bearing
// invariant for inline-mode rendering. Regression guard for the emit path.
// runeAt returns the rune at visible column col of a stripped (ANSI-free)
// line, or 0 if the line is shorter. Used to pin column alignment.
func runeAt(s string, col int) rune {
	r := []rune(s)
	if col >= len(r) {
		return 0
	}
	return r[col]
}

// The flush-left canvas spec, encoded as column assertions: structural
// glyphs (card gutters ┌ │ └, the user-echo chevron ›, the status dot)
// sit at column 0; the text they introduce sits at column 2 (glyph +
// single space). This is the single source of truth for "everything
// flush-left, text 2-space indented" and guards every renderer at once.
func TestFlushLeftCanvas_ColumnAlignment(t *testing.T) {
	// Tool card: ┌/│/└ at col 0, text at col 2.
	card := stripANSI(renderToolCard("x", "x()", "", "hi", false, 80, "", 0))
	cardLines := strings.Split(card, "\n")
	if len(cardLines) < 3 {
		t.Fatalf("expected a 3-line card, got %q", card)
	}
	header, body, footer := cardLines[0], cardLines[1], cardLines[len(cardLines)-1]
	for _, tc := range []struct {
		name        string
		line        string
		glyph, text rune
	}{
		{"header", header, '┌', 'x'},
		{"body", body, '│', 'h'},
		{"footer", footer, '└', '✓'}, // successful generic footer
	} {
		if got := runeAt(tc.line, 0); got != tc.glyph {
			t.Errorf("card %s col 0 = %q, want gutter %q (line %q)", tc.name, got, tc.glyph, tc.line)
		}
		if got := runeAt(tc.line, 1); got != ' ' {
			t.Errorf("card %s col 1 = %q, want a single space (line %q)", tc.name, got, tc.line)
		}
		if got := runeAt(tc.line, 2); got != tc.text {
			t.Errorf("card %s text starts at col %d not col 2 (line %q)", tc.name, strings.IndexRune(tc.line, tc.text), tc.line)
		}
	}

	// User echo: › at col 0, typed text at col 2.
	userLines := strings.Split(stripANSI(renderUserBlock("hello", 80)), "\n")
	var userRow string
	for _, l := range userLines {
		if strings.Contains(l, "hello") {
			userRow = l
		}
	}
	if runeAt(userRow, 0) != '›' || runeAt(userRow, 2) != 'h' {
		t.Errorf("user echo should be `› hello` (chevron col 0, text col 2), got %q", userRow)
	}

	// Assistant prose: text at col 2 via styleAssistantBody PaddingLeft(2).
	prose := stripANSI(highlightInlineText("plain prose"))
	if runeAt(prose, 0) != ' ' || runeAt(prose, 1) != ' ' || runeAt(prose, 2) != 'p' {
		t.Errorf("prose should be 2-space indented (text at col 2), got %q", prose)
	}

	// Status bar: separate footer text aligns with the cmdline content column,
	// not the outer input-frame border.
	status := stripANSI(newTestModel(t).renderStatus())
	if !strings.HasPrefix(status, strings.Repeat(" ", footerTextIndent(80))+"test-model") {
		t.Errorf("status bar should align with cmdline content, got %q", status)
	}
}

func TestTranscriptViewport_FollowsOutputWhenFooterHeightChanges(t *testing.T) {
	m := newTestModel(t)
	m.enteredConversation = true
	m.transcriptRows = nil
	m.transcriptDirty = false
	for i := range 50 {
		m.appendLine(fmt.Sprintf("history line %d", i))
	}
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	if !m.transcriptViewport.AtBottom() {
		t.Fatalf("test setup: expected transcript to start at bottom")
	}

	// Starting a turn grows the footer with live preview/thinking rows. The
	// transcript should still treat the user as being at the bottom and keep
	// following newly appended output, rather than appearing stuck until a
	// manual wheel/page-scroll nudges the viewport.
	m.turnActive = true
	m.appendLine("fresh output after footer growth")
	m, _ = applyMsg(m, cursorBlinkMsg{})

	if !m.transcriptViewport.AtBottom() {
		t.Fatal("transcript should keep following output when footer height changes while already at bottom")
	}
	if got := m.transcriptViewport.View(); !strings.Contains(stripANSI(got), "fresh output after footer growth") {
		t.Fatalf("latest transcript output should be visible after footer growth; viewport = %q", stripANSI(got))
	}
}

func TestQueuePrintln_FlushLeftCanvas(t *testing.T) {
	m := newTestModel(t)
	m.transcriptRows = nil
	m.transcriptDirty = false
	m.queuePrintln("alpha")
	m.queuePrintln("beta")
	// Both calls accumulate into the owned transcriptRows buffer (the
	// backing content for transcriptViewport) and flag it dirty for the
	// next refreshTranscriptViewport call.
	if len(m.transcriptRows) != 2 {
		t.Fatalf("expected 2 queued rows, got %d", len(m.transcriptRows))
	}
	if !m.transcriptDirty {
		t.Error("queuePrintln should flag transcriptDirty")
	}
	// Both land at column 0 — no leading margin spaces
	// (scrollbackLeftMargin is 0; see the const's flush-left canvas note).
	if got := stripANSI(m.transcriptRows[0]); got != "alpha" {
		t.Errorf("queuePrintln row = %q, want %q (flush-left, no margin)", got, "alpha")
	}
	if got := stripANSI(m.transcriptRows[1]); got != "beta" {
		t.Errorf("queuePrintln row = %q, want %q (flush-left, no margin)", got, "beta")
	}
}

// TestInit_ClearsScreenBeforeStartupCommands locks the launch clean-slate
// behavior: yottacode clears the visible inline viewport before any startup
// probe, spinner, or background watcher can redraw.
func TestInit_ClearsScreenBeforeStartupCommands(t *testing.T) {
	m := newTestModel(t)
	cmd := m.Init()
	if cmd == nil {
		t.Fatal("Init returned nil command")
	}

	batched := reflect.ValueOf(cmd())
	if batched.Kind() != reflect.Slice || batched.Len() == 0 {
		t.Fatalf("Init command should batch startup commands, got %#v", batched.Interface())
	}
	firstCmd, ok := batched.Index(0).Interface().(tea.Cmd)
	if !ok {
		t.Fatalf("first startup entry is %T, want tea.Cmd", batched.Index(0).Interface())
	}
	first := reflect.ValueOf(firstCmd())
	if first.Kind() != reflect.Struct || first.NumField() != 0 {
		t.Errorf("first startup command should be ClearScreen (empty-struct msg), got %#v", first.Interface())
	}
}

// Regression guard for the startup entry-banner bug: banners emitted at
// construction time (run.go calls enterYoloMode / toggle* before the first
// WindowSizeMsg) ran with m.width == 0, so queuePrintln wrapped them at the
// 80-col fallback. We assert the banner is DEFERRED at width 0 and re-emitted
// at the real width (one line, not 80-wrapped) once the first size lands, while
// the startup card remains hero chrome instead of transcript content.
func TestStartupBanner_DeferredUntilWidthKnown(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	sess, err := session.New("test-startup", "/cwd")
	if err != nil {
		t.Fatalf("session.New: %v", err)
	}
	cwd := t.TempDir()
	m := New(context.Background(), Config{
		// YoloMode state must be allocated (and inactive) so enterYoloMode
		// activates it and emits the banner — mirrors production wiring.
		Cfg:         agent.LoopConfig{Registry: agent.NewRegistry(), MaxIterations: 5, YoloMode: &agent.YoloModeState{}},
		Session:     sess,
		Permissions: permissions.LoadEmpty(cwd),
		ModelName:   "test-model",
		BaseURL:     "http://test/v1",
		Cwd:         cwd,
	})
	if m.width != 0 {
		t.Fatalf("expected width 0 before the first WindowSizeMsg, got %d", m.width)
	}

	// Construction-time emission (as run.go does it) at unknown width.
	m = enterYoloMode(m)
	if m.transcriptDirty || len(m.transcriptRows) != 0 {
		t.Errorf("entry banner must be deferred at width 0, got dirty=%v, %d queued rows",
			m.transcriptDirty, len(m.transcriptRows))
	}
	if len(m.historyLines) == 0 {
		t.Fatal("entry banner should still be recorded into historyLines while deferred")
	}

	// First WindowSizeMsg at a WIDE terminal.
	out, _ := m.update(tea.WindowSizeMsg{Width: 120, Height: 24})
	mm := out.(Model)

	var bodies []string
	for _, raw := range mm.transcriptRows {
		bodies = append(bodies, stripANSI(raw))
	}

	boxIdx, bannerIdx := -1, -1
	for i, b := range bodies {
		if strings.Contains(b, "YottaCode") {
			boxIdx = i
		}
		if strings.Contains(b, "yolo mode active") {
			bannerIdx = i
			// At width 120 the whole banner fits on one line; an 80-col
			// wrap would have split "no iteration cap" onto a second row.
			if !strings.Contains(b, "no iteration cap") {
				t.Errorf("entry banner wrapped early — emitted at the wrong width: %q", b)
			}
		}
	}
	if boxIdx >= 0 {
		t.Fatalf("startup card should be hero chrome, not transcript content; found at transcript row %d", boxIdx)
	}
	if bannerIdx < 0 {
		t.Fatal("permission entry banner was not emitted on first WindowSizeMsg")
	}
}

// ToolResult emits the unified tool card. Header carries the preview
// and duration; body / footer depend on the tool. We assert
// structural invariants here: the sharp-corner gutter chars (┌ └)
// appear, the preview is in the header, and the output ends up
// somewhere in the card.
func TestModel_ToolResultRendersUnifiedCard(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ToolStart{ToolName: "x", Preview: "x()"}})
	m.transcript.Reset()
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ToolResult{
		ToolName: "x",
		Output:   "wrote 11 bytes to /tmp/y",
	}})
	v := stripANSI(m.transcript.String())
	if !strings.Contains(v, "┌ x()") {
		t.Errorf("card header should carry the preview: %q", v)
	}
	if !strings.Contains(v, "│ wrote 11 bytes to /tmp/y") {
		t.Errorf("card body should carry the tool output: %q", v)
	}
	if !strings.Contains(v, "└ ") {
		t.Errorf("card should end with a footer gutter `└`: %q", v)
	}
}

func TestModel_TextareaStaysSingleRowForLongLine(t *testing.T) {
	// A long single-line input should NOT grow the textarea vertically.
	// Bubbles textarea Height is logical-line count and renders unused
	// slots as empty "› " padding rows; growing on visual-row count
	// produces an N-row tall input with only the last row of typed
	// text plus N-1 empty prompt rows below it. Letting height stay at
	// 1 means the textarea handles overflow via its own horizontal scroll.
	m := newTestModel(t)
	if h := m.textInput.Height(); h != 1 {
		t.Fatalf("initial input height = %d, want 1", h)
	}
	long := strings.Repeat("x", m.textInput.Width()*3)
	for _, r := range long {
		m, _ = applyMsg(m, tea.KeyPressMsg{Text: string(r)})
	}
	if h := m.textInput.Height(); h != 1 {
		t.Errorf("textarea should stay at height 1 for a single long line; got %d", h)
	}
}

func TestModel_TextareaGrowsOnExplicitNewlines(t *testing.T) {
	// Ctrl+J inserts a real \n. Each newline adds a logical line slot
	// to the textarea, so a multi-line message renders with all rows
	// visible below the prompt — up to the 6-row cap.
	m := newTestModel(t)
	for i := 0; i < 3; i++ {
		m, _ = applyMsg(m, tea.KeyPressMsg{Text: "a"})
		m, _ = applyMsg(m, tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
	}
	if h := m.textInput.Height(); h != 4 {
		t.Errorf("3 explicit newlines should produce height 4; got %d", h)
	}
}

func TestModel_TextareaHeightCappedAtSixOnManyNewlines(t *testing.T) {
	// Even with 100 explicit \n's the textarea must not eat the screen.
	m := newTestModel(t)
	for i := 0; i < 100; i++ {
		m, _ = applyMsg(m, tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
	}
	if h := m.textInput.Height(); h > 6 {
		t.Errorf("textarea height should cap at 6; got %d", h)
	}
}

// The borderless input is left-aligned and capped at min(120, w-4).
// On a wide terminal it stops well short of the right edge so the
// empty input doesn't read as an empty runway. We assert the cap
// rather than terminal-equality since the previous `== m.width`
// behavior assumed a full-width bordered box.
func TestModel_InputBoxRespectsWidthCap(t *testing.T) {
	m := newTestModel(t)
	// At width 80, cap is 80-4 = 76. Empty input renders the chevron +
	// placeholder so the line itself is short — the cap is an upper
	// bound, not a target. Assert ≤ cap and that there's no border
	// drawing left over.
	view := m.renderInputBox()
	cap := inputContentWidth(m.width)
	for _, line := range strings.Split(view, "\n") {
		if got := lipgloss.Width(line); got > cap {
			t.Errorf("input row width = %d, want ≤ cap %d: %q", got, cap, line)
		}
		if strings.ContainsAny(line, "╭╮╯╰┌┐└┘│") {
			t.Errorf("input should be borderless; frame chars found: %q", line)
		}
	}
}

// At a wide terminal width the cap is hard at 120 columns regardless
// of the actual terminal size. Catches regressions to a full-width
// input layout that would expand into "empty runway" territory.
func TestModel_InputBoxCapsAt120OnWideTerminal(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 200, Height: 24})
	if got := inputContentWidth(m.width); got != 120 {
		t.Errorf("input width cap on wide terminal = %d, want 120", got)
	}
}

func TestModel_MouseEventDoesNotPanic(t *testing.T) {
	// In inline mode the terminal owns scrollback; the model treats mouse
	// wheel as a no-op. This test just guards against a panic regression.
	m := newTestModel(t)
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("mouse handler panicked: %v", r)
		}
	}()
	m, _ = applyMsg(m, tea.MouseWheelMsg{Button: tea.MouseWheelDown})
}

// User block renders with the same chevron prompt as the live input bar on
// the first row. Hard-newline continuations indent under that prompt so a
// paste does not look like several independent submissions.
func TestModel_UserBlockUsesSingleInputChevron(t *testing.T) {
	m := newTestModel(t)
	m.appendLine(renderUserBlock("hello\nworld", m.width))
	v := stripANSI(m.transcript.String())
	if !strings.Contains(v, "› hello") || !strings.Contains(v, "  world") {
		t.Errorf("user block should render first-row chevron and continuation indent: %q", v)
	}
	if strings.Contains(v, "› world") {
		t.Errorf("user block should not repeat › prompt marker on pasted continuation: %q", v)
	}
	if strings.Contains(v, "▎ hello") {
		t.Errorf("user block should not use the old ▎ marker: %q", v)
	}
}

// A user input longer than the terminal width must be hard-wrapped with a
// hanging indent under the single › prompt. Without this, the terminal
// auto-wraps continuation rows to column 0 or repeats the prompt, making one
// pasted message look detached or split into multiple submissions.
func TestRenderUserBlock_LongLineHangIndentsUnderPrompt(t *testing.T) {
	long := "Can you scan the current codebase and identify any gaps in the core components such as memory, permissions, models, providers, any of the Github integrations etc"
	out := stripANSI(renderUserBlock(long, 80))
	rows := strings.Split(strings.Trim(out, "\n"), "\n")
	if len(rows) < 2 {
		t.Fatalf("expected at least two rows after wrap, got %d: %q", len(rows), rows)
	}
	if !strings.HasPrefix(rows[0], "› ") {
		t.Errorf("first row missing › prefix: %q", rows[0])
	}
	for i, row := range rows[1:] {
		if strings.HasPrefix(row, "› ") {
			t.Errorf("continuation row %d should indent, not repeat ›: %q", i+1, row)
		}
		if !strings.HasPrefix(row, "  ") {
			t.Errorf("continuation row %d missing hanging indent: %q", i+1, row)
		}
	}
}

func TestAbbrevHome_ReplacesPrefix(t *testing.T) {
	home := "/home/test"
	t.Setenv("HOME", home)
	got := abbrevHome(home + "/proj/sub")
	if got != "~/proj/sub" {
		t.Errorf("abbrevHome = %q, want '~/proj/sub'", got)
	}
}

func TestAbbrevHome_LeavesNonHomeAlone(t *testing.T) {
	t.Setenv("HOME", "/home/other")
	got := abbrevHome("/etc/passwd")
	if got != "/etc/passwd" {
		t.Errorf("abbrevHome = %q, want path unchanged", got)
	}
}

// errSentinel is a stable error value used by the error-render test.
var errSentinel = &simpleErr{msg: "boom"}

type simpleErr struct{ msg string }

func (e *simpleErr) Error() string { return e.msg }

// TestModel_NoValueBuilderFields guards against a regression where someone
// makes a Model field a value-typed strings.Builder. Bubbletea's Update is a
// value-receiver method, so every Update call gets a fresh stack copy of
// Model. strings.Builder panics on copy-by-value once it has been written
// to, which manifests as a runtime panic in the TUI even when unit tests
// pass (test stack frames often happen to land at the same address by
// coincidence). The fix is to use *strings.Builder; this test enforces it.
func TestModel_NoValueBuilderFields(t *testing.T) {
	builderType := reflect.TypeOf(strings.Builder{})
	mt := reflect.TypeOf(Model{})
	for i := 0; i < mt.NumField(); i++ {
		f := mt.Field(i)
		if f.Type == builderType {
			t.Errorf("Model.%s is a value-typed strings.Builder; switch it to *strings.Builder — the value form crashes under Bubbletea's value-receiver Update", f.Name)
		}
	}
}

// typeRunes is a small helper that pumps each rune of s into the model as a
// separate KeyRunes message — the same shape bubbletea would deliver for a
// real keyboard. Single-rune messages mean each keystroke triggers the
// palette/pre-grow logic exactly once, matching production.
func typeRunes(t *testing.T, m Model, s string) Model {
	t.Helper()
	for _, r := range s {
		m, _ = applyMsg(m, tea.KeyPressMsg{Text: string(r)})
	}
	return m
}

func TestModel_CtrlUKillsLineAndPopulatesRing(t *testing.T) {
	m := newTestModel(t)
	m = typeRunes(t, m, "hello world")
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	if got := m.textInput.Value(); got != "" {
		t.Errorf("Ctrl+U should clear the line; got %q", got)
	}
	if got := m.killRing; got != "hello world" {
		t.Errorf("kill ring = %q, want %q", got, "hello world")
	}
}

func TestModel_CtrlYYanksFromRing(t *testing.T) {
	m := newTestModel(t)
	m = typeRunes(t, m, "abc")
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: 'y', Mod: tea.ModCtrl})
	if got := m.textInput.Value(); got != "abc" {
		t.Errorf("Ctrl+Y should restore killed text; got %q", got)
	}
	if got := m.killRing; got != "abc" {
		t.Errorf("kill ring should survive yank; got %q", got)
	}
}

func TestModel_CtrlUAtColumnZeroPreservesRing(t *testing.T) {
	m := newTestModel(t)
	m = typeRunes(t, m, "first")
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	// Now the line is empty and the ring holds "first". A second Ctrl+U
	// at column 0 must not blank the ring.
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	if got := m.killRing; got != "first" {
		t.Errorf("Ctrl+U at column 0 should not overwrite ring; got %q", got)
	}
}

func TestModel_CtrlYWithEmptyRingIsNoop(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: 'y', Mod: tea.ModCtrl})
	if got := m.textInput.Value(); got != "" {
		t.Errorf("Ctrl+Y with empty ring should leave input empty; got %q", got)
	}
}

func TestModel_CtrlUKillsOnlyTextBeforeCursor(t *testing.T) {
	m := newTestModel(t)
	m = typeRunes(t, m, "left right")
	// Move cursor to between "left" and " right" — 4 lefts.
	for i := 0; i < len("right"); i++ {
		m.textInput, _ = m.textInput.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	if got := m.textInput.Value(); got != "right" {
		t.Errorf("Ctrl+U should kill only text-before-cursor; got %q", got)
	}
	if got := m.killRing; got != "left " {
		t.Errorf("kill ring should be %q, got %q", "left ", got)
	}
}

func TestModel_CtrlUThenYankRoundTripWithUnicode(t *testing.T) {
	m := newTestModel(t)
	// Multi-byte runes — kill-and-yank must preserve them char-for-char.
	m = typeRunes(t, m, "héllo ✓ 漢字")
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: 'y', Mod: tea.ModCtrl})
	if got := m.textInput.Value(); got != "héllo ✓ 漢字" {
		t.Errorf("round-trip should preserve unicode; got %q", got)
	}
}

// lastPathSegments keeps the trailing n components so the status-bar
// location chip can show "foo/bar" instead of a full absolute path.
func TestLastPathSegments(t *testing.T) {
	cases := []struct {
		in   string
		n    int
		want string
	}{
		{"/home/ppetkov/go/src/github.com/yottadynamics/yottacode", 2, "yottadynamics/yottacode"},
		{"foo/bar", 2, "foo/bar"},
		{"/foo/bar", 2, "foo/bar"},
		{"/a/b/c/d", 2, "c/d"},
		{"/a/b/c/d", 3, "b/c/d"},
		{"a/b/c", 1, "c"},
		{"/only", 2, "only"},
		{"single", 2, "single"},
		{"/home/me/proj/", 2, "me/proj"}, // trailing slash trimmed
		{"", 2, ""},
		{"/", 2, ""},
	}
	for _, tc := range cases {
		if got := lastPathSegments(tc.in, tc.n); got != tc.want {
			t.Errorf("lastPathSegments(%q, %d) = %q, want %q", tc.in, tc.n, got, tc.want)
		}
	}
}

func TestTranscriptFollowSurvivesFooterGrowth(t *testing.T) {
	m := newTestModel(t)
	m.enteredConversation = true
	for i := 0; i < 30; i++ {
		m.queuePrintln(fmt.Sprintf("row %02d", i))
	}
	m.refreshTranscriptViewport()
	if !m.transcriptFollow || !m.transcriptViewport.AtBottom() {
		t.Fatalf("test setup: transcript should start pinned to the bottom")
	}

	m.turnActive = true
	m.livePlan = samplePlan()
	m.livePlanTouched = true
	m.refreshTranscriptViewport()
	if !m.transcriptFollow {
		t.Fatalf("footer-only growth must not clear follow intent")
	}

	m.queuePrintln("new row after footer growth")
	m.refreshTranscriptViewport()
	if !m.transcriptViewport.AtBottom() {
		t.Fatalf("new output should stay visible after footer growth")
	}
}

func TestTranscriptFollowStopsAfterManualScroll(t *testing.T) {
	m := newTestModel(t)
	m.enteredConversation = true
	for i := 0; i < 30; i++ {
		m.queuePrintln(fmt.Sprintf("row %02d", i))
	}
	m.refreshTranscriptViewport()

	m.transcriptViewport.PageUp()
	m.updateTranscriptFollowIntent()
	if m.transcriptFollow {
		t.Fatalf("manual scroll up should disable automatic follow")
	}

	m.queuePrintln("new row while reading history")
	m.refreshTranscriptViewport()
	if m.transcriptViewport.AtBottom() {
		t.Fatalf("new output should not yank the viewport when user scrolled away")
	}
}

func TestView_RendersCompactTranscriptScrollIndicator(t *testing.T) {
	m := newSelectableTranscriptModel(t)
	m.transcriptViewport.PageUp()
	m.updateTranscriptFollowIntent()

	indicator := stripANSI(m.renderTranscriptScrollIndicator())
	if indicator == "" || !strings.Contains(indicator, "↑") {
		t.Fatalf("scrolled transcript should render a compact upward indicator; got %q", indicator)
	}
	if strings.Contains(stripANSI(m.renderTranscriptViewport()), "█") {
		t.Fatal("transcript viewport should not render a scrollbar thumb")
	}

	m.transcriptViewport.GotoBottom()
	if got := m.renderTranscriptScrollIndicator(); got != "" {
		t.Fatalf("bottom-of-transcript indicator = %q, want hidden", stripANSI(got))
	}
}
