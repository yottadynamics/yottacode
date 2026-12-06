package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yottadynamics/yottacode/internal/config"
)

func TestDoctorLSPDoesNotStartInstalledServers(t *testing.T) {
	home, workspace, bin := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(workspace)
	if err := os.WriteFile("main.go", []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	marker, server := filepath.Join(bin, "started"), filepath.Join(bin, "gopls")
	t.Setenv("SERVER_START_MARKER", marker)
	if err := os.WriteFile(server, []byte("#!/bin/sh\n: > \"$SERVER_START_MARKER\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.LSP.Servers = map[string][]string{"go": {server}}
	result := probeLSPDoctor(t.Context(), cfg)
	if len(result.Languages) != 1 || !result.Languages[0].ServerAvailable || result.Languages[0].Probe != "skipped: readiness only" {
		t.Fatalf("unexpected LSP doctor result: %+v", result)
	}
	for _, path := range []string{marker, filepath.Join(home, ".yottacode")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("LSP doctor wrote %q: %v", path, err)
		}
	}
}
