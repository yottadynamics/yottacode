package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/yottadynamics/yottacode/internal/config"
	"github.com/yottadynamics/yottacode/internal/mcp"
)

func TestMCPPicker_OpenShowsMenu(t *testing.T) {
	m := newTestModel(t)
	m.openMCPPicker()
	if !m.mcpPickerOpen {
		t.Fatal("expected mcpPickerOpen=true")
	}
	if m.mcpPicker == nil {
		t.Fatal("expected mcpPicker to be non-nil")
	}
	if m.mcpPicker.mode != mcpMenuMode {
		t.Errorf("mode = %d, want mcpMenuMode", m.mcpPicker.mode)
	}
	body := renderMCPPicker(m.mcpPicker, 80)
	if !strings.Contains(body, "List") || !strings.Contains(body, "Add") || !strings.Contains(body, "Remove") {
		t.Errorf("menu should show List/Add/Remove; got %q", body)
	}
}

func TestMCPPicker_EscClosesMenu(t *testing.T) {
	m := newTestModel(t)
	m.openMCPPicker()
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.mcpPickerOpen {
		t.Error("Esc on menu should close picker")
	}
}

func TestMCPPicker_NavigateMenu(t *testing.T) {
	m := newTestModel(t)
	m.openMCPPicker()
	if m.mcpPicker.menuCursor != 0 {
		t.Fatalf("initial cursor = %d, want 0", m.mcpPicker.menuCursor)
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyDown})
	if m.mcpPicker.menuCursor != 1 {
		t.Errorf("after down, cursor = %d, want 1", m.mcpPicker.menuCursor)
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyUp})
	if m.mcpPicker.menuCursor != 0 {
		t.Errorf("after up, cursor = %d, want 0", m.mcpPicker.menuCursor)
	}
}

func TestMCPPicker_EnterOnListOpensListMode(t *testing.T) {
	m := newTestModel(t)
	m.openMCPPicker()
	// cursor=0 → List
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.mcpPicker.mode != mcpListMode {
		t.Errorf("mode = %d, want mcpListMode", m.mcpPicker.mode)
	}
}

func TestMCPPicker_EnterOnAddOpensAddMode(t *testing.T) {
	m := newTestModel(t)
	m.openMCPPicker()
	// Navigate to Add (index 1)
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.mcpPicker.mode != mcpAddMode {
		t.Errorf("mode = %d, want mcpAddMode", m.mcpPicker.mode)
	}
	if len(m.mcpPicker.addFields) != 5 {
		t.Errorf("expected 5 add fields (name, command, args, url, header), got %d", len(m.mcpPicker.addFields))
	}
	if got := len(m.mcpPicker.mcpAddRows()); got != 4 {
		t.Errorf("local form should show 4 rows (name, type, command, args), got %d", got)
	}
}

func TestMCPPicker_EscFromListReturnsToMenu(t *testing.T) {
	m := newTestModel(t)
	m.openMCPPicker()
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter}) // → list
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.mcpPicker.mode != mcpMenuMode {
		t.Errorf("Esc from list should return to menu; mode = %d", m.mcpPicker.mode)
	}
}

func TestMCPPicker_AddValidation(t *testing.T) {
	m := newTestModel(t)
	seedConfigTOML(t, "")
	m.openMCPPicker(mcpAddMode)

	// Empty name → error
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.mcpPicker == nil {
		t.Fatal("picker should still be open on validation error")
	}
	if m.mcpPicker.addInputErr == "" {
		t.Error("expected validation error for empty name")
	}
}

func TestMCPPicker_ListWithServers(t *testing.T) {
	m := newTestModel(t)
	mgr := mcp.NewManager([]config.MCPServer{
		{Name: "fake", Command: "/no/such/binary/yottacode-picker-test"},
	}, 0, mcp.Policy{})
	mgr.Start(t.Context())
	m.mcpManager = mgr

	m.openMCPPicker(mcpListMode)
	if len(m.mcpPicker.servers) != 1 {
		t.Fatalf("expected 1 server entry; got %d", len(m.mcpPicker.servers))
	}
	if m.mcpPicker.servers[0].Name != "fake" {
		t.Errorf("server name = %q, want fake", m.mcpPicker.servers[0].Name)
	}
	body := renderMCPPicker(m.mcpPicker, 80)
	if !strings.Contains(body, "fake") {
		t.Errorf("list should show server name; got %q", body)
	}
}

func TestMCPPicker_RemoveCommitsAndCloses(t *testing.T) {
	m := newTestModel(t)
	seedConfigTOML(t, `
[[mcp_servers]]
name    = "test-srv"
command = "echo"
`)
	m.openMCPPicker(mcpRemoveMode)
	if len(m.mcpPicker.servers) == 0 {
		t.Fatal("expected at least 1 server for removal")
	}
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.mcpPickerOpen {
		t.Error("picker should close after remove")
	}
	content := m.transcript.String()
	if !strings.Contains(content, "removed") {
		t.Errorf("should confirm removal; got %q", content)
	}
}

func TestSlash_MCPOpensPickerWithNoArgs(t *testing.T) {
	m := newTestModel(t)
	m, _ = typeAndEnter(t, m, "/mcp")
	if !m.mcpPickerOpen {
		t.Error("/mcp with no args should open the picker")
	}
}

func TestSlash_MCPListStillWorks(t *testing.T) {
	m := newTestModel(t)
	mgr := mcp.NewManager([]config.MCPServer{
		{Name: "fake", Command: "/no/such/binary/yottacode-picker-test"},
	}, 0, mcp.Policy{})
	mgr.Start(t.Context())
	m.mcpManager = mgr

	m, _ = typeAndEnter(t, m, "/mcp list")
	if m.mcpPickerOpen {
		t.Error("/mcp list should not open picker")
	}
	content := m.transcript.String()
	if !strings.Contains(content, "fake") {
		t.Errorf("/mcp list should show server; got %q", content)
	}
}

// openMCPRemoteAdd opens the add form and switches the Type row to the
// given transport the way a user does: tab to Type, then right-arrow.
func openMCPRemoteAdd(t *testing.T, m Model, presses int) Model {
	t.Helper()
	m.openMCPPicker(mcpAddMode)
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyTab})
	for i := 0; i < presses; i++ {
		m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyRight})
	}
	return m
}

func TestMCPPicker_AddTypeSelectorSwitchesRows(t *testing.T) {
	m := newTestModel(t)
	seedConfigTOML(t, "")
	m = openMCPRemoteAdd(t, m, 1)
	p := m.mcpPicker
	if got := mcpAddTransports[p.addTransport].Value; got != "http" {
		t.Fatalf("transport = %q, want http", got)
	}
	rows := p.mcpAddRows()
	want := []int{mcpAddFieldName, mcpAddRowType, mcpAddFieldURL, mcpAddFieldHeader}
	for i := range want {
		if rows[i] != want[i] {
			t.Fatalf("rows = %v, want %v", rows, want)
		}
	}
	body := renderMCPPicker(p, 100)
	if !strings.Contains(body, "URL") || strings.Contains(body, "Command") {
		t.Errorf("remote form should show URL and hide Command; got %q", body)
	}
	// left wraps back to local.
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyLeft})
	if mcpAddTransports[m.mcpPicker.addTransport].Value != "" {
		t.Error("left from http should return to local (stdio)")
	}
}

func TestMCPPicker_AddRemoteWritesHTTPServer(t *testing.T) {
	m := newTestModel(t)
	seedConfigTOML(t, "")
	m = openMCPRemoteAdd(t, m, 1)
	p := m.mcpPicker
	p.addFields[mcpAddFieldName].SetValue("github")
	p.addFields[mcpAddFieldURL].SetValue("https://api.githubcopilot.com/mcp/")
	p.addFields[mcpAddFieldHeader].SetValue("Authorization=Bearer $GITHUB_TOKEN")

	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.mcpPickerOpen {
		t.Fatalf("picker should close on success; err=%q", p.addInputErr)
	}
	var got *config.MCPServer
	cfg := loadConfigForCommand(m)
	for i := range cfg.MCPServers {
		if cfg.MCPServers[i].Name == "github" {
			got = &cfg.MCPServers[i]
		}
	}
	if got == nil {
		t.Fatal("github server not written to config")
	}
	if got.Transport != "http" || got.URL != "https://api.githubcopilot.com/mcp/" || got.Command != "" {
		t.Errorf("unexpected server: %+v", *got)
	}
	if got.Headers["Authorization"] != "Bearer $GITHUB_TOKEN" {
		t.Errorf("header not stored verbatim (with $VAR): %+v", got.Headers)
	}
}

func TestMCPPicker_AddRemoteValidation(t *testing.T) {
	cases := []struct {
		name, url, header, wantErr string
	}{
		{"missing url", "", "", "URL is required"},
		{"bad header", "https://example.com/mcp", "no-equals-sign", "header"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(t)
			seedConfigTOML(t, "")
			m = openMCPRemoteAdd(t, m, 1)
			p := m.mcpPicker
			p.addFields[mcpAddFieldName].SetValue("srv")
			p.addFields[mcpAddFieldURL].SetValue(tc.url)
			p.addFields[mcpAddFieldHeader].SetValue(tc.header)
			m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
			if m.mcpPicker == nil || !strings.Contains(m.mcpPicker.addInputErr, tc.wantErr) {
				t.Fatalf("addInputErr = %q, want it to contain %q", m.mcpPicker.addInputErr, tc.wantErr)
			}
			if n := len(loadConfigForCommand(m).MCPServers); n != 0 {
				t.Errorf("invalid input must not write config; %d servers", n)
			}
		})
	}
}

func TestMCPPicker_AddRemoteHonoursRequireTLS(t *testing.T) {
	m := newTestModel(t)
	seedConfigTOML(t, "[mcp]\nrequire_tls = true\n")
	m = openMCPRemoteAdd(t, m, 1)
	p := m.mcpPicker
	p.addFields[mcpAddFieldName].SetValue("insecure")
	p.addFields[mcpAddFieldURL].SetValue("http://example.com/mcp")
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.mcpPicker == nil || m.mcpPicker.addInputErr == "" {
		t.Fatal("plain http must be rejected under require_tls")
	}
}

func TestMCPPicker_AddLocalStillWorks(t *testing.T) {
	m := newTestModel(t)
	seedConfigTOML(t, "")
	m.openMCPPicker(mcpAddMode)
	p := m.mcpPicker
	p.addFields[mcpAddFieldName].SetValue("mem")
	p.addFields[mcpAddFieldCommand].SetValue("npx")
	p.addFields[mcpAddFieldArgs].SetValue("-y @modelcontextprotocol/server-memory")
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	cfg := loadConfigForCommand(m)
	if len(cfg.MCPServers) != 1 || cfg.MCPServers[0].Command != "npx" || len(cfg.MCPServers[0].Args) != 2 || cfg.MCPServers[0].Transport != "" {
		t.Fatalf("unexpected config: %+v", cfg.MCPServers)
	}
}
