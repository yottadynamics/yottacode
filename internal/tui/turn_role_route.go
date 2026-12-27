package tui

import (
	"sync/atomic"

	"github.com/yottadynamics/yottacode/internal/agent"
	"github.com/yottadynamics/yottacode/internal/syncutil"
)

// turnRoleRoute publishes an immutable adapter and context budget together.
// The turn pins the pair before preparing each round; a role switch never
// changes the adapter or fallback chain of a request already being prepared.
type turnRoleRoute struct {
	// requestMu covers the short request snapshot and a live mode cycle.
	// It is never held during streaming or compaction.
	requestMu syncutil.Mutex
	current   atomic.Pointer[turnRoleTarget]
}

type turnRoleTarget struct {
	adapter agent.Streamer
	window  int
}

func (r *turnRoleRoute) set(ad agent.Streamer, window int) {
	r.current.Store(&turnRoleTarget{adapter: ad, window: window})
}

// lockRequestState serializes live mode and role updates with the agent's
// request snapshot, without holding the lock across a model call.
func (r *turnRoleRoute) lockRequestState() func() {
	if r == nil {
		return func() {}
	}
	r.requestMu.Lock()
	return r.requestMu.Unlock
}
