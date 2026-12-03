package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/yottadynamics/yottacode/internal/agent"
	"github.com/yottadynamics/yottacode/internal/config"
	"github.com/yottadynamics/yottacode/internal/mcp"
)

type fakeMCPClient struct{ name string }

func (f *fakeMCPClient) Name() string                { return f.name }
func (f *fakeMCPClient) Start(context.Context) error { return nil }
func (f *fakeMCPClient) Stop(context.Context) error  { return nil }
func (f *fakeMCPClient) ListTools(context.Context) ([]mcp.ToolDescriptor, error) {
	return nil, nil
}
func (f *fakeMCPClient) RefreshTools(context.Context) ([]mcp.ToolDescriptor, error) {
	return nil, nil
}
func (f *fakeMCPClient) CallTool(context.Context, string, string) (mcp.CallResult, error) {
	return mcp.CallResult{}, nil
}

func tools(names ...string) []mcp.ToolDescriptor {
	out := make([]mcp.ToolDescriptor, len(names))
	for i, n := range names {
		out[i] = mcp.ToolDescriptor{Name: n, Description: n}
	}
	return out
}

func mcpEventModel(t *testing.T) Model {
	t.Helper()
	m := newTestModel(t)
	seedConfigTOML(t, "")
	m.cfg.Registry = agent.NewRegistry()
	return m
}

func registeredClient(t *testing.T, m Model, name string) mcp.Client {
	t.Helper()
	tool, ok := m.cfg.Registry.Get(name)
	if !ok {
		t.Fatalf("tool %s not registered", name)
	}
	return tool.(*agent.MCPTool).Client
}

func TestMCPEvent_ToolsChangedReplacesCatalog(t *testing.T) {
	m := mcpEventModel(t)
	c := &fakeMCPClient{name: "gh"}
	registerMCPTools(m.cfg.Registry, config.Config{}, "gh", c, tools("alpha", "gone"))

	m, _ = applyMsg(m, mcpEventMsg{ev: mcp.Event{Server: "gh", Kind: mcp.EventToolsChanged, Client: c, Tools: tools("alpha", "beta", "gamma")}})

	for _, want := range []string{"mcp/gh/alpha", "mcp/gh/beta", "mcp/gh/gamma"} {
		if _, ok := m.cfg.Registry.Get(want); !ok {
			t.Errorf("%s should be registered", want)
		}
	}
	if _, ok := m.cfg.Registry.Get("mcp/gh/gone"); ok {
		t.Error("a tool the server stopped advertising must be dropped")
	}
	out := m.transcript.String()
	if !strings.Contains(out, "tools updated") || !strings.Contains(out, "+2") || !strings.Contains(out, "−1") || !strings.Contains(out, "3 tools") {
		t.Errorf("notice should summarise the diff; got %q", out)
	}
}

func TestMCPEvent_ReconnectRebindsToolsToFreshClient(t *testing.T) {
	m := mcpEventModel(t)
	oldC, newC := &fakeMCPClient{name: "gh"}, &fakeMCPClient{name: "gh"}
	registerMCPTools(m.cfg.Registry, config.Config{}, "gh", oldC, tools("alpha"))

	m, _ = applyMsg(m, mcpEventMsg{ev: mcp.Event{Server: "gh", Kind: mcp.EventDisconnected, Client: oldC, Err: errors.New("connection reset")}})
	if out := m.transcript.String(); !strings.Contains(out, "disconnected") || !strings.Contains(out, "reconnecting") {
		t.Errorf("disconnect notice missing; got %q", out)
	}
	if registeredClient(t, m, "mcp/gh/alpha") != mcp.Client(oldC) {
		t.Error("tools stay registered while reconnecting")
	}

	m, _ = applyMsg(m, mcpEventMsg{ev: mcp.Event{Server: "gh", Kind: mcp.EventReconnected, Client: newC, Tools: tools("alpha")}})
	if registeredClient(t, m, "mcp/gh/alpha") != mcp.Client(newC) {
		t.Error("after a reconnect the tool must be bound to the fresh client, not the dead one")
	}
	if out := m.transcript.String(); !strings.Contains(out, "reconnected") {
		t.Errorf("reconnect notice missing; got %q", out)
	}
}

func TestMCPEvent_GaveUpDropsToolsAndHintsRestart(t *testing.T) {
	m := mcpEventModel(t)
	c := &fakeMCPClient{name: "gh"}
	registerMCPTools(m.cfg.Registry, config.Config{}, "gh", c, tools("alpha"))
	registerMCPTools(m.cfg.Registry, config.Config{}, "other", &fakeMCPClient{name: "other"}, tools("keep"))

	m, _ = applyMsg(m, mcpEventMsg{ev: mcp.Event{Server: "gh", Kind: mcp.EventReconnectGaveUp, Err: errors.New("dial refused"), Attempts: 8}})

	if _, ok := m.cfg.Registry.Get("mcp/gh/alpha"); ok {
		t.Error("tools of a server that is gone should be dropped")
	}
	if _, ok := m.cfg.Registry.Get("mcp/other/keep"); !ok {
		t.Error("other servers must be untouched")
	}
	out := m.transcript.String()
	if !strings.Contains(out, "reconnect failed") || !strings.Contains(out, "/mcp restart gh") {
		t.Errorf("expected failure plus restart hint; got %q", out)
	}
}

func TestMCPEventQueuePreservesOrder(t *testing.T) {
	q := newMCPEventQueue()
	defer q.stop()
	got := make(chan tea.Msg, 8)
	q.run(func(msg tea.Msg) { got <- msg })

	kinds := []mcp.EventKind{mcp.EventDisconnected, mcp.EventReconnected, mcp.EventToolsChanged}
	for _, k := range kinds {
		q.push(mcp.Event{Server: "s", Kind: k})
	}
	for i, k := range kinds {
		msg := (<-got).(mcpEventMsg)
		if msg.ev.Kind != k {
			t.Fatalf("event %d = kind %d, want %d (a reconnect must not overtake its disconnect)", i, msg.ev.Kind, k)
		}
	}
}

func TestMCPEventQueuePushAfterStopDoesNotBlock(t *testing.T) {
	q := newMCPEventQueue()
	q.stop()
	for i := 0; i < 1000; i++ { // more than the buffer
		q.push(mcp.Event{Server: "s", Kind: mcp.EventToolsChanged})
	}
}
