package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/yottadynamics/yottacode/internal/agent"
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

func TestApprovalModal_BorderColorFollowsRisk(t *testing.T) {
	if got := approvalBorderColor(newApprovalTestModel(t, 80, 40, "go test ./...")); got != colorBrand {
		t.Errorf("safe command border should use the theme brand colour")
	}
	if got := approvalBorderColor(newApprovalTestModel(t, 80, 40, "ls && rm -rf /var/log")); got != colorErr {
		t.Errorf("destructive command border should be red")
	}
	m := newApprovalTestModel(t, 80, 40, "x")
	m.approvalTool = "edit_file"
	if got := approvalBorderColor(m); got != colorBrand {
		t.Errorf("non-shell tools use the brand colour")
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

func TestApprovalModal_DecisionBlockRows(t *testing.T) {
	m := newApprovalTestModel(t, 100, 40, "go test ./...")
	oneTime := approvalDecisionLines(m, 96, approvalChoices(m.approvalAllowAlwaysOK, m.approvalDenyAlwaysOK))
	if len(oneTime) != 1 {
		t.Fatalf("no persistent choices should leave one decision row, got %d: %q", len(oneTime), oneTime)
	}
	m.approvalAllowAlwaysOK = true
	m.approvalDerivedRule = "Bash(go *)"
	m.approvalDenyAlwaysOK = true
	m.approvalDerivedDenyRule = "Bash(go *)"
	rows := approvalDecisionLines(m, 96, approvalChoices(m.approvalAllowAlwaysOK, m.approvalDenyAlwaysOK))
	if len(rows) != 2 {
		t.Fatalf("one-time + persistent rows expected, got %d: %q", len(rows), rows)
	}
	second := ansi.Strip(rows[1])
	for _, want := range []string{"[S] session", "[A] always", "[D] never", "allow/deny rule: Bash(go\u00a0*)"} {
		if !strings.Contains(second, want) {
			t.Errorf("persistent row missing %q: %q", want, second)
		}
	}
	if got := approvalDecisionLines(m, 96, approvalChoices(false, false)); len(got) != 1 {
		t.Errorf("one-time-only mode should drop the persistent row, got %d rows", len(got))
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

func TestApprovalModal_ShortCallHasNoBlankPadding(t *testing.T) {
	m := newApprovalTestModel(t, 100, 50, "go test ./...")
	m.approvalAllowAlwaysOK = true
	m.approvalDerivedRule = "Bash(go *)"
	lines := strings.Split(ansi.Strip(renderApprovalModal(m)), "\n")
	// top border, command, blank separator, two decision rows, bottom border.
	if len(lines) != 6 {
		t.Fatalf("short card should be 6 rows, got %d:\n%s", len(lines), strings.Join(lines, "\n"))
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
	if m.approvalCursor != 1 || !strings.Contains(stripANSI(renderApprovalModal(m)), "❯ [Y] allow once") {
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

			m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 80, Height: 5})
			if m.approvalCursor != 0 {
				t.Fatal("shrink did not clear the hidden selection")
			}
			view := m.View().Content
			assertApprovalBounds(t, m, view)
			plain := stripANSI(view)
			if !strings.Contains(plain, "[Y] allow once") || !strings.Contains(plain, "[N] reject") || strings.Contains(plain, "["+strings.ToUpper(tc.key)+"]") {
				t.Fatalf("compact card shows the wrong actions:\n%s", plain)
			}
			for _, key := range []tea.KeyPressMsg{{Code: tea.KeyEnter}, {Text: tc.key}, {Text: strings.ToUpper(tc.key)}} {
				m, _ = applyMsg(m, key)
				if len(m.decisions) != 0 || !m.awaitingApproval {
					t.Fatalf("%q activated a hidden choice", key.String())
				}
			}
			m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyLeft})
			if !strings.Contains(stripANSI(m.View().Content), "❯ [N] reject") {
				t.Fatal("compact navigation did not wrap to visible reject")
			}
			m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyRight})
			if !strings.Contains(stripANSI(m.View().Content), "❯ [Y] allow once") {
				t.Fatal("compact navigation did not wrap to visible allow once")
			}
			m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 7, Height: 5})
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
	for _, want := range []string{"allow rules: Bash(echo *), Bash(head *)", "deny rule: Bash(echo *)"} {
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
	m := newApprovalTestModel(t, 80, 5, "echo hi")
	m.approvalAllowAlwaysOK = true
	m.approvalDerivedRule = "Bash(echo *)"
	m.decisions = make(chan agent.Decision, 1)
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyUp})
	if got := stripANSI(m.View().Content); !strings.Contains(got, "❯ [N] reject") {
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
