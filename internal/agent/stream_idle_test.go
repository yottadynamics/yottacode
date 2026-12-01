package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yottadynamics/yottacode/internal/adapter"
)

// idleScriptStreamer emits steps in order, sleeping gap before each, then either
// closes the channel or (hang) blocks forever. ignoreCtx simulates an adapter
// stuck in a read that never notices cancellation.
type idleScriptStreamer struct {
	steps     []adapter.StreamEvent
	gap       time.Duration
	hang      bool
	ignoreCtx bool
}

func (s *idleScriptStreamer) ChatStream(ctx context.Context, _ []adapter.Message, _ []adapter.Tool) <-chan adapter.StreamEvent {
	out := make(chan adapter.StreamEvent)
	go func() {
		defer close(out)
		for _, ev := range s.steps {
			select {
			case <-time.After(s.gap):
			case <-ctx.Done():
				return
			}
			select {
			case out <- ev:
			case <-ctx.Done():
				return
			}
		}
		if s.hang {
			if s.ignoreCtx {
				select {} // leaks by design: models an adapter that ignores ctx
			}
			<-ctx.Done()
		}
	}()
	return out
}

func idleCfg(s Streamer, idle time.Duration) LoopConfig {
	return LoopConfig{Adapter: s, Registry: NewRegistry(), MaxIterations: 2, StreamIdleTimeout: idle}
}

func TestStreamIdle_SilentStreamIsAbortedWithStallError(t *testing.T) {
	for name, ignoreCtx := range map[string]bool{"adapter honours ctx": false, "adapter ignores ctx": true} {
		t.Run(name, func(t *testing.T) {
			s := &idleScriptStreamer{steps: []adapter.StreamEvent{sseToken("hi")}, gap: time.Millisecond, hang: true, ignoreCtx: ignoreCtx}
			hist := []adapter.Message{{Role: adapter.RoleUser, Content: "q"}}
			start := time.Now()
			events, err := runTurnSync(t, context.Background(), idleCfg(s, 80*time.Millisecond), &hist, nil)
			var stall *StreamStalledError
			if !errors.As(err, &stall) {
				t.Fatalf("want *StreamStalledError, got %v", err)
			}
			if isCancelErr(err) {
				t.Errorf("a stall must not be classified as a user cancel")
			}
			if time.Since(start) > 5*time.Second {
				t.Errorf("took %s; watchdog did not fire promptly", time.Since(start))
			}
			var sawErr bool
			for _, ev := range events {
				if _, ok := ev.(ErrorEvent); ok {
					sawErr = true
				}
				if _, ok := ev.(TurnInterrupted); ok {
					t.Errorf("stall must surface as ErrorEvent, not TurnInterrupted")
				}
			}
			if !sawErr {
				t.Errorf("no ErrorEvent emitted for the stall")
			}
		})
	}
}

// Each event re-arms the timer: a slow-but-alive stream whose total duration
// exceeds the idle timeout must not be aborted.
func TestStreamIdle_ActiveStreamIsNotAborted(t *testing.T) {
	steps := []adapter.StreamEvent{sseToken("a"), sseToken("b"), sseToken("c"), sseToken("d"), sseToken("e"), sseDone("abcde")}
	s := &idleScriptStreamer{steps: steps, gap: 40 * time.Millisecond} // ~240ms total vs 120ms idle
	hist := []adapter.Message{{Role: adapter.RoleUser, Content: "q"}}
	if _, err := runTurnSync(t, context.Background(), idleCfg(s, 120*time.Millisecond), &hist, nil); err != nil {
		t.Fatalf("healthy stream aborted: %v", err)
	}
}

func TestStreamIdle_UserCancelStaysACancel(t *testing.T) {
	s := &idleScriptStreamer{steps: []adapter.StreamEvent{sseToken("hi")}, gap: time.Millisecond, hang: true}
	hist := []adapter.Message{{Role: adapter.RoleUser, Content: "q"}}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	_, err := runTurnSync(t, ctx, idleCfg(s, time.Minute), &hist, nil)
	if !isCancelErr(err) {
		t.Fatalf("want a cancel error, got %v", err)
	}
	var stall *StreamStalledError
	if errors.As(err, &stall) {
		t.Errorf("user cancel misreported as stall")
	}
}

func TestResolveStreamIdleTimeout(t *testing.T) {
	cases := []struct {
		name string
		cfg  time.Duration
		env  string
		want time.Duration
	}{
		{"default", 0, "", DefaultStreamIdleTimeout},
		{"explicit wins over env", 5 * time.Second, "1m", 5 * time.Second},
		{"negative disables", -1, "1m", 0},
		{"env duration", 0, "90s", 90 * time.Second},
		{"env off", 0, "off", 0},
		{"env zero", 0, "0", 0},
		{"malformed env keeps the safety net", 0, "banana", DefaultStreamIdleTimeout},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(StreamIdleTimeoutEnv, tc.env)
			if got := resolveStreamIdleTimeout(tc.cfg); got != tc.want {
				t.Errorf("got %s want %s", got, tc.want)
			}
		})
	}
}
