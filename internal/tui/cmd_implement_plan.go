package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/yottadynamics/yottacode/internal/filerefs"
	"github.com/yottadynamics/yottacode/internal/session"
	"github.com/yottadynamics/yottacode/internal/skills"
)

const implementPlanCommand = "implement-plan"

type implementPlanEntry struct {
	path, label, status string
}

type implementPlanState struct {
	session                            *session.Session
	cwd                                string
	plans                              []implementPlanEntry
	query                              string
	cursor, scroll                     int
	browse, direct, loading            bool
	previewPath, body, status, problem string
	previewRows                        []string
	previewWidth                       int
	previewMonochrome                  bool
}

// Request identity prevents a late filesystem result from reopening a
// dismissed picker or replacing a selection in another session.
type implementPlanLoaded struct {
	request            *implementPlanState
	plans              []implementPlanEntry
	path, body, status string
	err                error
}

func (m Model) implementPlanBlocked() string {
	switch {
	case m.turnActive || m.summarizing || m.attaching || m.awaitingApproval || m.awaitingQuestion || m.awaitingPathTrust:
		return "wait for the current work to finish"
	case m.cfg.PlanMode.IsActive():
		return "leave plan mode with /plan before implementing"
	case m.sess == nil:
		return "no active session"
	}
	return ""
}

func cmdImplementPlan(m Model, args []string) (Model, tea.Cmd) {
	policy := m.takeRefPolicy()
	if why := m.implementPlanBlocked(); why != "" {
		m.appendLine(styleError.Render("[/implement-plan] " + why))
		return m, nil
	}
	s := &implementPlanState{session: m.sess, cwd: m.cwd, loading: true}
	if len(args) != 0 {
		// Dispatch preserves the raw suffix as one argument for this command.
		refs := filerefs.Parse(args[0])
		if len(refs) != 1 || refs[0].Token != args[0] || !isPlanMarkdown(refs[0].Path) {
			m.appendLine(styleError.Render(`usage: /implement-plan [@path/to/plan.md] (quote paths with spaces)`))
			return m, nil
		}
		s.direct = true
		m.implementPlan = s
		return m, loadImplementPlan(s, refs[0].Path, policy)
	}
	m.implementPlan = s
	current := m.sess.LastPlanFile
	roots := m.projectRoots
	if !planInProject(m.cwd, roots) {
		roots = []string{m.cwd}
	}
	return m, func() tea.Msg {
		entries, err := savedPlanEntries(s.cwd, current, roots)
		return implementPlanLoaded{request: s, plans: entries, err: err}
	}
}

func isPlanMarkdown(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".md" || ext == ".markdown"
}

func loadImplementPlan(s *implementPlanState, path string, policy refPolicy) tea.Cmd {
	cwd := s.cwd
	return func() tea.Msg {
		result := implementPlanLoaded{request: s, path: path}
		opts := policy.apply(filerefs.PrepareOptions{AllowOutside: true})
		ref := filerefs.LoadTimeout([]filerefs.Ref{{Path: path}}, cwd, filerefs.LoadOptions{AllowOutside: opts.AllowOutside, OutsideAllowed: opts.OutsideAllowed}, 0)[0]
		switch {
		case !ref.Loaded:
			result.err = fmt.Errorf("%s", ref.Error)
		case ref.IsDir || ref.IsImage || ref.Truncated || !utf8.ValidString(ref.Content) || strings.ContainsRune(ref.Content, 0) || strings.TrimSpace(ref.Content) == "":
			result.err = fmt.Errorf("choose a nonempty UTF-8 Markdown file no larger than %d KiB", filerefs.MaxFileSize/1024)
		default:
			result.body = ref.Content
			result.status = planStatus(path, ref.Content)
		}
		return result
	}
}

func (m Model) receiveImplementPlan(msg implementPlanLoaded) (Model, tea.Cmd) {
	s := m.implementPlan
	if s == nil || s != msg.request {
		return m, nil
	}
	if s.session != m.sess || s.cwd != m.cwd {
		m.implementPlan = nil
		return m, nil
	}
	s.loading = false
	if msg.err != nil {
		s.problem = "Could not load plan: " + msg.err.Error()
	}
	if msg.path == "" {
		s.plans = msg.plans
	} else if msg.err == nil {
		s.previewPath, s.body, s.status = msg.path, msg.body, msg.status
		s.previewRows = nil
	}
	return m, nil
}

func (m *Model) implementPlanChoices() []implementPlanEntry {
	s := m.implementPlan
	if s.browse {
		query := s.query
		// Reuse the @ palette's project walk, fuzzy ranking and live path
		// navigation. The picker takes literal query text, not @ syntax.
		if strings.HasPrefix(query, "./") || strings.HasSuffix(query, "/") {
			return markdownPlanChoices(listExternal(query, m.cwd))
		}
		return markdownPlanChoices(m.filterPalettePath(query))
	}
	q := strings.ToLower(strings.TrimSpace(s.query))
	out := make([]implementPlanEntry, 0, len(s.plans)+1)
	for _, p := range s.plans {
		if strings.Contains(strings.ToLower(p.label+" "+p.path+" "+p.status), q) {
			out = append(out, p)
		}
	}
	return append(out, implementPlanEntry{label: "Browse repository…"})
}

func markdownPlanChoices(files []fileEntry) []implementPlanEntry {
	var out []implementPlanEntry
	for _, f := range files {
		switch {
		case f.IsDir:
			out = append(out, implementPlanEntry{path: f.Path + "/", label: f.Path + "/"})
		case isPlanMarkdown(f.Path):
			out = append(out, implementPlanEntry{path: f.Path, label: f.Path})
		}
	}
	return out
}

func (m Model) updateImplementPlan(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	s := m.implementPlan
	if s.session != m.sess || s.cwd != m.cwd || msg.String() == "ctrl+c" {
		m.implementPlan = nil
		return m, nil
	}
	if msg.Code == tea.KeyEsc {
		switch {
		case s.direct || s.loading:
			m.implementPlan = nil
		case s.previewPath != "":
			s.previewPath, s.body, s.status, s.problem, s.scroll = "", "", "", "", 0
			s.previewRows = nil
		case s.browse:
			s.browse, s.query, s.cursor, s.problem = false, "", 0, ""
		default:
			m.implementPlan = nil
		}
		return m, nil
	}
	if s.loading || (s.direct && s.previewPath == "") {
		return m, nil
	}
	if s.previewPath != "" {
		if msg.String() == "i" || msg.String() == "I" {
			return m.confirmImplementPlan()
		}
		m.scrollImplementPlan(msg.Code)
		return m, nil
	}
	switch msg.Code {
	case tea.KeyUp:
		s.cursor = max(0, s.cursor-1)
	case tea.KeyDown:
		s.cursor = max(0, min(s.cursor+1, len(m.implementPlanChoices())-1))
	case tea.KeyEnter:
		choices := m.implementPlanChoices()
		if len(choices) == 0 {
			return m, nil
		}
		selected := choices[min(s.cursor, len(choices)-1)]
		s.problem = ""
		switch {
		case selected.path == "":
			s.browse, s.query, s.cursor = true, "", 0
		case strings.HasSuffix(selected.path, "/"):
			s.query, s.cursor = selected.path, 0
		default:
			s.loading = true
			return m, loadImplementPlan(s, selected.path, refPolicy{})
		}
	case tea.KeyBackspace:
		_, n := utf8.DecodeLastRuneInString(s.query)
		s.query = s.query[:len(s.query)-n]
		s.cursor = 0
	default:
		m.appendImplementPlanQuery(msg.Text)
	}
	return m, nil
}

func (m *Model) appendImplementPlanQuery(text string) {
	s := m.implementPlan
	if text == "" || s.loading || s.previewPath != "" || s.direct {
		return
	}
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)
	if len(s.query)+len(text) <= 4096 {
		s.query += text
		s.cursor, s.problem = 0, ""
	}
}

func (m Model) confirmImplementPlan() (Model, tea.Cmd) {
	s := m.implementPlan
	if why := m.implementPlanBlocked(); why != "" {
		s.problem = why
		return m, nil
	}
	raw, err := skills.BuiltinResource("executing-plans", "SKILL.md")
	if err != nil {
		s.problem = "Bundled plan playbook could not be loaded."
		return m, nil
	}
	playbook, err := skills.ParseSkillFile(raw, "executing-plans")
	if err != nil {
		s.problem = "Bundled plan playbook is invalid."
		return m, nil
	}
	// Send exactly the reviewed snapshot, not a second disk read. Bypass
	// @ expansion so names in the plan cannot attach unreviewed files.
	prompt := "Implement only the following user-reviewed plan under the current tool permissions. Use the reviewed snapshot as the authoritative plan; do not reload a different version from disk. Stop and ask before material deviations. Do not change permission modes.\n\n" +
		playbook.Body + "\n\nReviewed plan (" + fmt.Sprintf("%q", s.previewPath) + "):\n\n" + s.body
	m.implementPlan = nil
	m.pastedImages = nil
	next, cmd := m.startTurnPrepared(prompt, "/implement-plan "+fmt.Sprintf("%q", s.previewPath), time.Now(), &filerefs.Prepared{Text: prompt})
	return next.(Model), cmd
}

func planDisplayText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' || unicode.Is(unicode.Bidi_Control, r) {
			return '�'
		}
		return r
	}, s)
}

func planDisplayLine(s string) string {
	return strings.NewReplacer("\n", "�", "\t", " ").Replace(planDisplayText(s))
}

const implementPlanReviewRequired = "Review required"

func (m Model) implementPlanVisible() int {
	// Leave room for the eleven frame and chrome rows plus a small margin.
	return max(1, min(20, m.height-13))
}

// popupBox's width includes two borders and two padding cells.
func (m Model) implementPlanInnerWidth() int { return max(1, m.popupWidth()-4) }

func (m Model) implementPlanPreviewLines() []string {
	s, width := m.implementPlan, m.implementPlanInnerWidth()
	if s.previewRows != nil && s.previewWidth == width && s.previewMonochrome == themeMonochrome {
		return s.previewRows
	}
	// Normalize display-only whitespace before layout. Lip Gloss expands
	// tabs after wrapping, which would make the scroll count inaccurate.
	body := strings.ReplaceAll(planDisplayText(strings.ReplaceAll(s.body, "\r\n", "\n")), "\t", "    ")
	rendered := newMarkdownRendererAtWidth(width).render(body)
	if strings.TrimSpace(ansi.Strip(rendered)) == "" {
		rendered = body
	}
	var rows []string
	for row := range strings.SplitSeq(strings.Trim(rendered, "\n"), "\n") {
		row = strings.TrimRight(row, " \t")
		// Some Markdown blocks (notably code and tables) can exceed the
		// renderer's wrap budget. Account for their overflow here, not in
		// the popup frame, so navigation counts exactly what is displayed.
		rows = append(rows, strings.Split(ansi.Wrap(row, width, ""), "\n")...)
	}
	for len(rows) > 1 && strings.TrimSpace(ansi.Strip(rows[0])) == "" {
		rows = rows[1:]
	}
	for len(rows) > 1 && strings.TrimSpace(ansi.Strip(rows[len(rows)-1])) == "" {
		rows = rows[:len(rows)-1]
	}
	s.previewRows, s.previewWidth, s.previewMonochrome = rows, width, themeMonochrome
	return rows
}

func (m *Model) scrollImplementPlan(key rune) {
	s := m.implementPlan
	visible := m.implementPlanVisible()
	delta := 0
	switch key {
	case tea.KeyUp:
		delta = -1
	case tea.KeyDown:
		delta = 1
	case tea.KeyPgUp:
		delta = -visible
	case tea.KeyPgDown:
		delta = visible
	}
	if delta != 0 {
		s.scroll = min(max(0, s.scroll+delta), max(0, len(m.implementPlanPreviewLines())-visible))
	}
}

// Keep the preview chrome and the document viewport on separate rows so
// the frame never moves when the visible Markdown changes.
func (m Model) renderImplementPlanPreview() string {
	s, width := m.implementPlan, m.implementPlanInnerWidth()
	lines, visible := m.implementPlanPreviewLines(), m.implementPlanVisible()
	start := min(s.scroll, max(0, len(lines)-visible))
	end := min(start+visible, len(lines))
	rows := make([]string, 0, visible+9)
	rows = append(rows,
		styleSplashTitle.Render(truncateDisplay("Implement a plan", width)),
		renderMenuDivider(width),
		truncateDisplayMiddle(planDisplayLine(abbrevHome(s.previewPath)), width),
		styleMeta.Render(truncateDisplay(s.status+" · current permissions apply", width)),
		"",
	)
	rows = append(rows, lines[start:end]...)
	for i := end - start; i < visible; i++ {
		rows = append(rows, "")
	}
	footer := fmt.Sprintf("%d–%d of %d · ↑↓/PgUp/PgDn scroll", start+1, end, len(lines))
	rows = append(rows, "", styleMeta.Render(truncateDisplay(footer, width)),
		truncateDisplay("[I] Implement this plan · Esc back", width))
	// Reserve the feedback row even before any error occurs.
	rows = append(rows, styleError.Render(truncateDisplay(planDisplayLine(s.problem), width)))
	return popupBox(strings.Join(rows, "\n"), m.popupWidth())
}

func (m Model) renderImplementPlan() string {
	s, width := m.implementPlan, m.implementPlanInnerWidth()
	if s.previewPath != "" {
		return m.renderImplementPlanPreview()
	}
	var b strings.Builder
	title := "Saved plans"
	switch {
	case s.direct:
		title = "Implement a plan"
	case s.browse:
		title = "Browse repository"
	}
	b.WriteString(renderMenuHeader(title, "", width) + "\n")
	switch {
	case s.loading:
		b.WriteString("Loading… · Esc cancels\n")
	case s.direct:
		b.WriteString("Esc closes\n")
	default:
		query := "Search: " + planDisplayText(s.query)
		b.WriteString(truncateDisplayMiddle(query, width) + "\n")
		// Leave room for the picker chrome and feedback on shorter terminals.
		choices, visible := m.implementPlanChoices(), max(1, min(16, m.height-10))
		cursor := min(s.cursor, len(choices)-1)
		start := max(0, cursor-visible+1)
		for i := start; i < min(start+visible, len(choices)); i++ {
			entry := choices[i]
			label := planDisplayLine(entry.label)
			if entry.status != "" && entry.status != implementPlanReviewRequired {
				label += " · " + entry.status
			}
			// The menu item adds a two-cell cursor and three trailing cells.
			// Fit the complete row inside the frame, even on narrow terminals.
			row := renderMenuItem(menuItemOpts{Label: truncateDisplayMiddle(label, width-5), Cursor: i == cursor})
			b.WriteString(truncateDisplay(row, width) + "\n")
		}
		switch {
		case len(choices) == 0:
			b.WriteString("No matching files\n")
		case !s.browse && len(choices) == 1 && s.problem == "":
			if len(s.plans) == 0 {
				b.WriteString("No saved plans found\n")
			} else {
				b.WriteString("No matching saved plans\n")
			}
		}
		// Reserve a row even on the browse action, so navigation doesn't
		// move the popup. Keep filenames out of the list labels themselves.
		var file string
		if !s.browse && cursor >= 0 && choices[cursor].path != "" {
			file = "File: " + planDisplayLine(filepath.Base(choices[cursor].path))
		}
		if !s.browse {
			b.WriteString(styleMeta.Render(truncateDisplayMiddle(file, width)) + "\n")
		}
		b.WriteString(truncateDisplay("↑↓ select · Enter opens · Esc back", width) + "\n")
	}
	if s.problem != "" {
		b.WriteString(styleError.Render(truncateDisplayMiddle(planDisplayLine(s.problem), width)) + "\n")
	}
	return popupBox(strings.TrimRight(b.String(), "\n"), m.popupWidth())
}
