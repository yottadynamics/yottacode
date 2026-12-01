package tui

import (
	"fmt"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yottadynamics/yottacode/internal/memory"
)

func TestView_DisablesMouseBeforeConversationStarts(t *testing.T) {
	m := newTestModel(t)
	if got := m.View().MouseMode; got != 0 {
		t.Errorf("View().MouseMode = %v, want disabled before transcript exists", got)
	}
}

func TestView_EnablesWheelOnlyMouseForConversation(t *testing.T) {
	m := newTestModel(t)
	m.enteredConversation = true
	if got := m.View().MouseMode; got != tea.MouseModeCellMotion {
		t.Errorf("View().MouseMode = %v, want MouseModeCellMotion for wheel scrolling", got)
	}
}

func TestView_DoesNotEnableAllMotionForInteractiveSurfaces(t *testing.T) {
	m := newTestModel(t)
	m.enteredConversation = true
	m.cheatsheetOpen = true
	if got := m.View().MouseMode; got == tea.MouseModeAllMotion {
		t.Errorf("View().MouseMode = %v, want no all-motion mouse handling", got)
	}
}

// newSelectableTranscriptModel builds a model with real, multi-line transcript
// content and a known viewport size, ready for mouse-wheel scroll tests.
func newSelectableTranscriptModel(t *testing.T) Model {
	t.Helper()
	m := newTestModel(t)
	m.enteredConversation = true
	for i := range 50 {
		m.appendLine(fmt.Sprintf("history line %d", i))
	}
	m, _ = applyMsg(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	return m
}

func TestMouseWheel_ScrollsTranscript(t *testing.T) {
	m := newSelectableTranscriptModel(t)
	if !m.transcriptViewport.AtBottom() {
		t.Fatalf("test setup: expected the viewport to start at the bottom")
	}

	m, _ = applyMsg(m, tea.MouseWheelMsg{X: 2, Y: 0, Button: tea.MouseWheelUp})
	if m.transcriptViewport.AtBottom() {
		t.Error("wheel-up should scroll the transcript viewport away from the bottom")
	}

	m, _ = applyMsg(m, tea.MouseWheelMsg{X: 2, Y: 0, Button: tea.MouseWheelDown})
	m, _ = applyMsg(m, tea.MouseWheelMsg{X: 2, Y: 0, Button: tea.MouseWheelDown})
	if !m.transcriptViewport.AtBottom() {
		t.Error("wheel-down should return the transcript viewport to the bottom")
	}
}

func TestMouseWheel_ScrollsTranscriptWhilePopupOpen(t *testing.T) {
	m := newSelectableTranscriptModel(t)
	m.cheatsheetOpen = true

	m, _ = applyMsg(m, tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.transcriptViewport.AtBottom() {
		t.Error("wheel scroll should still move transcript while a popup is open")
	}
	if !m.cheatsheetOpen {
		t.Error("wheel scrolling should not close popups")
	}
}

func TestMouseWheel_ScrollsMemoryBrowseWindow(t *testing.T) {
	m := newMemoryTestModel(t)
	m.memoryPicker = &memoryPickerState{mode: memoryBrowseMode, entries: make([]memory.MemoryEntry, 12)}
	m.memoryPickerOpen = true
	setBrowseVisible(&m, 3)
	box := popupBox(renderMemoryPicker(m.memoryPicker, m.popupWidth()))
	ox, oy := m.popupOrigin(box)
	m, _ = applyMsg(m, tea.MouseWheelMsg{X: ox + 2, Y: oy + 2, Button: tea.MouseWheelDown})
	if m.memoryPicker.entryCursor != 3 || m.memoryPicker.browseOffset != 1 {
		t.Fatalf("wheel-down cursor/window = %d/%d, want 3/1", m.memoryPicker.entryCursor, m.memoryPicker.browseOffset)
	}
	box = popupBox(renderMemoryPicker(m.memoryPicker, m.popupWidth()))
	ox, oy = m.popupOrigin(box)
	m, _ = applyMsg(m, tea.MouseWheelMsg{X: ox + 2, Y: oy + 2, Button: tea.MouseWheelUp})
	if m.memoryPicker.entryCursor != 0 || m.memoryPicker.browseOffset != 0 {
		t.Fatalf("wheel-up cursor/window = %d/%d, want 0/0", m.memoryPicker.entryCursor, m.memoryPicker.browseOffset)
	}
}

func TestMouseWheel_NoopBeforeFirstMessage(t *testing.T) {
	m := newTestModel(t)
	if m.enteredConversation {
		t.Fatal("test setup: fresh model should still be on the launch hero")
	}

	m, _ = applyMsg(m, tea.MouseWheelMsg{Button: tea.MouseWheelUp})
}
