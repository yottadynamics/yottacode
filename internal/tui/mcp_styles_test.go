package tui

import (
	"testing"

	"charm.land/lipgloss/v2"
)

// Regression: the /mcp status styles were package-level vars initialised
// before buildStyles ran, so they captured the pre-theme zero color and
// rendered unreadable black text (e.g. "running  46 tools" in the list).
func TestMCPStylesTrackActiveTheme(t *testing.T) {
	cases := []struct {
		name  string
		style lipgloss.Style
		want  lipgloss.Style
	}{
		{"header", styleMCPHeader, lipgloss.NewStyle().Foreground(colorAccent).Bold(true)},
		{"name", styleMCPName, lipgloss.NewStyle().Foreground(colorContent).Bold(true)},
		{"ok", styleMCPOK, lipgloss.NewStyle().Foreground(colorSuccess)},
		{"fail", styleMCPFail, lipgloss.NewStyle().Foreground(colorError)},
		{"meta", styleMCPMeta, lipgloss.NewStyle().Foreground(colorMuted)},
	}
	for _, tc := range cases {
		if got, want := tc.style.Render("x"), tc.want.Render("x"); got != want {
			t.Errorf("styleMCP%s renders %q, want %q (stale pre-theme color?)", tc.name, got, want)
		}
	}
}
