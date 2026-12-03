package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/yottadynamics/yottacode/internal/adapter"
	"github.com/yottadynamics/yottacode/internal/agent"
	"github.com/yottadynamics/yottacode/internal/config"
	"github.com/yottadynamics/yottacode/internal/contextwindow"
	"github.com/yottadynamics/yottacode/internal/filerefs"
	"github.com/yottadynamics/yottacode/internal/memory"
	"github.com/yottadynamics/yottacode/internal/skills"
)

// TestSlash_ContextRendersAllSections fires /context against a stub
// model and checks the expected section headers + the totals line are
// present in the overlay body. Asserts on stripped output so style
// codes don't break the match.
func TestSlash_ContextRendersAllSections(t *testing.T) {
	m := newTestModel(t)
	m.sess.Messages = append(m.sess.Messages,
		adapter.Message{Role: adapter.RoleSystem, Content: "you are an assistant."},
		adapter.Message{Role: adapter.RoleUser, Content: "hello"},
	)
	m, _ = typeAndEnter(t, m, "/context")

	if !m.contextReportOpen {
		t.Fatal("/context should open the inline report overlay")
	}
	got := ansi.Strip(m.contextReportBody)

	for _, want := range []string{
		"Context",
		"Diagnostics",
		"Window:",
		"Thresholds:",
		"Tool schema overhead:",
		"Largest bucket:",
		"Compaction:",
		"Last summarize:",
		"Last mid-turn compaction:",
		"Estimated usage by category",
		"Working set",
		"no referenced files this turn",
		"System prompt:",
		"System tools:",
		"MCP tools:",
		"Memory files:",
		"Messages:",
		"Free space:",
		"MCP tools",
		"/mcp",
		"Memory files",
		"/memory",
		"Skills",
		"/skills",
		"esc to close",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("/context output missing %q\n---\n%s", want, got)
		}
	}

	if !strings.Contains(got, "──") {
		t.Errorf("/context should render with submenu horizontal rules:\n%s", got)
	}

	if diag := strings.Index(got, "Diagnostics"); diag >= 0 {
		cats := strings.Index(got[diag:], "Estimated usage by category")
		section := ""
		if cats >= 0 {
			section = got[diag : diag+cats]
		}
		if !strings.Contains(section, " / ") || !strings.Contains(section, "test-model") {
			t.Errorf("/context should keep the progress summary under Diagnostics\n---\n%s", got)
		}
	} else {
		t.Errorf("/context output missing Diagnostics section\n---\n%s", got)
	}

	// The report is transient inspection — it must NOT leak into chat
	// history / the transcript (which feeds /export and resume replay).
	if tr := ansi.Strip(m.transcript.String()); strings.Contains(tr, "Estimated usage by category") {
		t.Errorf("/context output leaked into the transcript:\n%s", tr)
	}

	// Any key dismisses the overlay (mirrors the cheatsheet).
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.contextReportOpen {
		t.Error("esc should dismiss the /context overlay")
	}
	if m.contextReportBody != "" {
		t.Error("dismissing the overlay should release the cached body")
	}
}

// TestContextWorkingSet_ZeroOneMultipleAndFailed covers the attribution states
// independently of token accounting: empty, a single file, and a mixed set with
// a directory and failed reference.
func TestContextWorkingSet_ZeroOneMultipleAndFailed(t *testing.T) {
	cwd := t.TempDir()
	if got := ansi.Strip(renderContextWorkingSetSection(nil, cwd)); !strings.Contains(got, "Working set") || !strings.Contains(got, "no referenced files this turn") {
		t.Fatalf("empty working set should be concise, got:\n%s", got)
	}

	one := ansi.Strip(renderContextWorkingSetSection([]filerefs.Ref{{
		Path: "main.go", Loaded: true, Size: 1536,
	}}, cwd))
	if !strings.Contains(one, "./main.go") || !strings.Contains(one, "1.5 KB") {
		t.Fatalf("loaded file should show display path and size, got:\n%s", one)
	}

	many := ansi.Strip(renderContextWorkingSetSection([]filerefs.Ref{
		{Path: "pkg", Loaded: true, IsDir: true, Content: "(directory listing)\nf a.go\nd sub"},
		{Path: "missing.go", Error: "no such file"},
	}, cwd))
	if !strings.Contains(many, "./pkg") || !strings.Contains(many, "directory · 2 entries") {
		t.Errorf("directory should show entry count, got:\n%s", many)
	}
	failedLine := lineWith(many, "missing.go")
	if !strings.Contains(failedLine, "failed · no such file") {
		t.Errorf("failed ref should be distinct and retain its error, got %q", failedLine)
	}
}

// TestContextWorkingSet_DoesNotChangeTokenAccounting locks the attribution-only
// contract: setting active refs must not create a bucket or alter any existing
// bucket value. The injected content remains counted through System prompt.
func TestContextWorkingSet_DoesNotChangeTokenAccounting(t *testing.T) {
	m := newTestModel(t)
	m.cwd = t.TempDir()
	m.sess.Messages = []adapter.Message{
		{Role: adapter.RoleSystem, Content: "system prompt including already-injected content"},
		{Role: adapter.RoleUser, Content: "hello"},
	}
	before := ansi.Strip(renderContextReport(&m))
	m.activeFileRefs = []filerefs.Ref{{Path: "main.go", Loaded: true, Size: 4096}}
	after := ansi.Strip(renderContextReport(&m))

	for _, label := range []string{"System prompt", "System tools", "Skills", "MCP tools", "Memory files", "Messages", "Free space"} {
		if got, want := legendValue(t, after, label), legendValue(t, before, label); got != want {
			t.Errorf("%s changed from %s to %s after attribution-only refs", label, want, got)
		}
	}
	if strings.Contains(lineWith(after, "Working set:"), "tokens") {
		t.Errorf("working set must not appear as a token bucket:\n%s", after)
	}
}

// TestContext_SkillBodiesDoNotCountAgainstWindow is the regression for
// the /context Skills accounting: a skill's body loads on demand and is
// never in-window, so attaching a 100KB body must not surface that cost
// anywhere — not the total, not the Skills bucket, not the per-skill row.
// Only the always-loaded metadata (name + description) counts.
func TestContext_SkillBodiesDoNotCountAgainstWindow(t *testing.T) {
	msgs := []adapter.Message{
		{Role: adapter.RoleSystem, Content: "you are an assistant."},
		{Role: adapter.RoleUser, Content: "hi"},
	}

	withSkill := newTestModel(t)
	withSkill.sess.Messages = msgs
	withSkill.skills = []skills.Skill{{
		Name:        "huge-skill",
		Description: "x",
		Body:        strings.Repeat("B", 100_000), // ~25K tokens of body
		Source:      skills.ScopeBuiltin,
	}}

	report := ansi.Strip(renderContextReport(&withSkill))

	// The 100KB body's token figure must appear nowhere in the report.
	bodyTokens := formatTokens(contextwindow.EstimateText(strings.Repeat("B", 100_000)))
	if strings.Contains(report, bodyTokens) {
		t.Errorf("skill body (%s tokens) must never be counted in /context:\n%s", bodyTokens, report)
	}

	// Skills is now a counted legend bucket (carved out of System tools),
	// valued by the loaded metadata.
	if !strings.Contains(report, "Skills:") {
		t.Errorf("Skills should appear as a legend bucket:\n%s", report)
	}

	// The per-skill row shows the loaded metadata cost (name + description),
	// not the body, and is not tagged on demand.
	skillLine := lineWith(report, "huge-skill")
	if skillLine == "" {
		t.Fatalf("Skills section should list the skill:\n%s", report)
	}
	wantMeta := formatTokens(skillMetadataTokens("huge-skill", "x"))
	if !strings.Contains(skillLine, wantMeta+" tokens") {
		t.Errorf("skill row should show loaded metadata cost %q tokens, got %q", wantMeta, skillLine)
	}
	if strings.Contains(skillLine, "on demand") {
		t.Errorf("always-loaded skill metadata should not be tagged on demand: %q", skillLine)
	}
}

// TestContext_OnlyEnabledSkillsAreCounted is the regression guard for the
// "I installed a skill but don't see it in the calculation" report. Skills
// are off by default and a skill's metadata only enters the window once
// enabled (it lives in the Skill tool schema, which lists active skills).
// So the Skills section must show enabled skills with their loaded cost and
// disabled ones as `off`, never a phantom token figure for a skill that
// isn't actually loaded.
func TestContext_OnlyEnabledSkillsAreCounted(t *testing.T) {
	m := newTestModel(t)
	m.skills = []skills.Skill{
		{Name: "on-skill", Description: "loaded this session", Source: skills.ScopeBuiltin},
		{Name: "off-skill", Description: "not loaded this session", Source: skills.ScopeBuiltin},
	}
	m.skillTool = &agent.SkillTool{All: m.skills}
	m.skillTool.SetEnabled(map[string]bool{"on-skill": true}) // off-skill stays disabled

	report := ansi.Strip(renderContextReport(&m))

	onLine := lineWith(report, "on-skill")
	if !strings.Contains(onLine, "tokens") || strings.Contains(onLine, "off") {
		t.Errorf("enabled skill should show its loaded metadata cost, not off: %q", onLine)
	}
	offLine := lineWith(report, "off-skill")
	if !strings.Contains(offLine, "off") || strings.Contains(offLine, "tokens") {
		t.Errorf("disabled skill should show off / not loaded with no token cost: %q", offLine)
	}
}

// legendValue extracts a bucket's rendered token value from a stripped
// /context report — the text between "<label>:" and the trailing "(pct%)".
func legendValue(t *testing.T, report, label string) string {
	t.Helper()
	line := lineWith(report, label+":")
	if line == "" {
		t.Fatalf("legend has no %q row:\n%s", label, report)
	}
	rest := strings.TrimSpace(line[strings.Index(line, label+":")+len(label+":"):])
	if i := strings.Index(rest, "("); i >= 0 {
		rest = strings.TrimSpace(rest[:i])
	}
	return rest
}

// TestContext_SkillsBucketCarvedFromSystemTools locks the no-double-count
// invariant: an enabled skill's metadata already rides inside the Skill
// tool's schema (counted under System tools), so the Skills bucket must be
// carved OUT of System tools, not added on top. System tools + Skills must
// still sum to the full tool-schema cost.
func TestContext_SkillsBucketCarvedFromSystemTools(t *testing.T) {
	m := newTestModel(t)
	sk := []skills.Skill{{Name: "alpha", Description: "does alpha things in detail", Source: skills.ScopeBuiltin}}
	m.skills = sk
	tool := &agent.SkillTool{All: sk}
	tool.SetEnabled(map[string]bool{"alpha": true})
	m.skillTool = tool
	m.cfg.Registry.Register(tool) // so System tools counts the Skill tool schema (incl. alpha's metadata)

	wantSkill := skillMetadataTokens("alpha", "does alpha things in detail")
	fullSysTools, _ := contextToolTokens(&m) // includes alpha's metadata, pre-carve

	report := ansi.Strip(renderContextReport(&m))

	if got, want := legendValue(t, report, "Skills"), formatTokens(wantSkill); got != want {
		t.Errorf("Skills bucket = %s, want %s (alpha's loaded metadata)", got, want)
	}
	if got, want := legendValue(t, report, "System tools"), formatTokens(max(fullSysTools-wantSkill, 0)); got != want {
		t.Errorf("System tools should be carved down to %s (full %d - skill %d), got %s",
			want, fullSysTools, wantSkill, got)
	}
}

// TestContext_CustomCommandsStayOnDemand pins the other side of the split:
// a custom command contributes nothing to the window until invoked, so its
// row keeps the "(on demand)" tag that skill rows shed.
func TestContext_CustomCommandsStayOnDemand(t *testing.T) {
	m := newTestModel(t)
	m.customSlash = []slashCommand{{
		Name:     "deploy",
		Help:     "ship the current branch",
		IsCustom: true,
	}}
	report := ansi.Strip(renderContextReport(&m))
	line := lineWith(report, "deploy")
	if line == "" {
		t.Fatalf("custom command should appear in the Skills section:\n%s", report)
	}
	if !strings.Contains(line, "on demand") {
		t.Errorf("custom-command row should stay tagged (on demand): %q", line)
	}
}

func TestContextDiagnosticsExplainCompactionState(t *testing.T) {
	m := newTestModel(t)
	m.fileCfg.Context.AutoThreshold = 0.85
	m.cfg.Compaction = &agent.CompactionConfig{Window: 1000, Threshold: deriveCompactionThreshold(m.fileCfg.Context.AutoThreshold), TargetRatio: 0.35}
	m.lastContextSummary = "auto summarized 9K → 2K"
	m.lastContextCompaction = "force-compacted 12K → 8K"

	report := ansi.Strip(renderContextReport(&m))
	for _, want := range []string{
		"Diagnostics",
		// deriveCompactionThreshold(0.85) = 0.70 (the default fraction —
		// 0.85 leaves enough room below it that the margin-below-auto rule
		// doesn't need to lower it further). See deriveCompactionThreshold.
		"compaction 70%",
		"Tool schema overhead:",
		"Largest bucket:",
		"Compaction:",
		"Last summarize: auto summarized 9K → 2K",
		"Last mid-turn compaction: force-compacted 12K → 8K",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("diagnostics missing %q\n---\n%s", want, report)
		}
	}
}

func TestContextDiagnosticsPreemptiveCompactionOff(t *testing.T) {
	m := newTestModel(t)
	m.fileCfg.Context.AutoThreshold = 1.0 // disables auto-summarize AND the derived in-loop threshold
	m.cfg.Compaction = &agent.CompactionConfig{Window: 1000, Threshold: deriveCompactionThreshold(m.fileCfg.Context.AutoThreshold), TargetRatio: 0.35}

	report := ansi.Strip(renderContextReport(&m))
	if !strings.Contains(report, "compaction off") {
		t.Fatalf("threshold line should show compaction off:\n%s", report)
	}
	if !strings.Contains(report, "preemptive off; provider-overflow recovery can force one attempt") {
		t.Fatalf("compaction status should explain recovery-only mode:\n%s", report)
	}
}

func TestContextWindowSourceWording(t *testing.T) {
	m := newTestModel(t)
	m.modelName = "gpt-test"
	m.fileCfg.Providers = []config.Provider{{
		Name: "openai-auth",
		Kind: "openai-auth",
		Models: []config.Model{{
			Name:          "gpt-test",
			ContextWindow: 12345,
		}},
	}}
	if got := contextWindowSource(&m); got != "configured/scanned window" {
		t.Fatalf("source with configured window = %q", got)
	}
	m.fileCfg.Providers[0].Models[0].ContextWindow = 0
	m.fileCfg.Active.Provider = "openai-auth"
	if got := contextWindowSource(&m); !strings.Contains(got, "provider/catalog window") {
		t.Fatalf("source = %q, want provider/catalog wording", got)
	}
}

// lineWith returns the first line of s containing sub, or "" if none.
func lineWith(s, sub string) string {
	for _, ln := range strings.Split(s, "\n") {
		if strings.Contains(ln, sub) {
			return ln
		}
	}
	return ""
}

// TestSlash_ContextBucketSumLEWindow asserts the underlying invariant
// that drives the bar: the used buckets never exceed the resolved
// window, so the bar paint loop can't overrun. We don't render here —
// just compute against the helpers — to keep the assertion crisp.
func TestSlash_ContextBucketSumLEWindow(t *testing.T) {
	m := newTestModel(t)
	// Stuff a substantial system prompt + body so several buckets are
	// non-zero.
	m.sess.Messages = []adapter.Message{
		{Role: adapter.RoleSystem, Content: strings.Repeat("s", 400)},
		{Role: adapter.RoleUser, Content: strings.Repeat("u", 1200)},
		{Role: adapter.RoleAssistant, ToolCalls: []adapter.ToolCall{
			{Name: "read_file", ArgsJSON: `{"path":"main.go"}`},
		}},
	}
	window := m.contextWindow()
	if window <= 0 {
		t.Skip("test model has no resolvable window")
	}

	sysTok, convoTok := contextwindow_SplitMessages(t, m)
	sysTools, mcpTools := contextToolTokens(&m)
	used := sysTok + sysTools + mcpTools + convoTok
	// Memory is zero in the test fixture; skills are inventory-only and
	// deliberately not part of `used` (see renderContextReport).
	if used > window {
		t.Errorf("sum of used buckets (%d) exceeds window (%d)", used, window)
	}
}

// contextwindow_SplitMessages is a tiny test-local re-call to avoid a
// new import alias in the file — `import _` of contextwindow would be
// awkward when we just need the values. We re-derive them inline.
func contextwindow_SplitMessages(t *testing.T, m Model) (sys int, convo int) {
	t.Helper()
	for _, msg := range m.sess.Messages {
		c := len(msg.Content)
		for _, tc := range msg.ToolCalls {
			c += len(tc.Name) + len(tc.ArgsJSON)
		}
		const cpt = 4
		if msg.Role == adapter.RoleSystem {
			sys += (c + cpt - 1) / cpt
		} else {
			convo += (c + cpt - 1) / cpt
		}
	}
	return
}

// TestContextBarWidth_ClampedAcrossTerminalSizes locks down the floor /
// ceiling on the bar width so a narrow split or an ultra-wide terminal
// both render usably.
func TestContextBarWidth_ClampedAcrossTerminalSizes(t *testing.T) {
	cases := []struct {
		name      string
		termWidth int
		wantMin   int
		wantMax   int
	}{
		{"narrow", 20, contextBarMin, contextBarMin},
		{"default-80", 80, contextBarMax - 4, contextBarMax},
		{"wide-200", 200, contextBarMax, contextBarMax},
		{"unset", 0, 60, 70}, // hard-coded fallback in contextBarWidth
	}
	for _, c := range cases {
		got := contextBarWidth(c.termWidth)
		if got < c.wantMin || got > c.wantMax {
			t.Errorf("contextBarWidth(%d) = %d, want in [%d, %d]",
				c.termWidth, got, c.wantMin, c.wantMax)
		}
	}
}

// TestContextSegmentedBar_PaintsUsedBeforeFree checks the bar fills
// used buckets left-to-right and pads with `░` to width. After
// stripping ANSI we expect the head to contain `█` and the tail to be
// pure `░`.
func TestContextSegmentedBar_PaintsUsedBeforeFree(t *testing.T) {
	buckets := []contextBucket{
		{"a", 1000, colorAccent, true},
		{"b", 500, colorSuccess, true},
		{"free", 8500, colorDim, false},
	}
	bar := contextSegmentedBarPlain(buckets, 10_000, 64)
	if !strings.HasPrefix(bar, "█") {
		t.Errorf("bar should lead with used cells, got %q", bar[:5])
	}
	if !strings.HasSuffix(bar, "░░░") {
		t.Errorf("bar should end with free cells (░), got %q", bar[len(bar)-5:])
	}
	// `█` and `░` are 3-byte runes in UTF-8 — count by rune for the
	// display-width clamp assertion.
	cells := len([]rune(bar))
	if cells < contextBarMin || cells > contextBarMax {
		t.Errorf("bar length %d cells out of clamp range [%d, %d]",
			cells, contextBarMin, contextBarMax)
	}
}

// contextSegmentedBarPlain is a test helper that strips lipgloss
// styling for length / glyph assertions. Keeps the production
// renderer free of test hooks.
func contextSegmentedBarPlain(buckets []contextBucket, window, termWidth int) string {
	return ansi.Strip(renderContextSegmentedBar(buckets, window, termWidth))
}

// TestContextPercentLabel_RoundsAndHandlesEdge covers the small
// percent helper used in the bar trailer.
func TestContextPercentLabel_RoundsAndHandlesEdge(t *testing.T) {
	if got := contextPercentLabel(0, 0); got != "—" {
		t.Errorf("zero window should render em-dash, got %q", got)
	}
	if got := contextPercentLabel(50, 100); got != "50%" {
		t.Errorf("50/100 = %q, want 50%%", got)
	}
	if got := contextPercentLabel(33, 100); got != "33%" {
		t.Errorf("33/100 = %q, want 33%%", got)
	}
	// Cap at 100% to match the status bar — heuristic drift past the
	// window shouldn't render as "110%".
	if got := contextPercentLabel(150, 100); got != "100%" {
		t.Errorf("150/100 = %q, want 100%% (capped)", got)
	}
}

func TestContext_AttributesComposedMemoryAndFullCompactionFloor(t *testing.T) {
	m := newTestModel(t)
	t.Setenv("YOTTACODE_HOME", "")
	m.baseSystemPrompt = "BASE"
	m.fileCfg.Context.DefaultWindow = 4000
	m.fileCfg.Retrieval = config.RetrievalConfig{Enabled: true, TopK: 1, MinScore: 0.05}
	m.cfg.Compaction = &agent.CompactionConfig{}
	project := filepath.Join(m.cwd, ".yottacode", "YOTTACODE.md")
	writeUnderDir(t, project, strings.Repeat("project instructions ", 10))
	memDir, err := memory.UserMemoryDir()
	if err != nil {
		t.Fatal(err)
	}
	selected := filepath.Join(memDir, "ripgrep.md")
	writeUnderDir(t, selected, "---\nname: ripgrep\ntype: reference\ndescription: search tools\n---\n"+strings.Repeat("Use ripgrep for code search. ", 15))
	writeUnderDir(t, filepath.Join(memDir, "kubernetes.md"), "---\nname: kubernetes\ntype: reference\ndescription: cluster region\n---\nCluster runs in europe-west1.\n")

	m.sess.Messages = []adapter.Message{{Role: adapter.RoleSystem, Content: "BASE"}}
	legacy := ansi.Strip(renderContextReport(&m))
	if value := legendValue(t, legacy, "Memory files"); value != "0" {
		t.Fatalf("unattributed prompt should not show disk files; memory = %s", value)
	}
	m, _ = reloadMemoryNow(m, "")
	cold := ansi.Strip(renderContextReport(&m))
	if !strings.Contains(cold, "YOTTACODE.md") || !strings.Contains(cold, "MEMORY.md") || strings.Contains(cold, "ripgrep.md") {
		t.Fatalf("cold start should attribute anchors/indexes but no bodies:\n%s", cold)
	}

	m.rebuildSystemPromptForTurn(context.Background(), "should I use ripgrep")
	m.refreshTurnCompactionConfig()
	report := ansi.Strip(renderContextReport(&m))
	if !strings.Contains(report, "ripgrep.md") || strings.Contains(report, "kubernetes.md") {
		t.Fatalf("expected only the selected body in the report:\n%s", report)
	}
	memoryTokens := legendValue(t, report, "Memory files")
	if memoryTokens == "0" {
		t.Fatal("expected composed memory tokens")
	}
	full, _ := contextwindow.SplitMessages(m.sess.Messages)
	residual := legendValue(t, report, "System prompt")
	if residual == formatTokens(full) {
		t.Fatal("memory must be carved out of the System prompt bucket")
	}
	if want := contextSummaryLine(full, m.contextWindow(), m.modelName); !strings.Contains(report, want) {
		t.Errorf("report should keep the full prompt total %q:\n%s", want, report)
	}
	wantFloor := "floor≈" + formatTokens(full+int(m.cfg.Compaction.TargetRatio*float64(m.contextWindow()))) + " + messages"
	if !strings.Contains(report, wantFloor) {
		t.Errorf("compaction diagnostics missing %q:\n%s", wantFloor, report)
	}
	writeUnderDir(t, project, strings.Repeat("edited after composition ", 500))
	if err := os.Remove(selected); err != nil {
		t.Fatal(err)
	}
	if got := ansi.Strip(renderContextReport(&m)); got != report {
		t.Fatalf("disk edits changed attribution before recomposition:\n%s", got)
	}
}

// A report with only three logical lines can overflow once a path wraps.
func TestContextReportWrappedPaging(t *testing.T) {
	m := newTestModel(t)
	m.width, m.height = 36, 8
	m.contextReportBody = "Memory files\n" + strings.Repeat("long-path/", 30) + "\nesc to close"
	last := m.contextReportMaxScrollOffset()
	if last == 0 {
		t.Fatal("wrapped path should enable scrolling")
	}
	for offset := 0; offset <= last; offset++ {
		m.contextReportScrollOffset = offset
		box := popupBox(m.windowedContextReportBody(), m.popupWidth())
		if height := strings.Count(box, "\n") + 1; height > m.height {
			t.Fatalf("offset %d: popup height %d exceeds %d", offset, height, m.height)
		}
		if offset == last && !strings.Contains(ansi.Strip(box), "esc to close") {
			t.Fatal("final page is missing the dismiss hint")
		}
	}
}
