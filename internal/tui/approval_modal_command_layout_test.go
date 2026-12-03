package tui

import (
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/yottadynamics/yottacode/internal/agent"
)

// The title and tool name live in the top border, so the body is only the
// exact operation and the decision controls: no separate "Command" label.
func TestRenderApprovalModal_TitleInBorder(t *testing.T) {
	m := newTestModel(t)
	m.width = 80
	m.awaitingApproval = true
	m.approvalTool = "run_bash"
	m.approvalArgs = `{"command":"go test ./..."}`

	plain := stripANSI(renderApprovalModal(m))
	top := strings.Split(plain, "\n")[0]
	if !strings.HasPrefix(top, "┌─ Approval needed ") || !strings.Contains(top, " run_bash ─┐") {
		t.Fatalf("title and tool name should sit in the top border: %q", top)
	}
	if strings.Contains(plain, "Command") || strings.Contains(plain, "Review") {
		t.Fatalf("section label should be gone: %q", plain)
	}
	if !strings.Contains(plain, "$ go test ./...") {
		t.Fatalf("approval modal should show the exact shell command: %q", plain)
	}
}

// A tab must not expand after wrapping and push rule characters past the frame.
func TestRenderApprovalModal_TabRule(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 40, 60
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{
		ToolName: "run_bash", ArgsJSON: `{"command":"echo\tabcdefghijklmnop x"}`,
	}})
	plain := stripANSI(renderApprovalModal(m))
	_, tail, ok := strings.Cut(plain, "[S] [A]")
	if !ok || !strings.Contains(plain, "[A] Always allow in project") {
		t.Fatalf("expected persistent choice and rule:\n%s", plain)
	}
	allow, _, _ := strings.Cut(tail, "[D]")
	// Drop only layout padding and borders to reassemble the wrapped rule.
	if got := strings.Join(strings.Fields(strings.ReplaceAll(allow, "│", "")), ""); got != `Bash(echo\tabcdefghijklmnop*)` {
		t.Fatalf("wrapped rule missing or changed characters: %q\n%s", got, plain)
	}
}

func TestRenderApprovalModal_CommandRulesAndActions(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{
		ToolName: "run_bash", ArgsJSON: `{"command":"git status && ls"}`,
	}})
	plain := stripANSI(renderApprovalModal(m))
	want := []string{"", "$ git status", "&& ls", "", "Project rule", "[S] [A]   Bash(git *), Bash(ls *)", "[D]   Bash(git *)",
		strings.Repeat("─", m.width-4), "", "[Y] Run once", "[N] Reject once", "[S] Allow this session", "",
		"[A] Always allow in project", "[D] Always deny in project"}
	assertApprovalBodyRows(t, plain, want)
}

func TestRenderApprovalModal_CommitMessageAndWorktreeScope(t *testing.T) {
	m := newTestModel(t)
	m.height = 40
	m.cwd = filepath.Join(m.cwd, ".yottacode", "worktrees", "feature")
	const home = "/home/example"
	t.Setenv("HOME", home)
	tool := &agent.GitCommitApplyTool{Trailer: "Co-authored-by: Example <example@example.com>\n\n\n  Trailer: " + home}
	args := `{"message":"Keep ` + "`code`" + `, \"quotes\", and \\n"}`
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{
		ToolName: tool.Name(), Preview: tool.PreviewCall(args), ArgsJSON: args,
	}})
	want := []string{"", "$ git commit --cleanup=verbatim -F -", "", "Commit message:",
		"Keep `code`, \"quotes\", and " + `\n`, "", "Co-authored-by: Example <example@example.com>", "", "", "Trailer: " + home,
		"", "Project rule", "[S] [A]   Git(commit_apply * @worktree)", "[D]   Git(commit_apply *)",
		strings.Repeat("─", m.width-4), "", "[Y] Run once", "[N] Reject once", "[S] Allow this session", "",
		"[A] Always allow in project", "[D] Always deny in project"}
	plain := stripANSI(renderApprovalModal(m))
	assertApprovalBodyRows(t, plain, want)
	if !strings.Contains(plain, "│     Trailer: ") {
		t.Fatalf("commit message indentation was lost:\n%s", plain)
	}
}

func TestRenderApprovalModal_LongCommitScrollsOnlyPreview(t *testing.T) {
	m := newTestModel(t)
	tool := &agent.GitCommitApplyTool{Trailer: strings.Repeat("Trailer: filler\n", 20) + "Signed-off-by: Final Signer"}
	args := `{"message":"Keep the subject visible at the start"}`
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{
		ToolName: tool.Name(), Preview: tool.PreviewCall(args), ArgsJSON: args,
	}})
	start := stripANSI(renderApprovalModal(m))
	if !strings.Contains(start, "Keep the subject visible at the start") || strings.Contains(start, "Final Signer") {
		t.Fatalf("expected the start of a scrollable commit message:\n%s", start)
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnd})
	end := stripANSI(renderApprovalModal(m))
	if !strings.Contains(end, "Signed-off-by: Final Signer") || strings.Contains(end, "Keep the subject visible at the start") {
		t.Fatalf("End did not reveal the final trailer row:\n%s", end)
	}
	fixed := func(card string) string {
		_, controls, _ := strings.Cut(card, "Project rule")
		return controls[:strings.LastIndex(controls, "\n")+1] // exclude the scroll-position footer
	}
	if tail := fixed(start); tail == "" || tail != fixed(end) ||
		!strings.Contains(tail, "[D]   Git(commit_apply *)") || strings.Contains(tail, "[A]") {
		t.Fatalf("main-checkout rule and decisions should stay fixed while scrolling:\n%s\n%s", start, end)
	}
}

func TestRenderApprovalModal_ShortCardShedsSpacingBeforeChoices(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{
		ToolName: "run_bash", ArgsJSON: `{"command":"git status && ls"}`,
	}})
	// Two borders, three rule rows, five choices, and one preview row.
	m.height = 11
	plain := stripANSI(renderApprovalModal(m))
	assertApprovalBodyRows(t, plain, []string{"$ git status", "Project rule",
		"[S] [A]   Bash(git *), Bash(ls *)", "[D]   Bash(git *)", "[Y] Run once",
		"[N] Reject once", "[S] Allow this session", "[A] Always allow in project", "[D] Always deny in project"})
	assertApprovalBounds(t, m, plain)
	for _, key := range []string{"s", "a", "d"} {
		if !m.approvalDecisions().hasKey(key) {
			t.Errorf("visible key %q disabled", key)
		}
	}
	m.height--
	for _, key := range []string{"s", "a", "d"} {
		if m.approvalDecisions().hasKey(key) {
			t.Errorf("hidden key %q enabled", key)
		}
	}
}

func TestRenderApprovalModal_EditDiffRemainsInPreview(t *testing.T) {
	m := newTestModel(t)
	m, _ = applyMsg(m, agentEventMsg{ev: agent.ApprovalNeeded{
		ToolName: "edit_file", Preview: "summary only", ArgsJSON: `{"path":"notes.txt","old_string":"old text","new_string":"new text"}`,
	}})
	plain := stripANSI(renderApprovalModal(m))
	for _, want := range []string{"notes.txt", "- old text", "+ new text", "Project rule", "[Y] Run once"} {
		if !strings.Contains(plain, want) {
			t.Errorf("missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "summary only") {
		t.Fatalf("summary replaced the diff:\n%s", plain)
	}
}

func assertApprovalBodyRows(t *testing.T, plain string, want []string) {
	t.Helper()
	rows := strings.Split(plain, "\n")
	if len(rows) != len(want)+2 {
		t.Fatalf("unexpected modal rows:\n%s", plain)
	}
	keyColumn := -1
	for i, w := range want {
		row := rows[i+1]
		if got := strings.TrimSpace(strings.Trim(row, "│")); got != w {
			t.Errorf("body row %d = %q, want %q", i, got, w)
		}
		if strings.HasPrefix(w, "[Y]") {
			keyColumn = strings.Index(row, "[Y]")
		}
		if keyColumn >= 0 && strings.HasPrefix(w, "[") && strings.Index(row, w[:3]) != keyColumn {
			t.Errorf("action not aligned to [Y]: %q", row)
		}
	}
}
