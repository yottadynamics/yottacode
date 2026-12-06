package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yottadynamics/yottacode/internal/hostgocache"
)

func TestHostGoCommandCacheFollowsEffectiveDirectory(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GOTOOLCHAIN", "local")
	parent := t.TempDir()
	a, b := filepath.Join(parent, "first"), filepath.Join(parent, "other repo")
	for _, repo := range []string{a, b} {
		if err := os.Mkdir(repo, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := runGit(repo, "init", "-q"); err != nil {
			t.Fatal(err)
		}
	}
	from, err := hostgocache.Resolve(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	to, err := hostgocache.Resolve(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TARGET", "../other repo")
	for _, tc := range []struct {
		command string
		shared  bool
	}{
		{`cd '../other repo' && go env -json GOCACHE GOMODCACHE GOTELEMETRY`, true},
		{`go -C '../other repo' env -json GOCACHE GOMODCACHE GOTELEMETRY`, true},
		{`go env --C='../other repo' -json GOCACHE GOMODCACHE GOTELEMETRY`, true},
		{`cd "$TARGET" && go env -json GOCACHE GOMODCACHE GOTELEMETRY`, false},
		{`go -C "$TARGET" env -json GOCACHE GOMODCACHE GOTELEMETRY`, false},
		{`(cd "$TARGET"; command go env -json GOCACHE GOMODCACHE GOTELEMETRY)`, false},
		{`env go -C "$TARGET" env -json GOCACHE GOMODCACHE GOTELEMETRY`, false},
	} {
		t.Run(tc.command, func(t *testing.T) {
			for _, prepare := range []func(context.Context, string, Sandbox, string) (string, func(), error){
				prepareRunBashCommand, (&RunTestsTool{}).prepareRunTestsCommand,
			} {
				prepared, cleanup, err := prepare(t.Context(), tc.command, HostSandbox{}, a)
				if cleanup != nil {
					t.Cleanup(cleanup)
				}
				if err != nil || (cleanup == nil) != tc.shared {
					t.Fatalf("wrong sharing policy: %q, %v", prepared, err)
				}
				output, err := (HostSandbox{}).Command(t.Context(), prepared, a).CombinedOutput()
				if err != nil {
					t.Fatalf("execute: %v\n%s", err, output)
				}
				var env map[string]string
				if err := json.Unmarshal(output, &env); err != nil {
					t.Fatal(err)
				}
				if env["GOTELEMETRY"] != "off" || env["GOCACHE"] == from.BuildCache || env["GOMODCACHE"] == from.ModCache {
					t.Fatalf("effective Go environment leaked launch scope: %v", env)
				}
				if tc.shared != (env["GOCACHE"] == to.BuildCache && env["GOMODCACHE"] == to.ModCache) {
					t.Fatalf("wrong destination caches: %v", env)
				}
				if !tc.shared {
					if !strings.Contains(env["GOCACHE"], "yottacode-host-go-unshared-") {
						t.Fatalf("not an isolated command cache: %v", env)
					}
					cleanup()
					if _, err := os.Stat(env["GOCACHE"]); !os.IsNotExist(err) {
						t.Fatalf("temporary cache was not removed: %v", err)
					}
				}
			}
		})
	}
}
