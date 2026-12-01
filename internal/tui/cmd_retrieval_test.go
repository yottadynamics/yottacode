package tui

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/yottadynamics/yottacode/internal/adapter"
	"github.com/yottadynamics/yottacode/internal/agent"
	"github.com/yottadynamics/yottacode/internal/config"
	"github.com/yottadynamics/yottacode/internal/recall"
	"github.com/yottadynamics/yottacode/internal/session"
	"github.com/yottadynamics/yottacode/internal/skills"
)

func writeUnderDir(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestRebuildSystemPromptForTurn_AppliesRetrieval(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("YOTTACODE_HOME", "")
	cwd := t.TempDir()
	writeUnderDir(t, filepath.Join(home, ".yottacode", "USER.md"), "be terse")
	memDir := filepath.Join(home, ".yottacode", "memory", "user")
	writeUnderDir(t, filepath.Join(memDir, "ripgrep.md"),
		"---\nname: ripgrep\ntype: reference\ndescription: prefers ripgrep\n---\nProject prefers ripgrep for code search.\n")
	writeUnderDir(t, filepath.Join(memDir, "kubernetes.md"),
		"---\nname: kubernetes\ntype: reference\ndescription: cluster region\n---\nCluster runs in europe-west1.\n")

	m := Model{
		cwd:              cwd,
		baseSystemPrompt: "BASE",
		fileCfg: config.Config{
			Retrieval: config.RetrievalConfig{Enabled: true, TopK: 1, MinScore: 0.05},
		},
		sess: &session.Session{
			Messages: []adapter.Message{
				{Role: adapter.RoleSystem, Content: "stale content"},
			},
		},
	}
	m.rebuildSystemPromptForTurn(context.Background(), "should I use ripgrep")

	got := m.sess.Messages[0].Content
	if !strings.Contains(got, "be terse") {
		t.Errorf("USER section should always be present; got %q", got)
	}
	if !strings.Contains(got, "Project prefers ripgrep") {
		t.Errorf("relevant memory body should be selected; got %q", got)
	}
	if strings.Contains(got, "europe-west1") {
		t.Errorf("irrelevant memory body should be filtered; got %q", got)
	}
	if !strings.Contains(got, "BASE") {
		t.Errorf("base prompt should remain; got %q", got)
	}
}

func TestRebuildSystemPromptForTurn_PreservesSummarySection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("YOTTACODE_HOME", "")
	cwd := t.TempDir()

	prior := "BASE\n\n## Prior session context (summarized)\nshipped feature X yesterday"
	m := Model{
		cwd:              cwd,
		baseSystemPrompt: "BASE",
		fileCfg: config.Config{
			Retrieval: config.RetrievalConfig{Enabled: true, TopK: 0},
		},
		sess: &session.Session{
			Messages: []adapter.Message{
				{Role: adapter.RoleSystem, Content: prior},
			},
		},
	}
	m.rebuildSystemPromptForTurn(context.Background(), "anything")

	got := m.sess.Messages[0].Content
	if !strings.Contains(got, "## Prior session context (summarized)") {
		t.Errorf("summary heading should survive rebuild; got %q", got)
	}
	if !strings.Contains(got, "shipped feature X yesterday") {
		t.Errorf("summary body should survive rebuild; got %q", got)
	}
}

// recallRebuildModel builds a Model wired for auto-recall with one on-topic
// prior session already indexed and embedded, plus a summary and file-refs
// block in the system prompt so their preservation can be contrasted against
// the prior-conversations block.
func recallRebuildModel(t *testing.T) Model {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("YOTTACODE_HOME", "")
	cwd := t.TempDir()

	idx := recall.MustOpenForTest(t)
	ec := fakeEmbedServer(t, false)
	seedRecall(t, idx, ec, "past-auth", cwd, "we decided to use jwt auth everywhere")

	prior := "BASE\n\n## Prior session context (summarized)\nshipped feature X"
	return Model{
		cwd:              cwd,
		projectRoots:     rootsOf(cwd),
		recall:           idx,
		embedClient:      ec,
		baseSystemPrompt: "BASE",
		fileCfg: config.Config{
			Retrieval: config.RetrievalConfig{
				Enabled: true, TopK: 0,
				SessionRecall: defaultSR(),
			},
		},
		sess: &session.Session{
			ID: "live",
			Messages: []adapter.Message{
				{Role: adapter.RoleSystem, Content: prior},
			},
		},
	}
}

// The prior-conversations block is the one auto-injected block that is
// deliberately NOT preserved across rebuilds: it is regenerated from the
// current turn's query each time. Pin both halves — it must not accumulate
// when it keeps matching, and it must disappear when the new query matches
// nothing — while the summary and file-refs blocks beside it do survive.
func TestRebuildSystemPromptForTurn_DropsPriorConversationsBlock(t *testing.T) {
	m := recallRebuildModel(t)
	heading := strings.TrimSpace(priorConvosHeading)

	for i := range 2 {
		m.rebuildSystemPromptForTurn(context.Background(), "auth jwt")
		got := m.sess.Messages[0].Content
		if n := strings.Count(got, heading); n != 1 {
			t.Fatalf("rebuild %d: prior-conversations heading appears %d times, want exactly 1", i+1, n)
		}
	}

	// An off-topic query clears nothing, so the block must vanish entirely.
	m.rebuildSystemPromptForTurn(context.Background(), "docker kubernetes")
	got := m.sess.Messages[0].Content
	if strings.Contains(got, heading) {
		t.Errorf("prior-conversations block survived a non-matching turn: %q", got)
	}
	// The contrast that makes the invariant meaningful: the other tail blocks
	// are carried across the very same rebuild.
	if !strings.Contains(got, "shipped feature X") {
		t.Errorf("summary block should still survive; got %q", got)
	}
}

// Recall churns every turn, so it must live strictly beyond the cached prompt
// head or it would bust the provider prompt cache on each request.
func TestRebuildSystemPromptForTurn_CacheHeadBytesExcludesPriorConversations(t *testing.T) {
	m := recallRebuildModel(t)

	m.rebuildSystemPromptForTurn(context.Background(), "auth jwt")
	got := m.sess.Messages[0].Content
	head := m.sess.Messages[0].CacheHeadBytes
	if !strings.Contains(got, strings.TrimSpace(priorConvosHeading)) {
		t.Fatalf("expected recall to fire for this fixture; got %q", got)
	}
	if want := len(composeSystemPrompt(m.baseSystemPrompt, m.providerProfile)); head != want {
		t.Errorf("CacheHeadBytes = %d, want %d (the composed base head)", head, want)
	}
	if at := strings.Index(got, priorConvosHeading); at < head {
		t.Errorf("prior-conversations block starts at %d, inside the cached head (%d)", at, head)
	}

	// The cache head must not move just because recall did or didn't fire.
	m.rebuildSystemPromptForTurn(context.Background(), "docker kubernetes")
	if got := m.sess.Messages[0].CacheHeadBytes; got != head {
		t.Errorf("CacheHeadBytes moved with recall: %d then %d", head, got)
	}
}

// TestRebuildSystemPrompt_TurnGoroutineWritesUnderLock — regression for
// the retrieval move: rebuildSystemPromptForTurn now runs in the TURN
// goroutine and rewrites sess.Messages[0].Content there. Update-thread
// paths that touch the system message mid-turn (reloadMemoryNow via
// /memory and /model — PreservesTurn=false cancel-then-run, so they
// execute while the canceled turn goroutine is still unwinding) must
// serialize with it via histMu. Run with -race.
func TestRebuildSystemPrompt_TurnGoroutineWritesUnderLock(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("YOTTACODE_HOME", "")
	m := newTestModel(t)
	m.sess.Messages = append([]adapter.Message{{Role: adapter.RoleSystem, Content: "sys"}}, m.sess.Messages...)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() { // turn goroutine: locked rebuild (system Content rewrite)
		defer wg.Done()
		for range 500 {
			m.histMu.Lock()
			m.rebuildSystemPromptForTurn(context.Background(), "query")
			m.histMu.Unlock()
		}
	}()
	wg.Add(1)
	go func() { // Update goroutine: locked memory reload (same Content)
		defer wg.Done()
		for range 500 {
			_, _ = reloadMemoryNow(m, "")
		}
	}()
	wg.Wait()
}

func TestRebuildSystemPromptForTurn_NoSystemMessageNoOp(t *testing.T) {
	m := Model{
		cwd:              t.TempDir(),
		baseSystemPrompt: "BASE",
		fileCfg:          config.Config{Retrieval: config.RetrievalConfig{Enabled: true}},
		sess:             &session.Session{Messages: nil},
	}
	// Should not panic, should not insert a system message out of thin air.
	m.rebuildSystemPromptForTurn(context.Background(), "anything")
	if len(m.sess.Messages) != 0 {
		t.Errorf("expected no messages to be added; got %d", len(m.sess.Messages))
	}
}

func TestExtractSummarySection(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"absent", "BASE\n## User preferences\nfoo", ""},
		{
			"present at end",
			"BASE\n\n## Prior session context (summarized)\nbody text",
			"body text",
		},
	}
	for _, c := range tests {
		t.Run(c.name, func(t *testing.T) {
			if got := extractSummarySection(c.in); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestCommitSkillsPicker_PreservesActiveTurnPrompt(t *testing.T) {
	m := newTestModel(t)
	t.Setenv("YOTTACODE_HOME", "")
	m.baseSystemPrompt = "BASE"
	m.fileCfg.Retrieval = config.RetrievalConfig{Enabled: true, TopK: 1, MinScore: 0.05}
	writeUnderDir(t, filepath.Join(os.Getenv("HOME"), ".yottacode", "memory", "user", "ripgrep.md"),
		"---\nname: ripgrep\ntype: reference\ndescription: search tools\n---\nUse ripgrep for code search.\n")
	skill := skills.Skill{Name: "sample", Description: "Test metadata"}
	m.skillTool = &agent.SkillTool{All: []skills.Skill{skill}}
	m.skillTool.SetEnabled(map[string]bool{})
	m.sess.Messages = []adapter.Message{{Role: adapter.RoleSystem, Content: "BASE" + summaryHeading + "retained summary"}}
	m.rebuildSystemPromptForTurn(context.Background(), "ripgrep")
	m.sess.Messages[0].Content += priorConvosHeading + "retained recall"
	before := m.sess.Messages[0]
	if !strings.Contains(before.Content, "Use ripgrep") || len(before.SystemMemoryFiles) == 0 {
		t.Fatalf("fixture did not inject selected memory: %+v", before)
	}
	m.turnActive = true
	m, _ = commitSkillsPicker(m, &skillsPickerState{rows: []skills.Skill{skill}, enabled: map[string]bool{skill.Name: true}})
	if got := m.sess.Messages[0]; !reflect.DeepEqual(got, before) {
		t.Fatalf("committing /skills rewrote the active prompt:\nbefore: %+v\nafter: %+v", before, got)
	}
	if len(m.skillTool.Active()) != 1 {
		t.Fatal("new enablement did not reach the Skill tool")
	}
	m.turnActive = false
	m.rebuildSystemPromptForTurn(context.Background(), "ripgrep")
	next := m.sess.Messages[0]
	if head := next.Content[:next.CacheHeadBytes]; !strings.Contains(head, "# Available skills") || strings.Contains(head, "Use ripgrep") {
		t.Errorf("incorrect next-turn cache head: %q", head)
	}
	if !strings.Contains(next.Content, "retained summary") || !strings.Contains(next.Content, "Use ripgrep") {
		t.Fatal("next turn lost summary or selected memory")
	}
	m, _ = commitSkillsPicker(m, &skillsPickerState{rows: []skills.Skill{skill}})
	idle := m.sess.Messages[0]
	if strings.Contains(idle.Content, "# Available skills") || idle.Content[idle.CacheHeadBytes:] != next.Content[next.CacheHeadBytes:] {
		t.Fatal("idle skill toggle should change only the head")
	}
	for i, f := range idle.SystemMemoryFiles {
		old := next.SystemMemoryFiles[i]
		if idle.Content[f.Start:f.End] != next.Content[old.Start:old.End] {
			t.Errorf("idle toggle changed file attribution for %s", f.Path)
		}
	}
}
