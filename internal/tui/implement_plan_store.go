package tui

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/yottadynamics/yottacode/internal/filerefs"

	"github.com/yottadynamics/yottacode/internal/agent"
	"github.com/yottadynamics/yottacode/internal/memory"
)

// The Markdown format and global /plan list stay unchanged. Provenance
// filters out plans from other projects without hiding unscoped plans.
type planOrigin struct {
	Cwd      string `json:"cwd"`
	Decision string `json:"decision,omitempty"`
	Digest   string `json:"digest,omitempty"`
}

func readPlanOrigin(path string) planOrigin {
	var origin planOrigin
	// Metadata is local UI state, not an authorization source. Ignore malformed
	// records, directories and symlinks rather than inferring provenance.
	meta := path + ".json"
	f, err := os.OpenFile(meta, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return origin
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.Mode().IsRegular() {
		if data, err := io.ReadAll(io.LimitReader(f, 4097)); err == nil && len(data) <= 4096 && json.Unmarshal(data, &origin) == nil {
			return origin
		}
	}
	return planOrigin{}
}

func writePlanOrigin(path string, origin planOrigin) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(origin)
	if err != nil {
		return err
	}
	return memory.AtomicWrite(path+".json", data, 0o600)
}

func planDigest(body string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(body))))
}

func (m *Model) rememberPlanFile(path string) {
	if m.sess != nil {
		m.sess.LastPlanFile = path
	}
}

func (m *Model) recordPlanReview(decision string) {
	if m.approvalPlanPath == "" || m.approvalPlanBody == "" {
		return
	}
	// Record the exact snapshot shown in the approval dialog, not the live file.
	path := m.approvalPlanPath
	origin := readPlanOrigin(path)
	if origin.Cwd == "" {
		return // Legacy plans keep their unknown project provenance.
	}
	origin.Decision = decision
	origin.Digest = planDigest(m.approvalPlanBody)
	if err := writePlanOrigin(path, origin); err != nil {
		m.appendLine(styleError.Render("[plan] could not save review status: " + err.Error()))
	}
}

func planInProject(cwd string, roots []string) bool {
	if cwd == "" {
		return false
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		rel, err := filepath.Rel(root, cwd)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// Pin the session's plan, then preserve /plan list's newest-first order
// across both project and unscoped plans. Provenance filters, not ranks.
func savedPlanPaths(current string, roots []string) ([]string, error) {
	var paths []string
	if current != "" {
		paths = append(paths, current)
	}
	plans, err := agent.ListPlans()
	for _, plan := range plans {
		if plan.Path == current {
			continue
		}
		cwd := readPlanOrigin(plan.Path).Cwd
		if cwd == "" || planInProject(cwd, roots) {
			paths = append(paths, plan.Path)
		}
	}
	return paths, err
}

// Labels are hints only; the preview always reloads the selected file and
// rechecks status against the actual bytes shown to the user.
func planStatus(path, body string) string {
	origin := readPlanOrigin(path)
	if origin.Cwd != "" && origin.Decision == "" {
		return "Draft"
	}
	if origin.Digest != "" && origin.Digest == planDigest(body) {
		switch origin.Decision {
		case "approved":
			return "Approved"
		case "later":
			return "Saved for later"
		case "draft":
			return "Draft"
		}
	}
	return implementPlanReviewRequired
}

func savedPlanEntries(cwd, current string, roots []string) ([]implementPlanEntry, error) {
	paths, err := savedPlanPaths(current, roots)
	paths = paths[:min(len(paths), 50)]
	refs := make([]filerefs.Ref, 0, len(paths))
	for _, path := range paths {
		refs = append(refs, filerefs.Ref{Path: path})
	}
	refs = filerefs.LoadTimeout(refs, cwd, filerefs.LoadOptions{AllowOutside: true}, 0)
	entries := make([]implementPlanEntry, 0, len(refs))
	for _, ref := range refs {
		label := filepath.Base(ref.Path)
		status := implementPlanReviewRequired
		if ref.Loaded && !ref.IsDir && !ref.Truncated {
			status = planStatus(ref.Path, ref.Content)
			for line := range strings.SplitSeq(ref.Content, "\n") {
				if title, ok := strings.CutPrefix(strings.TrimSpace(line), "# "); ok && strings.TrimSpace(title) != "" {
					label = strings.TrimSpace(title)
					break
				}
			}
		}
		if ref.Path == current {
			label = "Current session · " + label
		}
		entries = append(entries, implementPlanEntry{path: ref.Path, label: label, status: status})
	}
	return entries, err
}
