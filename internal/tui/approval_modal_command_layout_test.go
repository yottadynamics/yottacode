package tui

import (
	"strings"
	"testing"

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
	rows := strings.Split(plain, "\n")
	want := []string{"$ git status", "&& ls", "Rules", "[S] [A]   Bash(git *), Bash(ls *)", "[D]   Bash(git *)",
		strings.Repeat("─", m.width-4), "[Y] Run once", "[N] Reject once", "[S] Allow this session", "",
		"[A] Always allow in project", "[D] Always deny in project"}
	if len(rows) != len(want)+2 {
		t.Fatalf("unexpected modal rows:\n%s", plain)
	}
	for i, w := range want {
		if got := strings.TrimSpace(strings.Trim(rows[i+1], "│")); got != w {
			t.Errorf("body row %d = %q, want %q", i, got, w)
		}
	}
	keyColumn := strings.Index(rows[7], "[Y]")
	for i, key := range []string{"[N]", "[S]", "", "[A]", "[D]"} {
		if key != "" && strings.Index(rows[8+i], key) != keyColumn {
			t.Errorf("%s not aligned to [Y]: %q", key, rows[8+i])
		}
	}
}
