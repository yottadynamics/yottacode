package wizard

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/yottadynamics/yottacode/internal/catalog"
	"github.com/yottadynamics/yottacode/internal/config"
)

// TestView_NarrowTerminalNoLineWrap renders every step at several
// terminal widths and asserts that no single output line exceeds
// the budget. The bug class this guards against is "long styled
// segments wrap at terminal width, stacking the rest of the screen
// vertically" — what the user reported as 'all the rows expand in
// one column' on resize.
//
// We measure visible width by stripping ANSI escapes; a 100-char
// styled string with color codes can have ~15 visible chars but
// len() == 100, so the naive byte/rune comparison would be a
// false-positive minefield.
func TestView_NarrowTerminalNoLineWrap(t *testing.T) {
	widths := []int{1, 20, 40, 60, 80, 120}

	steps := []struct {
		name string
		step stepID
	}{
		{"welcome", stepWelcome},
		{"providers", stepProviders},
		{"configure", stepConfigure},
		{"active", stepActive},
		{"router", stepRouter},
		{"memory search", stepMemorySearch},
		{"review", stepReview},
	}

	for _, width := range widths {
		for _, s := range steps {
			t.Run(fmt.Sprintf("w%d/%s", width, s.name), func(t *testing.T) {
				m := resizeWizard(newLayoutTestWizard(t), width, 24)
				// inputs are pre-built for every catalog entry by the
				// constructor; the test just marks a couple as
				// configured-with-model so activeChoices / Review have
				// content to render.
				anthIdx := catalogIndex("anthropic")
				customIdx := catalogIndex("custom")
				m.inputs[anthIdx].chosenModel = "claude-sonnet-4-6"
				m.inputs[anthIdx].configured = true
				m.inputs[customIdx].chosenModel = "test-model"
				m.inputs[customIdx].configured = true
				m.configIdx = customIdx
				m.inputs[customIdx].field = 2
				m.finalPlan = m.assemblePlan()
				m.step = s.step
				m.err = nil

				out := m.View().Content
				for i, line := range splitLines(out) {
					if vw := lipglossVisibleWidth(line); vw > width {
						t.Errorf("w=%d step=%s line %d width=%d exceeds budget=%d\n  line: %q",
							width, s.name, i, vw, width, line)
					}
				}
			})
		}
	}
}

// catalogIndex looks up the index of a catalog entry by name. Tests
// pre-fill m.inputs slots by index (the constructor builds one slot
// per entry, in Catalog order), so this helper keeps tests resilient
// to catalog reordering.
func catalogIndex(name string) int {
	for i, e := range Catalog {
		if e.Name == name {
			return i
		}
	}
	return -1
}

// splitLines splits a multi-line string on '\n' without dropping
// the trailing empty record (ranged loops in tests appreciate the
// one-line-per-iteration shape).
func splitLines(s string) []string {
	out := []string{}
	cur := ""
	for _, r := range s {
		if r == '\n' {
			out = append(out, cur)
			cur = ""
			continue
		}
		cur += string(r)
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

// lipglossVisibleWidth measures rendered width skipping ANSI
// escapes — same job lipgloss.Width does, but avoiding a direct
// dependency at test scope (the import is already at file scope
// in steps.go).
func lipglossVisibleWidth(s string) int {
	// We import lipgloss in steps.go; the test file shares the
	// package, so we can reach it via the package binding indirectly
	// through any symbol that uses it. Simpler: re-implement the
	// strip ourselves — ANSI escape sequences are ESC[...m. Strip
	// those, count runes.
	var b []rune
	in := []rune(s)
	for i := 0; i < len(in); i++ {
		if in[i] == 0x1b && i+1 < len(in) && in[i+1] == '[' {
			// Skip until 'm' or other letter terminator.
			for i+1 < len(in) {
				i++
				r := in[i]
				if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
					break
				}
			}
			continue
		}
		b = append(b, in[i])
	}
	return len(b)
}

// TestUpdate_WindowSizeMsg_ResizesInputs verifies the per-provider
// textinputs get their Width updated when WindowSizeMsg arrives.
// Without this, a resize from narrow → wide leaves stale tiny
// input boxes; wide → narrow leaves boxes that overflow the
// terminal. Either looks broken.
func TestUpdate_WindowSizeMsg_ResizesInputs(t *testing.T) {
	m := newLayoutTestWizard(t)
	in := catalogIndex("custom")
	if m.inputs[in].customModel.Width() != 48 {
		t.Fatal("unexpected width before the first resize")
	}
	m = resizeWizard(m, 32, 20)
	for _, width := range []int{m.inputs[in].key.Width(), m.inputs[in].baseURL.Width(), m.inputs[in].project.Width(), m.inputs[in].customModel.Width()} {
		if width != 18 {
			t.Errorf("narrow input width = %d, want 18", width)
		}
	}
	m = resizeWizard(m, 120, 40)
	for _, width := range []int{m.inputs[in].key.Width(), m.inputs[in].baseURL.Width(), m.inputs[in].project.Width(), m.inputs[in].customModel.Width()} {
		if width != 48 {
			t.Errorf("wide input width = %d, want 48", width)
		}
	}
}

// TestFocusActiveConfigField_FreeFormModel guards against the bug
// where the model textinput on a free-form provider (custom,
// nvidia-nim, ollama) was never Focus()'d, so bubbles/textinput's
// Update silently dropped every keystroke. The screenshot fixture
// for that bug showed "Configure custom (2/2)" with the user unable
// to type a model tag.
func TestFocusActiveConfigField_FreeFormModel(t *testing.T) {
	custom := *FindCatalogEntry("custom")
	m := newWizardModel(context.Background(), Options{})
	m.inputs = []providerInputs{m.newProviderInputs(custom)}
	m.configIdx = 0
	m.inputs[0].field = 2 // model field

	// Custom needs its base URL set before model becomes the active
	// field — otherwise fieldKind for field=2 still returns "model"
	// but our regression target is the focus call. Set it directly.
	m.inputs[0].baseURL.SetValue("https://example.test/v1")

	cmd := m.focusActiveConfigField()
	if cmd == nil {
		t.Fatalf("expected focus cmd (cursor blink) for free-form model field, got nil")
	}
	if !m.inputs[0].customModel.Focused() {
		t.Errorf("customModel should be focused for free-form provider; was not")
	}
	if m.inputs[0].key.Focused() || m.inputs[0].baseURL.Focused() {
		t.Errorf("only customModel should be focused; got key=%v baseURL=%v",
			m.inputs[0].key.Focused(), m.inputs[0].baseURL.Focused())
	}
}

// TestFocusActiveConfigField_CuratedPicker verifies the inverse of
// the free-form case: when the wizard is rendering a curated picker
// (anthropic/openai/gemini with a populated catalog), no textinput
// should be focused on field=2 — selection is via arrow keys.
// Returning nil here is correct: there's no input to blink.
//
// Synthesizes a populated curatedModels slice directly rather than
// depending on the embedded catalog (which is empty by default in
// CI; refresh requires API keys).
func TestFocusActiveConfigField_CuratedPicker(t *testing.T) {
	anthropic := *FindCatalogEntry("anthropic")
	m := newWizardModel(context.Background(), Options{})
	in := m.newProviderInputs(anthropic)
	// Inject a synthetic curated list so the picker code path is
	// exercised even when catalog.gen.json hasn't been refreshed.
	in.curatedModels = []catalog.Model{
		{ID: "model-a", DisplayName: "Model A", Provider: "anthropic"},
		{ID: "model-b", DisplayName: "Model B", Provider: "anthropic"},
	}
	m.inputs = []providerInputs{in}
	m.configIdx = 0
	m.inputs[0].field = 2 // model field

	cmd := m.focusActiveConfigField()
	if cmd != nil {
		t.Errorf("curated picker should not return a focus cmd on model field; got %v", cmd)
	}
	if m.inputs[0].customModel.Focused() {
		t.Errorf("customModel must NOT be focused for curated picker; selection is via arrow keys")
	}
}

// TestNewProviderInputs_GeminiCuratedPickerMergesModelsDev verifies
// the wizard's configure step sources Gemini's default-model picker
// from the curated catalog — embedded catalog.gen.json plus the
// models.dev merge — not the raw embedded list. The first entry also
// becomes the pre-selected default, same as the other curated kinds.
func TestNewProviderInputs_GeminiCuratedPickerMergesModelsDev(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	gem := *FindCatalogEntry("gemini")
	m := newWizardModel(context.Background(), Options{})
	in := m.newProviderInputs(gem)
	if len(in.curatedModels) == 0 {
		t.Fatalf("gemini configure step should offer the curated model picker")
	}
	embedded := map[string]bool{}
	for _, mm := range catalog.Get("gemini") {
		embedded[mm.ID] = true
	}
	extra := 0
	for _, mm := range in.curatedModels {
		if !embedded[mm.ID] {
			extra++
		}
	}
	if extra == 0 {
		t.Errorf("picker should include models.dev-merged gemini models beyond the embedded catalog (%d entries)",
			len(in.curatedModels))
	}
	if in.chosenModel != in.curatedModels[0].ID {
		t.Errorf("chosenModel = %q, want first picker entry %q", in.chosenModel, in.curatedModels[0].ID)
	}
}

// TestUpdateConfigure_DownArrowDrivesCuratedPicker is a regression
// test for the scroll bug where Down/Up keystrokes were intercepted
// at the top of updateConfigure for field navigation (key → baseURL
// → model) and never reached the curated picker — leaving the user
// unable to scroll past the first model. The fix routes Down/Up to
// the modelCursor when curatedPickerActive; Tab/Shift+Tab keep the
// field-switching role so the user can still jump back to key.
func TestUpdateConfigure_DownArrowDrivesCuratedPicker(t *testing.T) {
	anthropic := *FindCatalogEntry("anthropic")
	m := newWizardModel(context.Background(), Options{})
	in := m.newProviderInputs(anthropic)
	in.curatedModels = []catalog.Model{
		{ID: "a", Provider: "anthropic"},
		{ID: "b", Provider: "anthropic"},
		{ID: "c", Provider: "anthropic"},
	}
	in.envHas = true // skip key field so we land on model directly
	in.field = 2
	m.inputs = []providerInputs{in}
	m.configIdx = 0
	m.step = stepConfigure

	// Down should advance the cursor, NOT switch wizard fields.
	updated, _ := m.updateConfigure(tea.KeyPressMsg{Code: tea.KeyDown})
	wm := updated.(wizardModel)
	if wm.inputs[0].modelCursor != 1 {
		t.Errorf("Down: modelCursor = %d, want 1", wm.inputs[0].modelCursor)
	}
	if wm.inputs[0].field != 2 {
		t.Errorf("Down should not change field; got %d, want 2", wm.inputs[0].field)
	}
	// Down again → 2, then bounded at last entry.
	updated, _ = wm.updateConfigure(tea.KeyPressMsg{Code: tea.KeyDown})
	wm = updated.(wizardModel)
	updated, _ = wm.updateConfigure(tea.KeyPressMsg{Code: tea.KeyDown})
	wm = updated.(wizardModel)
	if wm.inputs[0].modelCursor != 2 {
		t.Errorf("Down should bound at last entry; got %d, want 2", wm.inputs[0].modelCursor)
	}
	// Up retreats.
	updated, _ = wm.updateConfigure(tea.KeyPressMsg{Code: tea.KeyUp})
	wm = updated.(wizardModel)
	if wm.inputs[0].modelCursor != 1 {
		t.Errorf("Up: modelCursor = %d, want 1", wm.inputs[0].modelCursor)
	}
	// Tab still switches fields (so the user isn't trapped on the
	// model row when they want to revisit the key).
	updated, _ = wm.updateConfigure(tea.KeyPressMsg{Code: tea.KeyTab})
	wm = updated.(wizardModel)
	if wm.inputs[0].field == 2 {
		t.Errorf("Tab should advance field past 2; stayed at %d", wm.inputs[0].field)
	}
}

// TestUpdate_PasteFillsFocusedConfigureField is a regression test for
// the bubbletea v2 migration: v2 delivers bracketed pastes as their
// own tea.PasteMsg instead of folding them into KeyPressMsg like v1's
// Paste-flagged runes, and wizardModel.Update never grew a case for
// it — so pasting an API key into `yottacode setup` was silently
// dropped. Routes the paste through the top-level Update (not
// updateConfigurePaste directly) to exercise the actual dispatch.
func TestUpdate_PasteFillsFocusedConfigureField(t *testing.T) {
	anthropic := *FindCatalogEntry("anthropic")
	m := newWizardModel(context.Background(), Options{})
	in := m.newProviderInputs(anthropic)
	in.field = 0 // key field
	m.inputs = []providerInputs{in}
	m.configIdx = 0
	m.step = stepConfigure
	m.focusActiveConfigField()

	updated, _ := m.Update(tea.PasteMsg{Content: "sk-pasted-secret"})
	wm := updated.(wizardModel)
	if got := wm.inputs[0].key.Value(); got != "sk-pasted-secret" {
		t.Fatalf("paste should fill the focused key field; got %q", got)
	}
}

// TestUpdateConfigure_OllamaDetectedModelsUsePicker verifies that a
// reachable Ollama instance with detected models gets the same picker
// UX as curated providers instead of a text box plus passive
// "installed:" hint. Arrow keys move through the detected local
// models, and Enter commits the highlighted model.
func TestUpdateConfigure_OllamaDetectedModelsUsePicker(t *testing.T) {
	ollama := *FindCatalogEntry("ollama")
	m := newWizardModel(context.Background(), Options{})
	m.ollamaProbe = OllamaProbeResult{
		Reachable: true,
		BaseURL:   "http://localhost:11434",
		Models:    []string{"all-minilm:latest", "qwen3.5:latest", "qwen3.5:9b"},
	}
	in := m.newProviderInputs(ollama)
	if in.chosenModel != "qwen3.5:latest" || in.customModel.Value() != in.chosenModel {
		t.Fatalf("first chat model should be prefilled, got %q", in.chosenModel)
	}
	in.field = 2
	m.inputs = []providerInputs{in}
	m.configIdx = 0
	m.step = stepConfigure

	out := stripANSI(m.viewConfigure().String())
	if strings.Contains(out, "all-minilm:latest") || !strings.Contains(out, "qwen3.5:latest") || !strings.Contains(out, "qwen3.5:9b") {
		t.Fatalf("Ollama picker should list only detected chat models; got:\n%s", out)
	}
	if strings.Contains(out, "installed:") {
		t.Fatalf("Ollama detected models should be picker rows, not an installed hint; got:\n%s", out)
	}
	if m.focusActiveConfigField() != nil {
		t.Fatalf("Ollama picker should not focus the free-form model input")
	}

	updated, _ := m.updateConfigure(tea.KeyPressMsg{Code: tea.KeyDown})
	wm := updated.(wizardModel)
	if wm.inputs[0].modelCursor != 1 {
		t.Fatalf("Down should select the second Ollama model; got cursor %d", wm.inputs[0].modelCursor)
	}
	updated, _ = wm.updateConfigure(tea.KeyPressMsg{Code: tea.KeyEnter})
	wm = updated.(wizardModel)
	if wm.inputs[0].chosenModel != "qwen3.5:9b" {
		t.Errorf("Enter should commit highlighted Ollama model; got %q", wm.inputs[0].chosenModel)
	}
}

// TestFocusActiveConfigField_SecondProviderFreeForm replays the
// reported bug: first provider non-free-form (anthropic), second
// free-form (custom). After advancing configIdx, the customModel
// of provider #2 must be focused — not provider #1's, and not
// nothing.
func TestFocusActiveConfigField_SecondProviderFreeForm(t *testing.T) {
	anth := *FindCatalogEntry("anthropic")
	custom := *FindCatalogEntry("custom")
	m := newWizardModel(context.Background(), Options{})
	m.inputs = []providerInputs{
		m.newProviderInputs(anth),
		m.newProviderInputs(custom),
	}
	// User advanced past anthropic; now on provider #2, model field.
	m.configIdx = 1
	m.inputs[1].field = 2

	cmd := m.focusActiveConfigField()
	if cmd == nil {
		t.Fatalf("expected focus cmd for second provider's free-form model; got nil")
	}
	if !m.inputs[1].customModel.Focused() {
		t.Errorf("provider #2 customModel should be focused; bug regression")
	}
	if m.inputs[0].customModel.Focused() {
		t.Errorf("provider #1 customModel should NOT be focused; configIdx=1 means focus is on #2")
	}
}

// TestInputWidthFor checks that fields are sized to the panel, not the terminal.
func TestInputWidthFor(t *testing.T) {
	tests := []struct {
		name string
		in   int
		want int
	}{
		{"unset (pre-WindowSizeMsg)", 0, 48},
		{"very narrow", 24, 16},
		{"compact", 28, 18},
		{"narrow", 40, 26},
		{"common 80 col", 80, 48},
		{"wide", 100, 48},
		{"ultra-wide", 200, 48},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := inputWidthFor(tc.in); got != tc.want {
				t.Errorf("inputWidthFor(%d) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}
}

// TestTruncate guards the ellipsis edge cases — short strings
// passthrough, long strings clip with "…", width 0 returns empty.
func TestTruncate(t *testing.T) {
	tests := []struct {
		s     string
		width int
		want  string
	}{
		{"", 10, ""},
		{"abc", 10, "abc"},
		{"abcdefgh", 5, "abcd…"},
		{"abc", 1, "…"},
		{"界界界", 4, "界…"},
		{"abc", 0, ""},
		{"unicode-é-é-é", 8, "unicode…"},
	}
	for _, tc := range tests {
		if got := truncate(tc.s, tc.width); got != tc.want {
			t.Errorf("truncate(%q, %d) = %q, want %q", tc.s, tc.width, got, tc.want)
		}
	}
}

// TestProvidersFlow_EnterDropsIntoConfigure locks in the rework's
// core promise: pressing Enter on a provider row jumps directly into
// that provider's configure screen, no checkboxes / multi-select /
// commit batch. Replaces the cursor-vs-checkbox ambiguity that made
// users hit Enter expecting "select this" and accidentally commit.
func TestProvidersFlow_EnterDropsIntoConfigure(t *testing.T) {
	m := newWizardModel(context.Background(), Options{})
	m.step = stepProviders
	target := catalogIndex("openai")
	m.providerCursor = target

	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	wm := updated.(wizardModel)
	if wm.step != stepConfigure {
		t.Fatalf("Enter on provider row should drop into stepConfigure; got %v", wm.step)
	}
	if wm.configIdx != target {
		t.Errorf("configIdx = %d, want %d (cursor target)", wm.configIdx, target)
	}
}

func TestProvidersFlow_ConfiguredMarker(t *testing.T) {
	m := newLayoutTestWizard(t)
	m.width = 120
	idx := catalogIndex("openai")
	m.inputs[idx].configured = true
	m.inputs[idx].chosenModel = "gpt-4o"

	for _, cursor := range []int{idx, catalogIndex("custom")} {
		m.providerCursor = cursor
		rows, focus := m.viewProviders().lines()
		arrow, check := m.styles.ok.Render("❯"), m.styles.ok.Render("✓")
		if focus != cursor+2 || !strings.HasPrefix(strings.TrimLeft(rows[focus], " "), arrow) || strings.Count(strings.Join(rows, "\n"), arrow) != 1 {
			t.Fatalf("expected one green arrow on the focused row: %q (focus: %d)", rows, focus)
		}
		if !strings.Contains(rows[idx+2], check+" ") {
			t.Errorf("ready provider should retain its check regardless of focus: %q", rows[idx+2])
		}
		if custom := rows[catalogIndex("custom")+2]; strings.Contains(custom, "✓") {
			t.Errorf("unconfigured provider should have no readiness check: %q", custom)
		}
	}
}

// TestProvidersFlow_ContinueRow asserts the sentinel row at the
// bottom of the list. Cursor parks on it at index len(Catalog),
// Enter advances to stepActive when at least one provider is
// configured, and is gated with an error otherwise.
func TestProvidersFlow_ContinueRow(t *testing.T) {
	m := newWizardModel(context.Background(), Options{})
	m.step = stepProviders
	// Force a clean state — the constructor may have auto-configured
	// providers from env, which would mask the gating test.
	for i := range m.inputs {
		m.inputs[i].configured = false
	}

	// Park cursor on the Continue sentinel.
	m.providerCursor = len(Catalog)
	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	wm := updated.(wizardModel)
	if wm.step != stepProviders {
		t.Errorf("Continue with nothing configured should stay on stepProviders; got %v", wm.step)
	}
	if wm.err == nil {
		t.Errorf("Continue with nothing configured should set an error; got nil")
	}

	// Now mark one provider configured and try again.
	idx := catalogIndex("anthropic")
	wm.inputs[idx].configured = true
	wm.inputs[idx].chosenModel = "claude-sonnet-4-6"
	wm.err = nil
	updated, _ = wm.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	wm = updated.(wizardModel)
	if wm.step != stepActive {
		t.Errorf("Continue with one configured should advance to stepActive; got %v", wm.step)
	}
}

// TestConfigureFlow_FinishMarksConfiguredAndReturns verifies that
// pressing Enter on the model field of the configure screen marks the
// provider configured and returns to the provider list (with the
// cursor parked on the just-configured row), instead of looping
// auto-advance into the next provider.
func TestConfigureFlow_FinishMarksConfiguredAndReturns(t *testing.T) {
	m := newWizardModel(context.Background(), Options{SkipValidation: true})
	idx := catalogIndex("anthropic")
	m.configIdx = idx
	m.inputs[idx].field = 2 // model field
	m.inputs[idx].chosenModel = ""
	m.inputs[idx].configured = false
	// Pre-fill the API key — the new guard refuses to mark configured
	// without a key in env, in input, or explicit skipKey, since
	// otherwise users end up with broken configs that fail at runtime
	// with a confusing 401.
	m.inputs[idx].key.SetValue("sk-test")
	// Anthropic is free-form now (no curated Models list) — so the
	// model branch reads in.customModel.Value() instead of
	// modelCursor. Pre-fill the textinput value so the Enter handler
	// has something to commit; an empty value would error with
	// "model tag required."
	m.inputs[idx].customModel.SetValue("claude-sonnet-4-6")
	// fieldKind for anthropic with no env key on field=0 returns
	// "key" — the model branch needs field=2 reachable. We jumped
	// straight to field=2 above to skip past key/baseURL.
	m.step = stepConfigure

	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	wm := updated.(wizardModel)
	if !wm.inputs[idx].configured {
		t.Errorf("Enter on model field should mark inputs[%d].configured = true", idx)
	}
	if wm.step != stepProviders {
		t.Errorf("Enter on model field should return to stepProviders; got %v", wm.step)
	}
	if wm.providerCursor != idx {
		t.Errorf("provider cursor should park on the just-configured row %d; got %d", idx, wm.providerCursor)
	}
}

// TestConfigureFlow_RefusesEmptyKey is the regression test for the
// reported "I configured OpenAI without entering an API key and the
// agent failed at runtime with local-no-auth" bug. Pressing Enter on
// the model field with no key in env, no key entered, and no
// explicit skipKey choice must NOT mark the provider configured.
// The user gets bounced back to the key field with a clear error.
func TestConfigureFlow_RefusesEmptyKey(t *testing.T) {
	m := newWizardModel(context.Background(), Options{SkipValidation: true})
	idx := catalogIndex("openai")
	m.configIdx = idx
	in := &m.inputs[idx]
	// Force the gap that makes this bug reachable: envHas=false
	// (env var not set when wizard opened), skipKey=false (no
	// explicit Ctrl+S), key.Value()="" (user didn't type one),
	// but field=2 (somehow advanced past key — happens via Tab or
	// when the curated picker steals focus on field=2).
	in.envHas = false
	in.skipKey = false
	in.key.SetValue("")
	in.customModel.SetValue("gpt-4o")
	in.field = 2
	in.configured = false
	m.step = stepConfigure

	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	wm := updated.(wizardModel)
	if wm.inputs[idx].configured {
		t.Errorf("provider must NOT be marked configured without an API key")
	}
	if wm.err == nil {
		t.Errorf("expected an error explaining the missing key; got nil")
	}
	if wm.inputs[idx].field != 0 {
		t.Errorf("user should be bounced back to key field (0); got %d", wm.inputs[idx].field)
	}
}

// TestConfigureFlow_AcceptsExplicitSkipKey: when the user explicitly
// chose to skip via Ctrl+S, the wizard accepts the empty-key state
// (the user signed off on it). Runtime will surface the missing-key
// error via the errored adapter.
func TestConfigureFlow_AcceptsExplicitSkipKey(t *testing.T) {
	m := newWizardModel(context.Background(), Options{SkipValidation: true})
	idx := catalogIndex("openai")
	m.configIdx = idx
	in := &m.inputs[idx]
	in.envHas = false
	in.skipKey = true // explicit user choice
	in.key.SetValue("")
	in.customModel.SetValue("gpt-4o")
	in.field = 2
	in.configured = false
	m.step = stepConfigure

	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	wm := updated.(wizardModel)
	if !wm.inputs[idx].configured {
		t.Errorf("explicit skipKey should still mark configured (user accepts the trade-off)")
	}
}

// TestConfigureFlow_GoBackReturnsToList verifies ESC from the
// configure screen returns to the provider list with the cursor on
// the row that was being edited — so the user keeps their place when
// reviewing or jumping between providers.
func TestConfigureFlow_GoBackReturnsToList(t *testing.T) {
	m := newWizardModel(context.Background(), Options{})
	idx := catalogIndex("openai")
	m.configIdx = idx
	m.providerCursor = 0 // simulate stale cursor from welcome
	m.step = stepConfigure

	back := m.goBack()
	if back.step != stepProviders {
		t.Errorf("goBack from stepConfigure should land on stepProviders; got %v", back.step)
	}
	if back.providerCursor != idx {
		t.Errorf("provider cursor should follow configIdx back to %d; got %d", idx, back.providerCursor)
	}
}

// TestNewWizardModel_EnvDetectedNotAutoConfigured guards the
// deliberate decision to NOT pre-mark configured for env-detected
// providers. ✓ exclusively means "user has walked through configure,"
// while the env badge carries the "key is detected" signal. The
// previous behavior surprised users into thinking Enter+ESC on a row
// had selected it, when really the constructor had marked it before
// they did anything.
func TestNewWizardModel_EnvDetectedNotAutoConfigured(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("XAI_API_KEY", "")
	t.Setenv("NVIDIA_API_KEY", "")

	m := newWizardModel(context.Background(), Options{})
	anthIdx := catalogIndex("anthropic")
	openaiIdx := catalogIndex("openai")

	// envHas should still reflect the detection so configure can skip
	// the key field — but configured stays false until the user
	// explicitly walks the provider through.
	if !m.inputs[anthIdx].envHas {
		t.Errorf("anthropic with key in env should set envHas=true")
	}
	if m.inputs[anthIdx].configured {
		t.Errorf("anthropic with key in env should NOT auto-configure (✓ requires explicit walk-through)")
	}
	if m.inputs[openaiIdx].configured {
		t.Errorf("openai without key in env should also not be configured")
	}
}

// TestCatalog_NvidiaNoteNo404 guards Pass 1 #4 — the "(404 means key
// ≠ model)" tail is gone from the provider-pick row. The explanation
// belongs at the point of failure (validation glyph), not as a
// preemptive warning before the user has done anything.
func TestCatalog_NvidiaNoteNo404(t *testing.T) {
	e := FindCatalogEntry("nvidia-nim")
	if e == nil {
		t.Fatal("nvidia-nim missing from catalog")
	}
	if strings.Contains(e.Note, "404") {
		t.Errorf("nvidia-nim Note should not preempt 404 warning; got %q", e.Note)
	}
}

// TestValidationGlyph_HintLabel guards Pass 1 #5 — the unstarted-
// validation hint reads "enter validate," not "ctrl+v validate."
// ctrl+v is universally paste; the old label fought muscle memory.
func TestValidationGlyph_HintLabel(t *testing.T) {
	in := providerInputs{} // unstarted
	got := stripANSI(wizardModel{}.validationGlyph(in, "", 200))
	if !strings.Contains(got, "enter validate") {
		t.Errorf("default hint should say 'enter validate'; got %q", got)
	}
	if strings.Contains(got, "ctrl+v") {
		t.Errorf("default hint must not mention ctrl+v; got %q", got)
	}
}

// TestValidationGlyph_OKLabel guards Pass 1 #7 — the OK glyph reads
// "✓ key valid" rather than the bare upstream "ok," so the user has
// unmistakable positive feedback. Upstream non-trivial details
// (e.g. provider-specific notes) stay visible after the label.
func TestValidationGlyph_OKLabel(t *testing.T) {
	in := providerInputs{
		validation: ValidationResult{Status: ValidationOK, Detail: "ok"},
	}
	got := stripANSI(wizardModel{}.validationGlyph(in, "", 200))
	if !strings.Contains(got, "key valid") {
		t.Errorf("OK glyph should say 'key valid'; got %q", got)
	}
	in.validation.Detail = "47 models"
	got = stripANSI(wizardModel{}.validationGlyph(in, "", 200))
	if !strings.Contains(got, "key valid · 47 models") {
		t.Errorf("OK glyph should preserve non-trivial detail; got %q", got)
	}
}

// TestFreeFormModelPlaceholder guards Pass 1 #6 — the model-tag
// example shown in the free-form input must match the provider being
// configured. Showing Ollama syntax under the NIM screen misleads.
func TestFreeFormModelPlaceholder(t *testing.T) {
	tests := []struct {
		provider string
		want     string
	}{
		// Cloud providers — went free-form when their curated Models
		// lists were removed. Placeholder shape per vendor.
		{"anthropic", "claude-sonnet-4-6"},
		{"openai", "gpt-4o"},
		{"gemini", "gemini-2.5-flash"},
		{"xai", "grok-4.20-0309-non-reasoning"},
		// Always-free-form providers.
		{"ollama", "llama3.1:8b"},
		{"nvidia-nim", "nvidia/nemotron-3-super-120b-a12b"},
		{"vertex-claude", "claude-sonnet-4-5@20250929"},
		{"vertex-gemini", "google/gemini-2.5-pro"},
		{"custom", "your-model-name"},
		{"unknown-future-provider", "model tag"}, // generic fallback
	}
	for _, tc := range tests {
		if got := FreeFormModelPlaceholder(tc.provider); got != tc.want {
			t.Errorf("FreeFormModelPlaceholder(%q) = %q, want %q", tc.provider, got, tc.want)
		}
	}
}

func TestWizard_VertexUsesProjectFieldForBaseURL(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	m := newWizardModel(context.Background(), Options{})
	entry := *FindCatalogEntry("vertex-claude")
	in := m.newProviderInputs(entry)
	m.inputs = []providerInputs{in}
	m.configIdx = 0
	m.step = stepConfigure

	if got := m.fieldKind(); got != "family" {
		t.Fatalf("initial fieldKind = %q, want family so the user can choose Gemini or Claude", got)
	}
	m.inputs[0].vertexFamily = VertexFamilyClaude
	updated, _ := m.updateConfigure(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = updated.(wizardModel)
	if got := m.fieldKind(); got != "project" {
		t.Fatalf("after choosing family, fieldKind = %q, want project", got)
	}
	if cmd := m.focusActiveConfigField(); cmd == nil {
		t.Fatal("Vertex project field should receive focus")
	}
	if !m.inputs[0].project.Focused() {
		t.Error("project textinput is not focused for Vertex configuration")
	}
	view := stripANSI(m.viewConfigure().String())
	if !strings.Contains(view, "GCP project") || !strings.Contains(view, "full URL:") {
		t.Errorf("Vertex configure view should show project field and derived URL; got:\n%s", view)
	}

	m.inputs[0].project.SetValue("my-project")
	updated, _ = m.updateConfigure(tea.KeyPressMsg{Code: tea.KeyEnter})
	wm := updated.(wizardModel)
	if got := wm.fieldKind(); got != "model" {
		t.Fatalf("after entering project, fieldKind = %q, want model", got)
	}
	if got := wm.inputs[0].baseURL.Value(); !strings.Contains(got, "/projects/my-project/") {
		t.Fatalf("derived base URL = %q, want project substituted", got)
	}
	if len(wm.inputs[0].curatedModels) == 0 {
		t.Fatal("Vertex Claude should use a curated model list in setup")
	}
	// Saving from the model field must still fail if the project field was
	// skipped or cleared after navigation.
	wm.inputs[0].project.SetValue("")
	updated, _ = wm.updateConfigure(tea.KeyPressMsg{Code: tea.KeyEnter})
	wm = updated.(wizardModel)
	if got := wm.fieldKind(); got != "project" {
		t.Fatalf("saving Vertex without project should return to project field; got %q", got)
	}
	if wm.err == nil || !strings.Contains(wm.err.Error(), "GCP project") {
		t.Fatalf("saving Vertex without project should report project error; got %v", wm.err)
	}
}

func TestWizard_VertexUsesEffectiveProviderNameInPlan(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	m := newWizardModel(context.Background(), Options{})
	in := m.newProviderInputs(*FindCatalogEntry("google-vertex"))
	in.configured = true
	in.vertexFamily = VertexFamilyGemini
	in.chosenModel = "google/gemini-2.5-pro"
	in.baseURL.SetValue(VertexBaseURL(VertexFamilyGemini, "my-project"))
	m.inputs = []providerInputs{in}
	m.activeCursor = 0
	m.routerEnabled = true

	plan := m.assemblePlan()
	if got := plan.Providers[0].Name; got != "vertex-gemini" {
		t.Fatalf("provider name = %q, want vertex-gemini", got)
	}
	if got := plan.ActiveProvider; got != "vertex-gemini" {
		t.Fatalf("active provider = %q, want vertex-gemini", got)
	}
	if len(plan.RouterCandList) != 1 || !strings.HasPrefix(plan.RouterCandList[0], "vertex-gemini:") {
		t.Fatalf("router candidates = %#v, want vertex-gemini entry", plan.RouterCandList)
	}
}

// validation lifts a "✓ key valid" banner into m.notice so the
// confirmation is visible even after the user has tabbed away from
// the key field. Failures don't set the banner (the per-field glyph
// already shouts).
func TestValidationDoneMsg_SetsNotice(t *testing.T) {
	anth := *FindCatalogEntry("anthropic")
	m := newWizardModel(context.Background(), Options{})
	m.inputs = []providerInputs{m.newProviderInputs(anth)}

	updated, _ := m.Update(validationDoneMsg{
		provider: "anthropic",
		result:   ValidationResult{Status: ValidationOK, Detail: "ok"},
	})
	wm := updated.(wizardModel)
	if !strings.Contains(wm.notice, "key valid") {
		t.Errorf("OK validation should set notice to include 'key valid'; got %q", wm.notice)
	}

	// Failure should not raise the success banner.
	wm.notice = ""
	updated, _ = wm.Update(validationDoneMsg{
		provider: "anthropic",
		result:   ValidationResult{Status: ValidationFailed, Detail: "401 Unauthorized"},
	})
	wm = updated.(wizardModel)
	if wm.notice != "" {
		t.Errorf("failed validation should not set success banner; got %q", wm.notice)
	}
}

// TestReviewActionPicker locks in the review screen's explicit final
// actions. The user should be able to see and focus Write, Back, or
// Abort before any config or secret file is written.
func TestReviewActionPicker(t *testing.T) {
	m := resizeWizard(newLayoutTestWizard(t), 100, 34)
	m = m.enterReview()
	out := stripANSI(m.viewReview().String())
	for _, want := range []string{"Save and finish", "Back", "Quit without saving", "Memory search:  Keyword only (semantic search skipped)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("review missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Configure optional search") || strings.Contains(out, "config.toml preview") {
		t.Fatalf("review should not show submenu or raw config:\n%s", out)
	}
	back := pressWizard(m, tea.KeyDown)
	back = pressWizard(back, tea.KeyEnter)
	if back.step != stepMemorySearch {
		t.Fatalf("Back should return to Memory search; got %v", back.step)
	}
	quit := pressWizard(pressWizard(m, tea.KeyDown), tea.KeyDown)
	next, cmd := quit.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !next.(wizardModel).aborted || cmd == nil {
		t.Fatal("Quit without saving did not abort")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("Quit without saving did not issue Quit")
	}
}

func TestReviewFooterShowsShortcutKeys(t *testing.T) {
	m := newLayoutTestWizard(t)
	m.step = stepReview

	footer := stripANSI(m.footerKeys(100, false))
	for _, want := range []string{"enter select", "y save", "n quit", "esc back"} {
		if !strings.Contains(footer, want) {
			t.Fatalf("review footer should advertise %q; got %q", want, footer)
		}
	}
}

func TestReviewActionPickerResetsOnEntry(t *testing.T) {
	m := newLayoutTestWizard(t).enterMemorySearch()
	m.reviewCursor = 2

	wm := pressWizard(m, tea.KeyEnter)
	if wm.step != stepReview {
		t.Fatalf("Memory search+enter should advance to review; got %v", wm.step)
	}
	if wm.reviewCursor != 0 {
		t.Fatalf("review cursor should reset to Write config on entry; got %d", wm.reviewCursor)
	}
}

func TestReviewActionPickerWriteDefault(t *testing.T) {
	m := newWizardModel(context.Background(), Options{})
	m.step = stepReview
	m.reviewCursor = 0

	updated, cmd := m.updateReview(tea.KeyPressMsg{Code: tea.KeyEnter})
	wm := updated.(wizardModel)
	if wm.step != stepWriting {
		t.Fatalf("Enter on default review action should start writing; got %v", wm.step)
	}
	if cmd == nil {
		t.Fatalf("starting write should return command")
	}
}

func TestWizardFlow_MemorySearchNavigationAndProgress(t *testing.T) {
	for _, assistant := range []struct{ provider, model string }{
		{"anthropic", "claude-sonnet-4-6"}, {"ollama", "llama3.1:8b"},
	} {
		for _, router := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/router=%v", assistant.provider, router), func(t *testing.T) {
				m := resizeWizard(newLayoutTestWizard(t), 100, 34)
				m.opts.EnableRouter = router
				idx := catalogIndex(assistant.provider)
				m.inputs[idx].configured, m.inputs[idx].chosenModel = true, assistant.model
				if router {
					idx := catalogIndex("openai")
					m.inputs[idx].configured, m.inputs[idx].chosenModel = true, "gpt-5"
					for i, choice := range m.activeChoices() {
						if choice[0] == assistant.provider {
							m.activeCursor = i
						}
					}
				}
				assertStep := func(step stepID, heading, progress string) {
					t.Helper()
					if out := stripANSI(m.View().Content); m.step != step || !strings.Contains(out, heading) || !strings.Contains(out, progress) {
						t.Fatalf("wanted %s (%s); step=%v view:\n%s", heading, progress, m.step, out)
					}
				}
				m.step = stepActive
				m = pressWizard(m, tea.KeyEnter)
				prior, memoryProgress, reviewProgress := stepActive, "Step 5 of 6", "Step 6 of 6"
				if router {
					assertStep(stepRouter, "Router", "Step 5 of 7")
					m = pressWizard(m, tea.KeyEnter)
					prior, memoryProgress, reviewProgress = stepRouter, "Step 6 of 7", "Step 7 of 7"
				}
				assertStep(stepMemorySearch, "Semantic memory search (optional)", memoryProgress)
				next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
				m = next.(wizardModel)
				assertStep(stepReview, "Review", reviewProgress)
				if cmd != nil || m.finalPlan.ActiveProvider != assistant.provider || m.finalPlan.ActiveModel != assistant.model || m.finalPlan.EnableRouter != router {
					t.Fatalf("default issued a command or changed the assistant/router: %+v", m.finalPlan)
				}
				m = pressWizard(m, tea.KeyEsc)
				assertStep(stepMemorySearch, "Semantic memory search (optional)", memoryProgress)
				m = pressWizard(m, tea.KeyEsc)
				if m.step != prior {
					t.Fatalf("Memory search Back got %v, want %v", m.step, prior)
				}
			})
		}
	}
}

// stripANSI removes ANSI escape sequences so tests can assert on
// substrings without escape codes inflating len(). Mirrors
// lipglossVisibleWidth's stripping logic but returns the cleaned
// string instead of just its length.
func stripANSI(s string) string {
	var b []rune
	in := []rune(s)
	for i := 0; i < len(in); i++ {
		if in[i] == 0x1b && i+1 < len(in) && in[i+1] == '[' {
			for i+1 < len(in) {
				i++
				r := in[i]
				if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
					break
				}
			}
			continue
		}
		b = append(b, in[i])
	}
	return string(b)
}

// TestFocusActiveConfigField_KeyAndBaseURL covers the fields that
// already worked, just so a future refactor of the switch can't
// accidentally regress them while fixing the model case.
func TestFocusActiveConfigField_KeyAndBaseURL(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("CUSTOM_API_KEY", "")
	custom := *FindCatalogEntry("custom")
	m := newWizardModel(context.Background(), Options{})
	m.envSnap = EnvSnapshot{Present: map[string]bool{}}
	m.inputs = []providerInputs{m.newProviderInputs(custom)}
	m.configIdx = 0
	// field 0 = key. Regression coverage for the bug where "custom"
	// empty-APIKeyEnv branch straight to "model", so the configure
	// screen never showed a key field at all — every custom endpoint
	// that actually requires a bearer token (Groq, Fireworks,
	// OpenRouter, Together, ...) was unconfigurable via the wizard.
	m.inputs[0].field = 0
	cmd := m.focusActiveConfigField()
	if cmd == nil {
		t.Fatalf("expected focus cmd for key field; got nil")
	}
	_ = cmd()
	if !m.inputs[0].key.Focused() {
		t.Errorf("key should be focused for custom on field=0 (APIKeyEnv must be non-empty)")
	}

	// anthropic covers the same field=0 key-focus path for a
	// non-free-form provider, so a future refactor can't regress one
	// without the other.
	anth := *FindCatalogEntry("anthropic")
	m.inputs = []providerInputs{m.newProviderInputs(anth)}
	m.inputs[0].field = 0
	cmd = m.focusActiveConfigField()
	if cmd == nil {
		t.Fatalf("expected focus cmd for key field; got nil")
	}
	_ = cmd()
	if !m.inputs[0].key.Focused() {
		t.Errorf("key should be focused on field=0 with non-empty APIKeyEnv")
	}

	// Now swap to custom, field=1 → baseURL.
	m.inputs = []providerInputs{m.newProviderInputs(custom)}
	m.inputs[0].field = 1
	cmd = m.focusActiveConfigField()
	if cmd == nil {
		t.Fatalf("expected focus cmd for baseURL field; got nil")
	}
	if !m.inputs[0].baseURL.Focused() {
		t.Errorf("baseURL should be focused for custom on field=1")
	}
}

func TestPickedOpenAIAuth(t *testing.T) {
	if pickedOpenAIAuth(nil) {
		t.Errorf("nil choices should be false")
	}
	if pickedOpenAIAuth([][2]string{{"anthropic", "claude-sonnet-4-6"}}) {
		t.Errorf("anthropic-only choices should be false")
	}
	if !pickedOpenAIAuth([][2]string{{"openai", "gpt-4o"}, {"openai-auth", "gpt-5.5"}}) {
		t.Errorf("openai-auth in mix should be true")
	}
}

// writeDoneMsg routes to stepOpenAIAuthLogin when openai-auth was
// picked and the write succeeded. The tea.Quit that used to fire
// here is now deferred until after the inline OAuth flow finishes;
// otherwise the user lands in a half-configured state with no token.
func TestWriteDoneRoutesThroughOpenAIAuthLogin(t *testing.T) {
	m := newWizardModel(context.Background(), Options{})
	// Mark openai-auth as configured so activeChoices includes it.
	for i := range m.inputs {
		if m.inputs[i].entry.Name == "openai-auth" {
			m.inputs[i].configured = true
			m.inputs[i].chosenModel = "gpt-5.5"
		}
	}
	// Sanity: activeChoices should now include openai-auth.
	choices := m.activeChoices()
	if !pickedOpenAIAuth(choices) {
		t.Fatalf("test setup: openai-auth not in active choices: %+v", choices)
	}

	updated, cmd := m.Update(writeDoneMsg{outcome: WriteOutcome{}, err: nil})
	wm := updated.(wizardModel)
	if wm.step != stepOpenAIAuthLogin {
		t.Errorf("step = %v, want stepOpenAIAuthLogin", wm.step)
	}
	if cmd == nil {
		t.Errorf("expected a tea.Cmd to drive StartLogin; got nil")
	}
}

// writeDoneMsg keeps the legacy fast-path when openai-auth wasn't
// picked — straight to stepDone + tea.Quit.
func TestWriteDoneSkipsOpenAIAuthStepWhenNotPicked(t *testing.T) {
	m := newWizardModel(context.Background(), Options{})
	for i := range m.inputs {
		if m.inputs[i].entry.Name == "anthropic" {
			m.inputs[i].configured = true
			m.inputs[i].chosenModel = "claude-sonnet-4-6"
		}
	}
	updated, _ := m.Update(writeDoneMsg{outcome: WriteOutcome{}, err: nil})
	wm := updated.(wizardModel)
	if wm.step != stepDone {
		t.Errorf("step = %v, want stepDone", wm.step)
	}
}

// A failed write skips the OAuth detour entirely — there's nothing
// useful to log into when the config didn't even land.
func TestWriteDoneSkipsOpenAIAuthOnError(t *testing.T) {
	m := newWizardModel(context.Background(), Options{})
	for i := range m.inputs {
		if m.inputs[i].entry.Name == "openai-auth" {
			m.inputs[i].configured = true
			m.inputs[i].chosenModel = "gpt-5.5"
		}
	}
	updated, _ := m.Update(writeDoneMsg{err: errors.New("disk full")})
	wm := updated.(wizardModel)
	if wm.step != stepDone {
		t.Errorf("step = %v, want stepDone (write error short-circuits OAuth)", wm.step)
	}
}

// openAIAuthDoneMsg with a successful login transitions to the model
// scan step and dispatches the scan cmd.
func TestOpenAIAuthDoneRoutesThroughScan(t *testing.T) {
	m := newWizardModel(context.Background(), Options{})
	updated, cmd := m.Update(openAIAuthDoneMsg{err: nil, accessToken: "tkn", chatgptAccountID: "acct-123"})
	wm := updated.(wizardModel)
	if wm.step != stepOpenAIAuthScan {
		t.Errorf("step = %v, want stepOpenAIAuthScan", wm.step)
	}
	if wm.openAIAuthAccessToken != "tkn" {
		t.Errorf("openAIAuthAccessToken = %q, want %q", wm.openAIAuthAccessToken, "tkn")
	}
	// Regression coverage: the chatgpt-account-id claim must survive
	// the login->scan handoff, not just the access token. Losing it
	// here is what makes every model probe 401 with an unrelated
	// "Incorrect API key" error even though the token itself is valid.
	if wm.openAIAuthChatGPTAccountID != "acct-123" {
		t.Errorf("openAIAuthChatGPTAccountID = %q, want %q", wm.openAIAuthChatGPTAccountID, "acct-123")
	}
	if cmd == nil {
		t.Errorf("expected scan cmd; got nil")
	}
}

// A failed login skips the scan — no point probing without a token.
func TestOpenAIAuthDoneSkipsScanOnLoginError(t *testing.T) {
	m := newWizardModel(context.Background(), Options{})
	updated, _ := m.Update(openAIAuthDoneMsg{err: errors.New("user cancelled")})
	wm := updated.(wizardModel)
	if wm.step != stepDone {
		t.Errorf("step = %v, want stepDone (login error short-circuits scan)", wm.step)
	}
}

// openAIAuthScanDoneMsg lands on stepDone and stores the discovered
// list. Subsequent renders surface "N models available".
func TestOpenAIAuthScanDoneSuccessLandsOnDone(t *testing.T) {
	m := newWizardModel(context.Background(), Options{})
	updated, _ := m.Update(openAIAuthScanDoneMsg{models: []string{"gpt-5.5", "gpt-5.4"}})
	wm := updated.(wizardModel)
	if wm.step != stepDone {
		t.Errorf("step = %v, want stepDone", wm.step)
	}
	if len(wm.openAIAuthModels) != 2 {
		t.Errorf("openAIAuthModels = %v, want 2 entries", wm.openAIAuthModels)
	}
	if wm.openAIAuthScanErr != nil {
		t.Errorf("openAIAuthScanErr = %v, want nil", wm.openAIAuthScanErr)
	}
}

// openAIAuthScanDoneMsg with an error still lands on stepDone but
// records the error so the summary renders the warning + retry hint.
func TestOpenAIAuthScanDoneFailureLandsOnDoneWithErr(t *testing.T) {
	m := newWizardModel(context.Background(), Options{})
	updated, _ := m.Update(openAIAuthScanDoneMsg{err: errors.New("backend down")})
	wm := updated.(wizardModel)
	if wm.step != stepDone {
		t.Errorf("step = %v, want stepDone", wm.step)
	}
	if wm.openAIAuthScanErr == nil {
		t.Errorf("openAIAuthScanErr should be set after a scan failure")
	}
}

// TestViewWelcome_DetectedBlock guards the consolidated "Detected"
// section on the welcome screen: a single header followed by aligned
// rows for ollama, existing config, and env keys. Replaces three
// disparate inline lines (✓ env, ✓ ollama, warn note) so users get one
// scannable status block instead of three.
func TestViewWelcome_DetectedBlock(t *testing.T) {
	m := newLayoutTestWizard(t)
	m.width = 100
	m.ollamaProbe = OllamaProbeResult{Reachable: true, BaseURL: "http://localhost:11434", Models: []string{"llama3"}}
	m.existingCfg = true
	m.envSnap = EnvSnapshot{SuggestedProviders: []string{"anthropic", "openai"}}

	got := stripANSI(m.viewWelcome())

	if !strings.Contains(got, "Detected") {
		t.Errorf("welcome should render Detected header; got:\n%s", got)
	}
	if !strings.Contains(got, "ollama running") || !strings.Contains(got, "http://localhost:11434") || !strings.Contains(got, "1 chat / 0 search models") {
		t.Errorf("welcome should render ollama row with URL + model count; got:\n%s", got)
	}
	if !strings.Contains(got, "existing config") || !strings.Contains(got, "tunables preserved") {
		t.Errorf("welcome should render existing config row; got:\n%s", got)
	}
	if !strings.Contains(got, "env keys") || !strings.Contains(got, "anthropic, openai") {
		t.Errorf("welcome should render env keys row; got:\n%s", got)
	}

	for _, want := range []string{"AI coding assistant", "chat model"} {
		if !strings.Contains(got, want) {
			t.Errorf("welcome should explain %q; got:\n%s", want, got)
		}
	}
}

// TestViewWelcome_DetectedBlockSuppressedWhenEmpty asserts the
// Detected header doesn't appear on a fresh machine with no probe
// signals — otherwise the user sees an empty block under the header.
func TestViewWelcome_DetectedBlockSuppressedWhenEmpty(t *testing.T) {
	m := newLayoutTestWizard(t)
	m.width = 100
	m.ollamaProbe = OllamaProbeResult{}
	m.existingCfg = false
	m.envSnap = EnvSnapshot{}

	got := stripANSI(m.viewWelcome())
	for _, want := range []string{"Keyword memory search works by default without Ollama.", "Semantic search also matches notes by meaning."} {
		if !strings.Contains(strings.Join(strings.Fields(got), " "), want) {
			t.Errorf("welcome missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Detected") {
		t.Errorf("Detected header should be suppressed when nothing is detected; got:\n%s", got)
	}
}

// TestOptionSelector_NoTriangleCursor guards the migration from the
// old "▸ label" cursor mark to the green-background highlight bar
// (matching the chat TUI's slash palette). The bar IS the cursor
// signal — leaving ▸ behind on any option list would be visually
// redundant. This test holds the line on every option-list view.
func TestOptionSelector_NoTriangleCursor(t *testing.T) {
	m := newWizardModel(context.Background(), Options{})
	m.width = 100

	// Seed enough state that every view has rows to render.
	anthIdx := catalogIndex("anthropic")
	m.inputs[anthIdx].chosenModel = "claude-sonnet-4-6"
	m.inputs[anthIdx].configured = true

	views := map[string]string{
		"providers": m.viewProviders().String(),
		"active":    m.viewActive().String(),
		"router":    m.viewRouter().String(),
	}
	for name, raw := range views {
		got := stripANSI(raw)
		if strings.Contains(got, "▸") {
			t.Errorf("%s: ▸ cursor should be replaced by the highlight bar; got:\n%s", name, got)
		}
	}
}

// TestPickerOptionsAreLegible guards the readability fix for the wizard
// pickers (the Memory search step is the one a user
// reported missing entirely). Non-cursor option labels must render in
// the terminal default foreground — bright, like the Welcome page — and
// descriptions in muted, never the dim shade that made option text easy
// to overlook.
func TestPickerOptionsAreLegible(t *testing.T) {

	t.Run("embed picker", func(t *testing.T) {
		m := newLayoutTestWizard(t)
		m.width = 100
		m.ollamaProbe = OllamaProbeResult{Reachable: true, DetectedLocally: true, BaseURL: "http://localhost:11434"}
		m = m.openModelPicker()
		out := m.viewMemorySearch().String()
		if !strings.Contains(stripANSI(out), "all-minilm") {
			t.Fatalf("expected option-picker mode; got:\n%s", stripANSI(out))
		}
		if dimFg, _, _ := strings.Cut(m.styles.dim.Render("x"), "x"); strings.Contains(out, dimFg) {
			t.Errorf("embed picker uses the dim foreground; option text must be default or muted")
		}
		if strings.Contains(out, m.styles.muted.Render("all-minilm")) {
			t.Errorf("the %q label is muted gray; it should be the terminal default foreground", "all-minilm")
		}
	})

	t.Run("provider list", func(t *testing.T) {
		m := newLayoutTestWizard(t)
		m.width = 100
		m.providerCursor = len(Catalog) // park cursor off the rows
		out := m.viewProviders().String()
		// An unconfigured, non-cursor provider name renders default-fg.
		if strings.Contains(out, m.styles.muted.Render("anthropic")) {
			t.Errorf("the %q name is muted gray; unconfigured names should be the terminal default foreground", "anthropic")
		}
		if !strings.Contains(out, m.styles.muted.Render("  Google Cloud models (gcloud sign-in)")) {
			t.Error("provider descriptions should use readable muted text")
		}
		plain := stripANSI(out)
		for _, unwanted := range []string{"_API_KEY", "internal/catalog", "cmd/yotta-models", "· "} {
			if strings.Contains(plain, unwanted) {
				t.Errorf("provider list exposes %q:\n%s", unwanted, plain)
			}
		}
	})

	t.Run("router", func(t *testing.T) {
		m := newLayoutTestWizard(t)
		m.width = 100
		m.routerCursor = 0 // cursor on "Off"; "Cheap first" is non-cursor
		out := m.viewRouter().String()
		if strings.Contains(out, m.styles.muted.Render("Cheap first")) {
			t.Errorf("the %q label is muted gray; non-cursor labels should be the terminal default foreground", "Cheap first")
		}
	})
}

func TestOllamaEmbeddingOnlyRecovery(t *testing.T) {
	m := newLayoutTestWizard(t)
	m.ollamaProbe = OllamaProbeResult{Reachable: true, Models: []string{"nomic-embed-text:v1.5", "embeddinggemma:latest"}}
	idx := catalogIndex("ollama")
	m.inputs[idx] = m.newProviderInputs(Catalog[idx])
	if got := m.inputs[idx].customModel.Value(); got != "" {
		t.Fatalf("embedding-only probe prefilled %q", got)
	}
	m.step = stepProviders
	m.providerCursor = idx
	updated, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = updated.(wizardModel)
	out := stripANSI(m.View().Content)
	for _, want := range []string{"No Ollama chat models installed", "ollama pull llama3.1:8b", "r to refresh", "choose another provider"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	updated, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = updated.(wizardModel)
	if m.step != stepConfigure || m.inputs[idx].configured || cmd != nil {
		t.Fatal("Enter must not configure an embedding-only Ollama provider")
	}
	updated, cmd = m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	m = updated.(wizardModel)
	if !m.ollamaProbing || cmd == nil {
		t.Fatal("refresh did not start a probe")
	}
	updated, _ = m.Update(ollamaProbeDoneMsg{result: OllamaProbeResult{Reachable: true, Models: []string{"nomic-embed-text:v1.5", "llama3.1:8b"}}})
	m = updated.(wizardModel)
	updated, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = updated.(wizardModel)
	if m.step != stepProviders || !m.inputs[idx].configured || m.inputs[idx].chosenModel != "llama3.1:8b" {
		t.Fatalf("refreshed chat choice did not configure Ollama directly: step=%v model=%q", m.step, m.inputs[idx].chosenModel)
	}
}

func TestUnreachableOllamaCannotConfigureAssistant(t *testing.T) {
	m := newLayoutTestWizard(t)
	m.ollamaProbe = OllamaProbeResult{BaseURL: "http://localhost:11434"}
	idx := catalogIndex("ollama")
	m.step, m.providerCursor = stepProviders, idx
	m = pressWizard(m, tea.KeyEnter)
	updated, _ := m.Update(tea.PasteMsg{Content: "invented:model"})
	m = pressWizard(updated.(wizardModel), tea.KeyEnter)
	if m.step != stepConfigure || m.inputs[idx].configured || len(m.activeChoices()) != 0 {
		t.Fatal("an unverified tag became ready")
	}
	out := stripANSI(m.viewConfigure().String())
	for _, want := range []string{"Cannot reach Ollama", "OLLAMA_HOST", "r to refresh", "choose another provider"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
	m = pressWizard(m, tea.KeyEsc)
	m.providerCursor = len(Catalog)
	if m = pressWizard(m, tea.KeyEnter); m.step != stepProviders || m.err == nil {
		t.Fatal("setup continued with no verified assistant")
	}
}

func allowWizardEmbeddings(m wizardModel) wizardModel {
	return pressWizard(pressWizard(m, tea.KeyDown), tea.KeyEnter)
}

func TestMemorySearchDefaultsAndInstalledOptIn(t *testing.T) {
	for _, tc := range []struct {
		name            string
		existing, force bool
	}{
		{name: "fresh"}, {name: "merge", existing: true}, {name: "replace", existing: true, force: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			opts := Options{ConfigPath: filepath.Join(dir, "config.toml"), EnvPath: filepath.Join(dir, ".env"), Force: tc.force}
			var want config.RetrievalConfig
			if tc.existing {
				cfg := config.Default()
				cfg.Retrieval.Strategy, cfg.Retrieval.EmbeddingModel = "semantic", "all-minilm:custom"
				cfg.Retrieval.Enabled, cfg.Retrieval.TopK, cfg.Retrieval.SessionRecall.Auto = false, 7, false
				want = cfg.Retrieval
				if err := config.Save(cfg, opts.ConfigPath); err != nil {
					t.Fatal(err)
				}
			}
			probe := OllamaProbeResult{Reachable: true, DetectedLocally: true, BaseURL: "http://localhost:11434", Models: []string{"nomic-embed-text:v1.5"}}
			m := buildWizardModel(context.Background(), opts, EnvSnapshot{}, probe, noLayoutTestModels)
			m = resizeWizard(m, 100, 34)
			idx := catalogIndex("anthropic")
			m.inputs[idx].configured, m.inputs[idx].chosenModel = true, "claude-sonnet-4-6"
			m.step = stepActive
			m = pressWizard(m, tea.KeyEnter)
			summary := "Keyword only (semantic search skipped)"
			if tc.existing {
				summary = "Keep existing settings"
			}
			out := stripANSI(m.View().Content)
			skip := "❯ Skip for now (keyword search only)"
			if tc.existing {
				skip = "❯ Skip for now (keep existing settings)"
			}
			for _, text := range []string{skip, "Enable semantic search with nomic-embed-text:v1.5 (installed, no download)"} {
				if !strings.Contains(out, text) {
					t.Fatalf("Memory search missing %q:\n%s", text, out)
				}
			}
			next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			m = next.(wizardModel)
			if m.step != stepReview || cmd != nil || !strings.Contains(stripANSI(m.viewReview().String()), "Memory search:  "+summary) {
				t.Fatalf("default did not immediately advance to Review: step=%v cmd=%v", m.step, cmd != nil)
			}
			configAction := "new file"
			if tc.force {
				configAction = "back up and replace"
			} else if tc.existing {
				configAction = "merge"
			}
			if got := strings.Join(strings.Fields(stripANSI(m.viewReview().String())), " "); !strings.Contains(got, " ("+configAction+") API keys:") {
				t.Fatalf("Review missing config action %q: %s", configAction, got)
			}
			defaultPlan := m.finalPlan
			m = pressWizard(m, tea.KeyEsc)
			m = pressWizard(m, tea.KeyUp)
			next, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			m = next.(wizardModel)
			if !m.embedConfirm || cmd != nil {
				t.Fatal("selecting a model must first open consent")
			}
			m = allowWizardEmbeddings(m)
			plan := m.finalPlan
			if m.step != stepReview || cmd != nil || plan.RetrievalStrategy != "auto" || plan.EmbeddingModel != "nomic-embed-text:v1.5" || plan.EmbeddingEndpoint != probe.BaseURL || plan.ActiveProvider != defaultPlan.ActiveProvider || plan.ActiveModel != defaultPlan.ActiveModel || len(plan.Providers) != 1 {
				t.Fatalf("installed selection ran a download, changed the assistant or was not applied: %+v", plan)
			}
			if out := stripANSI(m.viewReview().String()); !strings.Contains(out, "Memory search:  Semantic search selected · nomic-embed-text:v1.5") {
				t.Fatalf("Review did not label the chosen enhancement:\n%s", out)
			}
			m = pressWizard(m, tea.KeyEsc)
			m = pressWizard(m, tea.KeyEnter)
			if m.finalPlan.EmbeddingModel != "" || m.finalPlan.RetrievalStrategy != defaultPlan.RetrievalStrategy {
				t.Fatalf("accepting the default again did not undo the opt-in: %+v", m.finalPlan)
			}
			if _, err := Apply(m.finalPlan, WriteOptions{ConfigPath: opts.ConfigPath, EnvPath: opts.EnvPath, Force: opts.Force}); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.Load(opts.ConfigPath)
			if err != nil {
				t.Fatal(err)
			}
			if tc.existing && cfg.Retrieval != want || !tc.existing && cfg.Retrieval.Strategy != "bm25" {
				t.Fatalf("saved retrieval = %+v, want %+v (fresh: bm25)", cfg.Retrieval, want)
			}
		})
	}
}

func TestMemorySearchChoices(t *testing.T) {
	for _, tc := range []struct {
		name, action, status string
		probe                OllamaProbeResult
	}{
		{name: "unreachable", status: "Unreachable"},
		{name: "local download", probe: OllamaProbeResult{Reachable: true, DetectedLocally: true, BaseURL: "http://localhost:11434", Models: []string{"llama3"}}, action: "Enable semantic search with nomic-embed-text (~274 MB)", status: "● Detected locally"},
		{name: "remote installed", probe: OllamaProbeResult{Reachable: true, BaseURL: "http://user:pass@ollama.example:11434/private?key=secret#token", Models: []string{"all-minilm:latest", "nomic-embed-text:latest"}}, status: "Remote or unverified Ollama"},
		{name: "unknown endpoint", probe: OllamaProbeResult{Reachable: true}, status: "Remote or unverified Ollama"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := resizeWizard(newLayoutTestWizard(t), 100, 34)
			m.ollamaProbe = tc.probe
			m = m.enterMemorySearch()
			body := m.viewMemorySearch()
			lines, focused := body.lines()
			out := body.String()
			plain := stripANSI(out)
			const skip = "❯ Skip for now (keyword search only)"
			if strings.Count(out, m.styles.ok.Render("❯")) != 1 || strings.Count(plain, "❯") != 1 || tc.name != "remote installed" && strings.TrimRight(stripANSI(lines[focused]), " ") != skip {
				t.Fatalf("want one green marker with Skip focused:\n%s", out)
			}
			copy := strings.Join(strings.Fields(plain), " ")
			if !strings.Contains(copy, tc.status) {
				t.Fatalf("missing %q in %s", tc.status, plain)
			}
			if tc.action != "" {
				if idx := strings.Index(plain, tc.action); idx < 0 || idx >= strings.Index(plain, skip) {
					t.Fatalf("missing action before Skip for now:\n%s", plain)
				}
				m = pressWizard(m, tea.KeyUp)
				if got := stripANSI(m.viewMemorySearch().String()); strings.Count(got, "❯") != 1 || !strings.Contains(got, "❯ "+tc.action) {
					t.Fatalf("marker did not move to Enable:\n%s", got)
				}
			} else {
				if !strings.Contains(copy, "install or start Ollama locally, then run /setup in the TUI and restart yottacode.") {
					t.Fatalf("missing guidance for later setup:\n%s", plain)
				}
				if tc.name == "remote installed" {
					if !strings.Contains(copy, "http://ollama.example:11434") {
						t.Fatal("missing sanitized remote destination")
					}
					for _, secret := range []string{"user:pass", "private", "secret", "#token"} {
						if strings.Contains(copy, secret) {
							t.Fatalf("leaked %q", secret)
						}
					}
				}
				next := pressWizard(pressWizard(m, tea.KeyUp), tea.KeyEnter)
				if next.step != stepReview || next.finalPlan.EmbeddingModel != "" {
					t.Fatal("remote or unreachable setup must skip")
				}
				for _, forbidden := range []string{"Enable semantic search with", "not installed", "Install Ollama…", "Download", "retry", "other models"} {
					if strings.Contains(plain+stripANSI(m.footerKeys(100, false)), forbidden) {
						t.Errorf("unreachable view should not show %q:\n%s", forbidden, plain)
					}
				}
			}
		})
	}
}

func TestMemorySearchConfiguredRecommendationAndAlternatives(t *testing.T) {
	m := newLayoutTestWizard(t)
	cfg := config.Default()
	cfg.Retrieval.EmbeddingModel = "custom-vectors:latest"
	if err := config.Save(cfg, m.opts.ConfigPath); err != nil {
		t.Fatal(err)
	}
	probe := OllamaProbeResult{Reachable: true, DetectedLocally: true, BaseURL: "http://localhost:11434", Models: []string{"nomic-embed-text:latest", "custom-vectors:latest"}}
	m = resizeWizard(buildWizardModel(context.Background(), m.opts, EnvSnapshot{}, probe, noLayoutTestModels), 100, 34).enterMemorySearch()
	if out := stripANSI(m.View().Content); !strings.Contains(out, "Enable semantic search with custom-vectors (installed, no download)") || !strings.Contains(out, "m other models") || strings.Contains(out, "nomic-embed-text") {
		t.Fatalf("expected configured installed model and a shortcut, not another choice:\n%s", out)
	}
	direct := allowWizardEmbeddings(pressWizard(pressWizard(m, tea.KeyUp), tea.KeyEnter))
	if direct.step != stepReview || direct.finalPlan.EmbeddingModel != "custom-vectors" {
		t.Fatal("Enable did not choose the suggested installed model")
	}
	next, cmd := m.Update(tea.KeyPressMsg{Code: 'm'})
	m = next.(wizardModel)
	if !m.embedModelPicker || cmd != nil || !strings.Contains(stripANSI(m.View().Content), "Use nomic-embed-text · installed") {
		t.Fatal("m should open the secondary picker without side effects")
	}
	back := pressWizard(m, tea.KeyEsc)
	if back.embedModelPicker || back.step != stepMemorySearch || pressWizard(back, tea.KeyEnter).finalPlan.EmbeddingModel != "" {
		t.Fatal("Esc from the secondary picker should return to the safe default")
	}
	m = pressWizard(pressWizard(m, tea.KeyDown), tea.KeyDown)
	next, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = allowWizardEmbeddings(next.(wizardModel))
	if m.step != stepReview || m.finalPlan.EmbeddingModel != "nomic-embed-text" || cmd != nil {
		t.Fatal("explicit alternate did not replace the recommendation without downloading")
	}
	m = pressWizard(m, tea.KeyEsc)
	if m.embedModelPicker || m.embedCursor != searchSkip {
		t.Fatal("Review Back should reenter the top-level choices with Skip focused")
	}
}

func TestMemorySearchForceRecoversInvalidConfig(t *testing.T) {
	dir := t.TempDir()
	opts := Options{ConfigPath: filepath.Join(dir, "config.toml"), EnvPath: filepath.Join(dir, ".env"), Force: true}
	original := []byte("[retrieval\n")
	if err := os.WriteFile(opts.ConfigPath, original, 0o600); err != nil {
		t.Fatal(err)
	}
	m := buildWizardModel(context.Background(), opts, EnvSnapshot{}, OllamaProbeResult{}, noLayoutTestModels)
	idx := catalogIndex("anthropic")
	m.inputs[idx].configured, m.inputs[idx].chosenModel = true, "claude-sonnet-4-6"
	m = pressWizard(m.enterMemorySearch(), tea.KeyEnter)
	out, err := Apply(m.finalPlan, WriteOptions{ConfigPath: opts.ConfigPath, EnvPath: opts.EnvPath, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if backup, err := os.ReadFile(out.BackupPath); err != nil || string(backup) != string(original) {
		t.Fatalf("force recovery did not back up the invalid file: %q, %v", backup, err)
	}
	if cfg, err := config.Load(opts.ConfigPath); err != nil || cfg.Retrieval.Strategy != "bm25" {
		t.Fatalf("force recovery did not write a valid keyword-only config: retrieval=%+v, err=%v", cfg.Retrieval, err)
	}
}

func TestMemorySearchDownloadOptInAndRecovery(t *testing.T) {
	requests := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Method + " " + r.URL.Path
		if len(requests) == 1 {
			fmt.Fprintln(w, `{"error":"try again"}`)
		} else {
			fmt.Fprintln(w, `{"status":"success"}`)
		}
	}))
	defer server.Close()
	m := resizeWizard(newLayoutTestWizard(t), 100, 34)
	m.ollamaProbe = OllamaProbeResult{Reachable: true, DetectedLocally: true, BaseURL: server.URL}
	m = m.enterMemorySearch()
	m = pressWizard(m, tea.KeyEnter)
	if len(requests) != 0 || m.step != stepReview {
		t.Fatal("default must skip the download")
	}
	m = pressWizard(m, tea.KeyEsc)
	m = pressWizard(m, tea.KeyUp)
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(wizardModel)
	if !m.embedModelPicker || cmd != nil || m.embedPulling || len(requests) != 0 {
		t.Fatal("the top-level Enable action must not itself authorize a download")
	}
	if next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter}); next.(wizardModel).embedModelPicker || next.(wizardModel).step != stepMemorySearch || cmd != nil {
		t.Fatal("Back should be the safe default in the download picker")
	}
	m = pressWizard(pressWizard(pressWizard(m, tea.KeyEsc), tea.KeyUp), tea.KeyEnter)
	m = pressWizard(m, tea.KeyDown)
	if out := stripANSI(m.View().Content); !strings.Contains(out, "Download nomic-embed-text · ~274 MB") {
		t.Fatalf("download action and size are not explicit:\n%s", out)
	}
	m = pressWizard(m, tea.KeyEnter)
	if !m.embedConfirm || len(requests) != 0 {
		t.Fatal("download selection must show consent first")
	}
	m = pressWizard(m, tea.KeyDown)
	for range 2 {
		next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		m = next.(wizardModel)
		if !m.embedPulling || cmd == nil {
			t.Fatal("explicit selection did not start the download")
		}
		m = pressWizard(m, tea.KeyEsc)
		if m.step != stepMemorySearch || !m.embedPulling {
			t.Fatal("Back should not leave an in-flight download")
		}
		batch := cmd().(tea.BatchMsg)
		next, _ = m.Update(batch[1]())
		m = next.(wizardModel)
		if len(requests) == 1 && (m.step != stepMemorySearch || m.err == nil || !strings.Contains(m.err.Error(), "Download failed")) {
			t.Fatal("failed download should allow retry")
		}
	}
	if len(requests) != 2 || <-requests != "POST /api/pull" || <-requests != "POST /api/pull" || m.step != stepReview || m.finalPlan.EmbeddingModel != "nomic-embed-text" {
		t.Fatalf("successful retry did not return to Review with the downloaded model: %+v", m.finalPlan)
	}
}

func TestMemorySearchOnlySkipWhenOllamaUnreachable(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("force=%v", force), func(t *testing.T) {
			m := newLayoutTestWizard(t)
			opts := m.opts
			opts.EnvPath = filepath.Join(t.TempDir(), ".env")
			opts.Force = force
			cfg := config.Default()
			cfg.Retrieval.Strategy, cfg.Retrieval.EmbeddingModel = "semantic", "existing-embedding"
			cfg.Retrieval.TopK = 7
			if err := config.Save(cfg, opts.ConfigPath); err != nil {
				t.Fatal(err)
			}
			m = resizeWizard(buildWizardModel(context.Background(), opts, EnvSnapshot{}, OllamaProbeResult{}, noLayoutTestModels), 100, 34)
			idx := catalogIndex("anthropic")
			m.inputs[idx].configured, m.inputs[idx].chosenModel = true, "claude-sonnet-4-6"
			m.step = stepActive
			m = pressWizard(m, tea.KeyEnter)
			for _, key := range []tea.KeyPressMsg{
				{Code: tea.KeyUp}, {Code: tea.KeyDown}, {Code: 'k'}, {Code: 'j'},
				{Code: tea.KeyTab}, {Code: tea.KeyTab, Mod: tea.ModShift},
				{Code: 'm'}, {Code: 'r'}, {Code: 'y'}, {Code: 'n'},
			} {
				next, cmd := m.Update(key)
				m = next.(wizardModel)
				if m.step != stepMemorySearch || m.embedModelPicker || m.embedCursor != searchSkip || cmd != nil {
					t.Fatalf("%v changed the only choice or started a command", key)
				}
			}
			if out := stripANSI(m.viewMemorySearch().String()); !strings.Contains(out, "❯ Skip for now (keep existing settings)") {
				t.Fatalf("missing preservation note:\n%s", out)
			}
			next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			m = next.(wizardModel)
			if m.step != stepReview || cmd != nil || !strings.Contains(stripANSI(m.viewReview().String()), "Memory search:  Keep existing settings") {
				t.Fatalf("Skip should advance to Review without claiming a change to retrieval: %+v", m.finalPlan)
			}
			if _, err := Apply(m.finalPlan, WriteOptions{ConfigPath: opts.ConfigPath, EnvPath: opts.EnvPath, Force: force}); err != nil {
				t.Fatal(err)
			}
			got, err := config.Load(opts.ConfigPath)
			if err != nil || got.Retrieval != cfg.Retrieval {
				t.Fatalf("Skip changed existing retrieval settings: got %+v, want %+v; error=%v", got.Retrieval, cfg.Retrieval, err)
			}
		})
	}
}
