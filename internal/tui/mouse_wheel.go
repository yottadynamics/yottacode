package tui

import (
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const popupMouseWheelLines = 3

// handlePopupWheel scrolls the long ordinary approval preview without changing
// the pending keyboard-only decision.
func (m Model) handlePopupWheel(msg tea.MouseWheelMsg) (Model, bool) {
	if !m.ordinaryApproval() {
		return m, false
	}
	if msg.Button != tea.MouseWheelUp && msg.Button != tea.MouseWheelDown {
		return m, false
	}
	lay := m.approvalLayout()
	width, height := lay.innerW+4, lay.rows // labeled box includes four border/padding cells
	if lay.fallback {
		width, height = 0, len(lay.decision)
		for _, row := range lay.decision {
			width = max(width, ansi.StringWidth(row))
		}
	}
	ox, oy := m.centeredPopupOrigin(width, height)
	if msg.X < ox || msg.X >= ox+width || msg.Y < oy || msg.Y >= oy+height {
		return m, false
	}
	delta := popupMouseWheelLines
	if msg.Button == tea.MouseWheelUp {
		delta = -delta
	}
	m.approvalScrollOffset = max(0, min(m.approvalScrollOffset+delta, lay.maxScrollOffset()))
	return m, true
}

// handleMouseWheel keeps the three intentional wheel surfaces small and
// explicit: approval previews, memory browsing, and the transcript viewport.
func (m Model) handleMouseWheel(msg tea.MouseWheelMsg) (Model, tea.Cmd) {
	var handled bool
	m, handled = m.handlePopupWheel(msg)
	if handled {
		return m, nil
	}
	if m.memoryPickerOpen && m.memoryPicker != nil && m.memoryPicker.mode == memoryBrowseMode {
		if msg.Button != tea.MouseWheelUp && msg.Button != tea.MouseWheelDown {
			return m, nil
		}
		box := popupBox(renderMemoryPicker(m.memoryPicker, m.popupWidth()))
		ox, oy := m.popupOrigin(box)
		if msg.X < ox || msg.X >= ox+lipgloss.Width(box) || msg.Y < oy || msg.Y >= oy+lipgloss.Height(box) {
			return m, nil
		}
		step := 1
		if msg.Button == tea.MouseWheelUp {
			step = -1
		}
		m.memoryPicker.entryCursor += step * max(1, m.memoryPicker.browseVisible)
		m.clampMemoryBrowseCursor()
		return m, nil
	}
	if !m.enteredConversation {
		return m, nil
	}
	switch msg.Button {
	case tea.MouseWheelUp, tea.MouseWheelDown:
		var cmd tea.Cmd
		m.transcriptViewport, cmd = m.transcriptViewport.Update(msg)
		m.updateTranscriptFollowIntent()
		return m, cmd
	default:
		return m, nil
	}
}

// popupOpen reports overlays that intercept keyboard input.
// It remains separate from wheel routing, which has its own supported surfaces.
func (m Model) popupOpen() bool {
	return m.anyOverlayOpen() || m.awaitingApproval || m.awaitingPathTrust || m.awaitingQuestion || m.loopExitConfirmOpen
}
