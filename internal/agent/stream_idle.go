package agent

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// DefaultStreamIdleTimeout is how long a model stream may stay completely
// silent before the loop gives up on it. It is deliberately generous: some
// reasoning models legitimately emit no events for minutes (no reasoning
// summary, no heartbeat), and a false positive aborts healthy work, which is
// worse than a slow hang. Dead peers are already caught much sooner by TCP
// keepalive; this only covers a connection that stays open but goes quiet.
const DefaultStreamIdleTimeout = 10 * time.Minute

// StreamIdleTimeoutEnv overrides the default idle timeout. It takes a Go
// duration ("90s", "20m"); "0" or "off" disables the watchdog.
const StreamIdleTimeoutEnv = "YOTTACODE_STREAM_IDLE_TIMEOUT"

// resolveStreamIdleTimeout turns LoopConfig.StreamIdleTimeout into the
// effective value: >0 as given, <0 disabled (0 returned), 0 → environment
// override or the default. A malformed environment value falls back to the
// default rather than silently disabling the safety net.
func resolveStreamIdleTimeout(configured time.Duration) time.Duration {
	switch {
	case configured > 0:
		return configured
	case configured < 0:
		return 0
	}
	if v := strings.TrimSpace(os.Getenv(StreamIdleTimeoutEnv)); v != "" {
		if strings.EqualFold(v, "off") {
			return 0
		}
		if d, err := time.ParseDuration(v); err == nil {
			if d <= 0 {
				return 0
			}
			return d
		}
	}
	return DefaultStreamIdleTimeout
}

// StreamStalledError is returned by a turn when the model stream went silent
// for longer than the idle timeout and was cancelled by the watchdog (as
// opposed to the user cancelling). It deliberately does not wrap
// context.Canceled, so the loop reports it as a real error instead of a
// user interrupt.
type StreamStalledError struct{ Idle time.Duration }

func (e *StreamStalledError) Error() string {
	return fmt.Sprintf("model stream stalled: no data received for %s; the request was cancelled. Resend to retry (set %s to adjust or \"off\" to disable)", e.Idle.Round(time.Second), StreamIdleTimeoutEnv)
}
