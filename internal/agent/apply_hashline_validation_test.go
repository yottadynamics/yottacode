package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/yottadynamics/yottacode/internal/adapter"
)

func TestApplyHashlineToolMissingPathIsRejectedBeforeApproval(t *testing.T) {
	const args = `{"hunks":[{"anchor":"1#12345678","new":"replacement\n"}]}`
	streamer := &scriptedStreamer{turns: [][]adapter.StreamEvent{
		{sseDone("", adapter.ToolCall{ID: "c1", Name: "apply_hashline", ArgsJSON: args})},
		{sseToken("recovered"), sseDone("recovered")},
	}}
	reg := NewRegistry()
	reg.Register(&ApplyHashlineTool{Cwd: NewCwdRef(t.TempDir())})
	cfg := LoopConfig{Adapter: streamer, Registry: reg, MaxIterations: 5}
	hist := []adapter.Message{{Role: adapter.RoleUser, Content: "apply the edit"}}

	events, err := runTurnSync(t, context.Background(), cfg, &hist, func(ApprovalNeeded) Decision {
		t.Fatal("invalid apply_hashline call must not request approval")
		return Deny
	})
	if err != nil {
		t.Fatalf("Turn error = %v", err)
	}
	if hasEvent[ApprovalNeeded](events) {
		t.Fatal("invalid apply_hashline call emitted ApprovalNeeded")
	}
	var result *ToolResult
	for i := range events {
		if ev, ok := events[i].(ToolResult); ok && ev.ToolName == "apply_hashline" {
			result = &ev
			break
		}
	}
	if result == nil || !result.Errored || result.Output != "error: apply_hashline: path must be a non-empty top-level field" {
		t.Fatalf("ToolResult = %+v", result)
	}
}

func TestApplyHashlineToolPrevalidateRejectsMissingTopLevelPath(t *testing.T) {
	tool := &ApplyHashlineTool{}
	tests := []struct {
		name string
		args string
	}{
		{
			name: "omitted with valid hunk",
			args: `{"hunks":[{"anchor":"1#12345678","new":"replacement\n"}]}`,
		},
		{
			name: "empty",
			args: `{"path":"","hunks":[{"anchor":"1#12345678","new":"replacement\n"}]}`,
		},
		{
			name: "whitespace",
			args: `{"path":" \t","hunks":[{"anchor":"1#12345678","new":"replacement\n"}]}`,
		},
		{
			name: "null",
			args: `{"path":null,"hunks":[{"anchor":"1#12345678","new":"replacement\n"}]}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tool.PrevalidateArgs(tt.args)
			if err == nil || err.Error() != "apply_hashline: path must be a non-empty top-level field" {
				t.Fatalf("PrevalidateArgs error = %v", err)
			}
		})
	}
}

func TestApplyHashlineToolPrevalidateRejectsMalformedArgs(t *testing.T) {
	tool := &ApplyHashlineTool{}
	err := tool.PrevalidateArgs(`{"path":`)
	if err == nil || !strings.HasPrefix(err.Error(), "apply_hashline: invalid args:") {
		t.Fatalf("PrevalidateArgs error = %v", err)
	}
}

func TestApplyHashlineToolMissingPathDoesNotReachExecution(t *testing.T) {
	tool := &ApplyHashlineTool{Cwd: NewCwdRef(t.TempDir())}
	args := `{"hunks":[{"anchor":"1#12345678","new":"replacement\n"}]}`
	_, err := tool.Execute(context.Background(), args)
	if err == nil || err.Error() != "apply_hashline: path must be a non-empty top-level field" {
		t.Fatalf("Execute error = %v", err)
	}
}

func TestApplyHashlineToolPrevalidateAcceptsTopLevelPath(t *testing.T) {
	tool := &ApplyHashlineTool{}
	args := `{"path":"a.txt","hunks":[{"anchor":"1#12345678","new":"replacement\n"}]}`
	if err := tool.PrevalidateArgs(args); err != nil {
		t.Fatalf("PrevalidateArgs error = %v", err)
	}
}
