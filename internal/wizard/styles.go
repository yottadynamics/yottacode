package wizard

import (
	"image/color"

	"charm.land/bubbles/v2/textinput"
	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/compat"

	"github.com/yottadynamics/yottacode/internal/tui/themes"
)

// wizardStyles belongs to one wizard. Resolve adaptive colors locally rather
// than changing the chat TUI theme or compat.HasDarkBackground.
type wizardStyles struct {
	title, heading, hint, muted, dim, warn, err, ok, selected lipgloss.Style
	progress, optionSelected, border, path                    lipgloss.Style
	content, background, cursor                               color.Color
}

func newWizardStyles(p themes.Palette, dark bool) wizardStyles {
	pick := func(c compat.AdaptiveColor) color.Color {
		if dark {
			return c.Dark
		}
		return c.Light
	}
	fg := func(c compat.AdaptiveColor) lipgloss.Style {
		s := lipgloss.NewStyle()
		if !p.Monochrome {
			s = s.Foreground(pick(c))
		}
		return s
	}
	muted := fg(p.Content)
	// Dim is reserved for secondary details; keep reading text and keyboard
	// guidance at the palette's full contrast.
	s := wizardStyles{
		title:          fg(p.Success).Bold(true),
		heading:        fg(p.Accent).Bold(true),
		hint:           muted,
		muted:          muted,
		dim:            fg(p.Dim),
		warn:           fg(p.Warning).Bold(true),
		err:            fg(p.Error).Bold(true),
		ok:             fg(p.Success).Bold(true),
		selected:       fg(p.Accent).Bold(true),
		progress:       fg(p.Success),
		optionSelected: fg(p.Success).Reverse(true).Bold(true),
		border:         fg(p.Dim),
		path:           fg(p.Accent).Underline(true),
	}
	if !p.Monochrome {
		s.content, s.cursor = pick(p.Content), pick(p.Accent)
		if p.HasBackground {
			s.background = pick(p.Background)
		}
	}
	return s
}

func (s wizardStyles) inputStyles() textinput.Styles {
	state := textinput.StyleState{
		Text: lipgloss.NewStyle(), Prompt: s.selected, Placeholder: s.muted, Suggestion: s.dim,
	}
	return textinput.Styles{
		Focused: state,
		Blurred: state,
		Cursor:  textinput.CursorStyle{Color: s.cursor, Blink: true},
	}
}
