package mcp

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yottadynamics/yottacode/internal/config"
)

// supervisedServer is a real in-process MCP server on a fixed loopback
// address, so a test can take it down and bring a new one up at the same URL.
type supervisedServer struct {
	t         *testing.T
	addr      string
	srv       *sdk.Server
	ts        *httptest.Server
	rejecting atomic.Bool // when set, every request gets 401
	// sawListen records any subscriptions/listen request; failListen makes
	// the server reject it the way hosted servers that lack support do.
	sawListen  atomic.Bool
	failListen atomic.Bool
}

func addTestTool(srv *sdk.Server, name string) {
	sdk.AddTool(srv, &sdk.Tool{Name: name, Description: name},
		func(_ context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, any, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: name}}}, nil, nil
		})
}

func newSupervisedServer(t *testing.T, addr string) *supervisedServer {
	t.Helper()
	s := &supervisedServer{t: t}
	s.start(addr)
	return s
}

func (s *supervisedServer) start(addr string) {
	s.t.Helper()
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	var ln net.Listener
	var err error
	for i := 0; i < 50; i++ { // the port may linger briefly after a close
		if ln, err = net.Listen("tcp", addr); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		s.t.Fatalf("listen %s: %v", addr, err)
	}
	s.addr = ln.Addr().String()
	s.srv = sdk.NewServer(&sdk.Implementation{Name: "supervised", Version: "test"}, nil)
	addTestTool(s.srv, "alpha")
	inner := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return s.srv }, nil)
	s.ts = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.rejecting.Load() {
			http.Error(w, "revoked", http.StatusUnauthorized)
			return
		}
		if r.Body != nil {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			if bytes.Contains(body, []byte("subscriptions/listen")) {
				s.sawListen.Store(true)
				if s.failListen.Load() {
					// What GitHub's hosted server does.
					http.Error(w, "session not found", http.StatusNotFound)
					return
				}
			}
		}
		inner.ServeHTTP(w, r)
	}))
	s.ts.Listener = ln
	s.ts.Start()
}

// kill drops the server and every open connection, like a crash.
func (s *supervisedServer) kill() {
	s.ts.CloseClientConnections()
	s.ts.Close()
}

func (s *supervisedServer) url() string { return "http://" + s.addr + "/" }

// fastSupervision shortens keepalive and backoff for the test's lifetime.
func fastSupervision(t *testing.T) {
	t.Helper()
	oldKA, oldFail, oldPoll := remoteKeepAlive, remoteKeepAliveFailures, toolPollInterval
	remoteKeepAlive, remoteKeepAliveFailures, toolPollInterval = 100*time.Millisecond, 1, 50*time.Millisecond
	t.Cleanup(func() { remoteKeepAlive, remoteKeepAliveFailures, toolPollInterval = oldKA, oldFail, oldPoll })
}

func newSupervisedManager(t *testing.T, url string, attempts int) (*Manager, chan Event) {
	t.Helper()
	mgr := NewManager([]config.MCPServer{{Name: "r", Transport: "http", URL: url}}, 0, Policy{})
	mgr.reconnect = reconnectPolicy{baseDelay: 30 * time.Millisecond, maxDelay: 120 * time.Millisecond, maxAttempts: attempts, attemptTimeout: 2 * time.Second}
	events := make(chan Event, 32)
	mgr.SetEventHandler(func(ev Event) {
		select {
		case events <- ev:
		default:
		}
	})
	t.Cleanup(func() { mgr.Stop(context.Background()) })
	if res := mgr.Start(context.Background()); len(res) != 1 || res[0].Err != nil {
		t.Fatalf("Start: %+v", res)
	}
	return mgr, events
}

func waitEvent(t *testing.T, events <-chan Event, kind EventKind, within time.Duration) Event {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case ev := <-events:
			if ev.Kind == kind {
				return ev
			}
		case <-deadline:
			t.Fatalf("no event of kind %d within %s", kind, within)
		}
	}
}

// Regression: installing the SDK's tool-list-changed handler made it open a
// subscriptions/listen stream while connecting, and servers that reject that
// (GitHub's hosted MCP server: "session not found") failed to connect at all.
// A managed client must connect without ever subscribing.
func TestSupervisor_ConnectsToServerThatRejectsSubscriptions(t *testing.T) {
	fastSupervision(t)
	s := newSupervisedServer(t, "")
	t.Cleanup(s.kill)
	s.failListen.Store(true)

	mgr, _ := newSupervisedManager(t, s.url(), 3) // fails the test if Start errors
	if st := mgr.Status("r"); st.Err != nil || st.ToolCount != 1 {
		t.Fatalf("status = %+v, want healthy with 1 tool", st)
	}
	time.Sleep(300 * time.Millisecond) // let any late subscription attempt show up
	if s.sawListen.Load() {
		t.Error("the client must never send subscriptions/listen")
	}
}

func TestClientOptionsNeverInstallListChangedHandlers(t *testing.T) {
	ops := &sessionOps{hooks: sessionHooks{disconnected: func(error) {}}}
	opts := ops.clientOptions(time.Second)
	if opts.ToolListChangedHandler != nil || opts.PromptListChangedHandler != nil || opts.ResourceListChangedHandler != nil {
		t.Error("list-changed handlers trigger SDK subscriptions that some servers reject")
	}
}

func TestSupervisor_PollingPicksUpCatalogChange(t *testing.T) {
	fastSupervision(t)
	s := newSupervisedServer(t, "")
	t.Cleanup(s.kill)
	mgr, events := newSupervisedManager(t, s.url(), 3)

	addTestTool(s.srv, "beta")

	ev := waitEvent(t, events, EventToolsChanged, 5*time.Second)
	if len(ev.Tools) != 2 {
		t.Fatalf("event tools = %d, want 2 (alpha, beta)", len(ev.Tools))
	}
	if ev.Client != mgr.Client("r") {
		t.Error("event must carry the live client")
	}
	if got := mgr.Status("r").ToolCount; got != 2 {
		t.Errorf("status ToolCount = %d, want 2", got)
	}
}

func TestSupervisor_ReconnectsAfterServerRestart(t *testing.T) {
	fastSupervision(t)
	s := newSupervisedServer(t, "")
	mgr, events := newSupervisedManager(t, s.url(), 60)
	old := mgr.Client("r")
	addr := s.addr

	s.kill()
	dis := waitEvent(t, events, EventDisconnected, 5*time.Second)
	if dis.Err == nil {
		t.Error("disconnect event should carry the cause")
	}
	if st := mgr.Status("r"); st.Err == nil {
		t.Error("status should show the server as down while reconnecting")
	}

	s2 := newSupervisedServer(t, addr)
	t.Cleanup(s2.kill)
	rec := waitEvent(t, events, EventReconnected, 10*time.Second)
	if rec.Client == old || rec.Client != mgr.Client("r") {
		t.Error("reconnect must publish a fresh client")
	}
	if len(rec.Tools) != 1 || rec.Tools[0].Name != "alpha" {
		t.Errorf("reconnect tools = %+v", rec.Tools)
	}
	if st := mgr.Status("r"); st.Err != nil || st.ToolCount != 1 {
		t.Errorf("status after reconnect = %+v", st)
	}
	res, err := mgr.Client("r").CallTool(context.Background(), "alpha", "{}")
	if err != nil || res.Text != "alpha" {
		t.Fatalf("call after reconnect: %+v %v", res, err)
	}
}

func TestSupervisor_GivesUpAfterAttemptBudget(t *testing.T) {
	fastSupervision(t)
	s := newSupervisedServer(t, "")
	mgr, events := newSupervisedManager(t, s.url(), 2)

	s.kill()
	waitEvent(t, events, EventDisconnected, 5*time.Second)
	gu := waitEvent(t, events, EventReconnectGaveUp, 10*time.Second)
	if gu.Attempts != 2 || gu.Err == nil {
		t.Errorf("gave-up event = %+v, want 2 attempts and an error", gu)
	}
	if mgr.Status("r").Err == nil {
		t.Error("status should stay failed after giving up")
	}
}

func TestSupervisor_PermanentCredentialFailureIsNotRetried(t *testing.T) {
	fastSupervision(t)
	s := newSupervisedServer(t, "")
	t.Cleanup(s.kill)
	_, events := newSupervisedManager(t, s.url(), 20)

	s.rejecting.Store(true) // the token was revoked while connected
	waitEvent(t, events, EventDisconnected, 5*time.Second)
	gu := waitEvent(t, events, EventReconnectGaveUp, 10*time.Second)
	if gu.Attempts != 1 || !IsPermanentFailure(gu.Err) {
		t.Errorf("gave-up event = %+v, want 1 attempt and a permanent credential failure", gu)
	}
}

func TestSupervisor_DeliberateRestartAndDisableAreNotDisconnects(t *testing.T) {
	fastSupervision(t)
	s := newSupervisedServer(t, "")
	t.Cleanup(s.kill)
	mgr, events := newSupervisedManager(t, s.url(), 5)

	if res, err := mgr.Restart(context.Background(), "r"); err != nil || res.Err != nil {
		t.Fatalf("Restart: %+v %v", res, err)
	}
	if err := mgr.Disable(context.Background(), "r"); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	select {
	case ev := <-events:
		t.Fatalf("deliberate restart/disable must not emit events; got %+v", ev)
	case <-time.After(700 * time.Millisecond):
	}
}

func TestSupervisor_StopEndsReconnectLoop(t *testing.T) {
	fastSupervision(t)
	s := newSupervisedServer(t, "")
	mgr, events := newSupervisedManager(t, s.url(), 1000)

	s.kill()
	waitEvent(t, events, EventDisconnected, 5*time.Second)
	mgr.Stop(context.Background())
	select {
	case ev := <-events:
		if ev.Kind == EventReconnected || ev.Kind == EventReconnectGaveUp {
			t.Fatalf("no outcome expected after Stop; got %+v", ev)
		}
	case <-time.After(500 * time.Millisecond):
	}
}
