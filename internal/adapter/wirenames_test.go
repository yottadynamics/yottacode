package adapter

import (
	"context"
	"regexp"
	"strings"
	"testing"
)

var wireNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func TestWireNameSafeNamesUnchanged(t *testing.T) {
	for _, n := range []string{"read_file", "run_bash", "web_search", "a-b_C9", strings.Repeat("x", 64)} {
		if got := wireName(n); got != n {
			t.Errorf("wireName(%q) = %q, want unchanged", n, got)
		}
	}
}

func TestWireNameMatchesProviderPattern(t *testing.T) {
	for _, n := range []string{
		"mcp/github/list_issues",
		"mcp/my server/do.thing",
		"mcp/srv/" + strings.Repeat("long", 40),
		"mcp/srv/ünïcode",
		"",
	} {
		got := wireName(n)
		if n == "" {
			continue // empty names are rejected upstream of the codec
		}
		if !wireNamePattern.MatchString(got) {
			t.Errorf("wireName(%q) = %q does not match provider pattern", n, got)
		}
		if got != wireName(n) {
			t.Errorf("wireName(%q) not deterministic", n)
		}
	}
}

func TestWireNameNoCollisionOnNaiveReplacement(t *testing.T) {
	a, b := "mcp/a_b/c", "mcp/a/b_c"
	if wireName(a) == wireName(b) {
		t.Fatalf("%q and %q collapsed to %q", a, b, wireName(a))
	}
}

func TestWireNameTruncationStaysUnique(t *testing.T) {
	long := strings.Repeat("y", 100)
	a, b := "mcp/s/"+long+"1", "mcp/s/"+long+"2"
	if wireName(a) == wireName(b) {
		t.Fatal("long names that differ only in the tail must not collide")
	}
}

// recordingClient captures what the wrapped adapter would put on the wire and
// replies with a scripted assistant message.
type recordingClient struct {
	gotTools    []Tool
	gotMessages []Message
	reply       func(tools []Tool) *Message
}

func (r *recordingClient) Profile() ProviderProfile { return ProviderProfile{} }
func (r *recordingClient) ChatStream(_ context.Context, msgs []Message, tools []Tool) <-chan StreamEvent {
	r.gotMessages, r.gotTools = msgs, tools
	ch := make(chan StreamEvent, 2)
	ch <- StreamEvent{Kind: EventTokenDelta, Token: "hi"}
	ch <- StreamEvent{Kind: EventDone, Final: r.reply(tools)}
	close(ch)
	return ch
}

func drain(ch <-chan StreamEvent) (final *Message, err error) {
	for ev := range ch {
		switch ev.Kind {
		case EventDone:
			final = ev.Final
		case EventErr:
			err = ev.Err
		}
	}
	return
}

func TestWireNameClientRoundTrip(t *testing.T) {
	const internal = "mcp/github/list_issues"
	rec := &recordingClient{reply: func(tools []Tool) *Message {
		// The model calls the tool by whatever name it was declared with.
		return &Message{Role: RoleAssistant, ToolCalls: []ToolCall{
			{ID: "call_2", Name: tools[1].Name, ArgsJSON: `{}`},
			{ID: "call_3", Name: "read_file", ArgsJSON: `{}`},
		}}
	}}
	tools := []Tool{
		{Name: "read_file"},
		{Name: internal},
	}
	history := []Message{
		{Role: RoleUser, Content: "go"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "call_1", Name: internal, ArgsJSON: `{}`}}},
		{Role: RoleTool, ToolCallID: "call_1", Content: "ok"},
	}

	final, err := drain(withWireNames(rec).ChatStream(context.Background(), history, tools))
	if err != nil {
		t.Fatal(err)
	}

	// Wire side: every name is provider-safe, built-ins untouched, IDs kept.
	for _, tl := range rec.gotTools {
		if !wireNamePattern.MatchString(tl.Name) {
			t.Errorf("declared tool %q is not wire-safe", tl.Name)
		}
	}
	if rec.gotTools[0].Name != "read_file" {
		t.Errorf("built-in renamed to %q", rec.gotTools[0].Name)
	}
	replayed := rec.gotMessages[1].ToolCalls[0]
	if replayed.Name != rec.gotTools[1].Name {
		t.Errorf("history alias %q != declaration alias %q", replayed.Name, rec.gotTools[1].Name)
	}
	if replayed.ID != "call_1" || rec.gotMessages[2].ToolCallID != "call_1" {
		t.Error("call IDs must be preserved on replay")
	}

	// Agent side: internal names restored.
	if final == nil || final.ToolCalls[0].Name != internal || final.ToolCalls[1].Name != "read_file" {
		t.Fatalf("final tool calls not decoded: %+v", final)
	}

	// Caller's slices are never mutated.
	if tools[1].Name != internal || history[1].ToolCalls[0].Name != internal {
		t.Error("caller's tools/history were mutated")
	}
}

func TestWireNameClientPicksCorrectToolAmongNaiveCollisions(t *testing.T) {
	a, b := "mcp/a_b/c", "mcp/a/b_c"
	rec := &recordingClient{reply: func(tools []Tool) *Message {
		return &Message{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "1", Name: tools[1].Name}}}
	}}
	final, err := drain(withWireNames(rec).ChatStream(context.Background(), nil, []Tool{{Name: a}, {Name: b}}))
	if err != nil {
		t.Fatal(err)
	}
	if got := final.ToolCalls[0].Name; got != b {
		t.Fatalf("model called the second tool, decoded to %q, want %q", got, b)
	}
}

func TestWireNameClientPassThroughWhenAllSafe(t *testing.T) {
	rec := &recordingClient{reply: func([]Tool) *Message {
		return &Message{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "1", Name: "read_file"}}}
	}}
	tools := []Tool{{Name: "read_file"}}
	final, err := drain(withWireNames(rec).ChatStream(context.Background(), nil, tools))
	if err != nil || final.ToolCalls[0].Name != "read_file" {
		t.Fatalf("final=%+v err=%v", final, err)
	}
	if &rec.gotTools[0] != &tools[0] {
		t.Error("safe-only tool list should be passed through without copying")
	}
}

func TestWireNameClientUnknownToolNamePassesThrough(t *testing.T) {
	rec := &recordingClient{reply: func([]Tool) *Message {
		return &Message{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "1", Name: "hallucinated"}}}
	}}
	final, _ := drain(withWireNames(rec).ChatStream(context.Background(), nil, []Tool{{Name: "mcp/s/t"}}))
	if final.ToolCalls[0].Name != "hallucinated" {
		t.Fatalf("got %q", final.ToolCalls[0].Name)
	}
}

func TestWireNameClientRejectsAliasCollision(t *testing.T) {
	// A built-in literally named like another tool's alias must fail loudly
	// instead of silently dispatching to the wrong tool.
	alias := wireName("mcp/s/t")
	rec := &recordingClient{reply: func([]Tool) *Message { return &Message{} }}
	_, err := drain(withWireNames(rec).ChatStream(context.Background(), nil,
		[]Tool{{Name: "mcp/s/t"}, {Name: alias}}))
	if err == nil || !strings.Contains(err.Error(), "same provider-safe name") {
		t.Fatalf("err = %v, want collision error", err)
	}
}

type modelClient struct{ recordingClient }

func (modelClient) Model() string { return "m-1" }

func TestWireNameClientForwardsModel(t *testing.T) {
	if got := withWireNames(&modelClient{}).(interface{ Model() string }).Model(); got != "m-1" {
		t.Errorf("Model() = %q, want m-1", got)
	}
	if got := withWireNames(&recordingClient{}).(interface{ Model() string }).Model(); got != "" {
		t.Errorf("Model() on adapter without one = %q, want empty", got)
	}
}

func TestNewWithConfigWrapsWireNames(t *testing.T) {
	c := NewWithConfig(Config{BaseURL: "http://127.0.0.1:1/v1", Model: "m", APIKey: "k"})
	if _, ok := c.(*wireNameClient); !ok {
		t.Fatalf("NewWithConfig returned %T, want *wireNameClient", c)
	}
}
