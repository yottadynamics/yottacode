package tui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/yottadynamics/yottacode/internal/adapter"
	"github.com/yottadynamics/yottacode/internal/agent"
	"github.com/yottadynamics/yottacode/internal/cli"
	"github.com/yottadynamics/yottacode/internal/config"
)

type roleHandoffRequest struct {
	role    string
	history []adapter.Message
	tools   []adapter.Tool
}

// roleHandoffAdapter records the actual request and optionally asks for a
// mode transition on its first reply. No credentials or network are needed.
type roleHandoffAdapter struct {
	roleSwitchAdapter
	role     string
	boundary string
	requests chan<- roleHandoffRequest
}

func (a *roleHandoffAdapter) ChatStream(_ context.Context, history []adapter.Message, tools []adapter.Tool) <-chan adapter.StreamEvent {
	a.requests <- roleHandoffRequest{role: a.role, history: slices.Clone(history), tools: tools}
	msg := adapter.Message{Role: adapter.RoleAssistant, Content: "done"}
	if a.boundary != "" {
		msg.ToolCalls = []adapter.ToolCall{{ID: "call_boundary", Name: a.boundary, ArgsJSON: `{}`}}
		a.boundary = ""
	}
	ch := make(chan adapter.StreamEvent, 1)
	ch <- adapter.StreamEvent{Kind: adapter.EventDone, Final: &msg}
	close(ch)
	return ch
}

func TestAdvisorRoleHandoffRequests(t *testing.T) {
	for _, tc := range []struct {
		name, first, next, boundary, key string
		startPlan, endPlan, endAuto      bool
	}{
		{"enter_plan", "implementer", "advisor", "enter_plan_mode", "y", false, true, false},
		{"approve_auto", "advisor", "implementer", "exit_plan_mode", "a", true, false, true},
		{"approve_manual", "advisor", "advisor", "exit_plan_mode", "m", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, plan := newPlanModeTestModel(t)
			requests := make(chan roleHandoffRequest, 4)
			wireHandoffRouter(&m, requests)
			// Both endpoints serve the same name, but the configured active
			// advisor must not lend its window to the smaller implementer.
			m.router.AdvisorModel, m.router.ImplementerModel = "shared", "shared"
			m.router.AdvisorRef, m.router.ImplementerRef = "advisor:shared", "implementer:shared"
			m.fileCfg.Active.Provider = "advisor"
			m.fileCfg.Providers = []config.Provider{
				{Name: "advisor", Models: []config.Model{{Name: "shared", ContextWindow: 128000}}},
				{Name: "implementer", Models: []config.Model{{Name: "shared", ContextWindow: 32000}}},
			}
			m.cfg.Compaction = &agent.CompactionConfig{}
			m.cfg.Registry.Register(&agent.EnterPlanModeTool{})
			var entry agent.PlanEntry
			if tc.startPlan {
				entry = savedHandoffPlan(t)
				resumePlanFile(&m, entry)
			}
			if tc.endAuto {
				// The approval request uses the final planning iteration.
				m.cfg.MaxIterations = 1
			}
			if !tc.startPlan {
				m, _ = m.switchActiveModelToRouterRole("implementer")
			}
			m.cfg.Adapter.(*roleHandoffAdapter).boundary = tc.boundary

			const prompt = "inspect the proposed change"
			m = runHandoffTurn(t, m, prompt, tc.boundary, tc.key, func() {
				if entry.Path != "" {
					// The reviewed snapshot, not a later on-disk edit, must
					// accompany the approval to the next model.
					if err := os.WriteFile(entry.Path, []byte("# Unapproved edit\n"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			})
			if plan.IsActive() != tc.endPlan || m.cfg.AutoMode.IsActive() != tc.endAuto {
				t.Fatalf("final mode: Plan=%v Auto=%v", plan.IsActive(), m.cfg.AutoMode.IsActive())
			}
			wantWindow := 128000
			if tc.next == "implementer" {
				wantWindow = 32000
			}
			if got := m.cfg.Compaction.Window; got != wantWindow {
				t.Fatalf("compaction window = %d, want %d for %s", got, wantWindow, tc.next)
			}
			if len(requests) != 2 {
				t.Fatalf("got %d model requests, want 2", len(requests))
			}
			first, next := <-requests, <-requests
			if first.role != tc.first || next.role != tc.next {
				t.Fatalf("model requests went to %s then %s, want %s then %s", first.role, next.role, tc.first, tc.next)
			}
			if !slices.ContainsFunc(next.history, func(msg adapter.Message) bool { return msg.Role == adapter.RoleUser && msg.Content == prompt }) ||
				!slices.ContainsFunc(next.history, func(msg adapter.Message) bool { return msg.Role == adapter.RoleTool }) {
				t.Fatal("follow-up request lost user prompt or tool result")
			}
			if tc.startPlan && !slices.ContainsFunc(next.history, func(msg adapter.Message) bool {
				return msg.Role == adapter.RoleTool && msg.ToolCallID == "call_boundary" &&
					strings.Contains(msg.Content, entry.Path) && strings.Contains(msg.Content, "# Saved plan") &&
					!strings.Contains(msg.Content, "# Unapproved edit")
			}) {
				t.Fatal("follow-up tool result did not carry the reviewed plan snapshot")
			}
			if slices.ContainsFunc(next.tools, func(tool adapter.Tool) bool { return tool.Name == "exit_plan_mode" }) != tc.endPlan {
				t.Fatal("follow-up request did not receive the updated Plan tool schema")
			}
		})
	}
}

func TestResumePlanRoutesNextRequestToAdvisor(t *testing.T) {
	m, plan := newPlanModeTestModel(t)
	requests := make(chan roleHandoffRequest, 2)
	wireHandoffRouter(&m, requests)
	m, _ = toggleAutoMode(m)
	entry := savedHandoffPlan(t)
	m.plansPickerOpen = true
	m.plansPicker = &plansPickerState{plans: []agent.PlanEntry{entry}}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !plan.IsActive() || plan.PlanFile != entry.Path || m.cfg.AutoMode.IsActive() {
		t.Fatalf("resume state: Plan=%v path=%q Auto=%v", plan.IsActive(), plan.PlanFile, m.cfg.AutoMode.IsActive())
	}
	runHandoffTurn(t, m, "review the saved plan", "", "", nil)
	if len(requests) != 1 {
		t.Fatalf("got %d model requests, want 1", len(requests))
	}
	request := <-requests
	if request.role != "advisor" || !slices.ContainsFunc(request.history, func(msg adapter.Message) bool {
		return msg.Role == adapter.RoleSystem && strings.Contains(msg.Content, "# Saved plan")
	}) {
		t.Fatalf("saved plan did not reach the advisor (request went to %s)", request.role)
	}
}

func wireHandoffRouter(m *Model, requests chan<- roleHandoffRequest) {
	m.routerMode = config.RouterModeAuto
	m.router = &cli.RouterAdapters{
		Advisor:          &roleHandoffAdapter{role: "advisor", requests: requests},
		AdvisorModel:     "test-advisor",
		AdvisorRef:       "advisor:test-advisor",
		Implementer:      &roleHandoffAdapter{role: "implementer", requests: requests},
		ImplementerModel: "test-implementer",
		ImplementerRef:   "implementer:test-implementer",
	}
}

func savedHandoffPlan(t *testing.T) agent.PlanEntry {
	t.Helper()
	path := filepath.Join(t.TempDir(), "saved.md")
	if err := os.WriteFile(path, []byte("# Saved plan\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return agent.PlanEntry{Path: path, Slug: "saved", Modified: time.Now()}
}

// Drive the real turn and TUI approval handling without starting the terminal
// event loop (its spinner and repaint commands are irrelevant to routing).
func runHandoffTurn(t *testing.T, m Model, prompt, boundary, key string, beforeDecision func()) Model {
	t.Helper()
	started, _ := m.startTurn(prompt)
	m = started.(Model)
	if !m.turnActive {
		t.Fatal("turn did not start")
	}
	defer m.turnCancel()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	approved := false
	for {
		select {
		case ev, ok := <-m.eventsCh:
			if !ok {
				if err := <-m.turnErrCh; err != nil {
					t.Fatalf("turn failed: %v", err)
				}
				if boundary != "" && !approved {
					t.Fatalf("turn never asked for %s", boundary)
				}
				return m
			}
			if approval, ok := ev.(agent.ApprovalNeeded); ok {
				if approved || approval.ToolName != boundary {
					t.Fatalf("unexpected approval: %s", approval.ToolName)
				}
				m, _ = m.handleAgentEventTea(approval)
				if !m.awaitingApproval {
					t.Fatal("approval card did not open")
				}
				if beforeDecision != nil {
					beforeDecision()
				}
				m, _ = applyMsg(m, tea.KeyPressMsg{Text: key})
				approved = true
			}
		case <-timer.C:
			t.Fatal("timed out waiting for the turn to finish")
		}
	}
}

// A gated summarizer lets the test cycle modes only after compaction has
// captured its inputs, but before the next provider request is assembled.
type handoffSummarizer struct {
	started chan<- struct{}
	resume  <-chan struct{}
}

func (s handoffSummarizer) ChatStream(ctx context.Context, _ []adapter.Message, _ []adapter.Tool) <-chan adapter.StreamEvent {
	out := make(chan adapter.StreamEvent, 1)
	go func() {
		defer close(out)
		select {
		case s.started <- struct{}{}:
		case <-ctx.Done():
			return
		}
		select {
		case <-s.resume:
			out <- adapter.StreamEvent{Kind: adapter.EventDone, Final: &adapter.Message{Content: "Earlier work summarized."}}
		case <-ctx.Done():
		}
	}()
	return out
}

func TestAdvisorRoleHandoffDuringCompaction(t *testing.T) {
	m, _ := newPlanModeTestModel(t)
	requests := make(chan roleHandoffRequest, 3)
	wireHandoffRouter(&m, requests)
	m.router.Advisor.(*roleHandoffAdapter).profile = adapter.ProviderProfile{
		Provider: adapter.ProviderXAI, EnabledBuiltinTools: []adapter.BuiltinToolKind{adapter.BuiltinToolXSearch},
	}
	m.cfg.Registry.Register(&agent.EnterPlanModeTool{})
	m, _ = m.switchActiveModelToRouterRole("implementer")
	m.fileCfg.Context.DefaultWindow = 32000
	started, resume := make(chan struct{}), make(chan struct{})
	m.cfg.Compaction = &agent.CompactionConfig{Summarizer: handoffSummarizer{started, resume}}
	m.sess.Messages = []adapter.Message{
		{Role: adapter.RoleSystem, Content: "system"},
		{Role: adapter.RoleUser, Content: "Original task"},
	}
	for range 6 {
		m.sess.Messages = append(m.sess.Messages,
			adapter.Message{Role: adapter.RoleAssistant, Content: strings.Repeat("historical response ", 900)},
			adapter.Message{Role: adapter.RoleUser, Content: "Next step"},
		)
	}
	// A boundary call forces another round even though the live Plan gate
	// will reject it after Shift+Tab.
	m.cfg.Adapter.(*roleHandoffAdapter).boundary = "enter_plan_mode"
	startedTurn, _ := m.startTurn("continue the task")
	m = startedTurn.(Model)
	defer m.turnCancel()
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for waiting := true; waiting; {
		select {
		case <-started:
			waiting = false
		case _, ok := <-m.eventsCh:
			if !ok {
				t.Fatal("turn ended before compaction")
			}
		case <-timeout.C:
			t.Fatal("compaction did not start")
		}
	}
	m, _ = cycleAgentMode(m)
	close(resume)
	for done := false; !done; {
		select {
		case ev, ok := <-m.eventsCh:
			if !ok {
				if err := <-m.turnErrCh; err != nil {
					t.Fatal(err)
				}
				done = true
				continue
			}
			if approval, ok := ev.(agent.ApprovalNeeded); ok {
				t.Fatalf("unexpected approval for %s after entering Plan", approval.ToolName)
			}
		case <-timeout.C:
			t.Fatal("turn did not finish")
		}
	}
	if len(requests) != 2 {
		t.Fatalf("got %d model requests, want 2", len(requests))
	}
	first, next := <-requests, <-requests
	hasExit := func(req roleHandoffRequest) bool {
		return slices.ContainsFunc(req.tools, func(tool adapter.Tool) bool { return tool.Name == "exit_plan_mode" })
	}
	hasPlan := func(req roleHandoffRequest) bool {
		return slices.ContainsFunc(req.history, func(msg adapter.Message) bool {
			return msg.Role == adapter.RoleSystem && strings.Contains(msg.Content, "no plan file resolved yet")
		})
	}
	hasAdvisorPrompt := func(req roleHandoffRequest) bool {
		return slices.ContainsFunc(req.history, func(msg adapter.Message) bool {
			return msg.Role == adapter.RoleSystem && strings.Contains(msg.Content, "use x_search, not web_search")
		})
	}
	if hasAdvisorPrompt(first) || !hasAdvisorPrompt(next) {
		t.Fatal("compaction mixed provider prompts or overwrote the newly selected prompt")
	}
	if first.role != "implementer" || hasExit(first) || hasPlan(first) {
		t.Fatalf("compacted round mixed implementer and Plan state: role=%s exit=%v addendum=%v", first.role, hasExit(first), hasPlan(first))
	}
	if next.role != "advisor" || !hasExit(next) || !hasPlan(next) {
		t.Fatalf("following round did not switch to advisor and Plan together: role=%s exit=%v addendum=%v", next.role, hasExit(next), hasPlan(next))
	}
}
