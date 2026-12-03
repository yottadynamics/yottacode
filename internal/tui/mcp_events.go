package tui

import (
	"fmt"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/yottadynamics/yottacode/internal/mcp"
)

// mcpEventMsg carries a supervision event from the MCP manager (tool-list
// change, disconnect, reconnect, give-up) into the Bubble Tea loop. The
// manager reports from its own goroutines; applying the event here keeps all
// registry mutation and transcript output on the Update goroutine, in order.
type mcpEventMsg struct{ ev mcp.Event }

// forwardMCPEvents installs a manager event handler that queues events in
// order for the TUI. The returned send func must be called once the program
// exists; stop ends forwarding. Events are rare, and a lost
// disconnect/reconnect would leave tools bound to a dead client, so the queue
// blocks rather than drops.
func forwardMCPEvents(mgr *mcp.Manager) (start func(send func(tea.Msg)), stop func()) {
	q := newMCPEventQueue()
	mgr.SetEventHandler(q.push)
	return q.run, q.stop
}

// mcpEventQueue hands events to the TUI in the order they were pushed.
type mcpEventQueue struct {
	events chan mcp.Event
	done   chan struct{}
}

func newMCPEventQueue() *mcpEventQueue {
	return &mcpEventQueue{events: make(chan mcp.Event, 256), done: make(chan struct{})}
}

// push queues an event; it blocks only if 256 are already waiting, and
// returns immediately once the queue is stopped.
func (q *mcpEventQueue) push(ev mcp.Event) {
	select {
	case q.events <- ev:
	case <-q.done:
	}
}

// run delivers queued events to send, in order, until stop.
func (q *mcpEventQueue) run(send func(tea.Msg)) {
	go func() {
		for {
			select {
			case ev := <-q.events:
				send(mcpEventMsg{ev: ev})
			case <-q.done:
				return
			}
		}
	}()
}

func (q *mcpEventQueue) stop() { close(q.done) }

func handleMCPEvent(m Model, msg mcpEventMsg) (Model, tea.Cmd) {
	ev := msg.ev
	registry := m.cfg.Registry
	switch ev.Kind {
	case mcp.EventToolsChanged:
		added, removed, total := syncMCPServerTools(&m, ev)
		detail := fmt.Sprintf("%d tools", total)
		if added > 0 || removed > 0 {
			detail = fmt.Sprintf("+%d −%d, %d tools", added, removed, total)
		}
		m.appendLine(styleAuto.Render(SysMsg(SysState, "mcp", "tools updated", ev.Server, detail)))
	case mcp.EventDisconnected:
		m.appendLine(styleAuto.Render(SysMsg(SysFailure, "mcp", "disconnected", ev.Server,
			mcp.Redact(errString(ev.Err)), "reconnecting")))
	case mcp.EventReconnected:
		_, _, total := syncMCPServerTools(&m, ev)
		m.appendLine(styleAuto.Render(SysMsg(SysSuccess, "mcp", "reconnected", ev.Server, fmt.Sprintf("%d tools", total))))
	case mcp.EventReconnectGaveUp:
		// Tools bound to the dead client would only fail; drop them so the
		// model doesn't keep calling them. /mcp restart brings them back.
		if registry != nil {
			registry.DeregisterPrefix("mcp/" + ev.Server + "/")
		}
		m.appendLine(styleAuto.Render(SysMsg(SysFailure, "mcp", "reconnect failed", ev.Server,
			mcp.Redact(errString(ev.Err)))))
		if !mcp.IsPermanentFailure(ev.Err) {
			m.appendLine(styleAuto.Render(SysMsg(SysState, "mcp", "run /mcp restart "+ev.Server, "once the server is back")))
		}
	}
	return m, nil
}

func errString(err error) string {
	if err == nil {
		return "connection closed"
	}
	return err.Error()
}

// syncMCPServerTools replaces a server's whole tool generation in the agent
// registry with the event's catalog, bound to the event's client, and
// returns how many tools were added and removed (by name) and the new total.
// A tool registered against a replaced client would fail on every call, which
// is why a reconnect re-registers rather than patching.
func syncMCPServerTools(m *Model, ev mcp.Event) (added, removed, total int) {
	registry := m.cfg.Registry
	if registry == nil || ev.Client == nil {
		return 0, 0, len(ev.Tools)
	}
	prefix := "mcp/" + ev.Server + "/"
	before := map[string]bool{}
	for _, name := range registry.DeregisterPrefix(prefix) {
		before[name] = true
	}
	registerMCPTools(registry, loadConfigForCommand(*m), ev.Server, ev.Client, ev.Tools)

	var after []string
	for _, t := range registry.Tools() {
		if strings.HasPrefix(t.Name(), prefix) {
			after = append(after, t.Name())
		}
	}
	sort.Strings(after)
	for _, name := range after {
		if !before[name] {
			added++
		}
		delete(before, name)
	}
	return added, len(before), len(after)
}
