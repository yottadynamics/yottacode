package hostgocache

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type LegacyEntry struct {
	Kind  string `json:"kind"`
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
}

type LegacyReport struct {
	Entries    []LegacyEntry `json:"entries"`
	BuildBytes int64         `json:"build_bytes"`
	ModBytes   int64         `json:"module_bytes"`
}

// ReportLegacy inventories only Go cache directories used by old host tool
// and gopls layouts. It never follows cache symlinks, creates, or deletes files.
func ReportLegacy() (LegacyReport, error) {
	home, err := homeBase()
	if err != nil {
		return LegacyReport{}, err
	}
	return reportLegacy(home, tempBase())
}

func reportLegacy(home, temp string) (LegacyReport, error) {
	report := LegacyReport{Entries: []LegacyEntry{}}
	add := func(dir, kind string) error {
		info, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.IsDir()) {
			return nil
		}
		if err != nil {
			return err
		}
		var size int64
		if err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.Type().IsRegular() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			size += info.Size()
			return nil
		}); err != nil {
			return fmt.Errorf("inspect legacy %s cache %q: %w", kind, dir, err)
		}
		report.Entries = append(report.Entries, LegacyEntry{kind, dir, size})
		if kind == "build" {
			report.BuildBytes += size
		} else {
			report.ModBytes += size
		}
		return nil
	}
	seen := map[string]bool{}
	for _, parent := range []struct {
		base, subdir string
		lsp          bool
	}{{home, "host-go", false}, {temp, "host-go", false}, {temp, "lsp", true}} {
		root := filepath.Join(parent.base, parent.subdir)
		// If HOME's resolved base equals the fallback, count it only once.
		if seen[root] {
			continue
		}
		seen[root] = true
		if err := scanLegacyRoot(parent.base, root, parent.lsp, add); err != nil {
			return report, err
		}
	}
	return report, nil
}

func scanLegacyRoot(base, root string, lsp bool, add func(dir, kind string) error) error {
	for _, path := range []string{base, root} {
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.IsDir()) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	if lsp {
		if err := add(filepath.Join(root, "go-modcache"), "modules"); err != nil {
			return err
		}
	}
	for _, entry := range entries {
		if !entry.IsDir() || (lsp && !strings.HasPrefix(entry.Name(), "workspace-")) {
			continue
		}
		workspace := filepath.Join(root, entry.Name())
		if lsp {
			if err := add(filepath.Join(workspace, "go-cache"), "build"); err != nil {
				return err
			}
			continue
		}
		if err := add(filepath.Join(workspace, "cache"), "build"); err != nil {
			return err
		}
		if err := add(filepath.Join(workspace, "modcache"), "modules"); err != nil {
			return err
		}
	}
	return nil
}
