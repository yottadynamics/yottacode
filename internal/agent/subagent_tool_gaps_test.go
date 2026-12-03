package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yottadynamics/yottacode/internal/adapter"
	"github.com/yottadynamics/yottacode/internal/subagents"
	"github.com/yottadynamics/yottacode/internal/syncutil"
)

// recordingStreamer replies with a fixed final message per call and records
// the message list it was sent each time.
type recordingStreamer struct {
	mu      syncutil.Mutex
	replies []string
	calls   [][]adapter.Message
}

func (s *recordingStreamer) ChatStream(_ context.Context, msgs []adapter.Message, _ []adapter.Tool) <-chan adapter.StreamEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, append([]adapter.Message(nil), msgs...))
	reply := "done"
	if n := len(s.calls) - 1; n < len(s.replies) {
		reply = s.replies[n]
	}
	out := make(chan adapter.StreamEvent, 2)
	out <- sseDone(reply)
	close(out)
	return out
}

func agentArgsJSON(t *testing.T, m map[string]any) string {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// An explicit allowlist that omits consult_advisor must not get it; an
// inherit-all agent still does.
func TestAgentTool_ChildRegistryAdvisorRespectsAllowlist(t *testing.T) {
	restricted := subagents.AgentConfig{Name: "restricted", Tools: []string{"read_file"}, Prompt: "x"}
	open := subagents.AgentConfig{Name: "open", Prompt: "x"}
	tool, _ := newTestAgentTool(t, []subagents.AgentConfig{restricted, open}, nil, false)
	tool.AdvisorAdapter = &scriptedStreamer{}
	tool.AdvisorModel = "advisor-1"

	if _, ok := tool.buildChildRegistry(&restricted).Get(ConsultAdvisorToolName); ok {
		t.Fatal("agent whose allowlist omits consult_advisor must not receive it")
	}
	if _, ok := tool.buildChildRegistry(&open).Get(ConsultAdvisorToolName); !ok {
		t.Fatal("inherit-all agent should still receive consult_advisor")
	}
}

// Dispatch workers must expose the session-scoped tools builtin allowlists
// name (fetch_url, consult_advisor), a PRIVATE todo_write (never the parent's
// plan store), and nothing network/advisor for unattended workers.
func TestBuildWorktreeChildRegistry_SessionExtras(t *testing.T) {
	parent := NewRegistry()
	parent.Register(&mockTool{name: "fetch_url", output: "page"})
	parent.Register(&mockTool{name: "web_search", output: "hits"})
	parent.Register(&mockTool{name: "todo_write", output: "ok"})
	at := &AgentTool{ParentRegistry: parent, AdvisorAdapter: &scriptedStreamer{}, AdvisorModel: "adv"}
	d := &DispatchTool{Agent: at}
	cwd := NewCwdRef(t.TempDir())
	cfg := &subagents.AgentConfig{Name: "w", Tools: []string{"read_file", "fetch_url", "web_search", "todo_write", ConsultAdvisorToolName}}

	fg := d.buildWorktreeChildRegistry(cfg, cwd, cwd.Get(), nil, false, nil)
	for _, name := range []string{"fetch_url", "web_search", ConsultAdvisorToolName} {
		if _, ok := fg.Get(name); !ok {
			t.Errorf("foreground dispatch worker missing %s", name)
		}
	}
	got, ok := fg.Get("todo_write")
	if !ok {
		t.Fatal("dispatch worker should get its own todo_write")
	}
	if got == parent.mustGet(t, "todo_write") {
		t.Error("dispatch worker must not share the parent's todo_write")
	}

	bg := d.buildWorktreeChildRegistry(cfg, cwd, cwd.Get(), nil, true, nil)
	for _, name := range []string{"fetch_url", "web_search", ConsultAdvisorToolName} {
		if _, ok := bg.Get(name); ok {
			t.Errorf("unattended dispatch worker must not get %s", name)
		}
	}
}

// Builtin writer agents must be able to use the anchored-edit path the
// dispatch policy allows, and verification must be able to run tests.
func TestBuiltinAllowlists_ToolGaps(t *testing.T) {
	byName := map[string]subagents.AgentConfig{}
	for _, c := range subagents.LoadBuiltins() {
		byName[c.Name] = c
	}
	for _, n := range []string{"implement", "test", "docs"} {
		if !byName[n].ToolAllowed("edit_anchored") {
			t.Errorf("%s should allow edit_anchored", n)
		}
	}
	if !byName["verification"].ToolAllowed("run_tests") {
		t.Error("verification should allow run_tests")
	}
	for _, n := range []string{"Explore", "Plan"} {
		if !byName[n].ToolAllowed("lsp_selection_ranges") {
			t.Errorf("%s should allow lsp_selection_ranges", n)
		}
	}
	for _, n := range []string{"research-planner", "research-synthesizer"} {
		if byName[n].ToolAllowed(ConsultAdvisorToolName) {
			t.Errorf("%s is documented as tool-less and must not allow consult_advisor", n)
		}
	}
}

func TestAgentTool_ResumeContinuesPriorConversation(t *testing.T) {
	cfg := subagents.AgentConfig{Name: "Explore", Tools: []string{"read_file"}, Prompt: "be brief"}
	rec := &recordingStreamer{replies: []string{"first answer", "second answer"}}
	tool, _ := newTestAgentTool(t, []subagents.AgentConfig{cfg}, rec, false)

	out, err := tool.Execute(context.Background(), agentArgsJSON(t, map[string]any{"subagent_type": "Explore", "prompt": "question one"}))
	if err != nil || !strings.HasPrefix(out, "first answer") {
		t.Fatalf("first run = %q, %v", out, err)
	}
	var firstID string
	for _, tk := range tool.Tasks.List() {
		firstID = tk.ID
	}
	if firstID == "" {
		t.Fatal("no task recorded")
	}
	// The model must be able to learn the task id from the foreground result.
	if want := "resume_task_id:" + strconv.Quote(firstID[:8]); !strings.Contains(out, want) {
		t.Fatalf("foreground result lacks the task id footer %s: %q", want, out)
	}
	// Programmatic callers (deep_research) get the reply verbatim.
	plain, _ := tool.Execute(withPlainAgentResult(context.Background()), agentArgsJSON(t, map[string]any{"subagent_type": "Explore", "prompt": "plain"}))
	if strings.Contains(plain, "resume_task_id") {
		t.Fatalf("plain result must not carry the footer: %q", plain)
	}
	rec.calls = rec.calls[:1]
	rec.replies = []string{"first answer", "second answer"}

	out, err = tool.Execute(context.Background(), agentArgsJSON(t, map[string]any{
		"subagent_type": "Explore", "prompt": "follow up", "resume_task_id": firstID[:8],
	}))
	if err != nil || !strings.HasPrefix(out, "second answer") {
		t.Fatalf("resumed run = %q, %v", out, err)
	}
	if len(rec.calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(rec.calls))
	}
	var seen []string
	for _, m := range rec.calls[1] {
		seen = append(seen, m.Content)
	}
	joined := strings.Join(seen, "|")
	for _, want := range []string{"question one", "first answer", "follow up"} {
		if !strings.Contains(joined, want) {
			t.Errorf("resumed conversation missing %q; got %q", want, joined)
		}
	}
	if strings.Count(joined, "be brief") != 1 {
		t.Errorf("system prompt should appear once, got %q", joined)
	}
}

func TestAgentTool_ResumeRejections(t *testing.T) {
	a := subagents.AgentConfig{Name: "Explore", Tools: []string{"read_file"}, Prompt: "x"}
	b := subagents.AgentConfig{Name: "Plan", Tools: []string{"read_file"}, Prompt: "x"}
	rec := &recordingStreamer{}
	tool, _ := newTestAgentTool(t, []subagents.AgentConfig{a, b}, rec, false)
	if _, err := tool.Execute(context.Background(), agentArgsJSON(t, map[string]any{"subagent_type": "Explore", "prompt": "q"})); err != nil {
		t.Fatal(err)
	}
	var id string
	for _, tk := range tool.Tasks.List() {
		id = tk.ID
	}
	run := func(m map[string]any) string {
		out, err := tool.Execute(context.Background(), agentArgsJSON(t, m))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := len(rec.calls)
	cases := map[string]map[string]any{
		"unknown id": {"subagent_type": "Explore", "prompt": "p", "resume_task_id": "zzzzzzzz"},
		"wrong type": {"subagent_type": "Plan", "prompt": "p", "resume_task_id": id},
	}
	for name, args := range cases {
		if out := run(args); !strings.HasPrefix(out, "error:") {
			t.Errorf("%s: want recoverable error, got %q", name, out)
		}
	}
	if len(rec.calls) != before {
		t.Error("rejected resumes must not start a child run")
	}

	// A task with no saved history (e.g. rehydrated from a prior session).
	tool.Tasks.Add(&subagents.Task{ID: "deadbeef00000000", AgentType: "Explore", Status: subagents.TaskCompleted})
	if out := run(map[string]any{"subagent_type": "Explore", "prompt": "p", "resume_task_id": "deadbeef"}); !strings.Contains(out, "no resumable conversation") {
		t.Errorf("history-less task: got %q", out)
	}
}

func (r *Registry) mustGet(t *testing.T, name string) Tool {
	t.Helper()
	tool, ok := r.Get(name)
	if !ok {
		t.Fatalf("%s not registered", name)
	}
	return tool
}

func TestResumableHistory_TrimsDanglingToolTail(t *testing.T) {
	sys := adapter.Message{Role: adapter.RoleSystem, Content: "s"}
	usr := adapter.Message{Role: adapter.RoleUser, Content: "q"}
	done := adapter.Message{Role: adapter.RoleAssistant, Content: "answer"}
	call := adapter.Message{Role: adapter.RoleAssistant, ToolCalls: []adapter.ToolCall{{ID: "1", Name: "grep"}}}
	res := adapter.Message{Role: adapter.RoleTool, Content: "out", ToolCallID: "1"}

	if got := resumableHistory([]adapter.Message{sys, usr, done}); len(got) != 3 {
		t.Errorf("clean history should be kept whole, got %d", len(got))
	}
	// Iteration cap: ends mid tool loop after an earlier text reply.
	if got := resumableHistory([]adapter.Message{sys, usr, done, usr, call, res}); len(got) != 3 {
		t.Errorf("dangling tool tail should be trimmed to the last reply, got %d", len(got))
	}
	// Never produced a reply at all: nothing safe to resume.
	if got := resumableHistory([]adapter.Message{sys, usr, call, res}); got != nil {
		t.Errorf("no complete reply => nil, got %d msgs", len(got))
	}
}

func TestAgentTool_DescriptionAdvertisesResumeAndSelection(t *testing.T) {
	tool, _ := newTestAgentTool(t, []subagents.AgentConfig{{Name: "Explore", Prompt: "x"}}, nil, false)
	d := tool.Description()
	for _, want := range []string{"resume_task_id", "Explore for any lookup"} {
		if !strings.Contains(d, want) {
			t.Errorf("Agent description missing %q", want)
		}
	}
}

func TestMutationLock_StaleReadGuard(t *testing.T) {
	r := &MutationLockRegistry{}
	f := t.TempDir() + "/a.go"
	r.NoteRead("A", []string{f})
	if _, _, stale := r.CheckStale("A", []string{f}); stale {
		t.Fatal("nothing written yet: not stale")
	}
	r.NoteWrite("B", []string{f})
	p, who, stale := r.CheckStale("A", []string{f})
	if !stale || p == "" || !strings.Contains(who, "subagent") {
		t.Fatalf("A read before B wrote: want stale, got %q %q %v", p, who, stale)
	}
	if _, _, stale := r.CheckStale("C", []string{f}); stale {
		t.Fatal("an owner that never read the file is not blocked")
	}
	r.NoteRead("A", []string{f}) // re-read refreshes the view
	if _, _, stale := r.CheckStale("A", []string{f}); stale {
		t.Fatal("re-read should clear the stale state")
	}
	r.NoteWrite("A", []string{f}) // own write keeps own view current
	if _, _, stale := r.CheckStale("A", []string{f}); stale {
		t.Fatal("own write must not make own view stale")
	}
	r.NoteWrite("main", []string{f})
	if _, who, stale := r.CheckStale("A", []string{f}); !stale || who != "the parent agent" {
		t.Fatalf("parent write should be attributed to the parent, got %q %v", who, stale)
	}
}

func TestReadToolPaths(t *testing.T) {
	got := readToolPaths("read_file", `{"path":"x/y.go"}`, "/w")
	if len(got) != 1 || got[0] != "/w/x/y.go" {
		t.Errorf("read_file paths = %v", got)
	}
	got = readToolPaths("read_many_files", `{"paths":["a.go","/abs/b.go"]}`, "/w")
	if len(got) != 2 || got[0] != "/w/a.go" || got[1] != "/abs/b.go" {
		t.Errorf("read_many_files paths = %v", got)
	}
	if readToolPaths("grep", `{"pattern":"x"}`, "/w") != nil {
		t.Error("grep is not a whole-file read")
	}
}

// Prompt/allowlist regressions for the builtin agents: the docs agent must be
// able to read what changed, and the prompts must not tell a worker that shell
// and tests are unconditionally disabled (a sandboxed worker may run them) or
// leave rules fused together by a lost newline.
func TestBuiltinPrompts_Regressions(t *testing.T) {
	byName := map[string]subagents.AgentConfig{}
	for _, c := range subagents.LoadBuiltins() {
		byName[c.Name] = c
	}
	for _, tool := range []string{"git_log_file", "git_show_file_at_rev", "git_diff_stat", "list_git_changed_files"} {
		if !byName["docs"].ToolAllowed(tool) {
			t.Errorf("docs should allow %s", tool)
		}
	}
	for _, n := range []string{"implement", "test"} {
		p := byName[n].Prompt
		if strings.Contains(p, "are disabled because no human") {
			t.Errorf("%s prompt still claims shell/tests are unconditionally disabled in dispatch", n)
		}
		if !strings.Contains(p, "sandbox") {
			t.Errorf("%s prompt should mention the sandbox exception", n)
		}
	}
	if !strings.Contains(byName["implement"].Prompt, "Verify before you finish") {
		t.Error("implement prompt should require verification before finishing")
	}
	if !strings.Contains(byName["review"].Prompt, "accompanying tests") {
		t.Error("review prompt should cover missing test coverage")
	}
	for _, n := range []string{"Explore", "Plan", "review"} {
		if !strings.Contains(byName[n].Prompt, "`lsp_*` tools are unavailable") {
			t.Errorf("%s prompt should say what to do when LSP tools are unavailable", n)
		}
	}
	for name, c := range byName {
		if strings.Contains(c.Prompt, ".- If") || strings.Contains(c.Prompt, ".- **") {
			t.Errorf("%s prompt has two bullets fused together by a lost newline", name)
		}
	}
}

func TestAgentTool_PrivateTodoStore(t *testing.T) {
	cfg := subagents.AgentConfig{Name: "planner", Tools: []string{"todo_write"}}
	tool, parent := newTestAgentTool(t, []subagents.AgentConfig{cfg}, nil, false)
	parentTodo := &TodoWriteTool{Store: NewPlanStore()}
	parent.Register(parentTodo)
	parentTodo.Store.Replace([]Todo{{Content: "parent", Status: TodoPending}})

	first := tool.buildChildRegistry(&cfg).mustGet(t, "todo_write").(*TodoWriteTool)
	second := tool.buildChildRegistry(&cfg).mustGet(t, "todo_write").(*TodoWriteTool)
	if _, err := first.Execute(context.Background(), `{"todos":[{"content":"first child","status":"in_progress"}]}`); err != nil {
		t.Fatal(err)
	}
	if got := first.Store.Snapshot(); len(got) != 1 || got[0].Content != "first child" {
		t.Fatalf("first child plan = %#v", got)
	}
	if got := parentTodo.Store.Snapshot(); len(got) != 1 || got[0].Content != "parent" {
		t.Fatalf("parent plan changed: %#v", got)
	}
	if got := second.Store.Snapshot(); len(got) != 0 {
		t.Fatalf("sibling plan changed: %#v", got)
	}
}

// The two resumed runs fork the same history. One refreshes its read while
// the other tries to overwrite using the old view. The refresh must not leak.
func TestAgentTool_ResumeReadVersionsAcrossBranches(t *testing.T) {
	cfg := subagents.AgentConfig{Name: "writer", Tools: []string{"read_file", "write_file"}}
	refresh := make(chan struct{})
	staleDone := make(chan struct{})
	seen := make(chan string, 2)
	stream := lifecycleStreamer(func(ctx context.Context, msgs []adapter.Message, _ []adapter.Tool) <-chan adapter.StreamEvent {
		var prompt string
		var afterUser []adapter.Message
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Role == adapter.RoleUser {
				prompt, afterUser = msgs[i].Content, msgs[i+1:]
				break
			}
		}
		last := msgs[len(msgs)-1].Content
		read := adapter.ToolCall{ID: "read-" + prompt, Name: "read_file", ArgsJSON: `{"path":"file.txt"}`}
		write := adapter.ToolCall{ID: "write-" + prompt, Name: "write_file", ArgsJSON: `{"path":"file.txt","content":"new"}`}
		switch {
		case prompt == "original" && len(afterUser) == 0:
			return lifecycleReply(sseDone("", read))
		case prompt == "original":
			return lifecycleReply(sseDone("saved the original view"))
		case prompt == "fresh" && len(afterUser) == 0:
			return lifecycleReply(sseDone("", read))
		case prompt == "fresh" && len(afterUser) == 2:
			close(refresh)
			select {
			case <-staleDone:
			case <-ctx.Done():
			}
			return lifecycleReply(sseDone("", write))
		case prompt == "stale" && len(afterUser) == 0:
			select {
			case <-refresh:
			case <-ctx.Done():
			}
			return lifecycleReply(sseDone("", write))
		default:
			seen <- prompt + ": " + last
			if prompt == "stale" {
				close(staleDone)
			}
			return lifecycleReply(sseDone("follow-up finished"))
		}
	})
	tool, parent := newTestAgentTool(t, []subagents.AgentConfig{cfg}, stream, false)
	tool.MutationLocks = &MutationLockRegistry{}
	tool.AutoMode.Active.Store(true)
	parent.Register(&ReadFileTool{Cwd: tool.Cwd})
	parent.Register(&WriteFileTool{Cwd: tool.Cwd, WriteOpts: WritePathOptions{Cwd: tool.Cwd}})
	p := filepath.Join(tool.Cwd.Get(), "file.txt")
	if err := os.WriteFile(p, []byte("original\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if out, err := tool.Execute(ctx, `{"subagent_type":"writer","prompt":"original"}`); err != nil || !strings.Contains(out, "saved the original view") {
		t.Fatalf("original = %q, %v", out, err)
	}
	id := tool.Tasks.List()[0].ID
	if err := os.WriteFile(p, []byte("parent version\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tool.MutationLocks.NoteWrite(mainAccessOwner, []string{p})
	var wg sync.WaitGroup
	for _, prompt := range []string{"fresh", "stale"} {
		args := agentArgsJSON(t, map[string]any{"subagent_type": "writer", "resume_task_id": id, "prompt": prompt})
		wg.Go(func() {
			if out, err := tool.Execute(ctx, args); err != nil || !strings.Contains(out, "follow-up finished") {
				t.Errorf("%s = %q, %v", prompt, out, err)
			}
		})
	}
	wg.Wait()
	close(seen)
	results := map[string]string{}
	for s := range seen {
		name, result, _ := strings.Cut(s, ": ")
		results[name] = result
	}
	if !strings.Contains(results["stale"], "changed by the parent agent after you last read") {
		t.Errorf("stale branch must be blocked, got %q", results["stale"])
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "new" || strings.HasPrefix(results["fresh"], "error:") {
		t.Errorf("refreshed branch should write successfully, file=%q err=%v tool=%q", b, err, results["fresh"])
	}
}

type lifecycleStreamer func(context.Context, []adapter.Message, []adapter.Tool) <-chan adapter.StreamEvent

func (s lifecycleStreamer) ChatStream(ctx context.Context, msgs []adapter.Message, tools []adapter.Tool) <-chan adapter.StreamEvent {
	return s(ctx, msgs, tools)
}

func lifecycleReply(reply adapter.StreamEvent) <-chan adapter.StreamEvent {
	ch := make(chan adapter.StreamEvent, 1)
	ch <- reply
	close(ch)
	return ch
}

func TestDispatch_WorktreeHistoryIsNotCached(t *testing.T) {
	tool, _ := newTestAgentTool(t, []subagents.AgentConfig{{Name: "writer", Tools: []string{"write_file"}}}, &recordingStreamer{}, false)
	tool.MutationLocks = &MutationLockRegistry{}
	d := &DispatchTool{Agent: tool, Enabled: true}
	tool.ParentRegistry.Register(&WriteFileTool{Cwd: tool.Cwd})
	tool.Cwd.Set(dispatchTestRepo(t))
	out, err := d.Execute(context.Background(), `{"goal":"report","tasks":[
		{"subagent_type":"writer","prompt":"first","files":["a.txt"]},
		{"subagent_type":"writer","prompt":"second","files":["b.txt"]}]}`)
	if err != nil || !strings.Contains(out, "2 completed, 0 failed") {
		t.Fatalf("dispatch = %q, %v", out, err)
	}
	tasks := tool.Tasks.List()
	if len(tasks) != 2 {
		t.Fatalf("dispatch recorded %d tasks, want 2", len(tasks))
	}
	for _, task := range tasks {
		if task.Worktree == "" || tool.Tasks.HasResume(task.ID) {
			t.Errorf("worktree worker must not occupy resume cache: %s, worktree %q", task.ID, task.Worktree)
		}
	}
}
