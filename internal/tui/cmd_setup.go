package tui

import (
	"os"
	"os/exec"

	tea "charm.land/bubbletea/v2"

	"github.com/yottadynamics/yottacode/internal/config"
)

// setupDoneMsg fires when the suspended `yottacode setup` subprocess
// returns. The TUI reloads config.toml without rebuilding the active runtime.
type setupDoneMsg struct {
	err error
}

// cmdSetup handles `/setup` — suspends the TUI, spawns
// `<self> setup` as a subprocess, and reloads config when it returns.
//
// Spawning a subprocess (rather than nesting a tea.Program inside the
// chat program) keeps the two Bubbletea programs from fighting over
// the same TTY. tea.ExecProcess hands the terminal off cleanly and
// restores it when the child exits.
func cmdSetup(m Model, _ []string) (Model, tea.Cmd) {
	self, err := os.Executable()
	if err != nil {
		m.appendLine(styleError.Render(SysMsg(SysFailure, "setup", "resolve binary", err.Error())))
		return m, nil
	}
	cmd := exec.Command(self, "setup")
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = os.Environ()
	return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
		return setupDoneMsg{err: err}
	})
}

// handleSetupDone is called from the model's main Update switch. We
// reload config.toml and patch the in-memory file config so any new
// tunables take effect on the next turn. We do NOT swap the active
// adapter mid-session — the user can do that with /provider use or
// by quitting and relaunching, since changing the adapter mid-flight
// would require rebuilding the system prompt and the connection
// probe; that's a clear restart-worthy event.
func handleSetupDone(m Model, msg setupDoneMsg) (Model, tea.Cmd) {
	if msg.err != nil {
		m.appendLine(styleError.Render(SysMsg(SysFailure, "setup", "failed", msg.err.Error())))
		return m, nil
	}
	cfgPath, err := config.DefaultPath()
	if err != nil {
		m.appendLine(styleError.Render(SysMsg(SysFailure, "setup", "config path", err.Error())))
		return m, nil
	}
	newCfg, err := config.Load(cfgPath)
	if err != nil {
		m.appendLine(styleError.Render(SysMsg(SysFailure, "setup", "config reload", err.Error())))
		return m, nil
	}
	before, after := m.fileCfg.Retrieval, newCfg.Retrieval
	m.fileCfg = newCfg
	m.appendLine(styleAuto.Render(SysMsg(SysSuccess, "setup", "config reloaded", setupReloadHint(before, after))))
	return m, nil
}

func setupReloadHint(before, after config.RetrievalConfig) string {
	if before.Strategy != after.Strategy || before.EmbeddingModel != after.EmbeddingModel || before.EmbeddingEndpoint != after.EmbeddingEndpoint {
		if after.Strategy == "auto" || after.Strategy == "semantic" {
			return "restart yottacode to apply embedding changes, then run /memory reindex for existing notes"
		}
		return "restart yottacode to apply the memory search change"
	}
	return "/provider use <name> or restart"
}
