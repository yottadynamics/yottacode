package hostgocache

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveRepoAndLinkedWorktree(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	repo, linked, other := filepath.Join(t.TempDir(), "same"), filepath.Join(t.TempDir(), "same"), filepath.Join(t.TempDir(), "same")
	git(t, "init", "-q", repo)
	git(t, "-C", repo, "-c", "user.email=test@example.org", "-c", "user.name=Test", "-c", "commit.gpgsign=false", "commit", "-qm", "initial", "--allow-empty")
	git(t, "-C", repo, "worktree", "add", "-qd", linked)
	git(t, "init", "-q", other)
	subdir := filepath.Join(linked, "nested")
	if err := os.Mkdir(subdir, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(subdir, alias); err != nil {
		t.Fatal(err)
	}
	a, b := resolve(t, repo), resolve(t, linked)
	if a.Scope != "repo" || b.Scope != "repo" || a.BuildCache != b.BuildCache || a.ModCache != b.ModCache || a.Scratch == b.Scratch {
		t.Fatalf("linked worktree layout mismatch: %#v, %#v", a, b)
	}
	if got := resolve(t, alias); got != b {
		t.Fatalf("alias of nested checkout path = %#v, want %#v", got, b)
	}
	c := resolve(t, other)
	if a.BuildCache == c.BuildCache || a.ModCache == c.ModCache || a.Scratch == c.Scratch {
		t.Fatalf("unrelated repos with the same basename collided: %#v, %#v", a, c)
	}
	t.Setenv("GIT_DIR", filepath.Join(repo, ".git"))
	if got := resolve(t, other); got != c {
		t.Fatalf("inherited GIT_DIR changed cache identity: %#v", got)
	}
}

func TestResolveFallbackAndPrivateDirectories(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	x, y := resolve(t, a), resolve(t, b)
	if x.Scope != "workspace" || y.Scope != "workspace" || x.BuildCache == y.BuildCache || x.ModCache == y.ModCache || x.Scratch == y.Scratch {
		t.Fatalf("non-Git paths not isolated: %#v, %#v", x, y)
	}
	if _, err := os.Stat(filepath.Join(home, ".yottacode")); !os.IsNotExist(err) {
		t.Fatalf("Resolve created directories: %v", err)
	}
	if err := x.Prepare(); err != nil {
		t.Fatal(err)
	}
	if err := x.Prepare(); err != nil {
		t.Fatal(err)
	}
	for _, item := range x.Environment() {
		key, path, _ := strings.Cut(item, "=")
		if path == "" || key == "GOENV" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
			t.Fatalf("%s directory not private: %v, %v", key, info, err)
		}
	}
	if err := os.Symlink(a, y.Scratch); err != nil {
		t.Fatal(err)
	}
	if err := y.Prepare(); err == nil {
		t.Fatal("Prepare accepted symlinked scratch")
	}
	// Exercise checkout-local HOME detection without creating fallback paths.
	t.Setenv("HOME", a)
	if got := resolve(t, a); got.base != tempBase() {
		t.Fatalf("fallback base = %q", got.base)
	}
}

func TestResolveHashesCanonicalGitCommonDir(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	repo, separate := filepath.Join(t.TempDir(), "checkout"), filepath.Join(t.TempDir(), "metadata")
	git(t, "init", "-q", "--separate-git-dir", separate, repo)
	alias := filepath.Join(t.TempDir(), "git-alias")
	if err := os.Symlink(separate, alias); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git"), []byte("gitdir: "+alias+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	layout := resolve(t, repo)
	canonical, err := filepath.EvalSymlinks(separate)
	if err != nil {
		t.Fatal(err)
	}
	if got := filepath.Base(filepath.Dir(layout.BuildCache)); got != hashed("repo", canonical) {
		t.Fatalf("build cache key %q does not hash Git common dir %q", got, canonical)
	}
}

func resolve(t *testing.T, root string) Layout {
	t.Helper()
	p, err := Resolve(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func git(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestCheckoutLocalHomeUsesSameBaseFromEveryLinkedTree(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "primary")
	linked := filepath.Join(t.TempDir(), "linked")
	t.Setenv("HOME", t.TempDir())
	git(t, "init", "-q", repo)
	git(t, "-C", repo, "-c", "user.email=test@example.org", "-c", "user.name=Test", "-c", "commit.gpgsign=false", "commit", "-qm", "initial", "--allow-empty")
	git(t, "-C", repo, "worktree", "add", "-qd", linked)
	for _, home := range []string{repo, filepath.Join(linked, "home")} {
		t.Setenv("HOME", home)
		a, b := resolve(t, repo), resolve(t, linked)
		if a.base != tempBase() || a.BuildCache != b.BuildCache || a.ModCache != b.ModCache || a.Scratch == b.Scratch {
			t.Fatalf("checkout HOME %q produced inconsistent layouts: %+v, %+v", home, a, b)
		}
	}
}

func TestWithinChecksSameFileAncestors(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "Checkout")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(parent, "checkout")
	// On a case-sensitive filesystem use a symlink to exercise the same
	// inode-identity branch; on a case-insensitive filesystem use case alone.
	if _, err := os.Stat(alias); os.IsNotExist(err) {
		if err := os.Symlink(root, alias); err != nil {
			t.Fatal(err)
		}
	} else if err != nil {
		t.Fatal(err)
	}
	if !within(filepath.Join(alias, "missing", "cache"), root) || within(filepath.Join(parent, "other"), root) {
		t.Fatal("containment did not distinguish same-file ancestor from sibling")
	}
}

func TestPrepareDisablesActualGoTelemetry(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOPRIVATE", "")
	r := t.TempDir()
	layout := resolve(t, r)
	if err := layout.Prepare(); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	mode := filepath.Join(outside, "mode")
	if err := os.WriteFile(mode, []byte("on\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	privateMode := filepath.Join(layout.telemetryDir(), "mode")
	if err := os.Remove(privateMode); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(mode, privateMode); err != nil {
		t.Fatal(err)
	}
	if err := layout.Prepare(); err != nil {
		t.Fatal(err)
	}
	goenv := filepath.Join(outside, "env")
	if err := os.WriteFile(goenv, []byte("GOPRIVATE=must-not-load.example\nGOCACHEPROG=must-not-run\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "env", "-json", "GOTELEMETRY", "GOTELEMETRYDIR", "GOENV", "GOCACHEPROG", "GOPRIVATE")
	cmd.Dir = r
	cmd.Env = append(os.Environ(), "GOENV="+goenv, "GOCACHEPROG=must-not-run", "TEST_TELEMETRY_DIR="+outside)
	cmd.Env = append(cmd.Env, layout.Environment()...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("real go env: %v\n%s", err, out)
	}
	var values map[string]string
	if err := json.Unmarshal(out, &values); err != nil {
		t.Fatal(err)
	}
	if values["GOTELEMETRY"] != "off" || values["GOTELEMETRYDIR"] != layout.telemetryDir() || values["GOENV"] != "" || values["GOCACHEPROG"] != "" || values["GOPRIVATE"] != "" {
		t.Fatalf("real Go observed %v", values)
	}
	if entries, err := os.ReadDir(layout.telemetryDir()); err != nil || len(entries) != 1 || entries[0].Name() != "mode" {
		t.Fatalf("Go created unexpected telemetry state: %v, %v", entries, err)
	}
	if data, err := os.ReadFile(mode); err != nil || string(data) != "on\n" {
		t.Fatalf("external telemetry mode changed: %q, %v", data, err)
	}
}
