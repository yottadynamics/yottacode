package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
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
	bodyLines := make([]string, 0, lay.rows-2)
	if lay.titleGap {
		bodyLines = append(bodyLines, "")
	}
	bodyLines = append(bodyLines, previewLines...)
	if lay.ruleGap {
		bodyLines = append(bodyLines, "")
	}
	bodyLines = append(bodyLines, lay.rules...)
	if lay.divider {
		bodyLines = append(bodyLines, lipgloss.NewStyle().Foreground(colorBrand).Render(strings.Repeat("─", lay.innerW)))
	}
	if lay.actionGap {
		bodyLines = append(bodyLines, "")
	}
	decision := lay.decision
	if lay.selected(m.approvalCursor) != "" {
		// Selection only changes styling and the reserved two-cell marker.
		decision = approvalDecisionLines(lay.choices, m.approvalCursor)
	}
	for i, row := range decision {
		if lay.persistGap && i > 0 && lay.choices[i].onDisk && !lay.choices[i-1].onDisk {
			bodyLines = append(bodyLines, "")
		}
		bodyLines = append(bodyLines, row)
	}

	left := " " + lipgloss.NewStyle().Foreground(colorBrand).Bold(true).Render("Approval needed") + " "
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
	return renderLabeledBoxAtWidth(left, right, footer, bodyLines, lay.innerW, colorBrand)
}

// approvalDecisionLayout holds the fixed controls that fit the current viewport.
type approvalDecisionLayout struct {
	capW                          int
	choices                       []approvalChoice
	decision, rules               []string
	titleGap, ruleGap, actionGap  bool
	persistGap, divider, fallback bool
	fixedRows                     int // borders plus all non-preview rows
}

func (m Model) ordinaryApproval() bool {
	return m.awaitingApproval && m.approvalTool != "enter_plan_mode" && m.approvalTool != "exit_plan_mode"
}

// Decision layout is independent of the command preview. Even a cold hotkey
// never parses or wraps the command just to find out which choices fit.
type approvalControlsKey struct {
	width, height              int
	allow, deny                bool
	allowRule, denyRule, theme string
}

type approvalControlsCache struct {
	key    approvalControlsKey
	layout approvalDecisionLayout
}

func (m Model) approvalControlsKey() approvalControlsKey {
	return approvalControlsKey{m.width, m.height,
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

// Reserve the frame and one preview row before fitting actions. Rules and
// persistent actions are kept together: never enable a shortcut whose complete
// scope is not visible. Spacing (and finally the divider) yields before choices.
func (m Model) buildApprovalDecisions(key approvalControlsKey) approvalDecisionLayout {
	capW := capApprovalBoxWidth(key.width)
	if (key.width > 0 && capW < labeledBoxIndentW+len("[N] Reject once")) || (key.height > 0 && key.height < 5) {
		return m.approvalFallback()
	}
	choices := approvalChoices(key.allow && key.allowRule != "", key.deny && key.denyRule != "")
	decision := approvalDecisionLines(choices, 0)
	rules := approvalRuleLines(key, capW)
	fixedRows := 2 + len(rules) + len(decision)
	tooNarrow := false
	if capW > 0 {
		for _, group := range [][]string{rules, decision} {
			for _, row := range group {
				tooNarrow = tooNarrow || ansi.StringWidth(row) > capW
			}
		}
	}
	if tooNarrow || (key.height > 0 && fixedRows >= key.height) {
		choices, decision, rules = choices[:2], decision[:2], nil
		fixedRows = 2 + len(decision)
	}
	lay := approvalDecisionLayout{capW: capW, choices: choices, decision: decision, rules: rules, fixedRows: fixedRows}
	reserve := func(want bool) bool {
		if !want || (key.height > 0 && lay.fixedRows+1 >= key.height) {
			return false
		}
		lay.fixedRows++
		return true
	}
	lay.divider = reserve(true)
	lay.actionGap = reserve(lay.divider)
	lay.persistGap = reserve(choices[len(choices)-1].onDisk)
	lay.titleGap = reserve(true)
	lay.ruleGap = reserve(len(rules) > 0)
	return lay
}

// At tiny sizes use only the one-time hotkeys. Show complete tokens, never
// a clipped label or an invisible cursor. At 1×1 only rejection fits.
func (m Model) approvalFallback() approvalDecisionLayout {
	choices := approvalChoices(false, false)
	lay := approvalDecisionLayout{choices: choices, fallback: true}
	label := func(c approvalChoice) string {
		return styleApprovalHotkey.Render("["+strings.ToUpper(c.key)+"]") + " " + c.label
	}
	switch {
	case (m.width <= 0 || m.width >= len("[N] Reject once")) && m.height != 1:
		lay.decision = []string{label(choices[0]), label(choices[1])}
	case m.width <= 0 || m.width >= len("[Y] Run once  [N] Reject once"):
		lay.decision = []string{label(choices[0]) + "  " + label(choices[1])}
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
		body := strings.ReplaceAll(approvalBodyFor(*m), "\t", "    ")
		if m.approvalTool != "git_commit_apply" {
			body = collapseApprovalBlankLines(body)
		}
		preview := &approvalPreviewCache{
			key: previewKey, lines: approvalPreviewLinesFor(m.approvalTool, body, lay.capW),
		}
		if lay.capW <= 0 {
			for _, line := range preview.lines {
				preview.maxWidth = max(preview.maxWidth, ansi.StringWidth(line))
			}
		}
		m.approvalWrapped = preview
	}
	lay.preview = m.approvalWrapped
	lay.budget = approvalPreviewBudget(m.height, lay.fixedRows)
	lay.rows = lay.fixedRows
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
// indentation handling: shell and commit text keep their original indentation.
func approvalPreviewLinesFor(tool, body string, capW int) []string {
	wrapped := hardWrapLabeled(body, capW)
	lines := make([]string, 0, len(wrapped))
	for _, line := range wrapped {
		// Approval content uses one shared left gutter. Some specialized
		// previews already carry Markdown-era leading spaces; remove those
		// before applying the modal's canonical indentation.
		if tool != "run_bash" && tool != "git_commit_apply" {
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

// approvalBodyFor returns the actual command / diff / file content the user is being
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
	case "git_commit_apply":
		if rendered, ok := renderCommitApplyApproval(m.approvalPreview, m.approvalArgs); ok {
			return rendered
		}
	case "run_bash":
		if rendered, _, ok := renderRunBashApprovalWidth(m.approvalArgs, m.cwd, approvalContentWidth(m.width)); ok {
			return tildeifyHomeInText(rendered)
		}
	}
	return styleApprovalCommand.Render(tildeifyHomeInText(m.approvalPreview))
}

// The tool preview quotes the effective message, including any configured
// trailer that is not in ArgsJSON. Decode it for the card without treating it
// as Markdown, shell input, or terminal control sequences.
func renderCommitApplyApproval(preview, argsJSON string) (string, bool) {
	var message string
	quoted, ok := strings.CutPrefix(preview, "git_commit_apply(")
	if quoted, closed := strings.CutSuffix(quoted, ")"); ok && closed {
		var err error
		message, err = strconv.Unquote(quoted)
		if err != nil {
			return "", false
		}
	} else if preview == "" {
		var args struct {
			Message *string `json:"message"`
		}
		if json.Unmarshal([]byte(argsJSON), &args) != nil || args.Message == nil {
			return "", false
		}
		message = *args.Message
	} else {
		return "", false
	}
	return styleApprovalCommand.Render("$ git commit --cleanup=verbatim -F -") + "\n\n" +
		styleApprovalChoiceDim.Render("Commit message:") + "\n" + escapeApprovalControls(message, true), true
}

// Render control characters as text, keeping only the line breaks that are
// part of a commit message. Rule rows must never contain embedded controls.
func escapeApprovalControls(s string, multiline bool) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) && !(multiline && r == '\n') {
			q := strconv.QuoteRune(r)
			b.WriteString(q[1 : len(q)-1])
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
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
	key    string // lower-case hotkey, also what Enter on the cursor replays
	label  string
	onDisk bool // [A]/[D] persist to disk; [S] only lasts for this session
}

// approvalChoices lists the answers available for the pending approval, in
// cursor order. [S] shares allowAlways's gate: it needs the same derivable
// pattern as [A], just kept in memory instead of permissions.local.json.
func approvalChoices(allowAlways, denyAlways bool) []approvalChoice {
	choices := []approvalChoice{{key: "y", label: "Run once"}, {key: "n", label: "Reject once"}}
	if allowAlways {
		choices = append(choices,
			approvalChoice{key: "s", label: "Allow this session"},
			approvalChoice{key: "a", label: "Always allow in project", onDisk: true})
	}
	if denyAlways {
		choices = append(choices, approvalChoice{key: "d", label: "Always deny in project", onDisk: true})
	}
	return choices
}

// approvalRuleLines maps each scope to its actual derived rule, even if
// the allow and deny happen to match. Pack on rule boundaries when possible.
func approvalRuleLines(key approvalControlsKey, capW int) []string {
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
			rows = append(rows, labeledBoxIndent+styleApprovalChoiceDim.Render("Project rule"))
		}
		// Escape before measuring: the style renderer expands raw tabs after wrapping.
		rule := escapeApprovalControls(strings.ReplaceAll(item.rule, `\`, `\\`), false)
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

func approvalDecisionLines(choices []approvalChoice, cursor int) []string {
	cursorStyle := lipgloss.NewStyle().Foreground(colorSuccess).Bold(true)
	lines := make([]string, 0, len(choices))
	for i, c := range choices {
		marker := labeledBoxIndent
		label := styleApprovalChoice.Render(c.label)
		if cursor == i+1 {
			marker, label = cursorStyle.Render("❯ "), cursorStyle.Render(c.label)
		}
		lines = append(lines, marker+styleApprovalHotkey.Render("["+strings.ToUpper(c.key)+"]")+" "+label)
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

func approvalPreviewBudget(termHeight, fixedRows int) int {
	if termHeight <= 0 {
		return 0
	}
	// Leave two rows to show the surrounding transcript when space permits.
	budget := termHeight - fixedRows - 2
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
// Ordinary approvals use the brand frame, with risk styling in the preview.
// styleApprovalTitle is used by the separate worktree-exit prompt.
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
