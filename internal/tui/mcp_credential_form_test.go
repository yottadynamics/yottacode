package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestMCPPicker_LiteralCredentialNeedsSecondEnter(t *testing.T) {
	m := newTestModel(t)
	seedConfigTOML(t, "")
	m = openMCPRemoteAdd(t, m, 1)
	p := m.mcpPicker
	p.addFields[mcpAddFieldName].SetValue("srv")
	p.addFields[mcpAddFieldURL].SetValue("https://example.com/mcp")
	p.addFields[mcpAddFieldHeader].SetValue("Authorization=Bearer literal-secret-token")

	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.mcpPickerOpen {
		t.Fatal("first Enter must not save a literal credential")
	}
	if !strings.Contains(m.mcpPicker.addWarn, "plaintext") || !strings.Contains(m.mcpPicker.addWarn, "Authorization") {
		t.Errorf("warning should explain the plaintext risk; got %q", m.mcpPicker.addWarn)
	}
	if n := len(loadConfigForCommand(m).MCPServers); n != 0 {
		t.Fatalf("nothing should be written yet; %d servers", n)
	}
	if body := renderMCPPicker(m.mcpPicker, 140); !strings.Contains(body, "Press Enter again") {
		t.Errorf("form should render the warning; got %q", body)
	}

	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.mcpPickerOpen {
		t.Fatalf("second Enter should save; err=%q", m.mcpPicker.addInputErr)
	}
	if n := len(loadConfigForCommand(m).MCPServers); n != 1 {
		t.Errorf("expected the server saved after confirmation; got %d", n)
	}
}

func TestMCPPicker_ChangingLiteralHeaderReprompts(t *testing.T) {
	m := newTestModel(t)
	seedConfigTOML(t, "")
	m = openMCPRemoteAdd(t, m, 1)
	p := m.mcpPicker
	p.addFields[mcpAddFieldName].SetValue("srv")
	p.addFields[mcpAddFieldURL].SetValue("https://example.com/mcp")
	p.addFields[mcpAddFieldHeader].SetValue("Authorization=Bearer first-secret")
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})

	// A different literal after the warning must warn again, not slip through.
	m.mcpPicker.addFields[mcpAddFieldHeader].SetValue("Authorization=Bearer second-secret")
	m, _ = applyMsg(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.mcpPickerOpen {
		t.Fatal("a changed literal credential must be confirmed again")
	}
}

func TestSlash_MCPAddWarnsOnLiteralCredential(t *testing.T) {
	m := newTestModel(t)
	seedConfigTOML(t, "")
	m, _ = typeAndEnter(t, m, "/mcp add lit --transport http --url https://example.com/mcp --header Authorization=Bearer-literal123")
	if got := m.transcript.String(); !strings.Contains(got, "literal credential") {
		t.Errorf("slash add should warn about a literal credential; got %q", got)
	}
}

// The Type row is labelled by scheme, since remote servers are reached over
// https:// URLs.
func TestMCPPicker_AddTypeLabels(t *testing.T) {
	m := newTestModel(t)
	seedConfigTOML(t, "")
	m = openMCPRemoteAdd(t, m, 1)
	body := renderMCPPicker(m.mcpPicker, 120)
	if !strings.Contains(body, "remote (HTTPS)") {
		t.Errorf("Type row should offer remote (HTTPS); got %q", body)
	}
	if strings.Contains(body, "streamable HTTP") {
		t.Errorf("old label should be gone; got %q", body)
	}
	if strings.Contains(body, "Add from preset") {
		t.Errorf("preset entry should be gone; got %q", body)
	}
}

func TestMCPPicker_MenuHasNoPresetEntry(t *testing.T) {
	m := newTestModel(t)
	m.openMCPPicker()
	for _, item := range m.mcpPicker.menuItems {
		if strings.Contains(strings.ToLower(item.Label), "preset") {
			t.Errorf("menu should not offer presets; found %q", item.Label)
		}
	}
	if got := len(m.mcpPicker.menuItems); got != 4 {
		t.Errorf("menu = %d items, want 4 (List, Add, Remove, Logs)", got)
	}
}
