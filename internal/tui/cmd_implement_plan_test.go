package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/yottadynamics/yottacode/internal/agent"
	"github.com/yottadynamics/yottacode/internal/filerefs"
)

// Drive the asynchronous picker without running unrelated window refresh commands.
func finishPlanLoad(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected a plan load command")
	}
	msg := cmd()
	if _, ok := msg.(implementPlanLoaded); !ok {
		t.Fatalf("unexpected load message %T", msg)
	}
	m, _ = applyMsg(m, msg)
	return m
}

func TestImplementPlanPickerProjectScopeAndStatus(t *testing.T) {
	m, mode := newPlanModeTestModel(t)
	current := func() string {
		mode.Active.Store(true)
		maybeFillPlanFile(&m, "current plan")
		return mode.PlanFile
	}()
	mustWrite(t, current, "# Current plan\n\n- Implement it\n")
	m.approvalPlanPath = current
	m.approvalPlanBody = "# Current plan\n\n- Implement it\n"
	m.recordPlanReview("later")
	exitPlanMode(&m)

	cwd := m.cwd
	makePlan := func(slug, origin, text string, age time.Duration) string {
		t.Helper()
		path, err := agent.PlanFilePath(slug)
		if err != nil {
			t.Fatal(err)
		}
		mustWrite(t, path, text)
		stamp := time.Now().Add(-age)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		if origin != "" {
			if err := writePlanOrigin(path, planOrigin{Cwd: origin, Decision: "approved", Digest: planDigest(text)}); err != nil {
				t.Fatal(err)
			}
		}
		return path
	}
	newer := makePlan("newer", cwd, "# Newer feature", time.Second)
	older := makePlan("older", cwd, "# Older cleanup", time.Hour)
	makePlan("other", cwd+"-other", "# Another project's plan", 0)
	legacy := makePlan("legacy", "", "# Unknown origin", 0)
	mustWrite(t, older, "# Modified cleanup")
	stamp := time.Now().Add(-time.Hour)
	if err := os.Chtimes(older, stamp, stamp); err != nil {
		t.Fatal(err)
	}

	m, cmd := cmdImplementPlan(m, nil)
	m = finishPlanLoad(t, m, cmd)
	choices := m.implementPlanChoices()
	if len(choices) != 5 || choices[0].path != current || choices[1].path != legacy || choices[2].path != newer || choices[3].path != older || choices[4].label != "Browse repository…" {
		t.Fatalf("unexpected picker order/scope: %+v", choices)
	}
	if choices[0].status != "Saved for later" || choices[1].status != "Review required" || choices[2].status != "Approved" || choices[3].status != "Review required" {
		t.Fatalf("unexpected review status: %+v", choices)
	}
	m, _ = applyMsg(m, tea.PasteMsg{Content: "modified cleanup"})
	if choices := m.implementPlanChoices(); len(choices) != 2 || choices[0].path != older {
		t.Fatalf("search didn't match Markdown title: %+v", choices)
	}
}

func TestImplementPlanPreviewsLegacyPlanBeforeBrowsingRepository(t *testing.T) {
	m, _ := newPlanModeTestModel(t)
	path, err := agent.PlanFilePath("legacy")
	if err != nil {
		t.Fatal(err)
	}
	// Older installations already have a plans directory, but this fixture starts fresh.
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	body := "# Saved before project metadata existed\n"
	mustWrite(t, path, body)
	mustWrite(t, filepath.Join(m.cwd, "CHANGELOG.md"), "# Repository document")

	m, cmd := cmdImplementPlan(m, nil)
	m = finishPlanLoad(t, m, cmd)
	m, _ = applyMsg(m, tea.PasteMsg{Content: "legacy.md"})
	view := stripANSI(m.renderImplementPlan())
	if !strings.Contains(view, "Saved plans") || !strings.Contains(view, "Saved before project metadata existed") || !strings.Contains(view, "File: legacy.md") || strings.Contains(view, "Review required") || strings.Contains(view, "CHANGELOG.md") {
		t.Fatalf("expected saved plans, not repository files:\n%s", view)
	}
	m, cmd = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = finishPlanLoad(t, m, cmd)
	if s := m.implementPlan; s.browse || s.previewPath != path || s.body != body || s.status != "Review required" || m.turnActive {
		t.Fatalf("Enter should preview the legacy plan without starting work: %+v", s)
	}
	if !strings.Contains(stripANSI(m.renderImplementPlan()), "Review required") {
		t.Fatal("the review status must still appear in the preview")
	}
}

func TestImplementPlanBrowseAndConfirmExactPreview(t *testing.T) {
	m, _ := newPlanModeTestModel(t)
	m.cfg.Adapter = stubAdapterNoStream{}
	m.cfg.AutoMode.Active.Store(true)
	secret := filepath.Join(t.TempDir(), "unreviewed.txt")
	mustWrite(t, secret, "DO NOT ATTACH THIS")
	path := filepath.Join(m.cwd, "review  this.md")
	body := "# Implement feature\n\n- Refer to @" + secret + " without attaching it.\n"
	mustWrite(t, path, body)
	mustWrite(t, filepath.Join(m.cwd, "review.txt"), "not Markdown")

	m, cmd := cmdImplementPlan(m, nil)
	m = finishPlanLoad(t, m, cmd)
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter}) // Browse Markdown files
	m, _ = applyMsg(m, tea.PasteMsg{Content: "review"})
	if got := m.implementPlanChoices(); len(got) != 1 || got[0].path != filepath.Base(path) {
		t.Fatalf("browse candidates: %+v", got)
	}
	m, cmd = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = finishPlanLoad(t, m, cmd)
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.turnActive || m.implementPlan.body != body || !strings.Contains(stripANSI(m.renderImplementPlan()), "Implement this plan") {
		t.Fatal("Enter should preview without starting implementation")
	}
	mustWrite(t, path, "# Unreviewed replacement")
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: 'i', Text: "i"})
	if m.turnCancel != nil {
		defer m.turnCancel()
	}
	text := lastUserMessageContent(m)
	if !m.turnActive || m.implementPlan != nil || !m.cfg.AutoMode.IsActive() || m.cfg.YoloMode.IsActive() {
		t.Fatal("confirmation did not start under the existing permission mode")
	}
	if !strings.Contains(text, body) || !strings.Contains(text, "todo_write") || strings.Contains(text, "Unreviewed replacement") || strings.Contains(text, "DO NOT ATTACH THIS") {
		t.Fatalf("wrong implementation payload: %q", text)
	}
}

func TestImplementPlanPickerUsesAvailableHeight(t *testing.T) {
	m, _ := newPlanModeTestModel(t)
	m.implementPlan = &implementPlanState{}
	for i := 0; i < 20; i++ {
		m.implementPlan.plans = append(m.implementPlan.plans, implementPlanEntry{label: "Saved plan", path: "plan.md"})
	}
	// The frame has eight non-choice rows, including the filename footer.
	for _, tc := range []struct{ height, rows int }{{50, 16}, {16, 6}} {
		m.height = tc.height
		if got := lipgloss.Height(m.renderImplementPlan()); got != tc.rows+8 {
			t.Errorf("terminal height %d: picker height %d, want %d", tc.height, got, tc.rows+8)
		}
	}
}

func TestImplementPlanPickerKeepsOneRowPerPlan(t *testing.T) {
	m, _ := newPlanModeTestModel(t)
	m.width = 45
	m.implementPlan = &implementPlanState{plans: []implementPlanEntry{
		{path: "long.md", label: strings.Repeat("界", 60), status: "Review required"},
		{path: "untitled.md", label: "untitled.md"},
	}}
	box := m.renderImplementPlan()
	// Two borders, title, divider, spacer, search, three choices, and two footer rows.
	if got := lipgloss.Height(box); got != 11 {
		t.Fatalf("saved-plan rows wrapped: height %d\n%s", got, box)
	}
	if !strings.Contains(stripANSI(box), "untitled.md") {
		t.Fatal("untitled plan should display its filename")
	}
	m.implementPlan.cursor = 1
	if view := stripANSI(m.renderImplementPlan()); !strings.Contains(view, "File: untitled.md") || strings.Contains(view, "File: long.md") {
		t.Fatalf("filename footer should follow the selection:\n%s", view)
	}
	m.implementPlan.cursor = 2 // Browse repository has no filename.
	browse := m.renderImplementPlan()
	if lipgloss.Height(browse) != lipgloss.Height(box) || strings.Contains(stripANSI(browse), "File:") {
		t.Fatalf("browse action should clear the filename without moving the frame:\n%s", browse)
	}
}

// The frame and action row must not move as differently sized rows scroll by.
func TestImplementPlanPreviewStableFrame(t *testing.T) {
	m, _ := newPlanModeTestModel(t)
	m.implementPlan = &implementPlanState{
		previewPath: "/" + strings.Repeat("directory/", 15) + "plan.md",
		body:        "# Heading\n\n" + strings.Repeat("Ordinary prose should wrap at word boundaries without splitting words. ", 50) + "\n\n```\n" + strings.Repeat("界", 150) + "\n```\n",
		status:      "Review required",
	}
	m.height = 50
	if got := m.implementPlanVisible(); got != 20 {
		t.Fatalf("tall terminal should show 20 plan rows, got %d", got)
	}
	m.height = 19
	if got := lipgloss.Height(m.renderImplementPlan()); got != 17 {
		t.Fatalf("preview should fit a short terminal with a two-row margin, got %d", got)
	}
	m.height = 50
	for _, width := range []int{100, 47} {
		m.width = width
		m.implementPlan.scroll = 0
		lines := m.implementPlanPreviewLines()
		for _, line := range lines {
			if ansi.StringWidth(line) > m.implementPlanInnerWidth() {
				t.Fatalf("row exceeds the popup's text width: %q", line)
			}
		}
		plain := ansi.Strip(strings.Join(lines, "\n"))
		if strings.Contains(plain, "# Heading") || !strings.Contains(plain, "Heading") {
			t.Fatalf("expected rendered Markdown heading: %q", lines[0])
		}
		if !strings.Contains(strings.Join(strings.Fields(plain), " "), "Ordinary prose should wrap at word boundaries without splitting words.") {
			t.Fatal("prose did not retain word boundaries")
		}
		check := func() {
			t.Helper()
			box := m.renderImplementPlan()
			w, h := lipgloss.Size(box)
			if w != m.popupWidth() || h != m.implementPlanVisible()+11 {
				t.Fatalf("frame is %dx%d; want %dx%d", w, h, m.popupWidth(), m.implementPlanVisible()+11)
			}
			if !strings.Contains(ansi.Strip(strings.Split(box, "\n")[h-3]), "[I] Implement this plan") {
				t.Fatal("implementation action moved from its fixed row")
			}
		}
		check()
		m.scrollImplementPlan(tea.KeyPgDown)
		check()
		m.implementPlan.scroll = len(lines)
		check()
		m.implementPlan.problem = strings.Repeat("long feedback ", 20)
		check()
	}
	m.implementPlan.body = "# A short plan"
	m.implementPlan.previewRows = nil
	if got := lipgloss.Height(m.renderImplementPlan()); got != m.implementPlanVisible()+11 {
		t.Fatalf("short preview shrank to %d rows", got)
	}
}

func TestImplementPlanDirectPathAndCancellation(t *testing.T) {
	m, _ := newPlanModeTestModel(t)
	mustWrite(t, filepath.Join(m.cwd, "my  plan.md"), "# Quoted path")
	m, _ = m.dispatchSlash(`/implement-plan @"my  plan.md"`)
	if m.implementPlan == nil || !m.implementPlan.direct {
		t.Fatal("explicit path should skip the picker")
	}
	s := m.implementPlan
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEsc})
	m, _ = applyMsg(m, loadImplementPlan(s, "my  plan.md", refPolicy{})())
	if m.implementPlan != nil || m.turnActive {
		t.Fatal("cancelled preview should not return")
	}
	m, _ = m.dispatchSlash(`/implement-plan @my.md @other.md`)
	if m.implementPlan != nil {
		t.Fatal("multiple paths should not open a preview")
	}
}

func TestImplementPlanRejectsInvalidSources(t *testing.T) {
	m, _ := newPlanModeTestModel(t)
	outside := filepath.Join(t.TempDir(), "outside.md")
	mustWrite(t, outside, "# Outside")
	mustWrite(t, filepath.Join(m.cwd, "big.md"), strings.Repeat("a", filerefs.MaxFileSize+1))
	mustWrite(t, filepath.Join(m.cwd, "empty.md"), " \n")
	for _, tc := range []struct {
		path   string
		policy refPolicy
	}{
		{path: "missing.md"}, {path: "big.md"}, {path: "empty.md"},
		{path: outside, policy: refPolicy{restrict: true}},
	} {
		msg := loadImplementPlan(&implementPlanState{cwd: m.cwd}, tc.path, tc.policy)().(implementPlanLoaded)
		if msg.err == nil || msg.body != "" {
			t.Errorf("accepted invalid plan %q", tc.path)
		}
	}
}

func TestImplementPlanBusyOrInPlanModeDoesNotChangeState(t *testing.T) {
	m, mode := newPlanModeTestModel(t)
	mode.Active.Store(true)
	m, cmd := cmdImplementPlan(m, nil)
	if cmd != nil || m.implementPlan != nil || !mode.IsActive() {
		t.Fatal("command must not leave plan mode")
	}
	mode.Active.Store(false)
	cancelled := false
	m.turnActive = true
	m.turnCancel = func() { cancelled = true }
	m.pendingInputAfterTurn = agent.UserMessage{Content: "queued message"}
	m = typeText(t, m, "/implement-plan")
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if cancelled || m.implementPlan != nil || m.pendingInputAfterTurn.Content == "" {
		t.Fatal("busy invocation must preserve turn and steering")
	}
}
