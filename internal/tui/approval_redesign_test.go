package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/yottadynamics/yottacode/internal/agent"
	"github.com/yottadynamics/yottacode/internal/tui/themes"
)

func newApprovalTestModel(t *testing.T, width, height int, command string) Model {
	t.Helper()
	m := newTestModel(t)
	m.width = width
	m.height = height
	m.awaitingApproval = true
	m.approvalTool = "run_bash"
	m.approvalArgs = fmt.Sprintf(`{"command":%q}`, command)
	m.approvalPreview = command
	return m
}

func TestApprovalModal_DestructiveWarningWithBrandFrame(t *testing.T) {
	brand := lipgloss.NewStyle().Foreground(colorBrand)
	title := brand.Bold(true)
	for _, command := range []string{"ls && rm -rf scratch", "echo ok\nrm -rf scratch; eval sample"} {
		m := newApprovalTestModel(t, 80, 40, command)
		got := renderApprovalModal(m)
		for _, want := range []string{brand.Render("┌─"), title.Render("Approval needed"),
			brand.Render(strings.Repeat("─", m.width-4)), "⚠ DESTRUCTIVE: rm with -r/-f"} {
			if !strings.Contains(got, want) {
				t.Errorf("missing %q:\n%s", want, got)
			}
		}
		if strings.Contains(command, "\n") && !strings.Contains(got, "⚠ eval") {
			t.Errorf("the script should keep both reasons on the same line:\n%s", got)
		}
	}
}

func TestApprovalModal_RightBorderAlignedAtWidths(t *testing.T) {
	cmd := "rg -n 'a|b' internal | head -80 ; cat internal/agent/lsp_sync.go && ls"
	for _, width := range []int{40, 64, 120} {
		m := newApprovalTestModel(t, width, 40, cmd)
		m.approvalAllowAlwaysOK = true
		m.approvalDerivedRule = "Bash(rg *), Bash(head *), Bash(cat *), Bash(ls *)"
		m.approvalDenyAlwaysOK = true
		m.approvalCursor = 3
		lines := strings.Split(renderApprovalModal(m), "\n")
		w0 := ansi.StringWidth(lines[0])
		for i, line := range lines {
			if w := ansi.StringWidth(line); w != w0 || w > width {
				t.Errorf("width %d: line %d is %d wide (top %d): %q", width, i, w, w0, ansi.Strip(line))
			}
		}
	}
}

func TestApprovalModal_OmitsEmptyRulesBlock(t *testing.T) {
	m := newApprovalTestModel(t, 100, 40, "go test ./...")
	m.approvalDerivedRule = "Bash(go *)" // a stale or gated rule is not visible
	rows := strings.Split(stripANSI(renderApprovalModal(m)), "\n")
	if len(rows) != 8 || strings.Contains(strings.Join(rows, "\n"), "Project rule") {
		t.Fatalf("expected borders, command, separator and two one-time choices, got %q", rows)
	}
}

func TestApprovalModal_CompoundHasNoNumbersOrSeparatorBrackets(t *testing.T) {
	m := newApprovalTestModel(t, 100, 40, "rg foo | head -5 ; cat x")
	plain := ansi.Strip(renderApprovalModal(m))
	for _, bad := range []string{"1.", "2.", "(|)", "(;)", "!!"} {
		if strings.Contains(plain, bad) {
			t.Errorf("compound body should not contain %q:\n%s", bad, plain)
		}
	}
	for _, want := range []string{"| head -5", "; cat x"} {
		if !strings.Contains(plain, want) {
			t.Errorf("compound body missing operator row %q:\n%s", want, plain)
		}
	}
}

func TestGroupedSensitiveWarnings_KeepsEveryUniqueStore(t *testing.T) {
	hits := []string{"reads ~/.a", "reads ~/.b", "reads ~/.c", "reads ~/.d", "reads ~/.e", "reads ~/.a"}
	got := groupedSensitiveWarnings(hits)
	if len(got) != 1 || got[0] != "reads ~/.a, ~/.b, ~/.c, ~/.d, ~/.e" {
		t.Fatalf("grouped reads = %q", got)
	}
	if got := groupedSensitiveWarnings(hits[:3]); got[0] != "reads ~/.a, ~/.b, ~/.c" {
		t.Errorf("three paths should not collapse: %q", got)
	}
}

func TestApprovalModal_ScrollHintLivesInBottomBorder(t *testing.T) {
	var script []string
	for i := 0; i < 60; i++ {
		script = append(script, fmt.Sprintf("echo line%d", i))
	}
	m := newApprovalTestModel(t, 100, 30, strings.Join(script, "\n"))
	lines := strings.Split(ansi.Strip(renderApprovalModal(m)), "\n")
	bottom := lines[len(lines)-1]
	if !strings.HasPrefix(bottom, "└") || !strings.Contains(bottom, " of ") || !strings.HasSuffix(bottom, "─┘") {
		t.Fatalf("scroll position should be embedded in the bottom border: %q", bottom)
	}
	for _, line := range lines[1 : len(lines)-1] {
		if strings.Contains(line, "PgUp/PgDn") {
			t.Errorf("hint must not take a body row: %q", line)
		}
	}
	// Tall scripts stay within ~60% of the terminal for the preview itself.
	if got := len(lines); got > 30*6/10+8 {
		t.Errorf("card is %d rows tall on a 30-row terminal; preview should be capped", got)
	}
}

func TestApprovalModal_ShortCallHasOnlyIntentionalSpacing(t *testing.T) {
	m := newApprovalTestModel(t, 100, 50, "go test ./...")
	m.approvalAllowAlwaysOK = true
	m.approvalDerivedRule = "Bash(go *)"
	lines := strings.Split(ansi.Strip(renderApprovalModal(m)), "\n")
	// Two borders, four spacers, one command, two rule rows, a divider, and four actions.
	if len(lines) != 14 {
		t.Fatalf("short card should be 14 rows, got %d:\n%s", len(lines), strings.Join(lines, "\n"))
	}
}

func TestApprovalCursor_ArrowsMoveAndEnterConfirms(t *testing.T) {
	open := func() Model {
		m := newTestModel(t)
		m.decisions = make(chan agent.Decision, 1)
		m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{
			ToolName: "browser_inspect", Preview: "browser_inspect(main)", ArgsJSON: `{"selector":"main"}`,
		}})
		return m
	}
	m := open()
	if m.approvalCursor != 0 {
		t.Fatalf("nothing should be highlighted initially, cursor=%d", m.approvalCursor)
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyRight})
	if m.approvalCursor != 1 || !strings.Contains(stripANSI(renderApprovalModal(m)), "❯ [Y] Run once") {
		t.Fatalf("right should highlight [Y]: cursor=%d\n%s", m.approvalCursor, stripANSI(renderApprovalModal(m)))
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyRight})
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyRight})
	if got := m.approvalDecisions().selected(m.approvalCursor); got != "s" {
		t.Fatalf("third choice should be [S], got %q", got)
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	select {
	case d := <-m.decisions:
		if d != agent.AllowSession {
			t.Errorf("Enter on [S] sent %v, want AllowSession", d)
		}
	default:
		t.Fatal("Enter on a highlighted choice sent no decision")
	}
	if m.approvalCursor != 0 {
		t.Errorf("cursor should reset once the decision is sent")
	}

	// Left from nothing wraps to the last choice; right past the end wraps to the first.
	m = open()
	n := len(m.approvalDecisions().choices)
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyLeft})
	if m.approvalCursor != n {
		t.Errorf("left from none should select the last choice (%d), got %d", n, m.approvalCursor)
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyRight})
	if m.approvalCursor != 1 {
		t.Errorf("right from the last choice should wrap to 1, got %d", m.approvalCursor)
	}
}

func TestApprovalCursor_EnterWithoutSelectionDoesNotDecide(t *testing.T) {
	m := newTestModel(t)
	m.decisions = make(chan agent.Decision, 1)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{ToolName: "x", Preview: "p"}})
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	select {
	case d := <-m.decisions:
		t.Fatalf("Enter with nothing highlighted must not decide, sent %v", d)
	default:
	}
	if !m.awaitingApproval {
		t.Error("modal should stay open")
	}
}

func TestApprovalCursor_HotkeysStillWork(t *testing.T) {
	m := newTestModel(t)
	m.decisions = make(chan agent.Decision, 1)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{ToolName: "x", Preview: "p"}})
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyRight})
	m, _ = applyMsg(m, tea.KeyPressMsg{Text: "n"})
	select {
	case d := <-m.decisions:
		if d != agent.Deny {
			t.Errorf("n sent %v, want Deny", d)
		}
	default:
		t.Fatal("hotkey should decide regardless of the cursor")
	}
}

func TestApprovalCursor_UpDownScrollWhenOverflowing(t *testing.T) {
	var script []string
	for i := 0; i < 80; i++ {
		script = append(script, fmt.Sprintf("echo line%d", i))
	}
	m := newApprovalTestModel(t, 100, 30, strings.Join(script, "\n"))
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyDown})
	if m.approvalScrollOffset != 1 || m.approvalCursor != 0 {
		t.Fatalf("down should scroll an overflowing preview (offset=%d cursor=%d)", m.approvalScrollOffset, m.approvalCursor)
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyRight})
	if m.approvalCursor != 1 {
		t.Errorf("right should still move the cursor while scrolling is available, got %d", m.approvalCursor)
	}
}

func assertApprovalBounds(t *testing.T, m Model, rendered string) {
	t.Helper()
	rows := strings.Split(rendered, "\n")
	if len(rows) > m.height {
		t.Fatalf("%dx%d: rendered %d rows:\n%s", m.width, m.height, len(rows), stripANSI(rendered))
	}
	for i, row := range rows {
		if w := ansi.StringWidth(row); w > m.width {
			t.Fatalf("%dx%d: row %d is %d columns wide: %q", m.width, m.height, i, w, stripANSI(row))
		}
	}
}

func TestApprovalModal_CompactChoicesAndResize(t *testing.T) {
	for _, tc := range []struct {
		key    string
		cursor int
		want   agent.Decision
	}{
		{"s", 3, agent.AllowSession}, {"a", 4, agent.AllowAlways}, {"d", 5, agent.DenyAlways},
	} {
		t.Run(tc.key, func(t *testing.T) {
			m := newTestModel(t)
			installFakeTurn(t, &m)
			m.enteredConversation = true
			m.decisions = make(chan agent.Decision, 1)
			m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{
				ToolName: "run_bash", ArgsJSON: `{"command":"echo hi | head -1"}`,
			}})
			for range tc.cursor {
				m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyRight})
			}
			if got := stripANSI(m.View().Content); !strings.Contains(got, "❯ ["+strings.ToUpper(tc.key)+"]") {
				t.Fatalf("wide card did not highlight %q:\n%s", tc.key, got)
			}

			m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 80, Height: 6})
			if m.approvalCursor != 0 {
				t.Fatal("shrink did not clear the hidden selection")
			}
			view := m.View().Content
			assertApprovalBounds(t, m, view)
			plain := stripANSI(view)
			if !strings.Contains(plain, "[Y] Run once") || !strings.Contains(plain, "[N] Reject once") || strings.Contains(plain, "["+strings.ToUpper(tc.key)+"]") {
				t.Fatalf("compact card shows the wrong actions:\n%s", plain)
			}
			for _, key := range []tea.KeyPressMsg{{Code: tea.KeyEnter}, {Text: tc.key}, {Text: strings.ToUpper(tc.key)}} {
				m, _ = applyMsg(m, key)
				if len(m.decisions) != 0 || !m.awaitingApproval {
					t.Fatalf("%q activated a hidden choice", key.String())
				}
			}
			m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyLeft})
			if !strings.Contains(stripANSI(m.View().Content), "❯ [N] Reject once") {
				t.Fatal("compact navigation did not wrap to visible reject")
			}
			m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyRight})
			if !strings.Contains(stripANSI(m.View().Content), "❯ [Y] Run once") {
				t.Fatal("compact navigation did not wrap to visible allow once")
			}
			m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 7, Height: 6})
			m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyLeft})
			m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
			if m.approvalCursor != 0 || len(m.decisions) != 0 {
				t.Fatal("tiny fallback allowed a selection or confirmed one")
			}
			m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 80, Height: 24})
			m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
			if m.approvalCursor != 0 || len(m.decisions) != 0 {
				t.Fatal("growing the viewport restored a stale selection")
			}
			m, _ = applyMsg(m, tea.KeyPressMsg{Text: tc.key})
			select {
			case got := <-m.decisions:
				if got != tc.want {
					t.Fatalf("visible hotkey sent %v, want %v", got, tc.want)
				}
			default:
				t.Fatal("visible hotkey sent no decision after growing")
			}
		})
	}
}

func TestApprovalModal_CompoundShowsActualAllowAndDenyRules(t *testing.T) {
	m := newTestModel(t)
	m.decisions = make(chan agent.Decision, 1)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{
		ToolName: "run_bash", ArgsJSON: `{"command":"echo hi | head -1"}`,
	}})
	plain := strings.ReplaceAll(stripANSI(renderApprovalModal(m)), "\u00a0", " ")
	for _, want := range []string{"[S] [A]   Bash(echo *), Bash(head *)", "[D]   Bash(echo *)"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q:\n%s", want, plain)
		}
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyLeft})
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	select {
	case got := <-m.decisions:
		if got != agent.DenyAlways {
			t.Fatalf("Enter on [D] sent %v, want DenyAlways", got)
		}
	default:
		t.Fatal("Enter on [D] sent no decision")
	}
	if got := stripANSI(m.transcript.String()); !strings.Contains(got, "Blocked Bash(echo *)") || strings.Contains(got, "Blocked Bash(echo *),") {
		t.Fatalf("deny receipt did not match the displayed rule: %q", got)
	}
}

func TestApprovalModal_QueueDraftClearsHighlight(t *testing.T) {
	for _, full := range []bool{false, true} {
		t.Run(fmt.Sprintf("queueFull=%t", full), func(t *testing.T) {
			m := newTestModel(t)
			installFakeTurn(t, &m)
			m.decisions = make(chan agent.Decision, 1)
			m.textInput.SetValue("follow up")
			if full {
				m.userMsgCh <- agent.UserMessage{Content: "already queued"}
			}
			m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{ToolName: "run_bash", ArgsJSON: `{"command":"echo hi"}`}})
			m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyRight})
			if hints := strings.Join(m.contextualKeyHints(), " "); !strings.Contains(hints, "Enter: queue") || strings.Contains(hints, "Enter: confirm") {
				t.Fatalf("incorrect hint with draft and highlight: %q", hints)
			}
			m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
			if len(m.decisions) != 0 || !m.awaitingApproval || m.approvalCursor != 0 {
				t.Fatal("draft Enter must clear the selection without deciding")
			}
			wantQueued, wantDraft := "follow up", ""
			if full {
				wantQueued, wantDraft = "already queued", "follow up"
			}
			select {
			case got := <-m.userMsgCh:
				if got.Content != wantQueued {
					t.Errorf("queued %q, want %q", got.Content, wantQueued)
				}
			default:
				t.Fatal("no queued message")
			}
			if got := m.textInput.Value(); got != wantDraft {
				t.Errorf("remaining draft = %q, want %q", got, wantDraft)
			}
			if !full {
				m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
				if len(m.decisions) != 0 || !m.awaitingApproval {
					t.Error("second Enter after queueing confirmed a stale selection")
				}
			}
		})
	}
}

func TestApprovalModal_NarrowBordersAndScrollFooter(t *testing.T) {
	for _, width := range []int{1, 2, 3, 4, 7, 19, 20, 24, 30, 40, 64, 80, 120} {
		for _, height := range []int{1, 4, 5, 14, 30} {
			m := newTestModel(t)
			m, _ = applyMsg(m, tea.WindowSizeMsg{Width: width, Height: height})
			m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{
				ToolName: strings.Repeat("長い", 30), Preview: strings.Repeat("\t界界界 long preview\n", 80),
			}})
			m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyRight})
			box := renderApprovalModal(m)
			assertApprovalBounds(t, m, box)
			assertApprovalBounds(t, m, m.View().Content)
			rows := strings.Split(stripANSI(box), "\n")
			if strings.HasPrefix(rows[0], "┌") {
				for i, row := range rows {
					if ansi.StringWidth(row) != ansi.StringWidth(rows[0]) {
						t.Fatalf("%dx%d: frame row %d does not align: %q", width, height, i, row)
					}
				}
				footer := rows[len(rows)-1]
				if !strings.Contains(footer, "1-") || !strings.HasSuffix(footer, "─┘") {
					t.Fatalf("%dx%d: lost scroll position or footer border: %q", width, height, footer)
				}
			}
		}
	}
}

func TestApprovalModal_ScrollRevealsAllSensitiveStores(t *testing.T) {
	m := newApprovalTestModel(t, 40, 8, "ls ~")
	m.enteredConversation = true
	installFakeTurn(t, &m)
	hits := agent.BashSensitivePathHits("ls ~", m.cwd)
	if len(hits) <= 3 {
		t.Fatalf("fixture should produce several warnings: %v", hits)
	}
	var previews []string
	for {
		previews = append(previews, stripANSI(m.View().Content))
		next, _ := applyMsg(m, tea.KeyPressMsg{Code: tea.KeyPgDown})
		if next.approvalScrollOffset == m.approvalScrollOffset {
			break
		}
		m = next
	}
	if len(previews) < 2 || m.approvalScrollOffset != m.approvalMaxScrollOffset() {
		t.Fatal("PgDown did not scroll the approval preview")
	}
	for _, hit := range hits {
		store := strings.TrimPrefix(hit, "reads ")
		if !strings.Contains(strings.Join(previews, "\n"), store) {
			t.Errorf("scrolling never showed store %q", store)
		}
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyPgUp})
	if m.approvalScrollOffset == m.approvalMaxScrollOffset() {
		t.Error("PgUp did not scroll the preview back")
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyHome})
	if m.approvalScrollOffset != 0 {
		t.Error("Home did not return to the start of preview")
	}
}

func TestApprovalModal_CompactEnterConfirmsVisibleChoice(t *testing.T) {
	m := newApprovalTestModel(t, 80, 6, "echo hi")
	m.approvalAllowAlwaysOK = true
	m.approvalDerivedRule = "Bash(echo *)"
	m.decisions = make(chan agent.Decision, 1)
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyUp})
	if got := stripANSI(m.View().Content); !strings.Contains(got, "❯ [N] Reject once") {
		t.Fatalf("Up on a non-scrolling compact preview should select reject:\n%s", got)
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	select {
	case got := <-m.decisions:
		if got != agent.Deny {
			t.Fatalf("Enter sent %v, want Deny", got)
		}
	default:
		t.Fatal("Enter sent no decision")
	}
}

func TestApprovalModal_ResizeClampsPreviewOffset(t *testing.T) {
	m := newApprovalTestModel(t, 80, 10, strings.Repeat("echo hi\n", 30))
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnd})
	if m.approvalScrollOffset == 0 || m.approvalScrollOffset != m.approvalMaxScrollOffset() {
		t.Fatal("End did not scroll to the last page")
	}
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 80, Height: 4})
	if m.approvalScrollOffset != 0 {
		t.Fatal("resize to unscrollable fallback did not clear scroll offset")
	}
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 80, Height: 10})
	if m.approvalScrollOffset != 0 {
		t.Fatal("a stale scroll offset returned after growing")
	}
}

// Include both very short and fully wrapped rows, enough to scroll across a
// change in the number of digits in the footer's position indicator.
func longApprovalEvent(n int) agentEventMsg {
	return agentEventMsg{ev: agent.ApprovalNeeded{
		ToolName: "run_bash",
		ArgsJSON: fmt.Sprintf(`{"command":%q}`, "echo start\n"+
			strings.Repeat("echo "+strings.Repeat("x", 100)+"\necho short\n", n/2)+"echo end"),
	}}
}

func TestApprovalModal_GeometryAtEveryOffset(t *testing.T) {
	for _, width := range []int{24, 40, 80, 120} {
		m := newTestModel(t)
		m, _ = applyMsg(m, tea.WindowSizeMsg{Width: width, Height: 24})
		m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{
			ToolName: "run_bash", ArgsJSON: fmt.Sprintf(`{"command":%q}`,
				"echo "+strings.Repeat("x", 100)+"\n"+strings.Repeat("echo short\n", 100)+"echo end"),
		}})
		box := renderApprovalModal(m)
		x, y := m.popupOrigin(box)
		w, h := ansi.StringWidth(strings.SplitN(box, "\n", 2)[0]), strings.Count(box, "\n")+1
		last := m.approvalMaxScrollOffset()
		if last < 10 {
			t.Fatalf("width %d: fixture does not scroll far enough (%d)", width, last)
		}
		for offset := 0; offset <= last; offset++ {
			box = renderApprovalModal(m)
			ox, oy := m.popupOrigin(box)
			if ox != x || oy != y || strings.Count(box, "\n")+1 != h {
				t.Fatalf("width %d, offset %d: popup moved or changed height", width, offset)
			}
			for _, row := range strings.Split(box, "\n") {
				if ansi.StringWidth(row) != w {
					t.Fatalf("width %d, offset %d: popup changed width: %q", width, offset, row)
				}
			}
			m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyDown})
		}
		if m.approvalScrollOffset != last || !strings.Contains(stripANSI(renderApprovalModal(m)), "echo end") {
			t.Fatalf("width %d: failed to reach final preview row", width)
		}
	}
}

func TestApprovalModal_CacheInvalidation(t *testing.T) {
	m := newTestModel(t)
	t.Cleanup(func() { ApplyTheme(themes.DefaultName) })
	open := longApprovalEvent(30)
	m, _ = applyMsg(m, open)
	first := m.approvalWrapped
	if first == nil || m.approvalControls == nil {
		t.Fatal("opening a prompt did not prepare its caches")
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnd})
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyRight})
	if m.approvalWrapped != first || m.approvalScrollOffset == 0 || m.approvalCursor == 0 {
		t.Fatal("scroll/selection should reuse the wrapped preview")
	}
	controls := m.approvalControls
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 80, Height: 40})
	if m.approvalWrapped != first || m.approvalControls == controls {
		t.Fatal("height-only resize should recompute controls, not rewrap body")
	}
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 40, Height: 40})
	if m.approvalWrapped == first || m.approvalWrapped == nil || len(m.approvalWrapped.lines) <= len(first.lines) {
		t.Fatal("a narrower width should rewrap into more rows")
	}
	for _, tc := range []struct {
		name   string
		change func(*Model)
	}{
		{"cwd", func(m *Model) { m.cwd = t.TempDir() }},
		{"home", func(*Model) { t.Setenv("HOME", t.TempDir()) }},
		{"theme", func(*Model) { ApplyTheme("gruvbox") }},
		{"args", func(m *Model) { m.approvalArgs = `{"command":"rm stale"}` }},
		{"tool", func(m *Model) { m.approvalTool = "custom" }},
		{"preview", func(m *Model) { m.approvalPreview = "changed preview" }},
	} {
		old := m.approvalWrapped
		tc.change(&m)
		m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyHome})
		if m.approvalWrapped == old || m.approvalWrapped == nil {
			t.Errorf("%s change reused stale preview", tc.name)
		}
	}
	if got := stripANSI(renderApprovalModal(m)); !strings.Contains(got, "changed preview") || strings.Contains(got, "rm stale") {
		t.Fatalf("render used stale content: %q", got)
	}
	m, _ = applyMsg(m, open)
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnd})
	old := m.approvalWrapped
	m, _ = applyMsg(m, open) // even an identical request resets the active approval
	if m.approvalWrapped == old || m.approvalScrollOffset != 0 || m.approvalCursor != 0 {
		t.Fatal("replacement request retained prior preview or navigation state")
	}
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 80, Height: 3})
	if m.approvalWrapped != nil || m.approvalScrollOffset != 0 {
		t.Fatal("fallback should drop wrapped rows and reset scroll")
	}
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m.clearPendingDecisionUI()
	if m.approvalWrapped != nil || m.approvalControls != nil {
		t.Fatal("clearing a decision retained cache state")
	}
}

func TestApprovalModal_WheelBurstThenDecision(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  tea.KeyPressMsg
		want agent.Decision
	}{
		{"hotkey", tea.KeyPressMsg{Text: "y"}, agent.AllowOnce},
		{"selected", tea.KeyPressMsg{Code: tea.KeyEnter}, agent.Deny},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)
			installFakeTurn(t, &m)
			m.decisions = make(chan agent.Decision, 1)
			events := make(chan agent.Event, 64)
			m.eventsCh, m.turnErrCh = events, make(chan error, 1)
			for range cap(events) {
				events <- agent.IterationStart{Number: 1}
			}
			m, cmd := applyMsg(m, longApprovalEvent(250))
			if cmd != nil {
				t.Fatal("opening approval should park the event pump")
			}
			m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyRight})
			m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyRight}) // select [N]
			box := renderApprovalModal(m)
			x, y := m.popupOrigin(box)
			wheel := tea.MouseWheelMsg{X: x, Y: y, Button: tea.MouseWheelDown}
			outside := wheel
			outside.X--
			m, _ = applyMsg(m, outside)
			if m.approvalScrollOffset != 0 {
				t.Fatal("wheel outside popup scrolled its preview")
			}
			cache := m.approvalWrapped
			for range 500 {
				m, cmd = applyMsg(m, wheel)
				if cmd != nil || m.approvalWrapped != cache || m.approvalCursor != 2 || len(m.decisions) != 0 {
					t.Fatal("wheel rebuilt preview, changed decision, or scheduled work")
				}
			}
			last := m.approvalMaxScrollOffset()
			if last == 0 || m.approvalScrollOffset != last || len(events) != cap(events) {
				t.Fatal("wheel should clamp at the end without draining or growing the bounded event queue")
			}
			wheel.Button = tea.MouseWheelUp
			m, _ = applyMsg(m, wheel)
			if m.approvalScrollOffset != last-popupMouseWheelLines {
				t.Fatal("wheel did not move back from the end")
			}

			m, cmd = applyMsg(m, tc.key)
			if m.awaitingApproval || m.approvalWrapped != nil || m.approvalControls != nil || cmd == nil {
				t.Fatal("decision did not dismiss the approval, drop caches and resume events")
			}
			select {
			case got := <-m.decisions:
				if got != tc.want {
					t.Fatalf("sent %v, want %v", got, tc.want)
				}
			default:
				t.Fatal("no decision sent")
			}
			if _, ok := cmd().(agentEventMsg); !ok || len(events) != cap(events)-1 {
				t.Fatal("decision should schedule exactly one event read")
			}
			m, _ = applyMsg(m, wheel)
			m, _ = applyMsg(m, tc.key)
			if len(m.decisions) != 0 {
				t.Fatal("wheel or repeated key emitted a second decision")
			}
		})
	}
}

func BenchmarkApprovalLongPreview(b *testing.B) {
	m := newTestModel(b)
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 100, Height: 32})
	m.decisions = make(chan agent.Decision, 1)
	m, _ = applyMsg(m, longApprovalEvent(1000))
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnd})
	box := renderApprovalModal(m)
	x, y := m.popupOrigin(box)
	wheel := tea.MouseWheelMsg{X: x + 2, Y: y + 2, Button: tea.MouseWheelUp}
	key := tea.KeyPressMsg{Code: tea.KeyPgUp}
	yes := tea.KeyPressMsg{Text: "y"}
	b.Run("wheel", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = applyMsg(m, wheel)
		}
	})
	b.Run("wheel+key+render", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			next, _ := applyMsg(m, wheel)
			next, _ = applyMsg(next, key)
			_ = renderApprovalModal(next)
		}
	})
	b.Run("decide-at-end", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = applyMsg(m, yes)
			<-m.decisions
		}
	})
}
