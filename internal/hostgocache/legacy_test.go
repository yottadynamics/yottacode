package hostgocache

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLegacyReportCountsOnlyKnownCachesAndNeverModifies(t *testing.T) {
	home, temp := t.TempDir(), t.TempDir()
	files := map[string]string{
		filepath.Join(home, "host-go", "checkout", "cache", "file"):           "aaa",
		filepath.Join(home, "host-go", "checkout", "modcache", "dep", "file"): "bbbbb",
		filepath.Join(home, "host-go", "checkout", "xdg-config", "file"):      "ignored",
		filepath.Join(temp, "host-go", "checkout", "modcache", "file"):        "cc",
		filepath.Join(temp, "lsp", "workspace-abc", "go-cache", "file"):       "dddd",
		filepath.Join(temp, "lsp", "go-modcache", "file"):                     "eeeeeee",
		filepath.Join(temp, "sandbox-go-cache", "cache", "file"):              "ignored",
		filepath.Join(home, "host-go-cache", "repo-abc", "cache", "file"):     "ignored",
	}
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(home, "host-go", "checkout"), filepath.Join(home, "host-go", "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(temp, "sandbox-go-cache", "cache"), filepath.Join(home, "host-go", "checkout", "cache", "linked")); err != nil {
		t.Fatal(err)
	}
	got, err := reportLegacy(home, temp)
	if err != nil || got.BuildBytes != 7 || got.ModBytes != 14 || len(got.Entries) != 5 {
		t.Fatalf("legacy dry run = %#v, %v", got, err)
	}
	for path, body := range files {
		if data, err := os.ReadFile(path); err != nil || string(data) != body {
			t.Fatalf("dry run modified %s: %q, %v", path, data, err)
		}
	}
	empty, err := reportLegacy(filepath.Join(home, "missing"), filepath.Join(temp, "missing"))
	if err != nil || len(empty.Entries) != 0 || empty.BuildBytes != 0 || empty.ModBytes != 0 {
		t.Fatalf("missing cache dry run = %#v, %v", empty, err)
	}
}
