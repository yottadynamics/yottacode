package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

// Supervision.
//
// The Manager watches every started client for two things the SDK reports
// asynchronously:
//
//   - a changed tool catalog: the manager re-checks each running server's
//     tools/list periodically (toolPollInterval) and emits EventToolsChanged
//     when it differs, so the owner of the agent registry can swap tools.
//     Polling rather than the protocol's list_changed push, because
//     subscribing breaks connections to servers that don't support it.
//   - an unexpected end of session (subprocess death, remote server gone, a
//     remote session the server expired): the manager emits EventDisconnected
//     and reconnects with exponential backoff, emitting EventReconnected on
//     success or EventReconnectGaveUp after the attempt budget (or at once
//     when the failure is permanent — a rejected credential never heals).
//
// The Manager never touches the agent registry. Tools registered for a
// server hold the *client* they were built from, so after a reconnect the
// owner must re-register them against Event.Client; that is why events carry
// both the client and its tools.
//
// Concurrency: hooks fire on SDK goroutines; the event handler is invoked
// from supervisor goroutines and must not block for long. Every mutation is
// guarded by Manager.mu, and the per-server generation counter (see
// Manager.gen) makes supervision yield to any Restart, Enable, Disable, Add
// or Remove of the same server: a stale reconnect loop notices the bumped
// generation and exits without publishing anything.

// EventKind identifies a supervision event.
type EventKind int

const (
	// EventToolsChanged: the server's tool catalog changed; Tools is the
	// fresh (unfiltered) catalog and Client the live client.
	EventToolsChanged EventKind = iota + 1
	// EventDisconnected: a running server's session ended unexpectedly; Err
	// is the cause. A reconnect loop has started.
	EventDisconnected
	// EventReconnected: the reconnect succeeded; Client is the new client and
	// Tools its catalog.
	EventReconnected
	// EventReconnectGaveUp: reconnecting stopped (budget exhausted or a
	// permanent failure); Err is the last error, Attempts the tries made.
	EventReconnectGaveUp
)

// Event is one supervision notification. See EventKind for which fields are
// set.
type Event struct {
	Server   string
	Kind     EventKind
	Client   Client
	Tools    []ToolDescriptor
	Err      error
	Attempts int
}

type reconnectPolicy struct {
	baseDelay      time.Duration
	maxDelay       time.Duration
	maxAttempts    int
	attemptTimeout time.Duration
}

// defaultReconnectPolicy retries for roughly four minutes (1s, 2s, 4s, 8s,
// 16s, 30s, 30s, 30s between attempts) before giving up.
var defaultReconnectPolicy = reconnectPolicy{
	baseDelay:      time.Second,
	maxDelay:       30 * time.Second,
	maxAttempts:    8,
	attemptTimeout: 30 * time.Second,
}

// toolPollInterval is how often a running server's catalog is re-checked for
// changes. A variable so tests can shorten it.
var toolPollInterval = 5 * time.Minute

// SetEventHandler installs the supervision event handler, replacing any
// previous one. nil disables events (supervision still reconnects).
func (m *Manager) SetEventHandler(h func(Event)) {
	m.mu.Lock()
	m.handler = h
	m.mu.Unlock()
}

func (m *Manager) emit(ev Event) {
	m.mu.RLock()
	h := m.handler
	m.mu.RUnlock()
	if h != nil {
		h(ev)
	}
}

// hooksFor builds the session hooks for one client instance. The hook
// carries the client so a late notification from a replaced client is ignored.
func (m *Manager) hooksFor(name string, c Client) sessionHooks {
	return sessionHooks{
		disconnected: func(err error) { m.onDisconnected(name, c, err) },
	}
}

// watchTools polls one published, healthy client's catalog until the client
// is replaced or the manager stops, and reports a change as EventToolsChanged.
// Poll errors are ignored: a dead connection is the disconnect hook's job, and
// the previous catalog stays in use until a poll succeeds.
func (m *Manager) watchTools(name string, c Client) {
	interval := toolPollInterval // read here, not in the goroutine
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		initial, err := c.ListTools(ctx)
		cancel()
		if err != nil {
			return
		}
		last := toolsFingerprint(initial)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-m.stopCh:
				return
			case <-ticker.C:
			}
			m.mu.RLock()
			current := m.clients[name] == c
			m.mu.RUnlock()
			if !current {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			tools, err := c.RefreshTools(ctx)
			cancel()
			if err != nil {
				continue
			}
			if fp := toolsFingerprint(tools); fp != last {
				last = fp
				m.publishTools(name, c, tools)
			}
		}
	}()
}

// publishTools records a changed catalog and tells the event handler.
func (m *Manager) publishTools(name string, c Client, tools []ToolDescriptor) {
	m.mu.Lock()
	if m.clients[name] != c || m.closed() {
		m.mu.Unlock()
		return
	}
	if st := m.status[name]; st.Err == nil {
		st.ToolCount = len(tools)
		m.status[name] = st
	}
	m.mu.Unlock()
	m.emit(Event{Server: name, Kind: EventToolsChanged, Client: c, Tools: tools})
}

// toolsFingerprint summarises a catalog (names, descriptions, schemas,
// annotations) so a poll can tell whether anything changed.
func toolsFingerprint(tools []ToolDescriptor) string {
	b, err := json.Marshal(tools)
	if err != nil {
		return fmt.Sprintf("unhashable:%d", len(tools))
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (m *Manager) onDisconnected(name string, c Client, cause error) {
	m.mu.Lock()
	cfg, ok := m.configs[name]
	// Only a client that is still the live, healthy one is supervised: a
	// failed start, a replaced client, a disabled or removed server, or a
	// manager that is shutting down must not trigger a reconnect.
	if !ok || cfg.Disabled || m.clients[name] != c || m.status[name].Err != nil || m.closed() {
		m.mu.Unlock()
		return
	}
	m.gen[name]++
	myGen := m.gen[name]
	if cause == nil {
		cause = fmt.Errorf("connection closed")
	}
	m.status[name] = StartResult{Name: name, Err: fmt.Errorf("disconnected: %v", cause)}
	policy := m.reconnect
	m.mu.Unlock()

	m.emit(Event{Server: name, Kind: EventDisconnected, Client: c, Err: cause})
	go m.reconnectLoop(name, c, myGen, policy)
}

func (m *Manager) reconnectLoop(name string, dead Client, myGen uint64, p reconnectPolicy) {
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = dead.Stop(stopCtx) // release whatever is left of the dead connection
	stopCancel()

	delay := p.baseDelay
	var lastErr error
	for attempt := 1; attempt <= p.maxAttempts; attempt++ {
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-m.stopCh:
			timer.Stop()
			return
		}

		m.mu.RLock()
		cfg, ok := m.configs[name]
		stale := !ok || m.gen[name] != myGen
		m.mu.RUnlock()
		if stale {
			return
		}

		ctx, cancel := context.WithTimeout(context.Background(), p.attemptTimeout)
		res, _ := m.startAndPublish(ctx, name, cfg, myGen)
		cancel()

		m.mu.RLock()
		stale = m.gen[name] != myGen
		fresh := m.clients[name]
		m.mu.RUnlock()
		if stale || m.closed() {
			return
		}
		if res.Err == nil && fresh != nil {
			listCtx, listCancel := context.WithTimeout(context.Background(), 5*time.Second)
			tools, _ := fresh.ListTools(listCtx)
			listCancel()
			m.emit(Event{Server: name, Kind: EventReconnected, Client: fresh, Tools: tools})
			return
		}
		lastErr = res.Err
		if IsPermanentFailure(res.Err) {
			m.emit(Event{Server: name, Kind: EventReconnectGaveUp, Err: res.Err, Attempts: attempt})
			return
		}
		if delay *= 2; delay > p.maxDelay {
			delay = p.maxDelay
		}
	}
	m.emit(Event{Server: name, Kind: EventReconnectGaveUp, Err: lastErr, Attempts: p.maxAttempts})
}

// closed reports whether Stop has begun. Safe to call with or without mu.
func (m *Manager) closed() bool {
	select {
	case <-m.stopCh:
		return true
	default:
		return false
	}
}
