package agent

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yottadynamics/yottacode/internal/adapter"
)

// blockingMutatorTool is a ParallelSafe Mutator that signals startedCh right
// after Execute begins (i.e. after the loop's mutation lock is already
// acquired — see executeToolCallImpl) and blocks until releaseCh is closed.
// paths is what PathsToSnapshot reports, standing in for the file(s) a real
// edit tool would touch.
type blockingMutatorTool struct {
	name      string
	paths     []string
	startedCh chan struct{}
	releaseCh chan struct{}
}

func (b *blockingMutatorTool) Name() string                         { return b.name }
func (b *blockingMutatorTool) Description() string                  { return "test " + b.name }
func (b *blockingMutatorTool) Schema() map[string]any               { return map[string]any{"type": "object"} }
func (b *blockingMutatorTool) RequiresApproval(string) bool         { return false }
func (b *blockingMutatorTool) ParallelSafe(string) bool             { return true }
func (b *blockingMutatorTool) PreviewCall(string) string            { return b.name + "()" }
func (b *blockingMutatorTool) PathsToSnapshot(_, _ string) []string { return b.paths }
func (b *blockingMutatorTool) Execute(ctx context.Context, _ string) (string, error) {
	close(b.startedCh)
	select {
	case <-b.releaseCh:
		return "ok", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// TestExecuteToolCallsParallel_MutationLockRejectsSameFile pins the fix for
// the corruption scenario where two subagents (or a batch of parallel Agent
// calls from one parent message) share the parent's cwd with no worktree
// isolation and independently read-modify-write the same file: without a
// guard, both edits land and either clobber or duplicate each other with no
// error at all. With MutationLocks set, whichever call loses the race for
// the shared path must fail fast with a clear, recoverable error instead of
// running its Execute concurrently with the winner.
func TestExecuteToolCallsParallel_MutationLockRejectsSameFile(t *testing.T) {
	startedA := make(chan struct{})
	startedB := make(chan struct{})
	release := make(chan struct{})

	reg := NewRegistry()
	reg.Register(&blockingMutatorTool{name: "a", paths: []string{"/repo/shared.go"}, startedCh: startedA, releaseCh: release})
	reg.Register(&blockingMutatorTool{name: "b", paths: []string{"/repo/shared.go"}, startedCh: startedB, releaseCh: release})

	calls := []adapter.ToolCall{
		{ID: "1", Name: "a", ArgsJSON: "{}"},
		{ID: "2", Name: "b", ArgsJSON: "{}"},
	}
	cfg := LoopConfig{Registry: reg, Cwd: NewCwdRef("/repo"), MutationLocks: &MutationLockRegistry{}}
	events := make(chan Event, 64)
	decisions := make(chan Decision)

	resultsCh := make(chan []toolExecResult, 1)
	errCh := make(chan error, 1)
	go func() {
		results, err := executeToolCallsParallel(context.Background(), cfg, calls, events, decisions)
		resultsCh <- results
		errCh <- err
	}()

	// Exactly one of the two blocking tools should reach Execute (the lock
	// winner); the other must fail before ever getting there. A closed
	// channel stays permanently ready to receive, so once a winner is
	// picked here the loser's channel — not both again — is the only one
	// worth checking next.
	var loserStarted chan struct{}
	select {
	case <-startedA:
		loserStarted = startedB
	case <-startedB:
		loserStarted = startedA
	case <-time.After(2 * time.Second):
		t.Fatal("neither tool call started — the lock winner never reached Execute")
	}

	// The loser must not also start: give it a beat, then confirm it never
	// closes its started channel.
	select {
	case <-loserStarted:
		t.Fatal("both tool calls reached Execute concurrently on the same path")
	case <-time.After(150 * time.Millisecond):
		// Expected: the loser hit the lock conflict path, which returns
		// immediately without ever calling Execute.
	}

	close(release)

	var results []toolExecResult
	select {
	case results = <-resultsCh:
	case <-time.After(2 * time.Second):
		t.Fatal("executeToolCallsParallel did not return after releasing the winner")
	}
	if err := <-errCh; err != nil {
		t.Fatalf("executeToolCallsParallel returned unexpected error: %v", err)
	}

	var oks, conflicts int
	for _, r := range results {
		switch {
		case r.content == "ok":
			oks++
		case strings.Contains(r.content, "currently being edited by another tool call"):
			conflicts++
		default:
			t.Fatalf("unexpected result content: %q", r.content)
		}
	}
	if oks != 1 || conflicts != 1 {
		t.Fatalf("got oks=%d conflicts=%d, want exactly one of each", oks, conflicts)
	}
}

// TestExecuteToolCallsParallel_UnrelatedFilesRunConcurrently pins the fix
// for a regression: a shared cwd-lock sentinel path used to be appended to
// EVERY mutating call's lock-path set, which meant two edits to completely
// unrelated files (a.go, b.go) contended for the same key and one would be
// rejected as "conflicting" even though their real paths never overlapped.
// Cwd stability is now a separate RWMutex (see MutationLockRegistry), so
// unrelated mutations must both reach Execute concurrently.
func TestExecuteToolCallsParallel_UnrelatedFilesRunConcurrently(t *testing.T) {
	startedA := make(chan struct{})
	startedB := make(chan struct{})
	release := make(chan struct{})

	reg := NewRegistry()
	reg.Register(&blockingMutatorTool{name: "a", paths: []string{"/repo/a.go"}, startedCh: startedA, releaseCh: release})
	reg.Register(&blockingMutatorTool{name: "b", paths: []string{"/repo/b.go"}, startedCh: startedB, releaseCh: release})

	calls := []adapter.ToolCall{
		{ID: "1", Name: "a", ArgsJSON: "{}"},
		{ID: "2", Name: "b", ArgsJSON: "{}"},
	}
	cfg := LoopConfig{Registry: reg, Cwd: NewCwdRef("/repo"), MutationLocks: &MutationLockRegistry{}}
	events := make(chan Event, 64)
	decisions := make(chan Decision)

	done := make(chan struct{})
	go func() {
		_, _ = executeToolCallsParallel(context.Background(), cfg, calls, events, decisions)
		close(done)
	}()

	for _, ch := range []chan struct{}{startedA, startedB} {
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatal("both unrelated-file edits should reach Execute concurrently, but one never started")
		}
	}
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("executeToolCallsParallel did not return after releasing both")
	}
}

// TestExecuteToolCallsParallel_WorktreeSwapExcludesConcurrentMutation pins
// the cwd-stability half of the fix: enter_worktree/exit_worktree must
// still exclude a concurrent ordinary mutation (the hazard the old shared
// sentinel existed to prevent — a swap landing between a mutation's
// lock-path read and its own Execute's independent cwd read), even though
// unrelated mutations no longer exclude each other.
func TestExecuteToolCallsParallel_WorktreeSwapExcludesConcurrentMutation(t *testing.T) {
	startedSwap := make(chan struct{})
	startedEdit := make(chan struct{})
	release := make(chan struct{})

	reg := NewRegistry()
	reg.Register(&blockingMutatorTool{name: "enter_worktree", startedCh: startedSwap, releaseCh: release})
	reg.Register(&blockingMutatorTool{name: "edit", paths: []string{"/repo/a.go"}, startedCh: startedEdit, releaseCh: release})

	calls := []adapter.ToolCall{
		{ID: "1", Name: "enter_worktree", ArgsJSON: "{}"},
		{ID: "2", Name: "edit", ArgsJSON: "{}"},
	}
	cfg := LoopConfig{Registry: reg, Cwd: NewCwdRef("/repo"), MutationLocks: &MutationLockRegistry{}}
	events := make(chan Event, 64)
	decisions := make(chan Decision)

	done := make(chan struct{})
	go func() {
		_, _ = executeToolCallsParallel(context.Background(), cfg, calls, events, decisions)
		close(done)
	}()

	// Exactly one of the two should start; the other must wait behind the
	// exclusive/shared-vs-exclusive relationship, regardless of which wins
	// the race to go first.
	var loserStarted chan struct{}
	select {
	case <-startedSwap:
		loserStarted = startedEdit
	case <-startedEdit:
		loserStarted = startedSwap
	case <-time.After(2 * time.Second):
		t.Fatal("neither call started")
	}
	select {
	case <-loserStarted:
		t.Fatal("enter_worktree and a concurrent mutation both reached Execute at once — cwd stability not enforced")
	case <-time.After(150 * time.Millisecond):
	}

	close(release)
	select {
	case <-loserStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("second call never started after the first released")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("executeToolCallsParallel did not return")
	}
}

// countingMutator is a Mutator that touches a fixed path and counts Execute calls.
type countingMutator struct {
	name  string
	paths []string
	ran   int
}

func (c *countingMutator) Name() string                         { return c.name }
func (c *countingMutator) Description() string                  { return "test " + c.name }
func (c *countingMutator) Schema() map[string]any               { return map[string]any{"type": "object"} }
func (c *countingMutator) RequiresApproval(string) bool         { return false }
func (c *countingMutator) ParallelSafe(string) bool             { return true }
func (c *countingMutator) PreviewCall(string) string            { return c.name + "()" }
func (c *countingMutator) PathsToSnapshot(_, _ string) []string { return c.paths }
func (c *countingMutator) Execute(context.Context, string) (string, error) {
	c.ran++
	return "ok", nil
}

// TestLoop_StaleReadGuardBlocksOverwriteUntilReread drives the guard through
// the real tool-dispatch path: a subagent that read a file must be refused when
// it tries to mutate it after the parent changed it, and may proceed once it
// re-reads.
func TestLoop_StaleReadGuardBlocksOverwriteUntilReread(t *testing.T) {
	dir := t.TempDir()
	file := dir + "/shared.go"
	if err := os.WriteFile(file, []byte("package x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cwd := NewCwdRef(dir)
	locks := &MutationLockRegistry{}
	parentWrite := &countingMutator{name: "parent_write", paths: []string{file}}
	childWrite := &countingMutator{name: "child_write", paths: []string{file}}
	reg := NewRegistry()
	reg.Register(&ReadFileTool{Cwd: cwd})
	reg.Register(parentWrite)
	reg.Register(childWrite)

	child := LoopConfig{Registry: reg, Cwd: cwd, MutationLocks: locks, AccessOwner: "task-A"}
	parent := LoopConfig{Registry: reg, Cwd: cwd, MutationLocks: locks}
	run := func(cfg LoopConfig, name, args string) string {
		t.Helper()
		events := make(chan Event, 64)
		res, err := executeToolCallsParallel(context.Background(), cfg, []adapter.ToolCall{{ID: "1", Name: name, ArgsJSON: args}}, events, make(chan Decision))
		if err != nil || len(res) != 1 {
			t.Fatalf("%s: err=%v results=%d", name, err, len(res))
		}
		return res[0].content
	}

	run(child, "read_file", `{"path":"shared.go"}`)
	run(parent, "parent_write", `{}`)
	out := run(child, "child_write", `{}`)
	if !strings.Contains(out, "re-read") || childWrite.ran != 0 {
		t.Fatalf("stale child write must be refused before Execute; out=%q ran=%d", out, childWrite.ran)
	}
	run(child, "read_file", `{"path":"shared.go"}`)
	if out := run(child, "child_write", `{}`); out != "ok" || childWrite.ran != 1 {
		t.Fatalf("after re-read the write must proceed; out=%q ran=%d", out, childWrite.ran)
	}
	// The parent is never blocked by the guard, even though the child just wrote.
	if out := run(parent, "parent_write", `{}`); out != "ok" {
		t.Fatalf("parent write blocked: %q", out)
	}
}

// pausedReadFile holds a real read result behind a barrier, leaving a window
// for another loop to write before the first loop records the read.
type pausedReadFile struct {
	*ReadFileTool
	ready   chan struct{}
	release chan struct{}
}

func (p *pausedReadFile) ExecuteMultimodal(ctx context.Context, args string) (MultimodalResult, error) {
	res, err := p.ReadFileTool.ExecuteMultimodal(ctx, args)
	close(p.ready)
	select {
	case <-p.release:
		return res, err
	case <-ctx.Done():
		return MultimodalResult{}, ctx.Err()
	}
}

func runFileAccessTool(ctx context.Context, cfg LoopConfig, name, args string) (string, error) {
	out, _, _, _, err := executeToolCallImpl(ctx, cfg, adapter.ToolCall{ID: name, Name: name, ArgsJSON: args}, make(chan Event, 16), nil)
	return out, err
}

func TestLoop_StaleReadGuardWriteWhileReadInFlight(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "shared.txt", "old\n")
	cwd := NewCwdRef(dir)
	locks := &MutationLockRegistry{}
	reader := &ReadFileTool{Cwd: cwd}
	reg := NewRegistry()
	reg.Register(reader)
	reg.Register(&WriteFileTool{Cwd: cwd, WriteOpts: WritePathOptions{Cwd: cwd}})
	parent := LoopConfig{Registry: reg, Cwd: cwd, MutationLocks: locks, BypassPermissions: true}
	child := parent
	child.AccessOwner = "task-A"

	paused := &pausedReadFile{ReadFileTool: reader, ready: make(chan struct{}), release: make(chan struct{})}
	pausedCfg := child
	pausedCfg.Registry = NewRegistry()
	pausedCfg.Registry.Register(paused)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	const readArgs = `{"path":"shared.txt"}`
	run := func(cfg LoopConfig, name, args string) string {
		t.Helper()
		out, err := runFileAccessTool(ctx, cfg, name, args)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	type result struct {
		out string
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := runFileAccessTool(ctx, pausedCfg, "read_file", readArgs)
		done <- result{out, err}
	}()
	select {
	case <-paused.ready:
	case <-ctx.Done():
		t.Fatal("first read never reached the result barrier")
	}
	if out := run(parent, "write_file", `{"path":"shared.txt","content":"new\n"}`); !strings.HasPrefix(out, "wrote ") {
		t.Fatalf("concurrent writer did not run: %q", out)
	}
	// A newer read can finish first. When the old result later arrives, it
	// still must not be credited with seeing the parent's write.
	if out := run(child, "read_file", readArgs); !strings.Contains(out, "new") {
		t.Fatalf("second read did not see parent's contents: %q", out)
	}
	close(paused.release)
	select {
	case got := <-done:
		if got.err != nil || !strings.Contains(got.out, "old") {
			t.Fatalf("in-flight read did not return old contents: %#v", got)
		}
	case <-ctx.Done():
		t.Fatal("read did not finish")
	}
	const overwriteArgs = `{"path":"shared.txt","content":"child\n"}`
	if out := run(child, "write_file", overwriteArgs); !strings.Contains(out, "changed by the parent agent") || !strings.Contains(out, "re-read") {
		t.Fatalf("old read was incorrectly treated as current: %q", out)
	}
	if out := run(child, "read_file", readArgs); !strings.Contains(out, "new") {
		t.Fatalf("fresh read did not see parent's contents: %q", out)
	}
	if out := run(child, "write_file", overwriteArgs); !strings.HasPrefix(out, "wrote ") {
		t.Fatalf("fresh read failed to clear stale guard: %q", out)
	}
}

func TestLoop_StaleReadGuardBatchCreditsOnlyReturnedText(t *testing.T) {
	dir := t.TempDir()
	cwd := NewCwdRef(dir)
	reg := NewRegistry()
	reg.Register(&ReadManyFilesTool{Cwd: cwd, DenyReadPaths: []string{dir + "/secret"}})
	locks := &MutationLockRegistry{}
	cfg := LoopConfig{Registry: reg, Cwd: cwd, MutationLocks: locks, AccessOwner: "task-A"}
	writeFile(t, dir, "a.txt", "[skipped: ordinary file content]\n")
	writeFile(t, dir, "b.bin", "prefix\x00suffix")
	writeFile(t, dir, "c-empty.txt", "")
	writeFile(t, dir, "y-large.txt", strings.Repeat("x", maxReadManyTotalBytes))
	writeFile(t, dir, "z-budget.txt", "should not be returned")
	writeFile(t, dir, "secret", "denied")

	paths := []string{"a.txt", "b.bin", "c-empty.txt", "d-missing.txt", "y-large.txt", "z-budget.txt"}
	for i, path := range paths {
		paths[i] = dir + "/" + path
	}
	// Give each path an existing stale view so a bogus refresh can be detected.
	locks.NoteRead(cfg.AccessOwner, paths)
	locks.NoteWrite(mainAccessOwner, paths)
	read := func(args string) string {
		t.Helper()
		out, err := runFileAccessTool(context.Background(), cfg, "read_many_files", args)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := read(`{"paths":["a.txt","secret"]}`); !strings.HasPrefix(out, "error:") || strings.Contains(out, "ordinary file content") {
		t.Fatalf("denied batch did not fail as a whole: %q", out)
	}
	if _, _, stale := locks.CheckStale(cfg.AccessOwner, paths[:1]); !stale {
		t.Fatal("refused batch refreshed the readable path")
	}
	if out := read(`{"paths":["b.bin"]}`); !strings.Contains(out, "[skipped: not UTF-8 text") {
		t.Fatalf("binary-only batch did not preserve its inline skip: %q", out)
	}
	if out := read(`{"paths":["d-missing.txt"]}`); !strings.HasPrefix(out, "error:") || !strings.Contains(out, "d-missing.txt") {
		t.Fatalf("all-error batch did not fail: %q", out)
	}
	out := read(`{"paths":["z-budget.txt","a.txt","b.bin","c-empty.txt","d-missing.txt","y-large.txt"]}`)
	for _, marker := range []string{"[skipped: ordinary file content]", "[skipped: not UTF-8 text", "==> c-empty.txt <==", "==> d-missing.txt <==\n[error:", "…[truncated]", "1 file(s) not read: z-budget.txt"} {
		if !strings.Contains(out, marker) {
			t.Errorf("batch output missing %q", marker)
		}
	}
	for i, wantStale := range []bool{false, true, false, true, false, true} {
		if _, _, stale := locks.CheckStale(cfg.AccessOwner, paths[i:i+1]); stale != wantStale {
			t.Errorf("%s: stale = %v, want %v", paths[i], stale, wantStale)
		}
	}
}
