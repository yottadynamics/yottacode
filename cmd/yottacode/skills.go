package main

// `yottacode skills` is the user-facing surface for managing Agent
// Skills outside the TUI. Mirrors the in-TUI `/skills install|list|
// show|uninstall` subcommands so authoring, scripting, and CI flows
// don't have to round-trip through a Bubbletea session.

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/yottadynamics/yottacode/internal/skills"
	"github.com/yottadynamics/yottacode/internal/usercmd"
)

func newSkillsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "skills",
		Short: "Install, list, show, and remove Agent Skills",
		Long: `Manage SKILL.md-format Agent Skills stored under
~/.yottacode/skills/. Run without a subcommand for help.

  install <source>   install from official/<name>, a skills.sh page,
                     a GitHub URL/shorthand, a local path, or
                     https://.../SKILL.md URL
  list               list every loaded skill (built-in + user + project)
  show <name>        print the body of a loaded skill
  uninstall <name>   remove a user-installed skill from ~/.yottacode/skills/
  check [name]       compare installed bytes against ~/.yottacode/skills/.lock.json
  update [name]      re-fetch installed skills from their recorded source
  catalog refresh    refresh the offline official catalog metadata cache
  enable <name>...   approve the selected definitions for future sessions
  disable <name>...  revoke approval for the selected definitions
  new <slug>         scaffold a starter SKILL.md under ~/.yottacode/skills/<slug>/
  validate <path>    parse a SKILL.md (or skill dir) and report errors`,
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(
		newSkillsInstallCmd(),
		newSkillsListCmd(),
		newSkillsShowCmd(),
		newSkillsUninstallCmd(),
		newSkillsCheckCmd(),
		newSkillsUpdateCmd(),
		newSkillsCatalogCmd(),
		newSkillsEnableCmd(),
		newSkillsDisableCmd(),
		newSkillsNewCmd(),
		newSkillsValidateCmd(),
	)
	return cmd
}

func newSkillsInstallCmd() *cobra.Command {
	var force, project bool
	c := &cobra.Command{
		Use:   "install <source>",
		Short: "Install a SKILL.md from official/<name>, a local path, URL, or GitHub shorthand",
		Long: `Install one Agent Skill into ~/.yottacode/skills/<slug>/, where
<slug> is taken from the SKILL.md frontmatter ` + "`name`" + `.

Accepted source shapes:

  official/<name>            public official yottacode-skills catalog
  https://www.skills.sh/<owner>/<repo>/<skill>
                              skills.sh page URL (copies resources)
  ./path/to/skill           local directory containing SKILL.md
  ./path/to/skill/SKILL.md  local SKILL.md file (copies sibling resources)
  https://.../SKILL.md      non-GitHub single-file fetch
  owner/repo/path/to/skill  GitHub shorthand (copies resources from archive)
  https://github.com/owner/repo/tree/<ref>/path/to/skill
  https://github.com/owner/repo/blob/<ref>/path/to/skill/SKILL.md
  https://raw.githubusercontent.com/owner/repo/<ref>/path/to/skill/SKILL.md
                              GitHub URLs (copies resources from archive)

Refuses to overwrite an existing install unless --force is set.

With --project the skill goes into <cwd>/.yottacode/skills/ instead, so it
can be committed and shared with the team. Project skills take precedence
over user and bundled skills of the same name.

Official and local-path installs are enabled for future sessions
automatically for the installed definition. Project approvals apply only
to this project and these contents.
GitHub/URL installs stay disabled until you review and enable them
via skills enable or /skills enable — they may carry scripts you haven't seen.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			opts := skills.InstallOptions{Source: args[0], Force: force}
			if project {
				opts.Scope, opts.Cwd = skills.ScopeProject, cwd
			}
			res, err := skills.Install(opts)
			if err != nil {
				return err
			}
			label := string(res.SourceType)
			if res.Skill.Source == skills.ScopeProject {
				label += ", project scope"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "installed %s (%s) at %s\n", res.Skill.Name, label, res.Dir)
			for _, w := range res.Warnings {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", w)
			}
			if len(res.Scripts) > 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "contains %d script(s) the agent can run: %s\n",
					len(res.Scripts), strings.Join(res.Scripts, ", "))
			}
			if err := skills.RecordInstall(cwd, res); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: save activation preference: %s\n", err)
			} else if usercmd.Reserved[res.Skill.Name] {
				fmt.Fprintln(cmd.OutOrStdout(), "not enabled — the name is reserved")
			} else if skills.AutoEnableInstall(res) {
				fmt.Fprintf(cmd.OutOrStdout(), "enabled for future sessions when this %s definition is the one loaded\n", res.Skill.Source)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "not enabled — review the installed %s definition before enabling it\n", res.Skill.Source)
			}
			return nil
		},
	}
	c.Flags().BoolVarP(&force, "force", "f", false, "Overwrite an existing skill of the same name")
	c.Flags().BoolVar(&project, "project", false, "Install into <cwd>/.yottacode/skills (committable, shared with the team) instead of ~/.yottacode/skills")
	return c
}

// scopeRootFor resolves the --project flag to the scope and destination
// for check and update.
func scopeRootFor(project bool) (string, skills.Scope, error) {
	scope := skills.ScopeUser
	cwd := ""
	if project {
		scope = skills.ScopeProject
		var err error
		if cwd, err = os.Getwd(); err != nil {
			return "", "", err
		}
	}
	root, err := skills.ScopeRoot(scope, cwd)
	return root, scope, err
}

// skillNameCompletion offers loaded skill names for shell completion of
// commands whose positional args are skill names.
func skillNameCompletion(_ *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	res, err := skills.LoadAll(cwd, usercmd.Reserved)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return completeSkillNames(res.Skills, args, toComplete), cobra.ShellCompDirectiveNoFileComp
}

// uninstallSkillNameCompletion searches only the scope uninstall will touch.
func uninstallSkillNameCompletion(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	scope := skills.ScopeUser
	cwd := ""
	if project, _ := cmd.Flags().GetBool("project"); project {
		var err error
		cwd, err = os.Getwd()
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		scope = skills.ScopeProject
	}
	res, err := skills.LoadScoped(cwd, scope)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return completeSkillNames(res.Skills, args, toComplete), cobra.ShellCompDirectiveNoFileComp
}

func completeSkillNames(loaded []skills.Skill, args []string, toComplete string) []string {
	var out []string
	for _, sk := range loaded {
		if slices.Contains(args, sk.Name) || !strings.HasPrefix(sk.Name, toComplete) {
			continue
		}
		out = append(out, sk.Name+"\t"+string(sk.Source))
	}
	slices.Sort(out)
	return out
}

// truncateRunes returns at most n runes of s, suffixed with "…" when
// truncation happens. Used by `skills list` to fit each row inside
// the terminal width. Counts runes so multi-byte characters don't
// blow up the visual column width.
func truncateRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n == 1 {
		return "…"
	}
	return string(r[:n-1]) + "…"
}

func newSkillsShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show <name>",
		Short: "Print a loaded skill's metadata and body",
		Args:  cobra.ExactArgs(1),

		ValidArgsFunction: skillNameCompletion,
		RunE: func(cmd *cobra.Command, args []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			res, err := skills.LoadAll(cwd, usercmd.Reserved)
			if err != nil {
				return err
			}
			sk := skills.Find(res.Skills, args[0])
			if sk == nil {
				return fmt.Errorf("no skill named %q (run 'yottacode skills list' to see what's loaded)", args[0])
			}
			fmt.Fprint(cmd.OutOrStdout(), renderSkillShow(*sk))
			return nil
		},
	}
}

// renderSkillShow formats a Skill for the `show` surface. Splits
// metadata across its own block above the body so attribution +
// upstream pointers are easy to spot when vetting a community
// skill. Empty fields are dropped so the header stays compact for
// built-in skills (which generally don't populate them).
func renderSkillShow(sk skills.Skill) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n_%s — %s_\n\n", sk.Name, sk.Source, sk.SourcePath)
	lines := sk.DetailLines()
	for _, l := range lines {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	// Blank line before the body when any metadata was rendered, so the
	// body's `#` heading visually separates from the metadata block.
	if len(lines) > 0 {
		b.WriteByte('\n')
	}
	b.WriteString(sk.Body)
	b.WriteByte('\n')
	return b.String()
}

func newSkillsUninstallCmd() *cobra.Command {
	var project bool
	c := &cobra.Command{
		Use:     "uninstall <name>",
		Aliases: []string{"remove", "rm"},
		Short:   "Remove an installed skill",
		Long: `Uninstall removes a skill from ~/.yottacode/skills/. Built-in skills
are embedded in the binary and cannot be removed.

Project-scope skills (<cwd>/.yottacode/skills/) are usually committed
source, so they are only removed when you pass --project explicitly.`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: uninstallSkillNameCompletion,
		RunE: func(cmd *cobra.Command, args []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			scope := skills.ScopeUser
			if project {
				scope = skills.ScopeProject
			}
			path, err := skills.UninstallScoped(args[0], scope, cwd)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "removed %s\n", path)
			if err := skills.ForgetActivation(cwd, args[0], scope); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: scrub activation preference: %s\n", err)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&project, "project", false, "Remove from <cwd>/.yottacode/skills instead of ~/.yottacode/skills")
	return c
}

// newSkillsCheckCmd reports drift between the installed bytes and the
// lockfile's recorded hash. Read-only — exits non-zero only when
// invoked with a name that doesn't exist; per-skill modified/orphan
// statuses are reported but don't fail the command.
func newSkillsCheckCmd() *cobra.Command {
	var project, remote bool
	c := &cobra.Command{
		Use:   "check [name]",
		Short: "Check installed skills for drift from the lockfile",
		Long: `Compare each installed skill's current bytes to the hash recorded
in ~/.yottacode/skills/.lock.json. Reports:

  ok                  installed bytes match the lockfile
  modified            on-disk copy was edited after install
  missing-lock        installed but not tracked (reinstall to record)
  orphaned-lock       lockfile entry exists but the dir is gone
  hash-error          couldn't read the installed dir
  unapproved-source   project lockfile source has no matching local approval

With no name argument, every tracked + installed skill is checked.

By default the check is offline. With --remote, each tracked skill is also
re-fetched from its recorded source into a scratch directory and compared;
a skill whose upstream differs is annotated "(update available)" — run
'yottacode skills update' to apply it. Nothing installed is modified.

--project checks <cwd>/.yottacode/skills instead of ~/.yottacode/skills.`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: skillNameCompletion,
		RunE: func(cmd *cobra.Command, args []string) error {
			root, scope, err := scopeRootFor(project)
			if err != nil {
				return err
			}
			opts := skills.CheckOptions{Scope: scope, DestRoot: root, Remote: remote}
			if len(args) == 1 {
				opts.Name = args[0]
			}
			results, err := skills.Check(opts)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(results) == 0 {
				fmt.Fprintln(out, "(no installed skills)")
				return nil
			}
			maxName := 4
			for _, r := range results {
				if l := len(r.Name); l > maxName {
					maxName = l
				}
			}
			for _, r := range results {
				line := fmt.Sprintf("%-*s  %s", maxName, r.Name, r.Status)
				if note := r.Note(); note != "" {
					line += "  (" + note + ")"
				}
				fmt.Fprintln(out, line)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&project, "project", false, "Check <cwd>/.yottacode/skills instead of ~/.yottacode/skills")
	c.Flags().BoolVar(&remote, "remote", false, "Also compare each tracked skill with its upstream source (network)")
	return c
}

func newSkillsEnableCmd() *cobra.Command { return newSkillsToggleCmd(true) }

func newSkillsDisableCmd() *cobra.Command { return newSkillsToggleCmd(false) }

func newSkillsToggleCmd(on bool) *cobra.Command {
	verb := "disable"
	short := "Stop enabling the selected skill definitions in new sessions"
	if on {
		verb = "enable"
		short = "Approve the selected skill definitions for new sessions"
	}
	return &cobra.Command{
		Use:               verb + " <name>...",
		Short:             short,
		Args:              cobra.MinimumNArgs(1),
		ValidArgsFunction: skillNameCompletion,
		RunE: func(cmd *cobra.Command, args []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			res, err := skills.LoadAll(cwd, usercmd.Reserved)
			if err != nil {
				return err
			}
			changes := make([]skills.ActivationChange, 0, len(args))
			for _, name := range args {
				changes = append(changes, skills.ActivationChange{Skill: skills.Find(res.Skills, name), Name: name, On: on})
			}
			if err := skills.SetActivation(cwd, changes); err != nil {
				return err
			}
			for _, change := range changes {
				if change.Skill != nil {
					fmt.Fprintf(cmd.OutOrStdout(), "%sd %s (%s) for future sessions\n", verb, change.Name, change.Skill.Source)
				} else {
					fmt.Fprintf(cmd.OutOrStdout(), "cleared stale activation for %s\n", change.Name)
				}
			}
			return nil
		},
	}
}

// newSkillsNewCmd scaffolds a starter SKILL.md so a new author
// doesn't have to copy/paste frontmatter from another skill. Refuses
// to overwrite an existing dir unless --force is set.
func newSkillsNewCmd() *cobra.Command {
	var force bool
	c := &cobra.Command{
		Use:   "new <slug>",
		Short: "Scaffold a starter SKILL.md under ~/.yottacode/skills/<slug>/",
		Long: `Create ~/.yottacode/skills/<slug>/SKILL.md with placeholder
frontmatter (name, description, license, author, source-url) and a
body template. Fill in the TODO markers, then test with
` + "`yottacode skills validate ~/.yottacode/skills/<slug>`" + `.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, err := skills.NewSkill(skills.NewSkillOptions{
				Slug:  args[0],
				Force: force,
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "wrote %s\n", res.SkillFile)
			return nil
		},
	}
	c.Flags().BoolVarP(&force, "force", "f", false, "Overwrite an existing dir of the same slug")
	return c
}

// newSkillsValidateCmd runs the loader's parser against a SKILL.md
// (or a skill dir) and reports the first error or "ok". Useful in
// CI for community-contributed skills.
func newSkillsValidateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "validate <path>",
		Short: "Parse a SKILL.md (or skill dir) and report errors",
		Long: `Validates a SKILL.md against the same rules the runtime loader
applies (frontmatter shape, required fields, name pattern, length
caps, body non-empty). When path is a directory, the name field
must match the directory name; when path points at a bare SKILL.md
file, the name/dir match is skipped (CI / authoring use case).`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res := skills.Validate(args[0])
			out := cmd.OutOrStdout()
			if res.Err != nil {
				fmt.Fprintf(out, "%s: %v\n", res.Path, res.Err)
				return res.Err
			}
			fmt.Fprintf(out, "%s: ok (%s — %s)\n", res.Path, res.Skill.Name, res.Skill.Description)
			return nil
		},
	}
}

func newSkillsCatalogCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "catalog",
		Short: "Manage the offline official skills catalog metadata",
		Args:  cobra.NoArgs,
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "refresh",
		Short: "Refresh official catalog metadata from yottacode-skills",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			rows, err := skills.RefreshOfficialCatalog(skills.OfficialCatalogOptions{})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "refreshed official catalog (%d skills)\n", len(rows))
			return nil
		},
	})
	return cmd
}

// newSkillsUpdateCmd re-fetches installed skills from their recorded
// source. With no name argument, updates every tracked skill;
// otherwise updates just the named one. --force overrides the
// user-modified skip so an edited install can be reset to upstream.
func newSkillsUpdateCmd() *cobra.Command {
	var force, dryRun, diff, project bool
	c := &cobra.Command{
		Use:   "update [name]",
		Short: "Re-fetch installed skills from their recorded source",
		Long: `Walk the lockfile (~/.yottacode/skills/.lock.json) and re-run the
installer for each entry against its originally-recorded source.

By default skips any skill whose on-disk hash diverges from the
lockfile's recorded hash (so a hand-edit isn't silently overwritten);
pass --force to overwrite edits already present. Edits detected during the fetch
are preserved even with --force. With --dry-run, nothing is changed:
each source is fetched into a scratch directory and compared, so you can
see what an update would do first. Add --diff to preview available changes
in detail; --diff requires --dry-run. --project targets
<cwd>/.yottacode/skills instead of ~/.yottacode/skills.

Reports per skill:

  updated                 new bytes differ from what was installed
  unchanged               re-fetched, byte-identical
  update-available        --dry-run only: upstream differs from the install
  skipped-user-modified   on-disk hash diverges; --force to overwrite
  skipped-no-lockfile     skill has no lockfile entry (pre-Phase 2)
  error                   refetch failed`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: skillNameCompletion,
		RunE: func(cmd *cobra.Command, args []string) error {
			if diff && !dryRun {
				return fmt.Errorf("--diff requires --dry-run")
			}
			root, scope, err := scopeRootFor(project)
			if err != nil {
				return err
			}
			opts := skills.UpdateOptions{Scope: scope, DestRoot: root, Force: force, DryRun: dryRun, Diff: diff}
			if len(args) == 1 {
				opts.Name = args[0]
			}
			results, err := skills.Update(opts)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(results) == 0 {
				fmt.Fprintln(out, "(no tracked skills to update)")
				return nil
			}
			maxName := 4
			for _, r := range results {
				if l := len(r.Name); l > maxName {
					maxName = l
				}
			}
			var failed []string
			for _, r := range results {
				line := fmt.Sprintf("%-*s  %s", maxName, r.Name, r.Status)
				if r.Message != "" {
					line += "  (" + r.Message + ")"
				}
				fmt.Fprintln(out, line)
				if r.Diff != "" {
					fmt.Fprintln(out, r.Diff)
				}
				if r.Status == skills.UpdateError {
					failed = append(failed, r.Name)
				}
			}
			if len(failed) > 0 {
				// The report above has the per-skill details; main prints the summary.
				cmd.SilenceUsage = true
				cmd.SilenceErrors = true
				return fmt.Errorf("skill update failed for %s", strings.Join(failed, ", "))
			}
			return nil
		},
	}
	c.Flags().BoolVarP(&force, "force", "f", false, "Overwrite user-modified installs")
	c.Flags().BoolVarP(&dryRun, "dry-run", "n", false, "Report what would change without modifying anything")
	c.Flags().BoolVar(&diff, "diff", false, "Preview available changes in detail (requires --dry-run)")
	c.Flags().BoolVar(&project, "project", false, "Update <cwd>/.yottacode/skills instead of ~/.yottacode/skills")
	return c
}
