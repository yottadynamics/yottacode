package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/yottadynamics/yottacode/internal/agent"
	"github.com/yottadynamics/yottacode/internal/config"
	"github.com/yottadynamics/yottacode/internal/skills"
	"github.com/yottadynamics/yottacode/internal/usercmd"
)

// cmdSkills is the /skills entry point. No args opens the inline
// picker (the original behavior — multi-select to enable for the
// session). With args, dispatches to install / list / show /
// uninstall — the slash mirror of the `yottacode skills` CLI tree, so
// users don't have to leave the TUI to manage what's installed.
func cmdSkills(m Model, args []string) (Model, tea.Cmd) {
	if len(args) == 0 {
		m.openSkillsMenu()
		return m, nil
	}
	switch args[0] {
	case "install":
		return cmdSkillsInstall(m, args[1:])
	case "official":
		return cmdSkillsInstallOfficial(m, args[1:])
	case "list", "ls":
		// Catalog covers what "list" used to do (loaded skills with
		// source + description) and adds tabs + filter + per-row
		// actions on top. The flat-text /skills list dump was
		// redundant *and* badly wrapped on long descriptions in
		// narrow terminals; redirecting preserves user muscle
		// memory while routing them to the better view. The CLI
		// `yottacode skills list` remains for scripting use.
		return skillsMenuOpenCatalog(m)
	case "catalog":
		return cmdSkillsCatalog(m, args[1:])
	case "show":
		return cmdSkillsShow(m, args[1:])
	case "enable":
		return cmdSkillsToggle(m, args[1:], true)
	case "disable":
		return cmdSkillsToggle(m, args[1:], false)
	case "new":
		return cmdSkillsNew(m, args[1:])
	case "validate":
		return cmdSkillsValidate(m, args[1:])
	case "uninstall", "remove", "rm":
		return cmdSkillsUninstall(m, args[1:])
	case "check":
		return cmdSkillsCheck(m, args[1:])
	case "update":
		return cmdSkillsUpdate(m, args[1:])
	default:
		m.appendLine(styleError.Render(
			"[skills] unknown subcommand " + args[0] +
				" (try: list, install <source> [--force] [--project], official <name>, catalog refresh, show <name>, enable <name>..., disable <name>..., new <slug>, validate <path>, uninstall <name> [--project], check [name] [--remote] [--project], " + skillsUpdateUsage + ")"))
		return m, nil
	}
}

// cmdSkillsInstall parses the source + optional --force flag, runs
// the installer, and refreshes the session's loaded-skills state so
// the new skill is immediately visible to /skills, /help, and the
// slash dispatcher.
func cmdSkillsInstall(m Model, args []string) (Model, tea.Cmd) {
	var source string
	var force, project bool
	for _, a := range args {
		switch a {
		case "--force", "-f":
			force = true
		case "--project":
			project = true
		default:
			if source == "" {
				source = a
			}
		}
	}
	if source == "" {
		m.appendLine(styleError.Render("usage: /skills install <source> [--force] [--project]"))
		return m, nil
	}
	opts := skills.InstallOptions{Source: source, Force: force}
	if project {
		opts.Scope, opts.Cwd = skills.ScopeProject, m.cwd
	}
	res, err := skills.Install(opts)
	if err != nil {
		m.appendLine(styleError.Render("[skills] install: " + err.Error()))
		return m, nil
	}
	label := string(res.SourceType)
	if res.Skill.Source == skills.ScopeProject {
		label += ", project scope"
	}
	m.appendLine(styleAuto.Render(fmt.Sprintf(
		"[skills] installed %s (%s) at %s", res.Skill.Name, label, res.Dir)))
	for _, w := range res.Warnings {
		m.appendLine(styleError.Render("[skills] warning: " + w))
	}
	if note := scriptsNotice(res); note != "" {
		m.appendLine(styleMeta.Render(note))
	}
	return finishSkillsInstall(m, res), nil
}

func finishSkillsInstall(m Model, res skills.InstallResult) Model {
	var failed []skills.Skill
	if err := skills.RecordInstall(m.cwd, res); err != nil {
		failed = append(failed, res.Skill)
		m.appendLine(styleError.Render("[skills] save activation preference: " + err.Error()))
	}
	m = reloadSkillsRegistry(m, failed...)
	if usercmd.Reserved[res.Skill.Name] {
		m.appendLine(styleMeta.Render("[skills] not enabled — the name is reserved"))
	} else if sk := skills.Find(m.skills, res.Skill.Name); sk != nil && sk.Source != res.Skill.Source {
		m.appendLine(styleMeta.Render("[skills] installed definition is shadowed by the " + string(sk.Source) + " skill; that skill's activation was not changed"))
	} else if !skills.AutoEnableInstall(res) {
		m.appendLine(styleMeta.Render("[skills] external skill installed disabled; review with /skills show " + res.Skill.Name + ", then /skills enable " + res.Skill.Name))
	}
	return m
}

// scriptsNotice summarizes the scripts an install shipped, so the user sees
// what the agent could run before enabling it. Empty when there are none.
func scriptsNotice(res skills.InstallResult) string {
	if len(res.Scripts) == 0 {
		return ""
	}
	return fmt.Sprintf("[skills] %s ships %d script(s) the agent can run: %s",
		res.Skill.Name, len(res.Scripts), strings.Join(res.Scripts, ", "))
}

// cmdSkillsToggle persists changes to the selected definitions, not just names.
func cmdSkillsToggle(m Model, args []string, on bool) (Model, tea.Cmd) {
	verb := "disable"
	if on {
		verb = "enable"
	}
	if len(args) == 0 {
		m.appendLine(styleError.Render("usage: /skills " + verb + " <name>..."))
		return m, nil
	}
	if m.skillTool == nil {
		m.appendLine(styleError.Render("[skills] not available in this session"))
		return m, nil
	}
	changes := make([]skills.ActivationChange, 0, len(args))
	for _, name := range args {
		changes = append(changes, skills.ActivationChange{Skill: skills.Find(m.skillTool.All, name), Name: name, On: on})
	}
	if err := skills.SetActivation(m.cwd, changes); err != nil {
		m.appendLine(styleError.Render("[skills] " + verb + ": " + err.Error()))
		return reloadSkillsRegistry(m), nil
	}
	m = reloadSkillsRegistry(m)
	m.appendLine(styleAuto.Render(fmt.Sprintf("[skills] %sd %s (next turn will see the updated set)", verb, strings.Join(args, ", "))))
	return m, nil
}

// cmdSkillsNew scaffolds a starter SKILL.md under the user skills dir and
// reloads the registry so the new (still TODO-filled) skill shows in the
// Catalog. It is not auto-enabled: the template body is a placeholder.
func cmdSkillsNew(m Model, args []string) (Model, tea.Cmd) {
	var slug string
	var force bool
	for _, a := range args {
		switch a {
		case "--force", "-f":
			force = true
		default:
			if slug == "" {
				slug = a
			}
		}
	}
	if slug == "" {
		m.appendLine(styleError.Render("usage: /skills new <slug> [--force]"))
		return m, nil
	}
	res, err := skills.NewSkill(skills.NewSkillOptions{Slug: slug, Force: force})
	if err != nil {
		m.appendLine(styleError.Render("[skills] new: " + err.Error()))
		return m, nil
	}
	m.appendLine(styleAuto.Render("[skills] wrote " + res.SkillFile + " — fill in the TODO markers, then /skills validate " + res.Dir))
	return reloadSkillsRegistry(m), nil
}

// cmdSkillsValidate runs the loader's parser against a SKILL.md (or skill
// dir) and reports the result, so authors can lint without leaving the TUI.
func cmdSkillsValidate(m Model, args []string) (Model, tea.Cmd) {
	if len(args) == 0 {
		m.appendLine(styleError.Render("usage: /skills validate <path>"))
		return m, nil
	}
	res := skills.Validate(args[0])
	if res.Err != nil {
		m.appendLine(styleError.Render(fmt.Sprintf("[skills] %s: %v", res.Path, res.Err)))
		return m, nil
	}
	m.appendLine(styleAuto.Render(fmt.Sprintf("[skills] %s: ok (%s — %s)", res.Path, res.Skill.Name, res.Skill.Description)))
	return m, nil
}

// cmdSkillsInstallOfficial installs a public official skill by slug. It is a
// terse alias for `/skills install official/<slug>` so the shortcut remains
// discoverable without overloading the generic source parser in help text.
func cmdSkillsInstallOfficial(m Model, args []string) (Model, tea.Cmd) {
	if len(args) == 0 {
		m.appendLine(styleError.Render("usage: /skills official <name>"))
		return m, nil
	}
	return cmdSkillsInstall(m, []string{skills.OfficialPrefix + strings.TrimPrefix(args[0], skills.OfficialPrefix)})
}

// cmdSkillsCheck runs the drift check and dumps one line per skill.
// Read-only — no registry reload needed.
func cmdSkillsCheck(m Model, args []string) (Model, tea.Cmd) {
	opts := skills.CheckOptions{}
	var project bool
	for _, a := range args {
		switch a {
		case "--remote":
			opts.Remote = true
		case "--project":
			project = true
		default:
			if opts.Name == "" {
				opts.Name = a
			}
		}
	}
	if project {
		root, err := skills.ScopeRoot(skills.ScopeProject, m.cwd)
		if err != nil {
			m.appendLine(styleError.Render("[skills] check: " + err.Error()))
			return m, nil
		}
		opts.Scope, opts.DestRoot = skills.ScopeProject, root
	}
	if opts.Remote {
		// Re-fetching every tracked source is network-bound; run it off the
		// UI goroutine so the TUI stays responsive.
		m.appendLine(styleMeta.Render("[skills] checking upstream sources…"))
		return m, runSkillsReportCmd("check", func() (string, error) {
			results, err := skills.Check(opts)
			if err != nil {
				return "", err
			}
			return formatCheckResults(results), nil
		})
	}
	results, err := skills.Check(opts)
	if err != nil {
		m.appendLine(styleError.Render("[skills] check: " + err.Error()))
		return m, nil
	}
	m.appendLine(formatCheckResults(results))
	return m, nil
}

// formatCheckResults renders one line per skill for /skills check.
func formatCheckResults(results []skills.CheckResult) string {
	if len(results) == 0 {
		return "(no installed skills)"
	}
	maxName := 4
	for _, r := range results {
		if l := len(r.Name); l > maxName {
			maxName = l
		}
	}
	var b strings.Builder
	for _, r := range results {
		fmt.Fprintf(&b, "  %-*s  %s", maxName, r.Name, r.Status)
		if note := r.Note(); note != "" {
			b.WriteString("  (")
			b.WriteString(note)
			b.WriteString(")")
		}
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

// skillsReportMsg delivers the output of a slow slash subcommand (one that
// touches the network) back to the UI goroutine.
type skillsReportMsg struct {
	cmd  string
	text string
	err  error
}

// runSkillsReportCmd runs fn off the UI goroutine and reports its text (or
// error) as a skillsReportMsg.
func runSkillsReportCmd(name string, fn func() (string, error)) tea.Cmd {
	return func() tea.Msg {
		text, err := fn()
		return skillsReportMsg{cmd: name, text: text, err: err}
	}
}

func handleSkillsReport(m Model, msg skillsReportMsg) (Model, tea.Cmd) {
	if msg.err != nil {
		m.appendLine(styleError.Render("[skills] " + msg.cmd + ": " + msg.err.Error()))
		return m, nil
	}
	m.appendLine(msg.text)
	return m, nil
}

const skillsUpdateUsage = "update [name] [--force] [--dry-run [--diff]] [--project]"

// cmdSkillsUpdate validates arguments and prints per-skill status with optional
// previews. After a real update it reloads the registry so newly installed
// bytes flow to the next turn.
func cmdSkillsUpdate(m Model, args []string) (Model, tea.Cmd) {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		m.appendLine("usage: /skills " + skillsUpdateUsage + "\n--diff previews available changes and requires --dry-run.")
		return m, nil
	}
	opts := skills.UpdateOptions{}
	var project bool
	for _, a := range args {
		switch a {
		case "--force", "-f":
			opts.Force = true
		case "--dry-run", "-n":
			opts.DryRun = true
		case "--diff":
			opts.Diff = true
		case "--project":
			project = true
		default:
			if strings.HasPrefix(a, "-") {
				m.appendLine(styleError.Render(fmt.Sprintf("[skills] update: unknown flag %q", a)))
				return m, nil
			}
			if opts.Name != "" {
				m.appendLine(styleError.Render(fmt.Sprintf("[skills] update: unexpected argument %q (expected at most one skill name)", a)))
				return m, nil
			}
			opts.Name = a
		}
	}
	if opts.Diff && !opts.DryRun {
		m.appendLine(styleError.Render("[skills] update: --diff requires --dry-run"))
		return m, nil
	}
	if project {
		root, err := skills.ScopeRoot(skills.ScopeProject, m.cwd)
		if err != nil {
			m.appendLine(styleError.Render("[skills] update: " + err.Error()))
			return m, nil
		}
		opts.Scope, opts.DestRoot = skills.ScopeProject, root
	}
	if opts.DryRun {
		// A dry run still fetches every source; keep it off the UI goroutine.
		// Nothing on disk changes, so there is nothing to reload afterwards.
		m.appendLine(styleMeta.Render("[skills] fetching upstream sources (dry run)…"))
		return m, runSkillsReportCmd("update", func() (string, error) {
			results, err := skills.Update(opts)
			if err != nil {
				return "", err
			}
			return formatUpdateResults(results), nil
		})
	}
	results, err := skills.Update(opts)
	if err != nil {
		m.appendLine(styleError.Render("[skills] update: " + err.Error()))
		return m, nil
	}
	m.appendLine(formatUpdateResults(results))
	if len(results) == 0 {
		return m, nil
	}
	return reloadSkillsRegistry(m), nil
}

// formatUpdateResults renders each status row followed by its optional preview.
func formatUpdateResults(results []skills.UpdateResult) string {
	if len(results) == 0 {
		return "(no tracked skills to update)"
	}
	maxName := 4
	for _, r := range results {
		if l := len(r.Name); l > maxName {
			maxName = l
		}
	}
	var b strings.Builder
	for _, r := range results {
		fmt.Fprintf(&b, "  %-*s  %s", maxName, r.Name, r.Status)
		if r.Message != "" {
			b.WriteString("  (")
			b.WriteString(r.Message)
			b.WriteString(")")
		}
		b.WriteByte('\n')
		if r.Diff != "" {
			b.WriteString(r.Diff)
			b.WriteByte('\n')
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// cmdSkillsCatalog handles catalog maintenance subcommands. Browsing the
// catalog is offline; refresh is the explicit network operation that updates
// the local metadata cache.
func cmdSkillsCatalog(m Model, args []string) (Model, tea.Cmd) {
	if len(args) == 0 || args[0] != "refresh" {
		m.appendLine(styleError.Render("usage: /skills catalog refresh"))
		return m, nil
	}
	rows, err := skills.RefreshOfficialCatalog(skills.OfficialCatalogOptions{})
	if err != nil {
		m.appendLine(styleError.Render("[skills] catalog refresh: " + err.Error()))
		return m, nil
	}
	m.appendLine(styleAuto.Render(fmt.Sprintf("[skills] refreshed official catalog (%d skills)", len(rows))))
	return m, nil
}

// cmdSkillsShow prints the full body of one skill to the transcript.
// The Markdown isn't rendered through a styler — keeping it raw mirrors
// what the model receives via Skill(skill="<name>"), which is the
// useful comparison when authoring or debugging a skill.
func cmdSkillsShow(m Model, args []string) (Model, tea.Cmd) {
	if len(args) == 0 {
		m.appendLine(styleError.Render("usage: /skills show <name>"))
		return m, nil
	}
	if m.skillTool == nil {
		m.appendLine(styleError.Render("[skills] not available in this session"))
		return m, nil
	}
	name := args[0]
	sk := skills.Find(m.skillTool.All, name)
	if sk == nil {
		m.appendLine(styleError.Render("[skills] no skill named " + name))
		return m, nil
	}
	m.appendLine(renderSkillForTranscript(*sk))
	return m, nil
}

// renderSkillForTranscript formats a Skill for inline display in the
// transcript. Same shape as the CLI `show` output: header line +
// optional Author/Source metadata block + body. Empty metadata
// fields are dropped so built-ins (which usually don't populate
// them) stay compact.
func renderSkillForTranscript(sk skills.Skill) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n_%s — %s_\n", sk.Name, sk.Source, sk.SourcePath)
	for _, l := range sk.DetailLines() {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	b.WriteString(sk.Body)
	return b.String()
}

// cmdSkillsUninstall removes a user-scope skill (or a project-scope skill
// with --project) and refreshes the session.
func cmdSkillsUninstall(m Model, args []string) (Model, tea.Cmd) {
	var name string
	var project bool
	for _, a := range args {
		switch a {
		case "--project":
			project = true
		default:
			if name == "" {
				name = a
			}
		}
	}
	if name == "" {
		m.appendLine(styleError.Render("usage: /skills uninstall <name> [--project]"))
		return m, nil
	}
	scope := skills.ScopeUser
	if project {
		scope = skills.ScopeProject
	}
	path, err := skills.UninstallScoped(name, scope, m.cwd)
	if err != nil {
		m.appendLine(styleError.Render("[skills] uninstall: " + err.Error()))
		return m, nil
	}
	return finishSkillsUninstall(m, name, scope, path), nil
}

func finishSkillsUninstall(m Model, name string, scope skills.Scope, path string) Model {
	m.appendLine(styleAuto.Render("[skills] removed " + path))
	if err := skills.ForgetActivation(m.cwd, name, scope); err != nil {
		m.appendLine(styleError.Render("[skills] persistence scrub failed: " + err.Error()))
	}
	return reloadSkillsRegistry(m)
}

// reloadSkillsRegistry resolves the new active set before publishing it to
// the agent. If an install couldn't save its preference, keep that installed
// scope disabled in this session instead of reusing a legacy default.
func reloadSkillsRegistry(m Model, failedInstall ...skills.Skill) Model {
	res, err := skills.LoadAll(m.cwd, usercmd.Reserved)
	if err != nil {
		m.appendLine(styleError.Render("[skills] reload: " + err.Error()))
		return m
	}
	for _, w := range res.Warnings {
		m.appendLine(styleError.Render("[skills] " + w))
	}
	prefs, err := config.LoadSkillPreferences()
	if err != nil {
		m.appendLine(styleError.Render("[skills] read activation preferences: " + err.Error()))
		prefs = config.SkillsConfig{}
	}
	if m.skillTool != nil {
		on := skills.ActiveSet(m.cwd, res.Skills, prefs)
		for _, failed := range failedInstall {
			if sk := skills.Find(res.Skills, failed.Name); sk != nil && sk.Source == failed.Source {
				delete(on, failed.Name)
			}
		}
		m.skillTool.Replace(m.cwd, res.Skills, on)
	}
	m.skills = res.Skills
	return refreshSkillExposure(m)
}

func refreshSkillExposure(m Model) Model {
	var active []skills.Skill
	if m.skillTool != nil {
		active = m.skillTool.Active()
	}
	m.skillSlash = buildSessionSkillSlash(m.skills, active)
	if m.skillTool != nil {
		m, _ = recomposeSystemPromptWithSkills(m, active)
	}
	return m
}

func initialSkillSlash(loaded []skills.Skill, tool *agent.SkillTool) []slashCommand {
	if tool == nil {
		return buildSessionSkillSlash(loaded, nil)
	}
	return buildSessionSkillSlash(loaded, tool.Active())
}

// Non-project skills retain explicit user slash invocation even when hidden
// from the model. Unapproved project definitions must not replace that slash.
func buildSessionSkillSlash(loaded, active []skills.Skill) []slashCommand {
	var exposed []skills.Skill
	for _, sk := range loaded {
		if sk.Source != skills.ScopeProject || skills.Find(active, sk.Name) != nil {
			exposed = append(exposed, sk)
		}
	}
	return buildSkillSlash(exposed)
}

// buildSkillSlash converts loaded Agent Skills into the slashCommand
// shape the dispatcher and palette understand. Only skills with
// metadata.slash != "false" get an entry — skills can opt out of the
// palette when they're meant purely as model-side description-matched
// playbooks. Each Run closure injects the skill body as a synthetic
// user message so the model picks it up and continues the turn,
// mirroring what would happen if the model called the `Skill` tool.
func buildSkillSlash(loaded []skills.Skill) []slashCommand {
	if len(loaded) == 0 {
		return nil
	}
	out := make([]slashCommand, 0, len(loaded))
	for _, sk := range loaded {
		if !sk.SlashEnabled() {
			continue
		}
		out = append(out, slashCommand{
			Name:   sk.Name,
			Help:   sk.Description,
			Source: sk.SourcePath,
			// IsCustom stays false — skills are a distinct category
			// from custom commands. /help renders them under their
			// own "Skills:" header (see cmdHelp).
			PreservesTurn: false,
			Run:           skillCommandRun(sk),
		})
	}
	return out
}

// skillCommandRun returns the dispatcher closure for one skill.
// Mirrors customCommandRun's shape: render the compact "/<name>"
// invocation in scrollback, hand the full skill body to the agent as
// a synthetic user message. The model treats the body as guidance
// for the next reply, equivalent to having called the `Skill` tool
// with this skill's name. Any args after `/<name>` are appended so
// the user can pass context ("/remote-ops on prod-app-01").
func skillCommandRun(sk skills.Skill) func(Model, []string) (Model, tea.Cmd) {
	return func(m Model, args []string) (Model, tea.Cmd) {
		if sk.Source == skills.ScopeProject && (m.skillTool == nil || !m.skillTool.IsEnabled(sk.Name)) {
			m.appendLine(styleError.Render("[skills] project skill is not enabled"))
			return m, nil
		}
		if m.turnActive {
			m.appendLine(styleError.Render("[/" + sk.Name + "] a turn is already running — wait for it to finish or press Esc to cancel"))
			return m, nil
		}
		// Frame the body the same way Claude Code's system reminder
		// frames an invoked skill: explicit "follow this skill" header
		// so the model knows the next paragraph is a playbook, not a
		// task description. Append user-supplied args underneath so
		// "/remote-ops tail logs on prod-app-01" carries the user's
		// intent through.
		var b strings.Builder
		b.WriteString("Apply the following skill (")
		b.WriteString(sk.Name)
		b.WriteString("):\n\n")
		b.WriteString(strings.TrimSpace(sk.Body))
		if extra := strings.TrimSpace(strings.Join(args, " ")); extra != "" {
			b.WriteString("\n\nUser request: ")
			b.WriteString(extra)
		}
		display := "/" + sk.Name
		if len(args) > 0 {
			display += " " + strings.Join(args, " ")
		}
		out, c := m.startTurnWithDisplay(b.String(), display)
		return out.(Model), c
	}
}
