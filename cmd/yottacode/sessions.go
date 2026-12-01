package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/yottadynamics/yottacode/internal/cli"
	"github.com/yottadynamics/yottacode/internal/session"
	"github.com/yottadynamics/yottacode/internal/tui"
)

// newSessionsCmd builds the `yottacode sessions` subcommand tree.
// Mirrors the in-TUI /sessions picker (Resume / Rename / Export) plus
// a `list` for scripting / non-interactive workflows. The picker
// actions all have a non-interactive equivalent here.
//
// The bare `yottacode sessions` invocation prints help (cobra
// default) — there's no obvious "default action" for a command tree
// with four siblings.
func newSessionsCmd(opts *cli.ChatOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sessions",
		Short: "Inspect, resume, rename, export, or prune saved sessions",
		Long: `Sessions wraps the four actions the in-TUI /sessions picker exposes
into non-interactive cobra subcommands so they can be scripted or
called from CI, plus prune for freeing disk space.

  list     list saved sessions (newest first), optionally as JSON
  resume   launch the TUI on a saved session
  rename   set the friendly name on a saved session
  export   write a saved session to disk as Markdown or JSONL
  prune    delete old sessions and snapshots (dry run unless --yes)`,
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(
		newSessionsListCmd(),
		newSessionsResumeCmd(opts),
		newSessionsRenameCmd(),
		newSessionsExportCmd(),
		newSessionsPruneCmd(),
	)
	return cmd
}

// parseAge parses --older-than: a Go duration ("72h") or a whole number of
// days/weeks ("90d", "12w"), which time.ParseDuration lacks.
func parseAge(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("--older-than is required (e.g. 90d)")
	}
	for suffix, unit := range map[string]time.Duration{"d": 24 * time.Hour, "w": 7 * 24 * time.Hour} {
		if n, ok := strings.CutSuffix(s, suffix); ok {
			var v int
			if _, err := fmt.Sscanf(n, "%d", &v); err != nil || fmt.Sprint(v) != n || v <= 0 {
				return 0, fmt.Errorf("invalid age %q: want a positive whole number before %q", s, suffix)
			}
			return time.Duration(v) * unit, nil
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid age %q: use e.g. 90d, 12w or 72h", s)
	}
	return d, nil
}

// pruneListLimit caps how many candidate rows a dry run prints; the summary
// line always covers the full set.
const pruneListLimit = 50

// newSessionsPruneCmd deletes old session files and pre-summary snapshots.
// It is deliberately explicit: nothing is ever deleted automatically, the
// default is a dry run, and deletion needs --yes.
func newSessionsPruneCmd() *cobra.Command {
	var (
		olderThan     string
		snapshotsOnly bool
		includeNamed  bool
		yes           bool
	)
	cmd := &cobra.Command{
		Use:   "prune --older-than <age>",
		Short: "Delete old saved sessions and snapshots (dry run unless --yes)",
		Long: `Prune removes saved sessions, and the pre-summary snapshots written by
/summarize, that have not been saved to for at least --older-than
(e.g. 90d, 12w, 72h; minimum 24h). Age is the file's last-modified time, so
anything you touched recently is safe.

It never deletes anything unless you pass --yes; without it, prune prints
what it would remove and how much space that frees.

Sessions you gave a name (rename) are kept, along with their snapshots, unless
you pass --include-named. Use --snapshots-only to leave sessions alone and
remove only old snapshots.

A snapshot can be the only surviving copy of a session's pre-compaction
history: deleted files are not recoverable. Review the dry run first.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			age, err := parseAge(olderThan)
			if err != nil {
				return err
			}
			plan, err := session.PrunePlan(session.PruneOptions{
				OlderThan:     age,
				SnapshotsOnly: snapshotsOnly,
				IncludeNamed:  includeNamed,
			})
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			shown := plan.Items
			if len(shown) > pruneListLimit {
				shown = shown[:pruneListLimit]
			}
			for _, it := range shown {
				fmt.Fprintf(out, "%-8s %s\t%s\t%s\n", it.Kind, it.ID, it.ModTime.Format("2006-01-02"), formatBytes(it.Size))
			}
			if extra := len(plan.Items) - len(shown); extra > 0 {
				fmt.Fprintf(out, "… and %d more\n", extra)
			}
			if plan.KeptNamed > 0 {
				fmt.Fprintf(out, "kept %d named file(s); pass --include-named to include them\n", plan.KeptNamed)
			}
			if plan.KeptUnreadable > 0 {
				fmt.Fprintf(out, "kept %d file(s) whose session could not be read (name unknown); pass --include-named to include them\n", plan.KeptUnreadable)
			}
			if len(plan.Items) == 0 {
				fmt.Fprintf(out, "nothing older than %s to prune\n", olderThan)
				return nil
			}
			if !yes {
				fmt.Fprintf(out, "dry run: would delete %d file(s), freeing %s. Re-run with --yes to delete.\n", len(plan.Items), formatBytes(plan.TotalBytes))
				return nil
			}
			res := session.PruneApply(plan)
			fmt.Fprintf(out, "deleted %d file(s), freed %s\n", res.Removed, formatBytes(res.FreedBytes))
			if res.SkippedFresh > 0 {
				fmt.Fprintf(out, "skipped %d file(s) modified since the scan\n", res.SkippedFresh)
			}
			if len(res.Errors) > 0 {
				for _, e := range res.Errors {
					fmt.Fprintln(cmd.ErrOrStderr(), "error:", e)
				}
				return fmt.Errorf("%d file(s) could not be deleted", len(res.Errors))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&olderThan, "older-than", "", "Minimum age since last save, e.g. 90d, 12w, 72h (required, min 24h)")
	cmd.Flags().BoolVar(&snapshotsOnly, "snapshots-only", false, "Only remove old pre-summary snapshots, leave sessions alone")
	cmd.Flags().BoolVar(&includeNamed, "include-named", false, "Also remove sessions you renamed, and their snapshots")
	cmd.Flags().BoolVar(&yes, "yes", false, "Actually delete (default is a dry run)")
	return cmd
}

func formatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	// int64 tops out below 8 EiB, so six units (K..E) always cover it.
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// newSessionsListCmd prints metadata for every saved session,
// newest first. Plain-text by default; --json emits a stable shape
// for scripting. Mirrors the recent-list shown by the in-TUI picker
// (no 10-row cap here since CI / piping into `head` covers that).
func newSessionsListCmd() *cobra.Command {
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List saved sessions newest-first",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			infos, err := session.List()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if jsonOutput {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(infos)
			}
			if len(infos) == 0 {
				fmt.Fprintln(out, "(no saved sessions)")
				return nil
			}
			for _, s := range infos {
				name := s.Name
				if name == "" {
					name = "—"
				}
				wt := s.Worktree
				if wt == "" {
					wt = "—"
				}
				fmt.Fprintf(out, "%s\t%s\t%s\t%d msgs\t%d tokens\t%d turns\t%d tools\t%d subagents\tworktree=%s\t%s\n",
					s.ID,
					name,
					s.Model,
					s.Messages,
					s.TotalTokens,
					s.Turns,
					s.Tools,
					s.Subagents,
					wt,
					s.Created.Format(time.RFC3339),
				)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Emit session list as JSON")
	return cmd
}

// newSessionsResumeCmd launches the TUI on a saved session. Replaces
// the now-removed top-level `yottacode resume` — every picker action
// lives under `yottacode sessions <verb>` so the cobra surface
// matches the slash surface (where `/sessions` is the single entry
// point for Resume / Rename / Export).
func newSessionsResumeCmd(opts *cli.ChatOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "resume <id|name>",
		Short: "Launch the TUI on a saved session",
		Long: `Resume reopens a saved session in the interactive TUI. The session
identifier may be a session id or a name set via 'yottacode sessions
rename' or the in-TUI /sessions Rename action.

With --summarized (-s), the prior transcript is replaced by a
four-section summary (Decisions / Code changes / Open questions /
Preferences) injected into the system prompt — useful when the saved
session is large enough that replaying it would crowd the context
window.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Resume = args[0]
			if err := cli.Resolve(opts); err != nil {
				return err
			}
			return tui.Run(cmd.Context(), *opts)
		},
	}
	cmd.Flags().BoolVarP(&opts.Summarized, "summarized", "s", false,
		"Inject a structured summary of the prior transcript instead of replaying it verbatim")
	return cmd
}

// newSessionsRenameCmd sets the friendly Name field on a saved
// session. Non-interactive: load → mutate → save → exit. Mirrors
// the in-TUI /sessions Rename action without launching the picker.
func newSessionsRenameCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rename <id|name> <new-name>",
		Short: "Set the friendly name on a saved session",
		Long: `Rename writes a new Name field onto the saved session's JSON file.
Identifier may be the session id or its current name; new-name is the
label you want to find it by next time.

Names are not required to be unique — the canonical key is the
session id; names are convenience labels for 'yottacode sessions
resume <name>'.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, newName := args[0], args[1]
			// An archived snapshot has no persisted Name to set: Load
			// resolves its id into a freshly-minted session, so saving that
			// would write a brand-new duplicate of the archived history
			// under the requested name and report an id the user never
			// typed — while renaming nothing.
			if session.IsSnapshotID(id) {
				return fmt.Errorf("%q is an archived snapshot, not a session; archives cannot be renamed (resume it to continue the conversation, or use `sessions export` to write it out)", id)
			}
			loaded, err := session.Load(id)
			if err != nil {
				return err
			}
			loaded.Name = newName
			if err := loaded.Save(); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "renamed %s → %q\n", loaded.ID, newName)
			return nil
		},
	}
}

// newSessionsExportCmd writes a saved session out as Markdown or JSONL.
// Path argument is optional; when omitted, the file lands in the
// current working directory as <name-or-id>.md — matches the
// default the in-TUI picker pre-fills into its path textinput.
//
// --force overrides the "refuse to overwrite" guard so scripted
// runs that re-export the same session don't fail noisily.
func newSessionsExportCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "export <id|name> [path]",
		Short: "Write a saved session out as Markdown or JSONL",
		Long: `Export renders a saved session into a Markdown document with each
turn formatted (system messages omitted, tool output fenced) by default and
for .md paths. Use a .jsonl path to write a structured newline-delimited JSON
log for scripting, diffing, or jq-based analysis.

Identifier may be the session id or its name. When path is omitted
the file lands in the current working directory as
"<name-or-id>.md". Relative paths are resolved against cwd. The
command refuses to overwrite an existing file unless --force is
passed.`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			loaded, err := session.Load(id)
			if err != nil {
				return err
			}

			path := ""
			if len(args) == 2 {
				path = args[1]
			}
			if path == "" {
				cwd, err := os.Getwd()
				if err != nil {
					return err
				}
				base := loaded.ID
				if loaded.Name != "" {
					base = fmt.Sprintf("%s-%s", loaded.Name, loaded.ID)
				}
				// Exporting an archive goes through Load, which mints a
				// fresh session — naming the file after it would produce a
				// timestamp the user has never seen. Use the id they asked
				// for instead.
				if session.IsSnapshotID(id) {
					base = id
				}
				path = filepath.Join(cwd, base+".md")
			} else if !filepath.IsAbs(path) {
				cwd, err := os.Getwd()
				if err != nil {
					return err
				}
				path = filepath.Join(cwd, path)
			}

			if !force {
				if _, statErr := os.Stat(path); statErr == nil {
					return fmt.Errorf("refusing to overwrite %s (pass --force to replace)", path)
				} else if !errors.Is(statErr, os.ErrNotExist) {
					return statErr
				}
			}

			body := session.ExportMarkdown(loaded)
			label := "transcript"
			if strings.EqualFold(filepath.Ext(path), ".jsonl") {
				body = session.ExportJSONL(loaded)
				label = "log"
			}
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "wrote %s (%d bytes) to %s\n", label, len(body), path)
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite the destination if it already exists")
	return cmd
}
