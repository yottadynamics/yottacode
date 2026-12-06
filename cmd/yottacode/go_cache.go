package main

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/yottadynamics/yottacode/internal/hostgocache"
)

func newGoCacheCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "go-cache", Short: "Inspect yottacode's host Go caches"}
	var jsonOutput bool
	legacy := &cobra.Command{
		Use:   "legacy",
		Short: "Dry-run report of legacy host Go caches; does not delete anything",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			report, err := hostgocache.ReportLegacy()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if jsonOutput {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(report)
			}
			fmt.Fprintln(out, "Legacy host Go caches (dry run; nothing deleted):")
			for _, entry := range report.Entries {
				fmt.Fprintf(out, "  %s: %s (%q)\n", entry.Kind, humanBytes(entry.Bytes), entry.Path)
			}
			fmt.Fprintf(out, "  Build/test total: %s\n  Module total: %s\n", humanBytes(report.BuildBytes), humanBytes(report.ModBytes))
			return nil
		},
	}
	legacy.Flags().BoolVar(&jsonOutput, "json", false, "Emit paths and sizes in bytes as JSON")
	cmd.AddCommand(legacy)
	return cmd
}
