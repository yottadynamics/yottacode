package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/yottadynamics/yottacode/internal/agent"
	"github.com/yottadynamics/yottacode/internal/config"
	"github.com/yottadynamics/yottacode/internal/mcp"
)

type mcpPickerMode int

const (
	mcpMenuMode mcpPickerMode = iota
	mcpListMode
	mcpAddMode
	mcpRemoveMode
	mcpLogsMode
)

type mcpMenuItem struct {
	Label    string
	Subtitle string
	Action   mcpPickerMode
}

type mcpServerEntry struct {
	Name      string
	Status    string
	ToolCount int
	Error     string
}

type mcpPickerState struct {
	mode       mcpPickerMode
	menuItems  []mcpMenuItem
	menuCursor int

	servers    []mcpServerEntry
	listCursor int

	// addFields holds every text input in fixed order (see mcpAddField*);
	// which of them are shown depends on addTransport. addFocused indexes
	// the visible rows from mcpAddRows, not addFields.
	addFields    []textinput.Model
	addLabels    []string
	addFocused   int
	addTransport int // index into mcpAddTransports
	addInputErr  string

	// addWarn is a non-blocking notice shown in the form (e.g. a literal
	// credential about to be saved in plaintext). addLiteralConfirmed holds
	// the header text the user already saw that warning for: pressing Enter
	// again with the same text saves it.
	addWarn             string
	addLiteralConfirmed string
}

// Add-form text inputs, in addFields order.
const (
	mcpAddFieldName = iota
	mcpAddFieldCommand
	mcpAddFieldArgs
	mcpAddFieldURL
	mcpAddFieldHeader
)

// mcpAddRowType is the virtual (non-text) transport selector row.
const mcpAddRowType = -1

// mcpAddTransports are the selectable transports; the value is what is
// stored in config.MCPServer.Transport ("" = stdio).
var mcpAddTransports = []struct{ Label, Value string }{
	{"local (stdio)", ""},
	{"remote (HTTPS)", "http"},
	{"remote (SSE, legacy)", "sse"},
}

// mcpAddRows lists the visible rows top to bottom: an addFields index, or
// mcpAddRowType for the transport selector.
func (p *mcpPickerState) mcpAddRows() []int {
	if mcpAddTransports[p.addTransport].Value == "" {
		return []int{mcpAddFieldName, mcpAddRowType, mcpAddFieldCommand, mcpAddFieldArgs}
	}
	return []int{mcpAddFieldName, mcpAddRowType, mcpAddFieldURL, mcpAddFieldHeader}
}

// focusedAddField returns the addFields index under the cursor, or -1 when
// the cursor is on the transport selector.
func (p *mcpPickerState) focusedAddField() int {
	rows := p.mcpAddRows()
	if p.addFocused < 0 || p.addFocused >= len(rows) {
		return -1
	}
	return rows[p.addFocused]
}

func snapshotMCPServers(mgr *mcp.Manager, cfg config.Config) []mcpServerEntry {
	if mgr == nil {
		var entries []mcpServerEntry
		for _, s := range cfg.MCPServers {
			status := "not started"
			if s.Disabled {
				status = "disabled"
			}
			entries = append(entries, mcpServerEntry{Name: s.Name, Status: status})
		}
		return entries
	}
	names := mgr.Names()
	statuses := mgr.Statuses()
	entries := make([]mcpServerEntry, len(names))
	for i, name := range names {
		e := mcpServerEntry{Name: name}
		if i < len(statuses) {
			st := statuses[i]
			if st.Name == "" {
				e.Status = "starting..."
			} else if st.Err != nil {
				e.Status = "failed"
				e.Error = st.Err.Error()
			} else {
				e.Status = "running"
				e.ToolCount = st.ToolCount
			}
		}
		entries[i] = e
	}
	return entries
}

func (m *Model) openMCPPicker(initialMode ...mcpPickerMode) {
	cfg := loadConfigForCommand(*m)
	servers := snapshotMCPServers(m.mcpManager, cfg)
	st := &mcpPickerState{
		mode: mcpMenuMode,
		menuItems: []mcpMenuItem{
			{Label: "List", Subtitle: "view configured servers and their status", Action: mcpListMode},
			{Label: "Add", Subtitle: "configure a new MCP server", Action: mcpAddMode},
			{Label: "Remove", Subtitle: "delete a configured server", Action: mcpRemoveMode},
			{Label: "Logs", Subtitle: "view a server's stderr output", Action: mcpLogsMode},
		},
		servers: servers,
	}
	if len(initialMode) > 0 && initialMode[0] != mcpMenuMode {
		st.mode = initialMode[0]
		if st.mode == mcpAddMode {
			populateMCPAddFields(st)
		}
	}
	m.mcpPicker = st
	m.mcpPickerOpen = true
}

func populateMCPAddFields(p *mcpPickerState) {
	name := textinput.New()
	name.Placeholder = "my-server"
	name.CharLimit = 64
	name.Focus()

	command := textinput.New()
	command.Placeholder = "npx"
	command.CharLimit = 256

	args := textinput.New()
	args.Placeholder = "-y @modelcontextprotocol/server-memory"
	args.CharLimit = 512

	url := textinput.New()
	url.Placeholder = "https://api.example.com/mcp/ (https only)"
	url.CharLimit = 512

	header := textinput.New()
	header.Placeholder = "Authorization=Bearer $GITHUB_TOKEN (optional)"
	header.CharLimit = 1024

	p.addFields = []textinput.Model{name, command, args, url, header}
	p.addLabels = []string{"Name", "Command", "Args", "URL", "Header"}
	p.addFocused = 0
	p.addTransport = 0
	p.addInputErr = ""
	p.addWarn = ""
	p.addLiteralConfirmed = ""
}

func (m Model) updateMCPPicker(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	p := m.mcpPicker
	if p == nil {
		return m, nil
	}

	switch p.mode {
	case mcpMenuMode:
		return m.updateMCPMenu(msg)
	case mcpListMode:
		return m.updateMCPList(msg)
	case mcpAddMode:
		return m.updateMCPAdd(msg)
	case mcpRemoveMode:
		return m.updateMCPRemove(msg)
	case mcpLogsMode:
		return m.updateMCPLogs(msg)
	}
	return m, nil
}

func (m Model) updateMCPMenu(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	p := m.mcpPicker
	switch msg.String() {
	case "esc":
		m.mcpPickerOpen = false
		m.mcpPicker = nil
		return m, nil
	case "up", "k":
		if p.menuCursor > 0 {
			p.menuCursor--
		}
	case "down", "j":
		if p.menuCursor < len(p.menuItems)-1 {
			p.menuCursor++
		}
	case "enter":
		item := p.menuItems[p.menuCursor]
		p.mode = item.Action
		if item.Action == mcpAddMode {
			populateMCPAddFields(p)
		}
	}
	return m, nil
}

func (m Model) updateMCPList(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	p := m.mcpPicker
	switch msg.String() {
	case "esc":
		p.mode = mcpMenuMode
		return m, nil
	case "up", "k":
		if p.listCursor > 0 {
			p.listCursor--
		}
	case "down", "j":
		if p.listCursor < len(p.servers)-1 {
			p.listCursor++
		}
	case "enter":
		m.mcpPickerOpen = false
		m.mcpPicker = nil
	}
	return m, nil
}

func (m Model) updateMCPAdd(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	p := m.mcpPicker
	switch msg.String() {
	case "esc":
		p.mode = mcpMenuMode
		return m, nil
	case "tab":
		cycleMCPAddFocus(p, 1)
		return m, nil
	case "shift+tab":
		cycleMCPAddFocus(p, -1)
		return m, nil
	case "enter":
		return commitMCPAdd(&m)
	default:
		idx := p.focusedAddField()
		if idx < 0 {
			// Transport selector: left/right/space cycle the choice.
			switch msg.String() {
			case "left", "h", "shift+space":
				p.addTransport = (p.addTransport + len(mcpAddTransports) - 1) % len(mcpAddTransports)
			case "right", "l", "space", " ":
				p.addTransport = (p.addTransport + 1) % len(mcpAddTransports)
			}
			p.addInputErr = ""
			return m, nil
		}
		var cmd tea.Cmd
		p.addFields[idx], cmd = p.addFields[idx].Update(msg)
		return m, cmd
	}
}

// updateMCPPickerPaste forwards a bracketed paste to the focused
// add-server textinput. Only mcpAddMode has free-text fields — the
// list/remove/logs sub-modes are selection-only, so paste is a no-op
// there.
func updateMCPPickerPaste(m Model, msg tea.PasteMsg) (Model, tea.Cmd) {
	p := m.mcpPicker
	if p == nil || p.mode != mcpAddMode {
		return m, nil
	}
	idx := p.focusedAddField()
	if idx < 0 {
		return m, nil
	}
	var cmd tea.Cmd
	p.addFields[idx], cmd = p.addFields[idx].Update(msg)
	return m, cmd
}

func cycleMCPAddFocus(p *mcpPickerState, delta int) {
	n := len(p.mcpAddRows())
	if n == 0 {
		return
	}
	if idx := p.focusedAddField(); idx >= 0 {
		p.addFields[idx].Blur()
	}
	p.addFocused = (p.addFocused + delta + n) % n
	if idx := p.focusedAddField(); idx >= 0 {
		p.addFields[idx].Focus()
	}
}

func (m Model) updateMCPLogs(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	p := m.mcpPicker
	switch msg.String() {
	case "esc":
		p.mode = mcpMenuMode
		return m, nil
	case "up", "k":
		if p.listCursor > 0 {
			p.listCursor--
		}
	case "down", "j":
		if p.listCursor < len(p.servers)-1 {
			p.listCursor++
		}
	case "enter":
		if len(p.servers) > 0 {
			name := p.servers[p.listCursor].Name
			m.mcpPickerOpen = false
			m.mcpPicker = nil
			mgr := m.mcpManager
			if mgr == nil {
				return m, nil
			}
			client := mgr.Client(name)
			if client == nil {
				m.appendLine(styleAuto.Render(SysMsg(SysWarning, "mcp", "no live client", name)))
				return m, nil
			}
			src, ok := client.(mcp.LogSource)
			if !ok {
				m.appendLine(styleAuto.Render(SysMsg(SysState, "mcp", "no logs available", name)))
				return m, nil
			}
			lines := src.LogTail()
			if len(lines) == 0 {
				m.appendLine(styleAuto.Render(SysMsg(SysState, "mcp", "no log output yet", name)))
				return m, nil
			}
			m.appendLine(styleMCPHeader.Render(fmt.Sprintf("-- %s -- logs (last %d lines) --", name, len(lines))))
			for _, ln := range lines {
				m.appendLine(ln)
			}
		}
	}
	return m, nil
}

func (m Model) updateMCPRemove(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	p := m.mcpPicker
	switch msg.String() {
	case "esc":
		p.mode = mcpMenuMode
		return m, nil
	case "up", "k":
		if p.listCursor > 0 {
			p.listCursor--
		}
	case "down", "j":
		if p.listCursor < len(p.servers)-1 {
			p.listCursor++
		}
	case "enter":
		if len(p.servers) > 0 {
			return commitMCPRemove(&m)
		}
	}
	return m, nil
}

func commitMCPAdd(m *Model) (Model, tea.Cmd) {
	p := m.mcpPicker
	name := strings.TrimSpace(p.addFields[mcpAddFieldName].Value())
	transport := mcpAddTransports[p.addTransport].Value

	if name == "" {
		p.addInputErr = "name is required"
		return *m, nil
	}
	if !config.MCPNameValid(name) {
		p.addInputErr = "name must be lowercase letters, digits, hyphens, underscores; start with a letter"
		return *m, nil
	}

	server := config.MCPServer{Name: name, Transport: transport}
	var args []string
	var command string
	cfg := loadConfigForCommand(*m)
	if transport == "" {
		command = strings.TrimSpace(p.addFields[mcpAddFieldCommand].Value())
		if command == "" {
			p.addInputErr = "command is required"
			return *m, nil
		}
		if argsStr := strings.TrimSpace(p.addFields[mcpAddFieldArgs].Value()); argsStr != "" {
			args = strings.Fields(argsStr)
		}
		server.Command = command
		server.Args = args
	} else {
		url := strings.TrimSpace(p.addFields[mcpAddFieldURL].Value())
		if url == "" {
			p.addInputErr = "URL is required"
			return *m, nil
		}
		policy := mcp.Policy{RequireTLS: cfg.MCP.RequireTLS, AllowedHosts: cfg.MCP.AllowedHosts}
		if err := policy.CheckURL(url); err != nil {
			p.addInputErr = err.Error()
			return *m, nil
		}
		server.URL = url
		if h := strings.TrimSpace(p.addFields[mcpAddFieldHeader].Value()); h != "" {
			headers, err := parseKeyValueFlags([]string{h})
			if err != nil {
				p.addInputErr = "header: " + err.Error()
				return *m, nil
			}
			if lit := mcp.LiteralCredentialHeaders(headers); len(lit) > 0 && p.addLiteralConfirmed != h {
				p.addLiteralConfirmed = h
				p.addInputErr = ""
				p.addWarn = fmt.Sprintf("%s holds a literal credential that would be saved in plaintext in config.toml. "+
					"Prefer an environment reference, e.g. %s=Bearer $MY_TOKEN. Press Enter again to save it anyway.",
					strings.Join(lit, ", "), lit[0])
				return *m, nil
			}
			server.Headers = headers
		}
	}

	for _, s := range cfg.MCPServers {
		if s.Name == name {
			p.addInputErr = fmt.Sprintf("server %q already exists", name)
			return *m, nil
		}
	}

	cfg.MCPServers = append(cfg.MCPServers, server)
	if err := writeConfig(cfg); err != nil {
		p.addInputErr = fmt.Sprintf("write config: %v", err)
		return *m, nil
	}

	m.mcpPickerOpen = false
	m.mcpPicker = nil

	target := server.URL
	if transport == "" {
		argsHint := ""
		if len(args) > 0 {
			argsHint = fmt.Sprintf(" %s", strings.Join(args, " "))
		}
		target = strings.TrimSpace(command + argsHint)
	}
	m.appendLine(styleAuto.Render(SysMsg(SysSuccess, "mcp", "added", name, target)))

	mgr := m.mcpManager
	if mgr == nil {
		m.appendLine(styleAuto.Render(SysMsg(SysState, "mcp", "restart yottacode", "to start this server")))
		return *m, nil
	}

	// Start the server OFF the Update goroutine: mgr.Add + ListTools can
	// block up to the 30s start timeout on a slow/hung server, which would
	// otherwise freeze the entire TUI right after the user pressed Enter.
	// registry.Register is mutex-guarded, so registering from the command
	// goroutine can't race the agent goroutine's reads.
	m.appendLine(styleAuto.Render(SysMsg(SysProgress, "mcp", "starting server")))
	return *m, startMCPServerCmd(mgr, server, m.cfg.Registry)
}

// mcpServerStartedMsg carries the result lines from an off-thread MCP
// server start back to the Update goroutine for rendering.
type mcpServerStartedMsg struct {
	lines []string
}

// startMCPServerCmd starts an MCP server, lists its tools, and registers
// them — all in a tea.Cmd goroutine so a slow server doesn't freeze the
// UI. Returns the lines to append once it completes.
func startMCPServerCmd(mgr *mcp.Manager, server config.MCPServer, registry *agent.Registry) tea.Cmd {
	name := server.Name
	return func() tea.Msg {
		startCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		result, err := mgr.Add(startCtx, server)
		if err != nil {
			_ = mgr.Remove(startCtx, name)
			result, err = mgr.Add(startCtx, server)
		}
		if err != nil {
			return mcpServerStartedMsg{lines: []string{SysMsg(SysFailure, "mcp", "failed to start", name, err.Error())}}
		}
		if result.Err != nil {
			return mcpServerStartedMsg{lines: []string{
				SysMsg(SysFailure, "mcp", "failed to start", name, result.Err.Error()),
				SysMsg(SysState, "mcp", "check logs", "/mcp logs "+name),
			}}
		}
		fresh := mgr.Client(name)
		tools, err := fresh.ListTools(startCtx)
		if err != nil {
			return mcpServerStartedMsg{lines: []string{SysMsg(SysFailure, "mcp", "list tools", name, err.Error())}}
		}
		if registry != nil {
			for _, td := range tools {
				registry.Register(&agent.MCPTool{
					Server:      name,
					ToolName:    td.Name,
					Desc:        td.Description,
					InputSchema: td.InputSchema,
					ReadOnly:    td.ReadOnlyHint,
					Client:      fresh,
				})
			}
		}
		return mcpServerStartedMsg{lines: []string{SysMsg(SysSuccess, "mcp", "started", name, fmt.Sprintf("%d tools registered", len(tools)))}}
	}
}

func commitMCPRemove(m *Model) (Model, tea.Cmd) {
	p := m.mcpPicker
	if p.listCursor >= len(p.servers) {
		return *m, nil
	}
	name := p.servers[p.listCursor].Name

	cfg := loadConfigForCommand(*m)
	found := -1
	for i, s := range cfg.MCPServers {
		if s.Name == name {
			found = i
			break
		}
	}
	if found < 0 {
		m.appendLine(styleError.Render(fmt.Sprintf("no MCP server named %q in config.toml", name)))
		m.mcpPickerOpen = false
		m.mcpPicker = nil
		return *m, nil
	}

	cfg.MCPServers = append(cfg.MCPServers[:found], cfg.MCPServers[found+1:]...)
	if err := writeConfig(cfg); err != nil {
		m.appendLine(styleError.Render(fmt.Sprintf("failed to write config: %v", err)))
		m.mcpPickerOpen = false
		m.mcpPicker = nil
		return *m, nil
	}

	m.mcpPickerOpen = false
	m.mcpPicker = nil
	m.appendLine(styleAuto.Render(SysMsg(SysSuccess, "mcp", "removed", name)))
	stopMCPServer(m, name)
	return *m, nil
}

// --- renderers ---------------------------------------------------------------

func renderMCPPicker(p *mcpPickerState, width int) string {
	var body string
	switch p.mode {
	case mcpMenuMode:
		body = renderMCPMenu(p, width)
	case mcpListMode:
		body = renderMCPServerList(p, "MCP servers", false, width)
	case mcpAddMode:
		body = renderMCPAddForm(p, width)
	case mcpRemoveMode:
		body = renderMCPServerList(p, "Remove MCP server", true, width)
	case mcpLogsMode:
		body = renderMCPServerList(p, "View server logs", false, width)
	default:
		body = styleEmpty.Render("(unknown picker state)")
	}
	footerText := "enter confirm · esc back · up/down navigate"
	if p.mode == mcpAddMode {
		footerText = "enter save · tab/shift+tab switch fields · esc back"
	}
	footer := styleFooter.Render(footerText)
	return body + "\n\n" + footer
}

func renderMCPMenu(p *mcpPickerState, width int) string {
	var b strings.Builder
	b.WriteString(renderMenuHeader("MCP servers",
		"Manage Model Context Protocol server lifecycle.", width))
	b.WriteString("\n")
	for i, item := range p.menuItems {
		b.WriteString(renderMenuItem(menuItemOpts{
			Number:     i + 1,
			Label:      item.Label,
			LabelWidth: 10,
			Desc:       item.Subtitle,
			Cursor:     i == p.menuCursor,
			MaxWidth:   width,
		}))
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func renderMCPServerList(p *mcpPickerState, title string, isRemove bool, width int) string {
	var b strings.Builder
	desc := "View server status and tool counts. Press Enter to view logs."
	if isRemove {
		desc = "Select a server to remove from config.toml."
	}
	b.WriteString(renderMenuHeader(title, desc, width))
	b.WriteString("\n")
	if len(p.servers) == 0 {
		b.WriteString(styleEmpty.Render("  no MCP servers configured"))
		return b.String()
	}
	for i, srv := range p.servers {
		var detail string
		switch srv.Status {
		case "running":
			detail = styleMCPOK.Render("running") + "  " + styleMCPMeta.Render(fmt.Sprintf("%d tools", srv.ToolCount))
		case "failed":
			detail = styleMCPFail.Render("failed") + "  " + styleMCPFail.Render(srv.Error)
		case "starting...":
			detail = styleMCPMeta.Render("starting...")
		case "disabled":
			detail = styleMCPMeta.Render("disabled")
		default:
			detail = styleMCPMeta.Render(srv.Status)
		}
		b.WriteString(renderMenuItem(menuItemOpts{
			Label:      srv.Name,
			LabelWidth: 20,
			Desc:       detail,
			Cursor:     i == p.listCursor,
			MaxWidth:   width,
		}))
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func renderMCPAddForm(p *mcpPickerState, width int) string {
	var b strings.Builder
	b.WriteString(renderMenuHeader("Add MCP server",
		"Fill in the fields and press Enter to save. The server starts immediately.", width))
	b.WriteString("\n")

	if p.addInputErr != "" {
		b.WriteString(styleMCPFail.Render("  error: " + p.addInputErr))
		b.WriteString("\n\n")
	}
	if p.addWarn != "" {
		b.WriteString(lipgloss.NewStyle().Foreground(colorWarning).Render("  warning: " + p.addWarn))
		b.WriteString("\n\n")
	}

	fieldWidth := width - 22
	if fieldWidth < 20 {
		fieldWidth = 20
	}
	for i, row := range p.mcpAddRows() {
		cursor := "  "
		if i == p.addFocused {
			cursor = "❯ "
		}
		if row == mcpAddRowType {
			b.WriteString(cursor + fmt.Sprintf("%-10s", "Type") + " " + renderMCPAddTransport(p, i == p.addFocused))
			b.WriteString("\n")
			continue
		}
		field := p.addFields[row]
		field.SetWidth(fieldWidth)
		p.addFields[row] = field
		label := fmt.Sprintf("%-10s", p.addLabels[row])
		b.WriteString(cursor + label + " " + field.View())
		b.WriteString("\n")
	}
	if mcpAddTransports[p.addTransport].Value != "" {
		if unset := mcp.UnsetEnvRefs(p.addFields[mcpAddFieldHeader].Value()); len(unset) > 0 {
			refs := make([]string, len(unset))
			for i, v := range unset {
				refs[i] = "$" + v
			}
			b.WriteString("\n" + lipgloss.NewStyle().Foreground(colorWarning).Render(
				"  note: "+strings.Join(refs, ", ")+" not set in this shell — export it and restart yottacode, or the server will reject the request"))
			b.WriteString("\n")
		}
	}
	if i := p.addFocused; i >= 0 && i < len(p.mcpAddRows()) && p.mcpAddRows()[i] == mcpAddRowType {
		b.WriteString("\n" + styleMCPMeta.Render("  left/right: choose local or remote server"))
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// renderMCPAddTransport draws the transport choices inline, highlighting
// the selected one.
func renderMCPAddTransport(p *mcpPickerState, focused bool) string {
	parts := make([]string, len(mcpAddTransports))
	for i, t := range mcpAddTransports {
		switch {
		case i == p.addTransport && focused:
			parts[i] = styleMCPOK.Bold(true).Render("[" + t.Label + "]")
		case i == p.addTransport:
			parts[i] = styleMCPName.Render("[" + t.Label + "]")
		default:
			parts[i] = styleMCPMeta.Render(" " + t.Label + " ")
		}
	}
	return strings.Join(parts, " ")
}
