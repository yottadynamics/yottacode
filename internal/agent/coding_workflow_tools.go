package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	lspci "github.com/yottadynamics/yottacode/internal/lsp"
	"github.com/yottadynamics/yottacode/internal/permissions"
	"github.com/yottadynamics/yottacode/internal/shellseg"
)

const defaultApplyDiffToolTimeout = 30 * time.Second

var applyDiffToolTimeout = defaultApplyDiffToolTimeout

type ApplyDiffTool struct {
	Cwd       *CwdRef
	WriteOpts WritePathOptions
}

func (t *ApplyDiffTool) Name() string { return "apply_diff" }
func (t *ApplyDiffTool) Description() string {
	return "Apply a unified diff patch to files in the working tree using git apply. Rejects apply_patch-style patches with a targeted error and validates target paths before patching."
}
func (t *ApplyDiffTool) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"diff": map[string]any{"type": "string", "description": "Unified diff to apply"},
		},
		"required": []string{"diff"},
	}
}
func (t *ApplyDiffTool) RequiresApproval(string) bool { return true }

// PathsToSnapshot reports every file the diff touches so /checkpoints
// can restore each pre-image. Uses the same ParseDiffPaths the tool
// already runs during validation, so the snapshot set matches the
// validation set by construction.
func (t *ApplyDiffTool) PathsToSnapshot(cwd, argsJSON string) []string {
	var a struct {
		Diff string `json:"diff"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil || strings.TrimSpace(a.Diff) == "" {
		return nil
	}
	// Repair first so the snapshot set matches the paths Execute will
	// actually validate and patch (see Execute's repair call). Otherwise a
	// fully-escaped diff snapshots a garbage path and /checkpoints captures
	// no pre-image for the real target.
	rels := permissions.ParseDiffPaths(repairFullyEscapedDiff(a.Diff))
	out := make([]string, 0, len(rels))
	for _, rel := range rels {
		abs := rel
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(cwd, rel)
		}
		out = append(out, abs)
	}
	return out
}

func (t *ApplyDiffTool) PreviewCall(argsJSON string) string {
	var a struct {
		Diff string `json:"diff"`
	}
	_ = json.Unmarshal([]byte(argsJSON), &a)
	preview := a.Diff
	if len(preview) > 400 {
		preview = preview[:400] + "…"
	}
	return "apply_diff\n" + preview
}

// prepareModelDiff runs the side-effect-free shape checks shared by Execute
// and PrevalidateArgs: repair, envelope rejection and header parsing. It
// returns the normalised diff and its target paths.
func prepareModelDiff(diff string) (string, []string, error) {
	// Repair a fully JSON-escaped diff BEFORE anything reads it. This must
	// precede path parsing: ParseDiffPaths and ValidateWritePath have to
	// see the exact bytes `git apply` will receive. If the repair ran after
	// validation (as it once did), an escaped diff would be validated as a
	// single garbage "path" that matches no deny entry and resolves under
	// cwd, then repaired into a real multi-line patch targeting a denied
	// file — a deny-list bypass (self-granting a permissions rule) and,
	// symmetrically, a spurious "no recognizable file headers" rejection of
	// a diff the repair would have made applyable.
	diff = normalizeModelPatch(repairFullyEscapedDiff(diff))
	// Reject common non-diff wrappers before path parsing. These are model
	// input-shape mistakes, not git-apply problems, so returning a typed error
	// here gives the model a shorter self-correction loop.
	if err := validatePatchEnvelope(diff); err != nil {
		return "", nil, fmt.Errorf("apply_diff: %w", err)
	}
	// Parse target paths out of the diff header and run them through
	// the same write-path validator write_file/edit_file use, so
	// DefaultDenyPaths (yottacode state, .git internals, etc.) and the
	// cwd / --allow-paths confinement apply here too. Without this,
	// `git apply` would happily patch ../../etc/whatever as long as the
	// diff said so, bypassing the rest of the safety story.
	paths, pathErr := permissions.ParseDiffPathsStrict(diff)
	if pathErr != nil {
		return "", nil, fmt.Errorf("apply_diff: malformed_patch: %w", pathErr)
	}
	if len(paths) == 0 {
		if strings.Contains(diff, "*** Begin Patch") || strings.Contains(diff, "*** Update File:") {
			return "", nil, fmt.Errorf("apply_diff: apply_patch-style patches are not accepted here — use a unified diff, e.g. \"--- a/PATH\\n+++ b/PATH\\n@@ -12,3 +12,3 @@\\n context\\n-old\\n+new\\n context\\n\" (no \"*** Begin Patch\" / \"*** Update File:\" envelope; hunk headers need line numbers). For a single small change, edit_file is simpler")
		}
		// Echo a bounded, quoted snippet of what the parser actually saw
		// (post-repair — the same bytes ParseDiffPaths read). The failure
		// is usually an invisible one: a single JSON-escaped line, `@@`
		// hunks with no `---`/`+++`, or whitespace that ate the header. %q
		// surfaces newlines/tabs so the shape is legible, and naming the
		// expected header makes the error self-correcting. Mirrors the
		// git-apply failure path below, which already echoes patch=%q.
		got := diff
		if len(got) > 200 {
			got = got[:200] + "…"
		}
		return "", nil, fmt.Errorf("apply_diff: diff contains no recognizable file headers — "+
			"expected a `--- a/PATH` / `+++ b/PATH` header pair (or `rename from`/`rename to`); got %q", got)
	}
	return diff, paths, nil
}

// PrevalidateArgs rejects a structurally invalid patch (apply_patch format,
// missing headers) before the user is asked to approve it, so a patch that
// can never apply does not cost an approval round trip.
func (t *ApplyDiffTool) PrevalidateArgs(argsJSON string) error {
	var a struct {
		Diff string `json:"diff"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil || strings.TrimSpace(a.Diff) == "" {
		return nil // Execute reports these
	}
	_, _, err := prepareModelDiff(a.Diff)
	return err
}

func (t *ApplyDiffTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var a struct {
		Diff string `json:"diff"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("apply_diff: invalid args: %w", err)
	}
	_, rels, err := prepareModelDiff(a.Diff)
	if err != nil {
		return "", err
	}
	cwd := t.Cwd.Get()
	paths := make([]string, 0, len(rels))
	for _, rel := range rels {
		p := rel
		if !filepath.IsAbs(p) {
			p = filepath.Join(cwd, p)
		}
		paths = append(paths, p)
	}
	return withEditPathLocks(paths, func() (string, error) {
		return t.executeUnlocked(ctx, argsJSON, cwd)
	})
}

// executeUnlocked performs the validated patch while the target locks are held.
func (t *ApplyDiffTool) executeUnlocked(ctx context.Context, argsJSON, resolvedCwd string) (string, error) {
	var a struct {
		Diff string `json:"diff"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("apply_diff: invalid args: %w", err)
	}
	if strings.TrimSpace(a.Diff) == "" {
		return "", fmt.Errorf("apply_diff: diff is required")
	}
	if _, err := exec.LookPath("git"); err != nil {
		return "", errors.New("apply_diff: git binary not found in PATH")
	}
	var paths []string
	var shapeErr error
	a.Diff, paths, shapeErr = prepareModelDiff(a.Diff)
	if shapeErr != nil {
		return "", shapeErr
	}
	for _, rel := range paths {
		if err := validateUnifiedDiffHunks(a.Diff, rel); err != nil {
			return "", fmt.Errorf("apply_diff: %w", err)
		}
	}
	cwd := resolvedCwd
	for _, rel := range paths {
		abs := rel
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(cwd, rel)
		}
		if err := ValidateWritePath(abs, t.WriteOpts); err != nil {
			return "", fmt.Errorf("apply_diff: %w", err)
		}
	}
	patch, err := os.CreateTemp(cwd, "yottacode-apply-*.diff")
	if err != nil {
		return "", fmt.Errorf("apply_diff: create temp patch: %w", err)
	}
	patchPath := patch.Name()
	defer os.Remove(patchPath)
	if _, err := patch.WriteString(a.Diff); err != nil {
		patch.Close()
		return "", fmt.Errorf("apply_diff: write temp patch: %w", err)
	}
	if err := patch.Close(); err != nil {
		return "", fmt.Errorf("apply_diff: close temp patch: %w", err)
	}
	patchCtx, cancel := context.WithTimeout(ctx, applyDiffToolTimeout)
	defer cancel()
	if stderr, err, retriedIgnoringWhitespace := applyGitPatch(patchCtx, cwd, patchPath); err != nil {
		if errors.Is(patchCtx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("apply_diff: git apply timed out after %s", applyDiffToolTimeout)
		}
		if errors.Is(patchCtx.Err(), context.Canceled) {
			return "", fmt.Errorf("apply_diff: git apply canceled: %w", ctx.Err())
		}
		return "", fmt.Errorf("apply_diff: %w; stderr=%q hint=%q", err, boundedPatchDiagnostic(stderr),
			applyPatchFailureHint(stderr))
	} else if retriedIgnoringWhitespace {
		return "applied diff (after whitespace-ignore retry)", nil
	}
	return "applied diff", nil
}

type PatchFailureKind string

const (
	PatchFailureUnknown   PatchFailureKind = "unknown"
	PatchFailureMalformed PatchFailureKind = "malformed"
	PatchFailureStale     PatchFailureKind = "stale"
)

// ClassifyPatchFailure gives all user-facing surfaces the same patch-error
// vocabulary. The apply_diff tool and TUI cards both see either preflight
// errors or git-apply stderr; keeping the classifier here prevents their
// malformed/stale wording from drifting as new git diagnostics are observed.
func ClassifyPatchFailure(output string) PatchFailureKind {
	// Tool errors may include a quoted raw patch payload after `patch=` for
	// debugging. Classify only the diagnostic prefix so patch content containing
	// phrases like "corrupt patch" cannot override the real git/apply error.
	if i := strings.Index(output, " patch="); i >= 0 {
		output = output[:i]
	}
	switch {
	case strings.Contains(output, "patch does not apply"),
		strings.Contains(output, "patch failed:"),
		strings.Contains(output, "hunk context did not match the current file"):
		return PatchFailureStale
	case strings.Contains(output, "malformed_patch"),
		strings.Contains(output, "patch syntax is malformed"),
		strings.Contains(output, "apply_patch-style patches are not accepted"),
		strings.Contains(output, "markdown fences"),
		strings.Contains(output, "corrupt patch"),
		strings.Contains(output, "unexpected line:"),
		strings.Contains(output, "only garbage"):
		return PatchFailureMalformed
	default:
		return PatchFailureUnknown
	}
}

func boundedPatchDiagnostic(stderr string) string {
	const maxBytes = 4096
	stderr = strings.TrimSpace(stderr)
	if len(stderr) > maxBytes {
		return "…[diagnostic truncated]" + stderr[len(stderr)-maxBytes:]
	}
	return stderr
}

func applyPatchFailureHint(stderr string) string {
	switch ClassifyPatchFailure(stderr) {
	case PatchFailureMalformed:
		return "patch syntax is malformed — remove placeholder hunks like bare `@@`, or regenerate a complete unified diff with valid hunk headers"
	case PatchFailureStale:
		return "patch headers were valid, but hunk context did not match the current file — re-read the target file, preferably with anchors=true for the affected block, then regenerate the diff or switch to edit_anchored"
	default:
		return "context may not match the current file — re-read it and regenerate the diff"
	}
}

func normalizeModelPatch(diff string) string {
	return diff
}

// validatePatchEnvelope rejects wrappers that are common in model-authored
// patches but are never valid input to git apply. It intentionally stays
// conservative: real patch grammar validation remains with git apply and the
// hunk preflight below.
func validatePatchEnvelope(diff string) error {
	trimmed := strings.TrimSpace(diff)
	if strings.HasPrefix(trimmed, "```") {
		return fmt.Errorf("malformed_patch: remove markdown fences and pass only the unified diff")
	}
	if strings.HasPrefix(trimmed, "*** Begin Patch") || strings.HasPrefix(trimmed, "*** Update File:") || strings.HasPrefix(trimmed, "*** End Patch") {
		return fmt.Errorf("malformed_patch: apply_patch-style patches are not accepted here — use a unified diff, e.g. \"--- a/PATH\\n+++ b/PATH\\n@@ -12,3 +12,3 @@\\n context\\n-old\\n+new\\n context\\n\" (no \"*** Begin Patch\" / \"*** Update File:\" envelope; hunk headers need line numbers). For a single small change, edit_file is simpler")
	}
	return nil
}

var unifiedHunkHeaderRE = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+\d+(?:,\d+)? @@`)

// validateUnifiedDiffHunks catches malformed model-authored hunk headers before
// invoking git apply. Git's "only garbage" / "corrupt patch" diagnostics are
// technically correct but too opaque for the model to self-correct; returning a
// typed, narrow error here tells it exactly which file needs a real hunk range.
func validateUnifiedDiffHunks(diff, rel string) error {
	lines := strings.Split(diff, "\n")
	inFile := false
	seenHeader := false
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			inFile = false
		case strings.HasPrefix(line, "--- "):
			path, err := permissions.NormalizeDiffPath(strings.TrimPrefix(line, "--- "))
			if err != nil {
				return err
			}
			inFile = path == rel
		case strings.HasPrefix(line, "+++ "):
			path, err := permissions.NormalizeDiffPath(strings.TrimPrefix(line, "+++ "))
			if err != nil {
				return err
			}
			if path == rel {
				inFile = true
			}
		case inFile && strings.HasPrefix(line, "@@"):
			seenHeader = true
			if !unifiedHunkHeaderRE.MatchString(line) {
				return fmt.Errorf("malformed_patch: hunk header for %s must include line ranges, e.g. `@@ -12,7 +12,8 @@`; got %q", rel, line)
			}
		}
	}
	if !seenHeader {
		// Git permits metadata-only entries (renames and mode changes) without
		// ---/+++ headers or a content hunk. Let git apply validate those
		// entries; requiring a hunk here would reject valid patches.
		for _, line := range lines {
			if strings.HasPrefix(line, "old mode ") || strings.HasPrefix(line, "new mode ") ||
				strings.HasPrefix(line, "new file mode ") || strings.HasPrefix(line, "deleted file mode ") ||
				strings.HasPrefix(line, "similarity index ") || strings.HasPrefix(line, "rename from ") ||
				strings.HasPrefix(line, "rename to ") {
				return nil
			}
		}
		return fmt.Errorf("malformed_patch: diff for %s contains file headers but no hunk header", rel)
	}
	return nil
}

// applyGitPatch applies a prevalidated patch file with a strict-to-lenient
// ladder. The first pass uses --recount to repair model-authored hunk header
// arithmetic without loosening content matching; the retry only ignores
// whitespace after exact matching has already failed.
func applyGitPatch(ctx context.Context, dir, patchPath string) (string, error, bool) {
	attempts := [][]string{
		{"apply", "--whitespace=nowarn", "--recount", patchPath},
		{"apply", "--whitespace=nowarn", "--recount", "--ignore-whitespace", patchPath},
	}
	var firstErr error
	var firstStderr string
	for i, args := range attempts {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		hardenGitCmd(cmd)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		hardenGitCmd(cmd)
		cmd.WaitDelay = applyDiffToolTimeout
		if err := cmd.Run(); err != nil {
			// A canceled or timed-out command must not fall through to the
			// whitespace retry: cancellation is a terminal request.
			if ctx.Err() != nil {
				return stderr.String(), err, false
			}
			if firstErr == nil {
				firstErr = err
				firstStderr = stderr.String()
			}
			continue
		}
		return "", nil, i > 0
	}
	return firstStderr, firstErr, false
}

// repairFullyEscapedDiff repairs a diff that arrived fully JSON-escaped:
// a single line whose newlines were rendered as the literal 3-character
// sequence `\\n`. It only fires when the diff contains NO real newlines,
// which is the unambiguous signature of a mangled single-line diff. A
// genuine multi-line diff is returned untouched — its content lines may
// legitimately contain `\\n` (e.g. patching a `"\\n"` string/regex
// literal), and the previous unconditional ReplaceAll corrupted exactly
// those patches by splitting their content on a fabricated newline.
func repairFullyEscapedDiff(diff string) string {
	if strings.Contains(diff, "\n") {
		return diff
	}
	return strings.ReplaceAll(diff, `\\n`, "\n")
}

type ListGitChangedFilesTool struct{ Cwd *CwdRef }

func (t *ListGitChangedFilesTool) Name() string { return "list_git_changed_files" }
func (t *ListGitChangedFilesTool) Description() string {
	return "List changed files in the current git repository. Can include staged, unstaged, and optionally untracked files."
}
func (t *ListGitChangedFilesTool) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"staged":    map[string]any{"type": "boolean", "description": "Include staged changes (default true)"},
			"unstaged":  map[string]any{"type": "boolean", "description": "Include unstaged changes (default true)"},
			"untracked": map[string]any{"type": "boolean", "description": "Include untracked files (default true)"},
		},
	}
}
func (t *ListGitChangedFilesTool) RequiresApproval(string) bool { return false }
func (t *ListGitChangedFilesTool) ParallelSafe(string) bool     { return true }
func (t *ListGitChangedFilesTool) PreviewCall(argsJSON string) string {
	var a struct {
		Staged    *bool `json:"staged"`
		Unstaged  *bool `json:"unstaged"`
		Untracked *bool `json:"untracked"`
	}
	_ = json.Unmarshal([]byte(argsJSON), &a)
	return "list_git_changed_files()"
}
func (t *ListGitChangedFilesTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var a struct {
		Staged    *bool `json:"staged"`
		Unstaged  *bool `json:"unstaged"`
		Untracked *bool `json:"untracked"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("list_git_changed_files: invalid args: %w", err)
	}
	staged := true
	unstaged := true
	untracked := true
	if a.Staged != nil {
		staged = *a.Staged
	}
	if a.Unstaged != nil {
		unstaged = *a.Unstaged
	}
	if a.Untracked != nil {
		untracked = *a.Untracked
	}
	if _, err := exec.LookPath("git"); err != nil {
		return "", errors.New("list_git_changed_files: git binary not found in PATH")
	}
	seen := map[string]bool{}
	var out []string
	var artifacts generatedArtifactSummary
	appendLines := func(filterArtifacts bool, args ...string) error {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = t.Cwd.Get()
		hardenGitCmd(cmd)
		b, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(b)))
		}
		for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || seen[line] {
				continue
			}
			if filterArtifacts && artifacts.add(line) {
				continue
			}
			seen[line] = true
			out = append(out, line)
		}
		return nil
	}
	if staged {
		if err := appendLines(false, "diff", "--name-only", "--cached"); err != nil {
			return "", fmt.Errorf("list_git_changed_files: %w", err)
		}
	}
	if unstaged {
		if err := appendLines(false, "diff", "--name-only"); err != nil {
			return "", fmt.Errorf("list_git_changed_files: %w", err)
		}
	}
	if untracked {
		if err := appendLines(true, "ls-files", "--others", "--exclude-standard"); err != nil {
			return "", fmt.Errorf("list_git_changed_files: %w", err)
		}
		cmd := exec.CommandContext(ctx, "git", "ls-files", "--others", "--ignored", "--exclude-standard")
		cmd.Dir = t.Cwd.Get()
		hardenGitCmd(cmd)
		b, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("list_git_changed_files: git ls-files --others --ignored --exclude-standard: %s", strings.TrimSpace(string(b)))
		}
		for _, line := range splitNonEmptyLines(string(b)) {
			artifacts.add(line)
		}
	}
	if artifacts.count > 0 {
		out = append(out, artifacts.line())
	}
	if len(out) == 0 {
		return "(no changed files)\n", nil
	}
	return strings.Join(out, "\n") + "\n", nil
}

type GitCheckpointTool struct{ Cwd *CwdRef }

func (t *GitCheckpointTool) Name() string { return "git_checkpoint" }
func (t *GitCheckpointTool) Description() string {
	return "Create a local git checkpoint commit from all current changes. Useful before risky edits so you can roll back safely."
}
func (t *GitCheckpointTool) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"message": map[string]any{"type": "string", "description": "Commit message (default: checkpoint)"},
		},
	}
}
func (t *GitCheckpointTool) RequiresApproval(string) bool { return true }
func (t *GitCheckpointTool) PreviewCall(argsJSON string) string {
	var a struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal([]byte(argsJSON), &a)
	if strings.TrimSpace(a.Message) == "" {
		a.Message = "checkpoint"
	}
	return fmt.Sprintf("git_checkpoint(%q)", a.Message)
}
func (t *GitCheckpointTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var a struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("git_checkpoint: invalid args: %w", err)
	}
	msg := strings.TrimSpace(a.Message)
	if msg == "" {
		msg = "checkpoint"
	}
	if _, err := exec.LookPath("git"); err != nil {
		return "", errors.New("git_checkpoint: git binary not found in PATH")
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-m", msg}} {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = t.Cwd.Get()
		hardenGitCmd(cmd)
		b, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("git_checkpoint: git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(b)))
		}
	}
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "HEAD")
	cmd.Dir = t.Cwd.Get()
	hardenGitCmd(cmd)
	b, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git_checkpoint: rev-parse HEAD: %s", strings.TrimSpace(string(b)))
	}
	return fmt.Sprintf("created checkpoint %s", strings.TrimSpace(string(b))), nil
}

type RollbackTool struct {
	Cwd        *CwdRef
	LSPManager *lspci.Manager
}

func (t *RollbackTool) Name() string { return "rollback" }
func (t *RollbackTool) Description() string {
	return "Reset the git working tree to a target commit. Defaults to HEAD~1. Destructive: discards uncommitted changes."
}
func (t *RollbackTool) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"target": map[string]any{"type": "string", "description": "Commit or ref to reset to (default HEAD~1)"},
		},
	}
}
func (t *RollbackTool) RequiresApproval(string) bool { return true }
func (t *RollbackTool) PreviewCall(argsJSON string) string {
	var a struct {
		Target string `json:"target"`
	}
	_ = json.Unmarshal([]byte(argsJSON), &a)
	if strings.TrimSpace(a.Target) == "" {
		a.Target = "HEAD~1"
	}
	return fmt.Sprintf("rollback(%s)\n  $ git reset --hard %s", a.Target, a.Target)
}
func (t *RollbackTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var a struct {
		Target string `json:"target"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("rollback: invalid args: %w", err)
	}
	target := strings.TrimSpace(a.Target)
	if target == "" {
		target = "HEAD~1"
	}
	if _, err := exec.LookPath("git"); err != nil {
		return "", errors.New("rollback: git binary not found in PATH")
	}
	cmd := exec.CommandContext(ctx, "git", "reset", "--hard", target)
	cmd.Dir = t.Cwd.Get()
	hardenGitCmd(cmd)
	b, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("rollback: %s", strings.TrimSpace(string(b)))
	}
	out := strings.TrimSpace(string(b))
	if note := invalidateLSPServers(t.LSPManager); note != "" {
		out += "\n" + note
	}
	return out, nil
}

type runTestsArgs struct {
	Command string `json:"command"`
	Path    string `json:"path"`
}

// RunTestsTool runs a test command in cwd via /bin/sh -c. Command execution
// routes through Sandbox — nil selects HostSandbox (today's direct-on-host
// behavior), same contract as RunBashTool (see exec_tool.go).
type RunTestsTool struct {
	Cwd *CwdRef
	// Sandbox is nil-safe: a nil Sandbox behaves exactly like HostSandbox,
	// so every call site that doesn't set it keeps today's behavior.
	Sandbox Sandbox
}

// sandbox returns t.Sandbox, or HostSandbox{} when unset.
func (t *RunTestsTool) sandbox() Sandbox {
	if t.Sandbox != nil {
		return t.Sandbox
	}
	return HostSandbox{}
}

func (t *RunTestsTool) Name() string { return "run_tests" }
func (t *RunTestsTool) Description() string {
	return "Run a test command in the repository. Defaults to 'go test ./...'. Useful as a structured test/fix loop helper."
}
func (t *RunTestsTool) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command": map[string]any{"type": "string", "description": "Exact test command to run (default: go test ./...)"},
			"path":    map[string]any{"type": "string", "description": "Working directory relative to cwd (default: cwd)"},
		},
	}
}
func (t *RunTestsTool) RequiresApproval(string) bool { return true }
func (t *RunTestsTool) PreviewCall(argsJSON string) string {
	var a runTestsArgs
	_ = json.Unmarshal([]byte(argsJSON), &a)
	cmd := normalizeRunTestsCommand(a.Command)
	root := a.Path
	if root == "" {
		root = "."
	}
	preview := fmt.Sprintf("run_tests(%s in %s)", cmd, root)
	if sb := t.sandbox(); sb.Label() != (HostSandbox{}).Label() {
		preview = sb.Label() + " " + preview
	}
	return preview
}

func (t *RunTestsTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var a runTestsArgs
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("run_tests: invalid args: %w", err)
	}
	command := normalizeRunTestsCommand(a.Command)
	root, err := t.resolveRunTestsRoot(a.Path)
	if err != nil {
		return "", fmt.Errorf("run_tests: %w", err)
	}
	// Hardline floor: run_tests executes the same shell surface as
	// run_bash (and can be auto-approved for sandboxed background
	// dispatch workers), so catastrophic commands must be refused at
	// this execution chokepoint regardless of approval mode. Returning a
	// recoverable result keeps the model informed without running the
	// command.
	if blocked, reason := IsHardlineCommand(command); blocked {
		return fmt.Sprintf("BLOCKED (hardline): %s. This command is on the unconditional blocklist and cannot be run through the agent — not even with --yolo. If you genuinely need it, run it yourself in a terminal outside the agent.", reason), nil
	}
	if err := resourcePreflight(root); err != nil {
		var health *ResourceHealthError
		if errors.As(err, &health) {
			return formatRunTestsEnvironmentFailure(health.Kind, err.Error(), ""), nil
		}
		return "", fmt.Errorf("run_tests: %w", err)
	}
	sandbox := t.sandbox()
	runCommand, cleanup, err := t.prepareRunTestsCommand(ctx, command, sandbox, root)
	if err != nil {
		return "", fmt.Errorf("run_tests: %w", err)
	}
	if cleanup != nil {
		defer cleanup()
	}
	cmd := sandbox.Command(ctx, runCommand, root)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &capped{buf: &stdout, max: runTestsMaxStreamBytes}
	cmd.Stderr = &capped{buf: &stderr, max: runTestsMaxStreamBytes}
	runErr := cmd.Run()
	exit := 0
	if cmd.ProcessState != nil {
		exit = cmd.ProcessState.ExitCode()
	}
	rawResult := fmt.Sprintf("$ %s\nexit=%d\n--- stdout ---\n%s--- stderr ---\n%s", runCommand, exit, stdout.String(), stderr.String())
	result := summarizeRunTestsResult(runCommand, exit, stdout.String(), stderr.String())
	if runErr != nil {
		var exitErr *exec.ExitError
		kind := ResourceFailureUnknown
		if errors.As(runErr, &exitErr) {
			// A started test process may print arbitrary assertion text. Only
			// narrow runtime/resource signatures are inspected for exit errors.
			kind = ClassifyResourceFailure(runErr.Error() + "\n" + stdout.String() + "\n" + stderr.String())
		} else {
			kind = classifyProcessStartFailure(runErr)
		}
		if kind != ResourceFailureUnknown {
			return formatRunTestsEnvironmentFailure(kind, "test command could not run in the current environment", rawResult), nil
		}
	}
	var exitErr *exec.ExitError
	if runErr != nil && !errors.As(runErr, &exitErr) {
		return "", fmt.Errorf("run_tests: %w", runErr)
	}
	return podmanInfraNote(t.sandbox(), exit, result), nil
}

func formatRunTestsEnvironmentFailure(kind ResourceFailureKind, detail, evidence string) string {
	out := fmt.Sprintf("environment_failure=%s: %s; tests were not retried", kind, detail)
	if strings.TrimSpace(evidence) != "" {
		out += "\n--- bounded evidence ---\n" + evidence
	}
	return out
}

const (
	runTestsMaxStreamBytes   = 1 << 20
	runTestsFailureTailBytes = 16 << 10
)

func summarizeRunTestsResult(command string, exit int, stdout, stderr string) string {
	if exit == 0 {
		return fmt.Sprintf("$ %s\nexit=0", command)
	}
	var output strings.Builder
	output.WriteString(fmt.Sprintf("$ %s\nexit=%d\n", command, exit))
	if failure := tailRunTestsOutput(stderr, stdout); failure != "" {
		output.WriteString("--- failure output ---\n" + failure)
	}
	return output.String()
}

func tailRunTestsOutput(stderr, stdout string) string {
	combined := strings.TrimSpace(strings.Join([]string{strings.TrimSpace(stderr), strings.TrimSpace(stdout)}, "\n"))
	if combined == "" {
		return ""
	}
	if len(combined) <= runTestsFailureTailBytes {
		return combined
	}
	return "…[failure output truncated]\n" + combined[len(combined)-runTestsFailureTailBytes:]
}

func normalizeRunTestsCommand(command string) string {
	command = strings.TrimSpace(command)
	if command == "" {
		return "go test ./..."
	}
	return command
}

func safeScratchName(path string) string {
	name := strings.ToLower(filepath.Base(filepath.Clean(path)))
	name = regexp.MustCompile(`[^a-z0-9._-]+`).ReplaceAllString(name, "-")
	name = strings.Trim(name, ".-")
	if name == "" {
		return "workspace"
	}
	return name
}

func (t *RunTestsTool) resolveRunTestsRoot(path string) (string, error) {
	base := filepath.Clean(t.Cwd.Get())
	root := base
	if strings.TrimSpace(path) != "" {
		root = strings.TrimSpace(path)
		if !filepath.IsAbs(root) {
			root = filepath.Join(base, root)
		}
		root = filepath.Clean(root)
	}
	return root, nil
}

func (t *RunTestsTool) prepareRunTestsCommand(ctx context.Context, command string, sandbox Sandbox, root string) (string, func(), error) {
	if sandbox.Label() == (HostSandbox{}).Label() {
		wrapped, _, cleanup, err := prepareHostGoCommand(ctx, command, root)
		return wrapped, cleanup, err
	}
	env, err := commandEnvironment(root, true, true)
	if err != nil {
		return "", nil, err
	}
	return env.wrap(command, true), nil, nil
}

// goSegmentRE detects command segments that invoke Go directly, including common
// absolute or relative paths to the binary, without wrapping unrelated commands.
var goSegmentRE = regexp.MustCompile(`^(?:[A-Za-z_][A-Za-z0-9_]*=[^[:space:]]+[[:space:]]+)*(?:[./~[:alnum:]_-]+/)*go(?:[[:space:]]|$)`)

func runTestsCommandUsesGo(command string) bool {
	for _, segment := range shellseg.Split(command) {
		text := strings.TrimLeft(segment.Text, " \t(")
		if goSegmentRE.MatchString(text) {
			return true
		}
	}
	return false
}
