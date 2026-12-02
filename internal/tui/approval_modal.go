package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/compat"
	"github.com/charmbracelet/x/ansi"

	"github.com/yottadynamics/yottacode/internal/agent"
)

const (
	approvalModalMinInnerWidth = 64
	// Keep approval decisions compact on wide terminals. The preview can scroll
	// vertically, so a wider card only wastes horizontal space and makes the
	// hotkeys harder to scan.
	approvalModalMaxInnerWidth = 96
)

func renderApprovalModal(m Model) string {
	lay := m.approvalLayout()
	if lay.fallback {
		return strings.Join(lay.decision, "\n")
	}
	previewLines, hint := windowApprovalPreviewLines(lay.preview.lines, lay.budget, m.approvalScrollOffset)
	bodyLines := append(make([]string, 0, lay.rows-2), previewLines...)
	bodyLines = append(bodyLines, lay.rules...)
	border := lay.preview.border
	if !lay.compact {
		separator := ""
		if m.approvalTool == "run_bash" {
			separator = lipgloss.NewStyle().Foreground(border).Render(strings.Repeat("─", lay.innerW))
		}
		bodyLines = append(bodyLines, separator)
	}
	decision := lay.decision
	if lay.selected(m.approvalCursor) != "" {
		// Selection changes styling and the reserved two-cell marker, never
		// row count or width. Cached rows always have no selection.
		decision = approvalDecisionLines(m, lay.capW, lay.choices)
	}
	bodyLines = append(bodyLines, decision...)

	left := " " + lipgloss.NewStyle().Foreground(border).Bold(true).Render("Approval needed") + " "
	right := ""
	if m.approvalTool != "" {
		right = " " + styleApprovalTool.Render(m.approvalTool) + " "
	}
	footer := ""
	if hint != "" {
		if ansi.StringWidth(hint)+2 > lay.innerW {
			hint, _, _ = strings.Cut(hint, " · ")
			hint = "↕ " + hint
		}
		footer = " " + styleHint.Render(hint) + " "
	}
	return renderLabeledBoxAtWidth(left, right, footer, bodyLines, lay.innerW, border)
}

// approvalBorderColor picks the card colour: red when any shell segment is
// destructive, the theme brand colour otherwise.
func approvalBorderColor(m Model) compat.AdaptiveColor {
	if m.approvalTool == "run_bash" {
		var a struct {
			Command string `json:"command"`
		}
		if json.Unmarshal([]byte(m.approvalArgs), &a) == nil {
			for _, seg := range agent.SplitCommand(a.Command) {
				if seg.Risk == agent.RiskDestructive {
					return colorErr
				}
			}
		}
	}
	return colorBrand
}

// approvalDecisionLayout holds the controls that fit the current viewport.
type approvalDecisionLayout struct {
	capW     int
	choices  []approvalChoice
	decision []string
	rules    []string
	compact  bool
	fallback bool
}

func (m Model) ordinaryApproval() bool {
	return m.awaitingApproval && m.approvalTool != "enter_plan_mode" && m.approvalTool != "exit_plan_mode"
}

// Decision layout is independent of the command preview. Even a cold hotkey
// never parses or wraps the command just to find out which choices fit.
type approvalControlsKey struct {
	width, height              int
	bash, allow, deny          bool
	allowRule, denyRule, theme string
}

type approvalControlsCache struct {
	key    approvalControlsKey
	layout approvalDecisionLayout
}

func (m Model) approvalControlsKey() approvalControlsKey {
	return approvalControlsKey{m.width, m.height, m.approvalTool == "run_bash",
		m.approvalAllowAlwaysOK, m.approvalDenyAlwaysOK,
		m.approvalDerivedRule, m.approvalDerivedDenyRule, ActiveTheme()}
}

func (m Model) approvalDecisions() approvalDecisionLayout {
	key := m.approvalControlsKey()
	if cache := m.approvalControls; cache != nil && cache.key == key {
		return cache.layout
	}
	return m.buildApprovalDecisions(key)
}

// Keep the full prompt only when its rules, choices, borders, separator and
// at least one preview row fit. Otherwise only the one-time keys are active.
func (m Model) buildApprovalDecisions(key approvalControlsKey) approvalDecisionLayout {
	capW := capApprovalBoxWidth(key.width)
	minW := 16
	if key.bash {
		minW = labeledBoxIndentW + len("[N] Reject once")
	}
	if (key.width > 0 && capW < minW) || (key.height > 0 && key.height <= 4) {
		return m.approvalFallback()
	}
	m.approvalCursor = 0
	choices := approvalChoices(key.allow, key.deny)
	decision := approvalDecisionLines(m, capW, choices)
	var rules []string
	tooNarrow := false
	if key.bash {
		rules = bashApprovalRules(key, capW)
		for _, row := range decision {
			tooNarrow = tooNarrow || capW > 0 && ansi.StringWidth(row) > capW
		}
	}
	compact := tooNarrow || key.height > 0 && key.height < 4+len(rules)+len(decision)
	if compact {
		choices = choices[:2]
		rules = nil
		decision = approvalDecisionLines(m, capW, choices)
		if key.height > 0 && key.height < 3+len(decision) {
			return m.approvalFallback()
		}
	}
	return approvalDecisionLayout{capW: capW, choices: choices, decision: decision, rules: rules, compact: compact}
}

// At tiny sizes use only the one-time hotkeys. Show complete tokens, never
// a clipped label or an invisible cursor. At 1×1 only rejection fits.
func (m Model) approvalFallback() approvalDecisionLayout {
	choices := approvalChoices(false, false)
	lay := approvalDecisionLayout{choices: choices, fallback: true}
	switch {
	case m.approvalTool == "run_bash" && (m.width <= 0 || m.width >= 29):
		lay.decision = []string{styleApprovalHotkey.Render("[Y]") + " Run once  " + styleApprovalHotkey.Render("[N]") + " Reject once"}
	case m.approvalTool != "run_bash" && (m.width <= 0 || m.width >= 26):
		lay.decision = []string{styleApprovalHotkey.Render("[Y]") + " allow once  " + styleApprovalHotkey.Render("[N]") + " reject"}
	case m.width >= 7:
		lay.decision = []string{styleApprovalHotkey.Render("[Y] [N]")}
	case m.width >= 2:
		keys := "YN"
		if m.width >= 3 {
			keys = "Y N"
		}
		lay.decision = []string{styleApprovalHotkey.Render(keys)}
	case m.height != 1:
		lay.decision = []string{styleApprovalHotkey.Render("Y"), styleApprovalHotkey.Render("N")}
	default:
		lay.choices = choices[1:]
		lay.decision = []string{styleApprovalHotkey.Render("N")}
	}
	return lay
}

func (lay approvalDecisionLayout) selected(cursor int) string {
	if lay.fallback || cursor < 1 || cursor > len(lay.choices) {
		return ""
	}
	return lay.choices[cursor-1].key
}

func (lay approvalDecisionLayout) hasKey(key string) bool {
	for _, c := range lay.choices {
		if c.key == key {
			return true
		}
	}
	return false
}

type approvalPreviewKey struct {
	tool, args, preview, cwd, home, theme string
	capW                                  int
}

// Only one wrapped preview is retained per active approval. Both caches are
// immutable after publication: Bubble Tea copies Model by value, and a scroll
// update must not mutate the lines shared by a previous model or View.
type approvalPreviewCache struct {
	key      approvalPreviewKey
	lines    []string
	border   compat.AdaptiveColor
	maxWidth int // only needed before a terminal width is known
}

type approvalLayoutInfo struct {
	approvalDecisionLayout
	preview              *approvalPreviewCache
	budget, innerW, rows int
}

func (m *Model) approvalLayout() approvalLayoutInfo {
	key := m.approvalControlsKey()
	if m.approvalControls == nil || m.approvalControls.key != key {
		m.approvalControls = &approvalControlsCache{key, m.buildApprovalDecisions(key)}
	}
	lay := approvalLayoutInfo{approvalDecisionLayout: m.approvalControls.layout}
	if lay.fallback {
		m.approvalWrapped = nil
		return lay
	}
	home, _ := os.UserHomeDir()
	previewKey := approvalPreviewKey{m.approvalTool, m.approvalArgs, m.approvalPreview, m.cwd, home, key.theme, lay.capW}
	if m.approvalWrapped == nil || m.approvalWrapped.key != previewKey {
		// Expand tabs so terminal tab stops can't push out the right border.
		body := collapseApprovalBlankLines(strings.ReplaceAll(approvalBodyFor(*m), "\t", "    "))
		preview := &approvalPreviewCache{
			key: previewKey, lines: approvalPreviewLinesFor(m.approvalTool, body, lay.capW), border: approvalBorderColor(*m),
		}
		if lay.capW <= 0 {
			for _, line := range preview.lines {
				preview.maxWidth = max(preview.maxWidth, ansi.StringWidth(line))
			}
		}
		m.approvalWrapped = preview
	}
	lay.preview = m.approvalWrapped
	lay.budget = approvalPreviewBudget(m.height, len(lay.rules)+len(lay.decision))
	lay.rows = 3 + len(lay.rules) + len(lay.decision)
	if lay.compact {
		lay.budget = m.height - 2 - len(lay.decision)
		lay.rows-- // no separator
	}
	visible := len(lay.preview.lines)
	if lay.budget > 0 {
		visible = min(visible, lay.budget)
	}
	lay.rows += visible
	// The same geometry drives the frame and hit-testing. In particular no
	// visible preview row, cursor marker or scroll hint can resize the box.
	lay.innerW = lay.capW
	if lay.innerW == 0 {
		lay.innerW = max(approvalModalMinInnerWidth, lay.preview.maxWidth, ansi.StringWidth(m.approvalTool)+22)
		for _, group := range [][]string{lay.rules, lay.decision} {
			for _, row := range group {
				lay.innerW = max(lay.innerW, ansi.StringWidth(row))
			}
		}
	}
	return lay
}

// approvalPreviewLinesFor is approvalPreviewLines with tool-specific
// indentation handling: run_bash previews are code (script indentation and
// the line-number gutter are meaningful), so their leading spaces survive.
func approvalPreviewLinesFor(tool, body string, capW int) []string {
	wrapped := hardWrapLabeled(body, capW)
	lines := make([]string, 0, len(wrapped))
	for _, line := range wrapped {
		// Approval content uses one shared left gutter. Some specialized
		// previews already carry Markdown-era leading spaces; remove those
		// before applying the modal's canonical indentation.
		if tool != "run_bash" {
			line = strings.TrimLeft(line, " ")
		}
		lines = append(lines, labeledBoxIndent+line)
	}
	return lines
}

// collapseApprovalBlankLines removes repeated empty rows from compact
// approval previews while retaining intentional single blank separators.
func collapseApprovalBlankLines(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := false
	for _, line := range lines {
		if ansi.Strip(line) == "" {
			if blank {
				continue
			}
			blank = true
		} else {
			blank = false
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// modal — the actual command / diff / file content the user is being
// asked to approve. Per-tool customizers handle edit_file (diff),
// write_file (rendered file), and run_bash (parsed compound command);
// other tools fall back to the raw preview.
func approvalBodyFor(m Model) string {
	switch m.approvalTool {
	case "pr_create", "pr_update":
		if rendered, ok := renderPRApprovalPreview(m.approvalTool, m.approvalArgs); ok {
			return rendered
		}
	case "edit_file":
		if diff, ok := renderEditDiff(m.approvalArgs); ok {
			return diff
		}
	case "write_file":
		// Body (file contents) was emitted to scrollback at
		// ApprovalNeeded time so it persists past the modal and
		// doesn't cram the box. Here we render only the destination
		// path + size summary — the user already saw the body above.
		if rendered, ok := renderWriteFileApprovalSummary(m.approvalArgs); ok {
			return collapseApprovalBlankLines(rendered)
		}
	case "run_bash":
		if rendered, _, ok := renderRunBashApprovalWidth(m.approvalArgs, m.cwd, approvalContentWidth(m.width)); ok {
			return tildeifyHomeInText(rendered)
		}
	}
	return styleApprovalCommand.Render(tildeifyHomeInText(m.approvalPreview))
}

// renderPRApprovalPreview builds a compact, readable approval body for PR
// mutations. The stored body remains Markdown; only this decision preview
// converts headings, lists, checkboxes, and inline code for the terminal.
func renderPRApprovalPreview(tool, argsJSON string) (string, bool) {
	var args struct {
		Base  string `json:"base"`
		Ref   string `json:"ref"`
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil || strings.TrimSpace(args.Body) == "" {
		return "", false
	}
	label := tool + "("
	if args.Base != "" {
		label += "base=" + args.Base + ")"
	} else if args.Ref != "" {
		label += "ref=" + args.Ref + ")"
	} else {
		label += ")"
	}
	lines := []string{"  action: " + label}
	if args.Title != "" {
		lines = append(lines, "  title: "+args.Title)
	}
	if args.Base != "" {
		lines = append(lines, "  base: "+args.Base)
	} else if args.Ref != "" {
		lines = append(lines, "  ref: "+args.Ref)
	}
	for _, line := range strings.Split(strings.TrimSpace(args.Body), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
			if len(lines) > 0 && lines[len(lines)-1] != "" {
				lines = append(lines, "")
			}
		case strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "# "):
			line = strings.TrimSpace(strings.TrimLeft(line, "#"))
			lines = append(lines, "  "+line)
		case strings.HasPrefix(line, "- [x] ") || strings.HasPrefix(line, "- [X] "):
			lines = append(lines, "  ☑ "+strings.TrimSpace(line[6:]))
		case strings.HasPrefix(line, "- [ ] "):
			lines = append(lines, "  ☐ "+strings.TrimSpace(line[6:]))
		case strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") || strings.HasPrefix(line, "+ "):
			lines = append(lines, "  • "+strings.TrimSpace(line[2:]))
		case line == "---":
			lines = append(lines, "  ────────────────────")
		default:
			lines = append(lines, "  "+line)
		}
	}
	for i := range lines {
		lines[i] = renderInlinePRPreview(lines[i])
	}
	return strings.Join(lines, "\n"), true
}

func renderInlinePRPreview(line string) string {
	for strings.Contains(line, "`") {
		start := strings.IndexByte(line, '`')
		end := strings.IndexByte(line[start+1:], '`')
		if end < 0 {
			break
		}
		line = line[:start] + line[start+1:start+1+end] + line[start+2+end:]
	}
	return line
}

// approvalChoice is one selectable answer in the decision block.
type approvalChoice struct {
	key      string // lower-case hotkey, also what Enter on the cursor replays
	label    string
	persists bool // [S]/[A]/[D] change policy; [Y]/[N] answer this call only
}

// approvalChoices lists the answers available for the pending approval, in
// cursor order. [S] shares allowAlways's gate: it needs the same derivable
// pattern as [A], just kept in memory instead of permissions.local.json.
func approvalChoices(allowAlways, denyAlways bool) []approvalChoice {
	choices := []approvalChoice{{key: "y", label: "allow once"}, {key: "n", label: "reject"}}
	if allowAlways {
		choices = append(choices,
			approvalChoice{key: "s", label: "session", persists: true},
			approvalChoice{key: "a", label: "always", persists: true})
	}
	if denyAlways {
		choices = append(choices, approvalChoice{key: "d", label: "never", persists: true})
	}
	return choices
}

// bashApprovalRules maps each scope to its actual derived rule, even if
// the allow and deny happen to match. Pack on rule boundaries when possible.
func bashApprovalRules(key approvalControlsKey, capW int) []string {
	var rows []string
	for _, item := range []struct {
		keys, rule string
		available  bool
	}{
		{"[S] [A]   ", key.allowRule, key.allow},
		{"[D]   ", key.denyRule, key.deny},
	} {
		if !item.available || item.rule == "" {
			continue
		}
		if rows == nil {
			rows = append(rows, labeledBoxIndent+styleApprovalChoiceDim.Render("Rules"))
		}
		// Escape before measuring: the style renderer expands raw tabs after wrapping.
		rule := strings.NewReplacer(`\`, `\\`, "\t", `\t`).Replace(item.rule)
		lines := []string{rule}
		if capW > 0 {
			lines = packApprovalRules(rule, capW-labeledBoxIndentW-len(item.keys))
		}
		prefix := item.keys
		for _, line := range lines {
			rows = append(rows, labeledBoxIndent+styleApprovalChoiceDim.Render(prefix+line))
			prefix = strings.Repeat(" ", len(item.keys))
		}
	}
	return rows
}

func approvalDecisionLines(m Model, capW int, choices []approvalChoice) []string {
	cursorStyle := lipgloss.NewStyle().Foreground(colorSuccess).Bold(true)
	render := func(i int, c approvalChoice, label string) string {
		marker := labeledBoxIndent
		if m.approvalCursor == i+1 {
			marker, label = cursorStyle.Render("❯ "), cursorStyle.Render(label)
		} else {
			label = styleApprovalChoice.Render(label)
		}
		return marker + styleApprovalHotkey.Render("["+strings.ToUpper(c.key)+"]") + " " + label
	}
	if m.approvalTool == "run_bash" {
		labels := map[string]string{
			"y": "Run once", "n": "Reject once", "s": "Allow this session",
			"a": "Always allow in project", "d": "Always deny in project",
		}
		var lines []string
		for i, c := range choices {
			// Separate the first on-disk rule from one-time and session decisions.
			if (c.key == "a" || c.key == "d") && i > 0 && choices[i-1].key != "a" {
				lines = append(lines, "")
			}
			lines = append(lines, render(i, c, labels[c.key]))
		}
		return lines
	}

	// Non-shell cards retain their existing compact controls and rule labels.
	var groups [2][]string
	for i, c := range choices {
		g := 0
		if c.persists {
			g = 1
		}
		groups[g] = append(groups[g], render(i, c, c.label))
	}

	// Each item carries a 2-column marker slot, which doubles as the row's left
	// gutter, so items sit one space apart and the unselected rows still read as
	// evenly spaced columns.
	const gap = " "
	const ruleGap = "    "
	var lines []string
	// flow packs a group onto rows (wrapping on narrow terminals) and returns
	// the final, still-open row so the caller can append to it.
	flow := func(items []string) string {
		row := ""
		for _, it := range items {
			if row != "" && capW > 0 && ansi.StringWidth(row)+len(gap)+ansi.StringWidth(it) > capW {
				lines = append(lines, row)
				row = ""
			}
			if row != "" {
				row += gap
			}
			row += it
		}
		return row
	}
	lines = append(lines, flow(groups[0]))
	if len(groups[1]) == 0 {
		return lines
	}
	last := flow(groups[1])
	allowRule, denyRule := "", ""
	if m.approvalAllowAlwaysOK {
		allowRule = m.approvalDerivedRule
	}
	if m.approvalDenyAlwaysOK {
		denyRule = m.approvalDerivedDenyRule
	}
	type ruleDetail struct{ label, rule string }
	var rules []ruleDetail
	if allowRule != "" && allowRule == denyRule {
		rules = append(rules, ruleDetail{"allow/deny rule: ", allowRule})
	} else {
		if allowRule != "" {
			label := "allow rule: "
			if strings.Contains(allowRule, ", ") {
				label = "allow rules: "
			}
			rules = append(rules, ruleDetail{label, allowRule})
		}
		if denyRule != "" {
			rules = append(rules, ruleDetail{"deny rule: ", denyRule})
		}
	}
	lines = append(lines, last)
	for _, detail := range rules {
		parts := strings.Split(detail.rule, ", ")
		for i := range parts {
			parts[i] = strings.ReplaceAll(parts[i], " ", "\u00a0")
		}
		rule := strings.Join(parts, ", ")
		label := styleApprovalChoiceDim.Render(detail.label)
		styled := label + styleApprovalChoice.Render(rule)
		last := len(lines) - 1
		if capW == 0 || ansi.StringWidth(lines[last])+len(ruleGap)+ansi.StringWidth(styled) <= capW {
			lines[last] += ruleGap + styled
			continue
		}
		avail := capW - labeledBoxIndentW
		hang := ansi.StringWidth(label)
		// Only hang the label if enough space remains for the entire first
		// pattern. A long pattern gets the full row width below its label.
		if ansi.StringWidth(parts[0]) > avail-hang && hang > 0 {
			lines = append(lines, labeledBoxIndent+styleApprovalChoiceDim.Render(strings.TrimSpace(detail.label)))
			label, hang = "", 0
		}
		for j, line := range packApprovalRules(rule, avail-hang) {
			prefix := strings.Repeat(" ", hang)
			if j == 0 {
				prefix = label
			}
			lines = append(lines, labeledBoxIndent+prefix+styleApprovalChoice.Render(line))
		}
	}
	return lines
}

// packApprovalRules wraps a comma-joined rule list one whole rule at a time, so
// a rule such as Bash(golangci-lint *) is never split at its hyphen. A single
// rule wider than width is hard-wrapped as a last resort.
func packApprovalRules(rules string, width int) []string {
	var lines []string
	row := ""
	parts := strings.Split(rules, ", ")
	for i, part := range parts {
		if i < len(parts)-1 {
			part += ","
		}
		switch {
		case row == "":
			row = part
		case ansi.StringWidth(row)+1+ansi.StringWidth(part) <= width:
			row += " " + part
		default:
			lines = append(lines, row)
			row = part
		}
	}
	if row != "" {
		lines = append(lines, row)
	}
	var out []string
	for _, l := range lines {
		out = append(out, strings.Split(ansi.Hardwrap(l, width, true), "\n")...)
	}
	return out
}

// approvalContentWidth is the line budget inside the approval box (interior
// minus the left gutter), or 0 when the terminal width is unknown.
func approvalContentWidth(termWidth int) int {
	capW := capApprovalBoxWidth(termWidth)
	if capW <= labeledBoxIndentW {
		return 0
	}
	return capW - labeledBoxIndentW
}

func capApprovalBoxWidth(termWidth int) int {
	capW := capLabeledBoxWidth(termWidth)
	if capW <= 0 {
		return capW
	}
	return min(capW, approvalModalMaxInnerWidth)
}

func approvalPreviewBudget(termHeight, controlRows int) int {
	if termHeight <= 0 {
		return 0
	}
	// Two border rows, the separator, the rules and decision rows, and two rows of
	// breathing room so the transcript stays visible behind the card.
	budget := termHeight - 2 - 1 - controlRows - 2
	// A long script or diff never takes more than ~60% of the terminal; the
	// rest scrolls inside the card.
	budget = min(budget, max(termHeight*6/10, 5))
	if budget < 1 {
		return 1
	}
	return budget
}

func windowApprovalPreviewLines(lines []string, budget, offset int) ([]string, string) {
	if budget <= 0 || len(lines) <= budget {
		return lines, ""
	}
	maxOffset := len(lines) - budget
	offset = min(max(offset, 0), maxOffset)
	end := min(len(lines), offset+budget)
	hint := fmt.Sprintf("%d-%d of %d · ↑/↓ PgUp/PgDn", offset+1, end, len(lines))
	return lines[offset:end], hint
}

func (lay approvalLayoutInfo) maxScrollOffset() int {
	if lay.preview == nil || lay.budget <= 0 {
		return 0
	}
	return max(len(lay.preview.lines)-lay.budget, 0)
}

func (m Model) approvalMaxScrollOffset() int {
	return m.approvalLayout().maxScrollOffset()
}

func (m Model) updateApprovalScroll(msg tea.KeyPressMsg) (Model, bool) {
	if msg.Mod != 0 {
		return m, false
	}
	switch msg.Code {
	case tea.KeyUp, tea.KeyDown, tea.KeyPgUp, tea.KeyPgDown, tea.KeyHome, tea.KeyEnd:
	default:
		return m, false
	}
	lay := m.approvalLayout()
	maxOffset := lay.maxScrollOffset()
	if maxOffset == 0 {
		return m, false
	}
	m.approvalScrollOffset = min(m.approvalScrollOffset, maxOffset)
	switch msg.Code {
	case tea.KeyUp:
		m.approvalScrollOffset = max(0, m.approvalScrollOffset-1)
	case tea.KeyDown:
		m.approvalScrollOffset = min(maxOffset, m.approvalScrollOffset+1)
	case tea.KeyPgUp:
		m.approvalScrollOffset = max(0, m.approvalScrollOffset-lay.budget)
	case tea.KeyPgDown:
		m.approvalScrollOffset = min(maxOffset, m.approvalScrollOffset+lay.budget)
	case tea.KeyHome:
		m.approvalScrollOffset = 0
	case tea.KeyEnd:
		m.approvalScrollOffset = maxOffset
	default:
		return m, false
	}
	return m, true
}

func approvalModalTargetInnerWidth(capW int) int {
	if capW <= 0 {
		return approvalModalMinInnerWidth
	}
	return min(approvalModalMinInnerWidth, capW)
}

// approvalToast formats the post-decision confirmation that lands in
// scrollback after the user picks `[A]`. Keeps the modal itself
// focused on the immediate decision and gives the user a clear
// receipt of what got persisted.
func approvalToast(rule string) string {
	return styleApprovalToast.Render(fmt.Sprintf("✓ Added %s to permissions.local.json", rule))
}

// approvalSessionToast is approvalToast's mirror for the "[S] session"
// path — deliberately worded to make clear the grant is memory-only and
// gone on restart, since it uses the same styling as the persisted-rule
// toast and the difference matters.
func approvalSessionToast(rule string) string {
	return styleApprovalToast.Render(fmt.Sprintf("✓ Allowed %s for this session (not saved to disk)", rule))
}

// approvalDenyToast is approvalToast's mirror for the "[D] never" path —
// the receipt for a persisted block rule.
func approvalDenyToast(rule string) string {
	return styleApprovalToast.Render(fmt.Sprintf("✓ Blocked %s — saved to permissions.local.json", rule))
}

// Approval-modal styles. Bare declarations — see plan_mode_render.go's
// note: initializers would capture the zero AdaptiveColor at package
// init, freezing the modal at default-fg regardless of theme. Actual
// construction lives in buildStyles (styles.go).
//
// Design: the title sits left in the border colour (brand, or red for a
// destructive command); the tool name sits right in Dim so the eye lands on the
// command body.
var (
	styleApprovalTitle     lipgloss.Style
	styleApprovalTool      lipgloss.Style
	styleApprovalCommand   lipgloss.Style
	styleApprovalHotkey    lipgloss.Style
	styleApprovalChoice    lipgloss.Style
	styleApprovalChoiceDim lipgloss.Style
	styleApprovalToast     lipgloss.Style
)

// updateApprovalCursor moves the arrow-key selection through the decision
// choices. ←/→ always move it; ↑/↓ move it only when the preview is not
// scrolling (updateApprovalScroll claims those first on an overflowing preview).
// Selection wraps. Hotkeys keep working regardless of the cursor.
func (m Model) updateApprovalCursor(msg tea.KeyPressMsg, lay approvalDecisionLayout) (Model, bool) {
	n := len(lay.choices)
	if lay.fallback || msg.Mod != 0 {
		return m, false
	}
	if lay.selected(m.approvalCursor) == "" {
		m.approvalCursor = 0
	}
	switch msg.Code {
	case tea.KeyRight, tea.KeyDown:
		m.approvalCursor = m.approvalCursor%n + 1
	case tea.KeyLeft, tea.KeyUp:
		if m.approvalCursor <= 1 {
			m.approvalCursor = n
		} else {
			m.approvalCursor--
		}
	default:
		return m, false
	}
	return m, true
}
