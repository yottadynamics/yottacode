// Package hostgocache owns Go cache and scratch paths for host execution.
// It does not manage the sandbox Go cache or the user's own Go caches.
package hostgocache

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/yottadynamics/yottacode/internal/execguard"
	"github.com/yottadynamics/yottacode/internal/sandboxcache"
)

const (
	cacheSubdir   = "host-go-cache"
	scratchSubdir = "host-go-scratch"
)

type Layout struct {
	Scope      string `json:"scope"`
	BuildCache string `json:"build_cache"`
	ModCache   string `json:"module_cache"`
	Scratch    string `json:"scratch"`
	base       string
}

// Resolve is read-only. Linked worktrees share a repo key, but each checkout
// keeps its own scratch. Without Git, both keys are local to the given path.
func Resolve(ctx context.Context, workspace string) (Layout, error) {
	workspace, err := canonicalPath(workspace)
	if err != nil {
		return Layout{}, fmt.Errorf("resolve Go workspace: %w", err)
	}
	scope, key := "workspace", workspace
	var worktrees []string
	var complete bool
	if common, top, ok := gitPaths(ctx, workspace); ok {
		scope, key, workspace = "repo", common, top
		worktrees, complete = gitWorktrees(ctx, common)
	}
	if err := ctx.Err(); err != nil {
		return Layout{}, err
	}
	base, err := homeBase()
	if err != nil {
		return Layout{}, err
	}
	// Check the whole worktree family, so a HOME in any of its checkouts
	// selects the same safe base from every sibling. If Git cannot enumerate
	// the family, use the conservative external base for the repo.
	if within(base, workspace) || (scope == "repo" && !complete) {
		base = tempBase()
	}
	for _, tree := range worktrees {
		if within(base, tree) {
			base = tempBase()
			break
		}
	}
	for _, tree := range append(worktrees, workspace) {
		if within(base, tree) {
			return Layout{}, fmt.Errorf("no Go cache location outside checkout %q", tree)
		}
	}
	cache := filepath.Join(base, cacheSubdir, hashed(scope, key))
	return Layout{
		Scope: scope, BuildCache: filepath.Join(cache, "cache"), ModCache: filepath.Join(cache, "modcache"),
		Scratch: filepath.Join(base, scratchSubdir, hashed("workspace", workspace)), base: base,
	}, nil
}

// NewUnshared allocates a unique layout for a shell command whose Go cwd
// cannot be known in advance. The caller owns its lifetime.
func NewUnshared() (Layout, func(), error) {
	dir, err := os.MkdirTemp("/var/tmp", "yottacode-host-go-unshared-")
	if err != nil {
		return Layout{}, nil, err
	}
	return Layout{
			Scope: "command", BuildCache: filepath.Join(dir, "cache"), ModCache: filepath.Join(dir, "modcache"),
			Scratch: filepath.Join(dir, "scratch"), base: dir,
		}, func() {
			// Go modules can contain read-only directories. Make only our own
			// directories writable before removing the command's temporary tree.
			_ = filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
				if err == nil && entry.IsDir() {
					_ = os.Chmod(path, 0o700)
				}
				return nil
			})
			_ = os.RemoveAll(dir)
		}, nil
}

// within compares existing ancestors by file identity as well as spelling.
// This catches aliases on case-insensitive filesystems without folding case
// on filesystems where differently cased names can denote different files.
func within(path, root string) bool {
	if sandboxcache.PathWithinWorkspace(path, root) {
		return true
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		return false
	}
	for dir := filepath.Clean(path); ; dir = filepath.Dir(dir) {
		if info, err := os.Stat(dir); err == nil && os.SameFile(info, rootInfo) {
			return true
		}
		if filepath.Dir(dir) == dir {
			return false
		}
	}
}

func homeBase() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve yottacode home: %w", err)
	}
	return canonicalPath(filepath.Join(home, ".yottacode"))
}

func tempBase() string {
	return filepath.Join("/var/tmp", fmt.Sprintf("yottacode-%d", os.Getuid()))
}

func hashed(scope, path string) string {
	return fmt.Sprintf("%s-%x", scope, sha256.Sum256([]byte(path)))
}

// canonicalPath resolves symlinks even if the final components don't exist.
func canonicalPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err == nil || !os.IsNotExist(err) || filepath.Dir(abs) == abs {
		return resolved, err
	}
	parent, err := canonicalPath(filepath.Dir(abs))
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(abs)), nil
}

func gitPaths(ctx context.Context, workspace string) (common, top string, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	revParse := func(arg string) (string, error) {
		out, err := gitOutput(ctx, workspace, "rev-parse", arg)
		return strings.TrimSuffix(string(out), "\n"), err
	}
	top, err := revParse("--show-toplevel")
	if err != nil || !filepath.IsAbs(top) {
		return "", "", false
	}
	common, err = revParse("--git-common-dir")
	if err != nil || common == "" {
		return "", "", false
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(workspace, common)
	}
	common, err = filepath.EvalSymlinks(common)
	if err != nil {
		return "", "", false
	}
	top, err = filepath.EvalSymlinks(top)
	return common, top, err == nil
}

func gitOutput(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	execguard.HardenGit(cmd, time.Second)
	env := cmd.Env[:0]
	for _, item := range cmd.Env {
		key, _, _ := strings.Cut(item, "=")
		switch key {
		case "GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_IMPLICIT_WORK_TREE", "GIT_PREFIX":
			continue
		}
		env = append(env, item)
	}
	cmd.Env = env
	return cmd.Output()
}

func gitWorktrees(ctx context.Context, common string) ([]string, bool) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := gitOutput(ctx, common, "--git-dir", common, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, false
	}
	var roots []string
	complete := true
	for _, field := range strings.Split(string(out), "\x00") {
		if path, ok := strings.CutPrefix(field, "worktree "); ok {
			root, err := canonicalPath(path)
			if err != nil {
				complete = false
				continue
			}
			// Git can print the metadata directory as the primary root
			// with --separate-git-dir. Don't pick HOME based on that list.
			if len(roots) == 0 && within(common, root) && within(root, common) {
				complete = false
			}
			roots = append(roots, root)
		}
	}
	return roots, complete && len(roots) > 0
}

func (p Layout) telemetryDir() string {
	config := filepath.Join(p.Scratch, "xdg-config")
	if runtime.GOOS == "darwin" {
		config = filepath.Join(p.Scratch, "Library", "Application Support")
	}
	return filepath.Join(config, "go", "telemetry")
}

// Environment returns only the variables controlled by host Go policy.
func (p Layout) Environment() []string {
	tmp := filepath.Join(p.Scratch, "tmp")
	return []string{
		"HOME=" + p.Scratch, "TMPDIR=" + tmp, "GOTMPDIR=" + tmp,
		"XDG_CACHE_HOME=" + filepath.Join(p.Scratch, "xdg-cache"),
		"XDG_CONFIG_HOME=" + filepath.Join(p.Scratch, "xdg-config"),
		"XDG_DATA_HOME=" + filepath.Join(p.Scratch, "xdg-data"),
		"XDG_STATE_HOME=" + filepath.Join(p.Scratch, "xdg-state"),
		"GOCACHE=" + p.BuildCache, "GOMODCACHE=" + p.ModCache,
		"GOENV=off", "GOCACHEPROG=", "GOPLSCACHE=" + filepath.Join(p.Scratch, "gopls-cache"),
		"GOTELEMETRY=", "GOTELEMETRYDIR=", "TEST_TELEMETRY_DIR=",
	}
}

// Prepare is only for execution. Do not call it from read-only diagnostics.
func (p Layout) Prepare() error {
	if err := privateBase(p.base); err != nil {
		return err
	}
	dirs := []string{p.BuildCache, p.ModCache, p.Scratch}
	if p.Scope != "command" {
		dirs = append([]string{filepath.Join(p.base, cacheSubdir), filepath.Dir(p.BuildCache), filepath.Join(p.base, scratchSubdir)}, dirs...)
	}
	for _, name := range []string{"tmp", "xdg-cache", "xdg-config", "xdg-data", "xdg-state", "gopls-cache"} {
		dirs = append(dirs, filepath.Join(p.Scratch, name))
	}
	telemetry := p.telemetryDir()
	if runtime.GOOS == "darwin" {
		dirs = append(dirs, filepath.Join(p.Scratch, "Library"), filepath.Dir(filepath.Dir(telemetry)))
	}
	dirs = append(dirs, filepath.Dir(telemetry), telemetry)
	for _, dir := range dirs {
		if err := os.Mkdir(dir, 0o700); err != nil && !os.IsExist(err) {
			return err
		}
		if err := checkOwnedDir(dir, 0o077); err != nil {
			return err
		}
	}
	return writeTelemetryMode(telemetry)
}

func privateBase(base string) error {
	if err := os.MkdirAll(base, 0o700); err != nil {
		return err
	}
	return checkOwnedDir(base, 0o022)
}

func writeTelemetryMode(dir string) error {
	// Rename rather than truncate: concurrent starts never see partial mode
	// data and an existing mode symlink cannot redirect a write outside scratch.
	file, err := os.CreateTemp(dir, ".mode-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.WriteString("off\n")
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), filepath.Join(dir, "mode"))
}

func checkOwnedDir(path string, forbidden os.FileMode) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&forbidden != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return fmt.Errorf("unsafe Go cache or scratch directory permissions or ownership: %q", path)
	}
	return nil
}
