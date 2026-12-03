package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/yottadynamics/yottacode/internal/config"
	"github.com/yottadynamics/yottacode/internal/skills"
)

// newSkillsListCmd lists effective skills by default, or all definitions in
// an explicit scope, with enablement and lockfile drift. No network.
func newSkillsListCmd() *cobra.Command {
	var scope string
	var enabledOnly, asJSON bool
	c := &cobra.Command{
		Use:   "list",
		Short: "List skills with enablement and drift status",
		Long: `List effective skills (project overrides user, which overrides bundled).
Use --scope to list definitions in that scope, including shadowed ones.

Columns:

  SCOPE     bundled, user (~/.yottacode/skills) or project (<cwd>/.yottacode/skills)
  ENABLED   yes when this definition starts enabled in a new session (see 'skills enable' / 'skills disable')
  STATUS    installed skills only: ok (matches the lockfile), modified
            (hand-edited since install), untracked (no lockfile entry).
            Lockfile read or parse failures are reported on stderr instead.

Use --json for a stable machine-readable form (full descriptions, paths, and
scripts shipped by each skill).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var want skills.Scope
			switch strings.ToLower(scope) {
			case "":
			case "user":
				want = skills.ScopeUser
			case "project":
				want = skills.ScopeProject
			case "bundled", "builtin":
				want = skills.ScopeBuiltin
			default:
				return fmt.Errorf("invalid --scope %q (want user, project or bundled)", scope)
			}
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			prefs, cerr := config.LoadSkillPreferences()
			if cerr != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: read config: %v\n", cerr)
				prefs = config.SkillsConfig{}
			}
			entries, warnings, err := skills.Inventory(cwd, skills.InventoryOptions{
				Preferences: prefs,
				Scope:       want,
				EnabledOnly: enabledOnly,
			})
			if err != nil {
				return err
			}
			for _, w := range warnings {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", w)
			}
			out := cmd.OutOrStdout()
			if asJSON {
				if entries == nil {
					entries = []skills.InventoryEntry{}
				}
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(entries)
			}
			if len(entries) == 0 {
				fmt.Fprintln(out, "(no skills found)")
				return nil
			}
			writeSkillsTable(out, entries)
			return nil
		},
	}
	c.Flags().StringVar(&scope, "scope", "", "Only list skills from one scope: user, project, or bundled")
	c.Flags().BoolVar(&enabledOnly, "enabled", false, "Only list skills that start enabled")
	c.Flags().BoolVar(&asJSON, "json", false, "Emit JSON instead of a table")
	return c
}

// writeSkillsTable renders the list. On a TTY it prints a header and truncates
// descriptions to fit one line per row (soft-wrapping broke column alignment
// in narrow terminals); piped output keeps full descriptions and omits the
// header so existing `| grep` / `| awk` consumers keep working.
func writeSkillsTable(out interface{ Write([]byte) (int, error) }, entries []skills.InventoryEntry) {
	maxName := len("NAME")
	for _, e := range entries {
		maxName = max(maxName, len(e.Name))
	}
	const scopeW, enabledW, statusW = 9, 7, 9
	tty := term.IsTerminal(int(os.Stdout.Fd()))
	descMax := 0
	if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && tty {
		// <name>  <scope>  <enabled>  <status>  <description>
		descMax = w - maxName - scopeW - enabledW - statusW - 4*2
		if descMax < 20 {
			descMax = 0
		}
	}
	if tty {
		fmt.Fprintf(out, "%-*s  %-*s  %-*s  %-*s  %s\n", maxName, "NAME", scopeW, "SCOPE",
			enabledW, "ENABLED", statusW, "STATUS", "DESCRIPTION")
	}
	for _, e := range entries {
		enabled, status := "-", e.Status
		if e.Enabled {
			enabled = "yes"
		}
		if status == "" {
			status = "-"
		}
		desc := e.Description
		if descMax > 0 {
			desc = truncateRunes(desc, descMax)
		}
		fmt.Fprintf(out, "%-*s  %-*s  %-*s  %-*s  %s\n", maxName, e.Name, scopeW, e.Scope,
			enabledW, enabled, statusW, status, desc)
	}
}
