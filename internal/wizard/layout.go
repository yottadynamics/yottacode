package wizard

import (
	"fmt"
	"image"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	wizardPanelWidth  = 100
	wizardPanelHeight = 34
	wizardBodyWidth   = 84
	wizardFrameMinW   = 28
	wizardFrameMinH   = 11
)

// stepBody keeps the focused row's position next to the code that draws it.
// Plain text and input views must not double as scroll markers.
type stepBody struct {
	strings.Builder
	focus     int // byte offset into Builder, meaningful only when hasFocus
	hasFocus  bool
	focusRows int // rows occupied by a wrapped choice; zero means one row
}

// String returns the body as rendered, before the viewport clips it.
func (b stepBody) String() string { return b.Builder.String() }

func (b *stepBody) markFocus() {
	b.focus, b.hasFocus = b.Len(), true
}

func (b stepBody) lines() ([]string, int) {
	raw := b.String()
	focus := 0
	if b.hasFocus {
		focus = strings.Count(raw[:b.focus], "\n")
	}
	raw = strings.TrimRight(raw, "\n")
	for strings.HasPrefix(raw, "\n") {
		raw = raw[1:]
		focus--
	}
	if raw == "" {
		return nil, 0
	}
	return strings.Split(raw, "\n"), max(0, focus)
}

func (m wizardModel) stepView() (string, stepBody) {
	text := func(title, content string) (string, stepBody) {
		var body stepBody
		body.WriteString(content)
		return title, body
	}
	switch m.step {
	case stepWelcome:
		return text(stepLabels[m.step], m.viewWelcome())
	case stepProviders:
		return stepLabels[m.step], m.viewProviders()
	case stepConfigure:
		return m.configHeading(), m.viewConfigure()
	case stepActive:
		return stepLabels[m.step], m.viewActive()
	case stepRouter:
		return stepLabels[m.step], m.viewRouter()
	case stepMemorySearch:
		return stepLabels[m.step], m.viewMemorySearch()
	case stepReview:
		return stepLabels[m.step], m.viewReview()
	case stepWriting:
		return text("Writing configuration", fmt.Sprintf("  %s saving %s", m.spin.View(), m.styles.path.Render(m.opts.ConfigPath)))
	case stepOpenAIAuthLogin:
		return text("Browser sign-in", m.viewOpenAIAuthLogin())
	case stepOpenAIAuthScan:
		return text("Discovering models", m.viewOpenAIAuthScan())
	case stepCopilotLogin:
		return text("GitHub Copilot sign-in", m.viewCopilotLogin())
	case stepDone:
		return text("Done", m.viewDoneSummary())
	}
	return "Setup", stepBody{}
}

// View paints the palette background as cells across the alternate screen,
// not as a terminal-wide color setting. The frame shares the same canvas.
func (m wizardModel) View() tea.View {
	layout := m.layout()
	canvas := lipgloss.NewCanvas(layout.width, layout.height)
	if m.aborted {
		canvas.Compose(lipgloss.NewLayer(truncate("aborted", layout.width)))
	} else {
		x := (layout.width - layout.panelWidth) / 2
		y := (layout.height - layout.panelHeight) / 2
		lipgloss.NewLayer(strings.Join(layout.lines, "\n")).Draw(canvas,
			image.Rect(x, y, x+layout.panelWidth, y+layout.panelHeight))
	}
	if m.styles.content != nil || m.styles.background != nil {
		for y := range layout.height {
			for x := range layout.width {
				cell := canvas.CellAt(x, y)
				if cell.Width == 0 { // continuation of a wide grapheme
					continue
				}
				// Apply defaults after composing so nested SGR resets cannot
				// punch holes in the surface.
				if cell.Style.Fg == nil && cell.Content != " " {
					cell.Style.Fg = m.styles.content
				}
				if cell.Style.Bg == nil {
					cell.Style.Bg = m.styles.background
				}
			}
		}
	}
	v := tea.NewView(canvas.Render())
	v.AltScreen = true
	return v
}

type wizardLayout struct {
	width, height           int
	panelWidth, panelHeight int
	lines                   []string
	bodyStart, bodyRows     int
	bodyTotal               int
}

func (m wizardModel) layout() wizardLayout {
	width, height := m.width, m.height
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 24
	}
	// Only the terminal dimensions determine the frame. Individual steps
	// arrange or scroll their content inside it without moving its edges.
	panelW := panelWidthFor(width)
	panelH := min(wizardPanelHeight, height)
	if height >= wizardFrameMinH+2 {
		panelH = min(panelH, height-2)
	}
	title, body := m.stepView()
	bodyLines, focus := body.lines()
	w := lineWidthFor(width)
	reviewInset := 0
	if m.step == stepReview {
		w, reviewInset = reviewBodySize(width)
	}
	l := wizardLayout{width: width, height: height, panelWidth: panelW, panelHeight: panelH}
	framed := panelW >= wizardFrameMinW && panelH >= wizardFrameMinH
	h := panelH
	chromeWidth := panelW
	if framed {
		h -= 2
		chromeWidth -= 2
	}
	l.bodyTotal = len(bodyLines)

	// Keep the section title and key bindings at fixed rows, independent
	// of body length and selection. Remove decoration before content on
	// the smallest terminals.
	var header, footer []string
	logo := m.styles.title.Render("yottacode") + " " + m.styles.muted.Render("setup wizard")
	caption := m.styles.heading.Render(title)
	counter := m.headerCounter(chromeWidth)
	if h >= 7 {
		header = []string{logo, counter, caption}
	} else if h >= 4 {
		header = []string{logo, caption}
	} else {
		header = []string{caption}
	}
	if m.step == stepMemorySearch && m.embedConfirm && h < 14 {
		header = []string{caption} // prioritize the complete consent disclosure
	}
	status := ""
	if m.err != nil {
		status = m.styles.err.Render("• " + m.err.Error())
	} else if m.notice != "" {
		status = m.styles.hint.Render("• " + m.notice)
	}
	if h >= 7 || (h >= 5 && status != "") { // preserve at least one body row
		footer = append(footer, status)
	}
	if h >= 14 && m.step != stepMemorySearch {
		header = append([]string{""}, header...)
		footer = append([]string{""}, footer...)
	}
	if framed && (m.step == stepReview || (m.step == stepMemorySearch && !m.embedConfirm && h >= 11)) {
		ruleWidth := w
		if m.step == stepReview {
			ruleWidth = chromeWidth - 2*reviewInset
		}
		header = append(header, m.styles.border.Render(strings.Repeat("─", ruleWidth)))
	} else if h >= 14 && m.step != stepMemorySearch {
		header = append(header, "")
	}
	showKeys := h >= 2
	if len(bodyLines) > 0 && h <= 2 {
		header = nil // on the smallest screens, prioritize the focused body row
	}
	if showKeys {
		footer = append(footer, "") // pinned key hints, filled after sizing body
	}
	l.bodyRows = max(0, h-len(header)-len(footer))
	maxStart := max(0, len(bodyLines)-l.bodyRows)
	if m.manualPage {
		l.bodyStart = min(max(0, m.pageOffset), maxStart)
	} else {
		// In keyboard navigation give the focused row context on either
		// side, clamping at the ends. This also handles tabbing to inputs.
		start := max(focus-l.bodyRows/2, focus+min(body.focusRows, l.bodyRows)-l.bodyRows)
		l.bodyStart = min(max(0, start), maxStart)
	}
	if showKeys {
		footer[len(footer)-1] = m.footerKeys(chromeWidth, maxStart > 0 && l.bodyRows > 0)
		if m.step == stepMemorySearch && m.embedConfirm && !m.embedPulling && maxStart > 0 {
			footer[len(footer)-1] = m.styles.hint.Render(truncate("Resize to allow · Esc back", chromeWidth))
		}
	}
	if framed {
		l.lines = append(l.lines, m.styles.border.Render("╭"+strings.Repeat("─", chromeWidth)+"╮"))
	}
	appendLine := func(line string) {
		if framed {
			edge := m.styles.border.Render("│")
			line = edge + line + strings.Repeat(" ", chromeWidth-lipgloss.Width(line)) + edge
		}
		l.lines = append(l.lines, line)
	}
	appendChrome := func(rows []string) {
		for _, line := range rows {
			// Notices and errors may contain newlines; the pinned chrome
			// always occupies exactly the slots it was allocated.
			line, _, _ = strings.Cut(line, "\n")
			line = truncate(line, chromeWidth)
			appendLine(strings.Repeat(" ", (chromeWidth-lipgloss.Width(line))/2) + line)
		}
	}
	appendChrome(header)

	// Center the body as one block, preserving indentation and a common
	// left edge for options. Measure the whole body so paging can't shift it.
	blockWidth := 0
	for i, line := range bodyLines {
		bodyLines[i] = truncate(line, w)
		blockWidth = max(blockWidth, lipgloss.Width(bodyLines[i]))
	}
	bodyLeft := strings.Repeat(" ", (chromeWidth-blockWidth)/2)
	bodyTop := max(0, (l.bodyRows-len(bodyLines))/2)
	if m.step == stepReview {
		bodyLeft, bodyTop = strings.Repeat(" ", reviewInset), 0
	}
	for i := range l.bodyRows {
		j := l.bodyStart + i - bodyTop
		if j >= 0 && j < len(bodyLines) {
			line := bodyLines[j]
			if m.step == stepMemorySearch {
				appendLine(strings.Repeat(" ", (chromeWidth-lipgloss.Width(line))/2) + line)
			} else {
				appendLine(bodyLeft + line)
			}
		} else {
			appendLine("")
		}
	}
	appendChrome(footer)
	if framed {
		l.lines = append(l.lines, m.styles.border.Render("╰"+strings.Repeat("─", chromeWidth)+"╯"))
	}
	return l
}

func (m wizardModel) pageBody(direction int) wizardModel {
	l := m.layout()
	if l.bodyRows > 0 && l.bodyTotal > l.bodyRows {
		m.manualPage = true
		m.pageOffset = min(max(l.bodyStart+direction*max(1, l.bodyRows-1), 0), l.bodyTotal-l.bodyRows)
	}
	return m
}

func (m wizardModel) headerCounter(width int) string {
	n, totalSteps := m.stepProgress()
	if n == 0 {
		return ""
	}
	label := fmt.Sprintf("Step %d of %d", n, totalSteps)
	if width < len(label)+totalSteps*2+2 {
		return m.styles.hint.Render(label)
	}
	dots := make([]string, totalSteps)
	for i := range dots {
		switch {
		case i+1 < n:
			dots[i] = m.styles.progress.Render("●")
		case i+1 == n:
			dots[i] = m.styles.heading.Render("◉")
		default:
			dots[i] = m.styles.dim.Render("○")
		}
	}
	return m.styles.hint.Render(label) + "   " + strings.Join(dots, " ")
}

func (m wizardModel) footerKeys(width int, scrollable bool) string {
	var full, compact string
	switch m.step {
	case stepWelcome:
		full, compact = "> Next  (Enter) · Esc quits", "> Next  (Enter)"
	case stepProviders:
		full, compact = "↑↓ move · enter configure · esc back", "↑↓ · enter · esc"
	case stepConfigure:
		full, compact = "tab next field · enter continue · ctrl+s skip key · esc back", "tab · enter · esc"
		if m.configIdx < len(m.inputs) {
			in := m.inputs[m.configIdx]
			switch {
			case m.ollamaNeedsChat(in):
				full, compact = "r refresh · esc back", "r · esc"
			case m.modelPickerActive(in) || m.familyPickerActive(in):
				full, compact = "↑↓ choose · tab next field · enter continue · esc back", "↑↓ · tab · enter · esc"
			}
		}
	case stepActive, stepRouter:
		full, compact = "↑↓ choose · enter continue · esc back", "↑↓ · enter · esc"
	case stepMemorySearch:
		switch {
		case m.embedPulling:
			full, compact = "ctrl+c quit", "ctrl+c"
		case m.ollamaProbe.embeddingEndpoint() == "":
			full, compact = "enter skip · esc back", "enter · esc"
		case !m.embedConfirm && !m.embedModelPicker && hasAlternateSearchModels(m.searchOptions()):
			full, compact = "↑↓ choose · enter select · m other models · esc back", "↑↓ · enter · m · esc"
		default:
			full, compact = "↑↓ choose · enter select · esc back", "↑↓ · enter · esc"
		}
	case stepReview:
		full, compact = "↑↓ choose · enter select · y save · n quit · esc back", "↑↓ · enter · y/n · esc"
	case stepWriting, stepOpenAIAuthLogin, stepOpenAIAuthScan, stepCopilotLogin:
		full, compact = "ctrl+c cancel", "ctrl+c"
	}
	if scrollable {
		const page = "pgup/pgdn"
		if full == "" {
			full, compact = page+" scroll", page
		} else {
			full += " · " + page
			if lipgloss.Width(compact)+3+len(page) <= width {
				compact += " · " + page
			}
		}
	}
	if lipgloss.Width(full) > width {
		full = compact
	}
	// Emphasize the welcome action without relying on color to explain the key.
	if m.step == stepWelcome && width >= len("> Next") {
		const action = "> Next"
		return m.styles.ok.Render(action) + m.styles.hint.Render(truncate(strings.TrimPrefix(full, action), width-len(action)))
	}
	return m.styles.hint.Render(truncate(full, width))
}

func panelWidthFor(terminalWidth int) int {
	if terminalWidth >= 32 {
		terminalWidth -= 4 // leave terminal margins when there is room
	}
	return min(wizardPanelWidth, terminalWidth)
}

func lineWidthFor(terminalWidth int) int {
	if terminalWidth <= 0 {
		terminalWidth = 80
	}
	width := panelWidthFor(terminalWidth)
	if width >= wizardFrameMinW {
		width -= 2 // reserve the frame columns, even when height hides them
	}
	return min(wizardBodyWidth, width)
}

func reviewBodySize(terminalWidth int) (width, inset int) {
	width = lineWidthFor(terminalWidth)
	if width >= wizardFrameMinW {
		inset = 2
	}
	return width - 2*inset, inset
}

func inputWidthFor(terminalWidth int) int {
	return min(48, max(1, lineWidthFor(terminalWidth)-8))
}

func (in *providerInputs) resize(width int) {
	for _, input := range []*textinput.Model{&in.key, &in.baseURL, &in.project, &in.customModel} {
		if input.Width() == width {
			continue
		}
		pos := input.Position()
		input.SetWidth(0)
		input.CursorEnd() // reset the old visible range before applying the new width
		input.SetWidth(width)
		input.CursorEnd()
		input.SetCursor(pos)
	}
}

func (in *providerInputs) setStyles(styles textinput.Styles) {
	for _, input := range []*textinput.Model{&in.key, &in.baseURL, &in.project, &in.customModel} {
		input.SetStyles(styles)
	}
}

func (m wizardModel) renderRowBar(content string) string {
	w := lineWidthFor(m.width)
	indent := "  "
	if w < 8 {
		indent = ""
	}
	barW := w - 2*len(indent)
	return indent + m.styles.optionSelected.Width(barW).Render(truncate(content, barW))
}

// Give every choice row the same width so the layout centers the choices
// as one block. A reserved cursor column keeps labels aligned as focus moves.
func (m wizardModel) renderMemoryChoices(b *stepBody, labels []string, cursor int) {
	w := lineWidthFor(m.width)
	rows := make([][]string, len(labels))
	blockWidth := 0
	for i, label := range labels {
		if w <= 2 {
			rows[i] = []string{""}
			continue
		}
		rows[i] = strings.Split(ansi.Wrap(label, w-2, ""), "\n")
		for j, line := range rows[i] {
			rows[i][j] = truncate(line, w-2)
			blockWidth = max(blockWidth, lipgloss.Width(rows[i][j]))
		}
	}
	for i, lines := range rows {
		focused := i == cursor
		if focused {
			b.markFocus()
			b.focusRows = len(lines)
		}
		for j, line := range lines {
			marker := " "
			if focused && j == 0 {
				marker = m.styles.ok.Render("❯")
			}
			padding := strings.Repeat(" ", blockWidth-lipgloss.Width(line))
			if focused {
				line = m.styles.optionSelected.Render(line)
			}
			if w > 2 {
				marker += " "
			}
			b.WriteString(marker + line + padding + "\n")
		}
	}
}

// truncate measures display cells and preserves ANSI, including styles in
// composed rows. Very narrow columns may fit only the ellipsis.
func truncate(s string, width int) string {
	if width <= 0 {
		return ""
	}
	return ansi.Truncate(s, width, "…")
}
