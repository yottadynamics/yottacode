package wizard

import (
	"context"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/yottadynamics/yottacode/internal/catalog"
	"github.com/yottadynamics/yottacode/internal/config"
	"github.com/yottadynamics/yottacode/internal/tui/themes"
)

func newLayoutTestWizard(t *testing.T) wizardModel {
	t.Helper()
	t.Setenv("NO_COLOR", "")
	return buildWizardModel(context.Background(), Options{
		ConfigPath: filepath.Join(t.TempDir(), "config.toml"),
	}, EnvSnapshot{}, OllamaProbeResult{}, noLayoutTestModels)
}

func noLayoutTestModels(string) []catalog.Model { return nil }

func resizeWizard(m wizardModel, width, height int) wizardModel {
	updated, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return updated.(wizardModel)
}

func pressWizard(m wizardModel, code rune) wizardModel {
	updated, _ := m.Update(tea.KeyPressMsg{Code: code})
	return updated.(wizardModel)
}

func rowContaining(lines []string, text string) int {
	for i, line := range lines {
		if strings.Contains(line, text) {
			return i
		}
	}
	return -1
}

func columnOf(line, text string) int {
	if i := strings.Index(line, text); i >= 0 {
		return ansi.StringWidth(line[:i])
	}
	return -1
}

func TestWizardFrameAndTextBlockAreCentered(t *testing.T) {
	m := newLayoutTestWizard(t)
	for _, size := range []struct {
		width, height  int
		frameW, frameH int
	}{
		{120, 40, 100, 34},
		{90, 30, 86, 28},
		{60, 20, 56, 18},
	} {
		t.Run(fmt.Sprintf("%dx%d", size.width, size.height), func(t *testing.T) {
			m := resizeWizard(m, size.width, size.height)
			plain := strings.Split(ansi.Strip(m.View().Content), "\n")
			left, top := (size.width-size.frameW)/2, (size.height-size.frameH)/2
			bottom := top + size.frameH - 1
			if len(plain) != size.height ||
				strings.TrimSpace(plain[top]) != "╭"+strings.Repeat("─", size.frameW-2)+"╮" ||
				strings.TrimSpace(plain[bottom]) != "╰"+strings.Repeat("─", size.frameW-2)+"╯" ||
				!strings.HasPrefix(plain[top], strings.Repeat(" ", left)+"╭") ||
				strings.TrimSpace(plain[top-1]) != "" || strings.TrimSpace(plain[bottom+1]) != "" {
				t.Fatalf("frame not centered at the expected size:\n%s", strings.Join(plain, "\n"))
			}
			keys := "> Next  (Enter) · Esc quits"
			if size.width == 60 { // The welcome copy scrolls at this size.
				keys += " · pgup/pgdn"
			}
			for _, text := range []string{"yottacode setup wizard", "Welcome", keys} {
				row := rowContaining(plain, text)
				if row < 0 || columnOf(plain[row], text) != (size.width-lipgloss.Width(text))/2 {
					t.Fatalf("%q not centered in the frame:\n%s", text, strings.Join(plain, "\n"))
				}
			}
		})
	}
	m = resizeWizard(m, 120, 40)
	welcome := strings.Split(ansi.Strip(m.View().Content), "\n")
	longest := "→ Connect a provider: sign in, use an API key, or run Ollama locally."
	row := rowContaining(welcome, longest)
	if row < 0 || columnOf(welcome[row], longest) != (120-lipgloss.Width(longest)-4)/2+4 {
		t.Fatal("welcome copy is not centered as a block with its bullet indentation intact")
	}
	m = pressWizard(m, tea.KeyEnter)
	providers := strings.Split(ansi.Strip(m.View().Content), "\n")
	if rowContaining(providers, "Pick providers") != rowContaining(welcome, "Welcome") ||
		rowContaining(providers, "enter configure") != rowContaining(welcome, "> Next") {
		t.Fatal("changing screens moved fixed chrome")
	}
	focused := strings.Join(providers, "\n")
	if strings.Count(focused, "❯") != 1 || !strings.Contains(focused, "❯   "+Catalog[0].Name+" ") {
		t.Fatal("expected a single cursor on the focused provider")
	}
	moved := pressWizard(m, tea.KeyDown)
	focused = ansi.Strip(moved.View().Content)
	if strings.Count(focused, "❯") != 1 || !strings.Contains(focused, "❯   "+Catalog[1].Name+" ") {
		t.Fatal("expected the cursor to move to the next provider")
	}
	left, description := -1, -1
	for _, entry := range Catalog {
		label := " " + entry.Name + " " // match the whole name, not a prefix such as openai in openai-auth
		row := rowContaining(providers, label)
		if row < 0 {
			t.Fatalf("missing provider row %q", label)
		}
		x := columnOf(providers[row], label)
		if left != -1 && x != left {
			t.Fatalf("provider row %q starts at %d, not the shared column %d", label, x, left)
		}
		left = x
		x = columnOf(providers[row], entry.Note)
		if x < 0 || (description != -1 && x != description) {
			t.Fatalf("provider row %q has no description in the shared column: %q", label, providers[row])
		}
		description = x
	}
	if left <= 12 {
		t.Fatal("provider list is flush against the frame rather than inset in a centered block")
	}
}

func TestWizardFrameStaysFixedAcrossSteps(t *testing.T) {
	m := newLayoutTestWizard(t)
	for _, size := range [][2]int{{120, 40}, {90, 30}, {60, 16}} {
		m = resizeWizard(m, size[0], size[1])
		// Compare the rendered borders, including their position on screen.
		bounds := func(m wizardModel) [4]int {
			rows := strings.Split(ansi.Strip(m.View().Content), "\n")
			top, bottom := rowContaining(rows, "╭"), rowContaining(rows, "╯")
			if top < 0 || bottom < 0 {
				t.Fatalf("missing frame at %v on step %v", size, m.step)
			}
			return [4]int{top, bottom, columnOf(rows[top], "╭"), columnOf(rows[bottom], "╯")}
		}
		want := bounds(m)
		search := m.enterMemorySearch()
		for _, step := range []stepID{stepWelcome, stepProviders, stepConfigure, stepActive, stepRouter, stepMemorySearch, stepReview} {
			state := search
			state.step = step
			if got := bounds(state); got != want {
				t.Errorf("terminal %v, step %v: frame bounds %v, want %v", size, step, got, want)
			}
		}
	}
}

func TestWizardBackgroundPaintsWholeScreenAsCells(t *testing.T) {
	m := resizeWizard(newLayoutTestWizard(t), 120, 40)
	m = pressWizard(m, tea.KeyEnter) // includes reversed selection and nested styles
	v := m.View()
	if !v.AltScreen || v.BackgroundColor != nil || v.ForegroundColor != nil || strings.Contains(v.Content, "\x1b]11;") {
		t.Fatal("expected an alternate screen without terminal color overrides")
	}
	if m.palette.Background.Dark == nil {
		t.Fatal("default theme should provide a background")
	}
	rows := strings.Split(v.Content, "\n")
	if len(rows) != m.height {
		t.Fatalf("canvas has %d rows, want %d", len(rows), m.height)
	}
	for y, row := range rows {
		if width := ansi.StringWidth(row); width != m.width {
			t.Fatalf("row %d width = %d, want %d", y, width, m.width)
		}
	}
	canvas := lipgloss.NewCanvas(m.width, m.height)
	canvas.Compose(lipgloss.NewLayer(v.Content))
	for y := range m.height {
		for x := range m.width {
			cell := canvas.CellAt(x, y)
			if cell.Width != 0 && cell.Style.Bg != m.palette.Background.Dark {
				t.Fatalf("cell (%d,%d) background = %v, want %v", x, y, cell.Style.Bg, m.palette.Background.Dark)
			}
		}
	}
	corner := canvas.CellAt(10, 3)
	if corner.Content != "╭" || corner.Style.Fg != m.palette.Dim.Dark {
		t.Fatalf("frame corner should use the muted palette color, got %+v", corner)
	}
}

func TestWizardKeepsProviderFocusVisibleInShortTerminal(t *testing.T) {
	m := resizeWizard(newLayoutTestWizard(t), 60, 10)
	m = pressWizard(m, tea.KeyEnter)
	assertFocus := func(want string) {
		t.Helper()
		rows := strings.Split(ansi.Strip(m.View().Content), "\n")
		if len(rows) != m.height || rowContaining(rows, "Pick providers") != 2 || rowContaining(rows, "enter configure") != 9 {
			t.Fatalf("short terminal lost its fixed chrome: %q", rows)
		}
		if row := rowContaining(rows, want); row < 3 || row > 7 {
			t.Fatalf("focused row %q outside body: %q", want, rows)
		}
	}
	assertFocus(Catalog[0].Name)
	if strings.Contains(m.View().Content, "╭") {
		t.Fatal("short terminal should drop the decorative border")
	}
	for range Catalog {
		m = pressWizard(m, tea.KeyDown)
	}
	assertFocus("Continue →")
	m = pressWizard(m, tea.KeyEnter)
	assertFocus("Continue →")
	if !strings.Contains(ansi.Strip(m.View().Content), "configure a provider with a chat model first") {
		t.Fatal("validation error is not visible on the short screen")
	}
	for range Catalog {
		m = pressWizard(m, tea.KeyUp)
	}
	assertFocus(Catalog[0].Name)
	m = resizeWizard(m, 20, 2)
	m = pressWizard(m, tea.KeyDown)
	rows := strings.Split(ansi.Strip(m.View().Content), "\n")
	if len(rows) != 2 || !strings.Contains(rows[0], Catalog[1].Name) || !strings.Contains(rows[1], "enter") {
		t.Fatalf("two-row terminal lost the focused provider or keyboard hints: %q", rows)
	}
}

func TestWizardProviderRowsTruncateWithoutHidingReadiness(t *testing.T) {
	m := newLayoutTestWizard(t)
	m.step = stepProviders
	m.ollamaProbe = OllamaProbeResult{Reachable: true, Models: []string{"llama3.1:8b", "nomic-embed-text:latest"}}
	idx := catalogIndex("ollama")
	m.providerCursor = idx
	m.inputs[idx].configured = true
	m.inputs[idx].chosenModel = "llama3.1:8b"
	for _, tc := range []struct {
		width int
		want  string
	}{
		{42, "Loc… [1 chat]"},
		{20, "❯ ✓ ollama [1 chat]"},
		{13, "❯ ✓ ollama"},
		{8, "❯ ✓ oll…"},
		{3, "❯ ✓"},
		{1, "❯"},
	} {
		m := resizeWizard(m, tc.width, 2)
		rows := strings.Split(ansi.Strip(m.View().Content), "\n")
		if len(rows) != 2 || ansi.StringWidth(rows[0]) > tc.width || !strings.Contains(rows[0], tc.want) {
			t.Errorf("width %d: wanted %q on the focused row, got %q", tc.width, tc.want, rows)
		}
	}
	m = resizeWizard(m, 20, 2)
	m.providerCursor = len(Catalog)
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "❯ Continue → 1 ready") {
		t.Errorf("narrow Continue should retain the provider count: %q", got)
	}
}

func TestWizardBodyScrollsForModelPickerAndTextInput(t *testing.T) {
	m := resizeWizard(newLayoutTestWizard(t), 54, 9)
	m.step, m.configIdx = stepConfigure, catalogIndex("anthropic")
	in := &m.inputs[m.configIdx]
	in.field = 2
	for i := range 15 {
		in.curatedModels = append(in.curatedModels, catalog.Model{ID: fmt.Sprintf("test-model-%02d", i)})
	}
	for range 14 {
		m = pressWizard(m, tea.KeyDown)
	}
	out := ansi.Strip(m.View().Content)
	if !strings.Contains(out, "test-model-14") || !strings.Contains(out, "↑↓") {
		t.Fatalf("last model or model keyboard hints not visible:\n%s", out)
	}
	m = resizeWizard(m, 21, 6)
	out = ansi.Strip(m.View().Content)
	if !strings.Contains(out, "test-model-14") || !strings.Contains(out, "enter") {
		t.Fatalf("resize lost model focus or keyboard hints:\n%s", out)
	}

	m.configIdx = catalogIndex("google-vertex")
	if m.configIdx < 0 {
		t.Fatal("Vertex catalog entry missing")
	}
	m.inputs[m.configIdx].field = 1
	m.focusActiveConfigField()
	project := strings.Repeat("go-project-", 5) + "the-end"
	updated, _ := m.Update(tea.PasteMsg{Content: project})
	m = resizeWizard(updated.(wizardModel), 20, 4)
	out = ansi.Strip(m.View().Content)
	in = &m.inputs[m.configIdx]
	if in.project.Value() != project || in.project.Position() != len(project) || !in.project.Focused() || !strings.Contains(out, "the-end") {
		t.Fatalf("resizing did not preserve focused project value/cursor: %q", out)
	}
}

func TestWizardReviewFrame(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "home"} {
		t.Setenv(key, home)
	}
	m := resizeWizard(newLayoutTestWizard(t), 120, 40)
	m.opts.ConfigPath = filepath.Join(home, ".yottacode", "config.toml")
	m.opts.EnvPath = filepath.Join(home, ".yottacode", ".env")
	in := &m.inputs[catalogIndex("anthropic")]
	in.configured, in.chosenModel = true, "claude-sonnet-4-6"
	in.key.SetValue("secret-not-for-review")
	m = pressWizard(m.enterMemorySearch(), tea.KeyEnter)
	if len(m.finalPlan.EnvKeys) != 1 {
		t.Fatal("expected a planned API key write")
	}
	l := m.layout()
	if l.panelHeight != wizardPanelHeight || l.bodyRows < l.bodyTotal {
		t.Fatalf("Review should fit its recap inside the shared frame: height=%d body=%d/%d", l.panelHeight, l.bodyTotal, l.bodyRows)
	}
	out := m.View().Content
	lines := strings.Split(ansi.Strip(out), "\n")
	last := -1
	for _, want := range []string{"Step 6 of 6", "Review", "─", "Selected Configuration", "Assistant:", "Memory search:", "Changes to Apply", "Config file:", "API keys:", "❯ Save and finish", "Back", "Quit without saving", "enter select · y save · n quit · esc back"} {
		i := rowContaining(lines[last+1:], want)
		if i < 0 {
			t.Fatalf("Review missing %q in order:\n%s", want, ansi.Strip(out))
		}
		last += i + 1
	}
	var valueCol int
	for i, value := range []string{
		"anthropic · claude-sonnet-4-6", "Keyword only (semantic search skipped)",
		filepath.Join("~", ".yottacode", "config.toml") + " (new file)",
		filepath.Join("~", ".yottacode", ".env") + " (0600)",
	} {
		r := rowContaining(lines, value)
		if r < 0 {
			t.Fatalf("Review missing %q:\n%s", value, ansi.Strip(out))
		}
		if col := columnOf(lines[r], value); i == 0 {
			valueCol = col
		} else if col != valueCol {
			t.Errorf("value %q begins at column %d, want %d", value, col, valueCol)
		}
	}
	if strings.Contains(out, "ANTHROPIC_API_KEY") || strings.Contains(out, "secret-not-for-review") {
		t.Fatal("Review exposed API key data")
	}
	for _, skip := range []struct{ option, plan bool }{{true, false}, {false, true}} {
		disabled := m
		disabled.opts.SkipEnvWrite, disabled.finalPlan.SkipEnvWrite = skip.option, skip.plan
		if got := ansi.Strip(disabled.View().Content); !strings.Contains(got, ".env write disabled") || strings.Contains(got, "(0600)") {
			t.Errorf("Review showed a destination for disabled key writes:\n%s", got)
		}
	}
	body := m.viewReview().String()
	if !strings.Contains(body, m.styles.ok.Render("❯")+" "+m.styles.optionSelected.Render("Save and finish")) {
		t.Fatal("focused Review action did not use the themed success marker")
	}
	if got := ansi.Strip(pressWizard(m, tea.KeyDown).View().Content); !strings.Contains(got, "❯ Back") || strings.Contains(got, "❯ Save and finish") {
		t.Fatalf("Review marker did not follow focus:\n%s", got)
	}
}

func TestWizardReviewPaths(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	for _, tc := range []struct{ name, path, home, want string }{
		{"inside home", filepath.Join(home, "config.toml"), home, filepath.Join("~", "config.toml")},
		{"sibling with common prefix", filepath.Join(base, "home-other", "config.toml"), home, filepath.Join(base, "home-other", "config.toml")},
		{"outside home", filepath.Join(base, "config.toml"), home, filepath.Join(base, "config.toml")},
		{"relative", "config.toml", home, "config.toml"},
		{"unknown home", filepath.Join(home, "config.toml"), "", filepath.Join(home, "config.toml")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := reviewPath(tc.path, tc.home); got != tc.want {
				t.Errorf("reviewPath(%q, %q) = %q, want %q", tc.path, tc.home, got, tc.want)
			}
		})
	}
}

func TestWizardReviewCanPageToSummaryAndReturnToFocus(t *testing.T) {
	m := resizeWizard(newLayoutTestWizard(t).enterReview(), 33, 13)
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "❯ Save and finish") {
		t.Fatalf("Review did not start on the focused action:\n%s", got)
	}
	for range m.layout().bodyTotal {
		if m.layout().bodyStart == 0 {
			break
		}
		m = pressWizard(m, tea.KeyPgUp)
	}
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "Selected Configuration") || !strings.Contains(got, "Review") {
		t.Fatalf("paging did not reveal the Review summary with pinned header:\n%s", got)
	}
	if got := ansi.Strip(pressWizard(m, tea.KeyDown).View().Content); !strings.Contains(got, "❯ Back") {
		t.Fatalf("navigation did not restore the focused action:\n%s", got)
	}
}

func TestWizardMemorySearchFrame(t *testing.T) {
	m := resizeWizard(newLayoutTestWizard(t), 120, 40)
	m.ollamaProbe = OllamaProbeResult{Reachable: true, DetectedLocally: true, BaseURL: "http://localhost:11434"}
	m = m.enterMemorySearch()
	l := m.layout()
	if l.panelHeight != wizardPanelHeight || l.bodyRows < l.bodyTotal || l.bodyStart != 0 {
		t.Fatalf("Memory search should fit its body inside the shared frame: %+v", l)
	}
	var rows []string
	for _, line := range l.lines {
		rows = append(rows, ansi.Strip(line))
	}
	last := -1
	for _, want := range []string{
		"Semantic memory search (optional)", strings.Repeat("─", wizardBodyWidth),
		"yottacode searches saved notes by keyword", "when the exact wording differs.",
		"Ollama status: ● Detected locally", "Enable semantic search with nomic-embed-text (~274 MB)",
		"❯ Skip for now (keyword search only)", "↑↓ choose · enter select · esc back",
	} {
		i := rowContaining(rows[last+1:], want)
		if i < 0 {
			t.Fatalf("Memory search missing %q in order:\n%s", want, strings.Join(rows, "\n"))
		}
		last += i + 1
		if strings.Contains(want, "Enable semantic search with") || strings.Contains(want, "Skip for now") {
			continue // Choices are centered as a group, not individually.
		}
		row := strings.Trim(rows[last], "│ ")
		if col, center := columnOf(rows[last], row), (l.panelWidth-lipgloss.Width(row))/2; col != center {
			t.Errorf("row %q begins at %d, want %d", row, col, center)
		}
	}
	enable := "Enable semantic search with nomic-embed-text (~274 MB)"
	skip := "Skip for now (keyword search only)"
	wantCol := (l.panelWidth-lipgloss.Width("❯ "+enable))/2 + 2
	for _, state := range []wizardModel{m, pressWizard(m, tea.KeyUp)} {
		rows := strings.Split(ansi.Strip(state.View().Content), "\n")
		// The frame is centered in the terminal; measure columns relative to it.
		left := (state.width - l.panelWidth) / 2
		for _, label := range []string{enable, skip} {
			i := rowContaining(rows, label)
			if i < 0 || columnOf(rows[i], label) != left+wantCol {
				t.Fatalf("choice %q did not stay aligned after changing focus", label)
			}
		}
	}
	for _, want := range []string{"Ollama status:", "Enable semantic search with"} {
		i := rowContaining(rows, want)
		if got := strings.Trim(rows[i-1], "│ "); got != "" {
			t.Errorf("expected blank row before %q, got %q", want, got)
		}
	}
}

func TestWizardKeepsReviewAndSearchFocusVisible(t *testing.T) {
	m := resizeWizard(newLayoutTestWizard(t), 44, 7)
	m.step = stepReview
	m.ollamaProbe = OllamaProbeResult{Reachable: true, DetectedLocally: true, BaseURL: "http://localhost:11434", Models: []string{"nomic-embed-text:v1.5"}}
	m = pressWizard(m, tea.KeyDown)
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "Back") {
		t.Fatalf("review action scrolled out of view:\n%s", got)
	}
	m = pressWizard(m, tea.KeyEnter)
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "❯ Skip") {
		t.Fatalf("default option scrolled out of view:\n%s", got)
	}
	m = pressWizard(m, tea.KeyUp)
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "❯ Enable semantic search") || !strings.Contains(got, "embed-text:v1.5") {
		t.Fatalf("installed search option scrolled out of view:\n%s", got)
	}
	m = resizeWizard(m, 35, 2)
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "❯ Enable semantic") {
		t.Fatalf("shortest viewport did not retain the start of the focused choice:\n%s", got)
	}
	m = pressWizard(m, tea.KeyTab)
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "❯ Skip") {
		t.Fatalf("Tab did not reveal and focus Skip on the shortest viewport:\n%s", got)
	}
}

func TestWizardCanPageNonInteractiveBody(t *testing.T) {
	m := resizeWizard(newLayoutTestWizard(t), 38, 8)
	m.step = stepOpenAIAuthLogin
	m.openAIAuthURL = "https://example.test/" + strings.Repeat("challenge", 16) + "-last-piece"
	initial := ansi.Strip(m.View().Content)
	if !strings.Contains(initial, "pgup/pgdn") || !strings.Contains(initial, "ctrl+c") || strings.Contains(initial, "last-piece") {
		t.Fatalf("unexpected first auth page:\n%s", initial)
	}
	for range 10 {
		m = pressWizard(m, tea.KeyPgDown)
	}
	out := ansi.Strip(m.View().Content)
	if !strings.Contains(out, "last-piece") || !strings.Contains(out, "Browser sign-in") || !strings.Contains(out, "ctrl+c") {
		t.Fatalf("paging failed to expose end of auth URL with fixed chrome:\n%s", out)
	}
	for range 10 {
		m = pressWizard(m, tea.KeyPgUp)
	}
	if got := ansi.Strip(m.View().Content); got != initial {
		t.Fatalf("paging back did not return to the first page:\n%s", got)
	}
}

func TestWizardThemeIsLocalAndUsesSavedConfig(t *testing.T) {
	m := newLayoutTestWizard(t)
	if m.palette.Name != themes.DefaultName {
		t.Fatalf("first-run theme = %q, want %q", m.palette.Name, themes.DefaultName)
	}
	original := m.View().Content
	fromConfig := func(text string) wizardModel {
		t.Helper()
		if err := os.WriteFile(m.opts.ConfigPath, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return buildWizardModel(context.Background(), m.opts, EnvSnapshot{}, OllamaProbeResult{}, noLayoutTestModels)
	}
	saved := fromConfig("[theme]\nname = 'nord'\n")
	if saved.palette.Name != "nord" || saved.View().Content == original || m.View().Content != original {
		t.Fatal("saved palette was not applied independently of the first wizard")
	}
	if broken := fromConfig("[theme]\nname = 'missing'\n"); broken.palette.Name != themes.DefaultName {
		t.Fatalf("unknown palette did not fall back: %q", broken.palette.Name)
	}
	if broken := fromConfig("[theme\n"); broken.palette.Name != themes.DefaultName {
		t.Fatalf("invalid config did not fall back: %q", broken.palette.Name)
	}
	t.Setenv("NO_COLOR", "1")
	mono := fromConfig("")
	if mono.palette.Name != "no-color" || mono.styles.background != nil || mono.View().BackgroundColor != nil ||
		strings.Contains(mono.View().Content, "\x1b[48;") {
		t.Fatal("colorless wizard should leave the terminal background alone")
	}
	t.Setenv("NO_COLOR", "")
	terminal := fromConfig("[theme]\nname = 'terminal'\n")
	light, _ := terminal.Update(tea.BackgroundColorMsg{Color: color.White})
	updated := light.(wizardModel)
	if updated.palette.Name != "terminal" || updated.styles.title.GetForeground() != lipgloss.Color("2") || terminal.styles.title.GetForeground() != lipgloss.Color("10") {
		t.Fatal("terminal background response did not select only the receiving wizard's light variant")
	}
	if strings.Contains(updated.View().Content, "\x1b[48;") || updated.View().BackgroundColor != nil {
		t.Fatal("transparent theme unexpectedly painted a background")
	}
}

func TestWizardEmbeddingConsentAtNarrowSizes(t *testing.T) {
	m := resizeWizard(newLayoutTestWizard(t), 42, 19)
	m.ollamaProbe = OllamaProbeResult{Reachable: true, DetectedLocally: true, BaseURL: "http://localhost:11434", Models: []string{"nomic-embed-text"}}
	idx := catalogIndex("openrouter")
	m.inputs[idx].configured, m.inputs[idx].chosenModel = true, "example/chat"
	m = pressWizard(pressWizard(m.enterMemorySearch(), tea.KeyUp), tea.KeyEnter)
	m = pressWizard(m, tea.KeyDown)
	view := strings.Join(strings.Fields(strings.ReplaceAll(ansi.Strip(m.View().Content), "│", " ")), " ")
	for _, phrase := range []string{"Send prompts and memory notes", "http://localhost:11434", "past chats for indexing", "Allow embeddings"} {
		if !strings.Contains(view, phrase) {
			t.Errorf("missing %q from rendered consent: %s", phrase, view)
		}
	}
	if tiny := pressWizard(resizeWizard(m, 42, 7), tea.KeyEnter); tiny.step != stepMemorySearch || tiny.embedChosenModel != "" {
		t.Fatal("accepted consent with disclosure clipped")
	}
	accepted := pressWizard(m, tea.KeyEnter)
	if accepted.step != stepReview || accepted.finalPlan.EmbeddingEndpoint != m.ollamaProbe.BaseURL {
		t.Fatalf("visible consent did not pin the endpoint: %+v", accepted.finalPlan)
	}
	_, err := Apply(accepted.finalPlan, WriteOptions{ConfigPath: m.opts.ConfigPath, EnvPath: filepath.Join(t.TempDir(), ".env")})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(m.opts.ConfigPath)
	if err != nil || cfg.Retrieval.EmbeddingEndpoint != m.ollamaProbe.BaseURL || cfg.Retrieval.Strategy != "auto" {
		t.Fatalf("approved endpoint not persisted: %+v, %v", cfg.Retrieval, err)
	}
}
