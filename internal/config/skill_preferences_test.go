package config

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestEditSkillPreferencesAcrossProcesses(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureDefault(path); err != nil {
		t.Fatal(err)
	}
	const extra = "[future]\nitems = [{ value = 'untouched' }]\n"
	if err := writeConfigFile(path, []byte(DefaultsTOML+"\n"+extra), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EditSkillPreferences(func(p *SkillsConfig) {
		p.Approvals = []SkillApproval{{Name: "revoked", Scope: "user", Digest: "old"}}
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	start := func(role string) (wait func(), signal func()) {
		t.Helper()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSkillPreferencesChild$")
		cmd.Env = append(os.Environ(), "YOTTACODE_TEST_SKILL_EDITOR="+role)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			if cmd.ProcessState == nil {
				_ = cmd.Wait()
			}
		})
		stdout := bufio.NewReader(out)
		if line, err := stdout.ReadString('\n'); err != nil || line != "ready\n" {
			t.Fatalf("%s failed to reach barrier: %q (%v)", role, line, err)
		}
		return func() {
				var output bytes.Buffer
				_, _ = output.ReadFrom(stdout)
				if err := cmd.Wait(); err != nil {
					t.Fatalf("%s: %v\n%s%s", role, err, output.Bytes(), stderr.Bytes())
				}
			}, func() {
				if _, err := fmt.Fprintln(in, "continue"); err != nil {
					t.Fatal(err)
				}
				_ = in.Close()
			}
	}

	waitRevoke, release := start("revoke")
	// The first process is paused inside its edit callback, before rename.
	// Probe the lock without blocking, so a process-local mutex cannot pass
	// this test even if the OS happens to schedule the edits sequentially.
	lock, err := os.OpenFile(configLockPath(path), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatalf("expected the edit callback to hold the sidecar lock, got %v", err)
	}
	waitEnable, enable := start("enable")
	enable()
	release()
	waitRevoke()
	waitEnable()

	prefs, err := LoadSkillPreferences()
	if err != nil {
		t.Fatal(err)
	}
	if len(prefs.Approvals) != 0 || !reflect.DeepEqual(prefs.DefaultOn, []string{"enabled"}) {
		t.Fatalf("lost enable or revived approval: %+v", prefs)
	}
	doc, mode, err := readConfigDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	wantFuture := map[string]any{"items": []any{map[string]any{"value": "untouched"}}}
	if !reflect.DeepEqual(doc["future"], wantFuture) || mode != 0o600 {
		t.Fatalf("unrelated settings or mode changed: future=%#v mode=%o", doc["future"], mode)
	}
	originalLock, err := lock.Stat()
	if err != nil {
		t.Fatal(err)
	}
	currentLock, err := os.Stat(configLockPath(path))
	if err != nil || !os.SameFile(originalLock, currentLock) {
		t.Fatalf("sidecar replaced or removed: %v", err)
	}
}

func TestSkillPreferencesChild(t *testing.T) {
	role := os.Getenv("YOTTACODE_TEST_SKILL_EDITOR")
	if role == "" {
		return
	}
	barrier := func() {
		t.Helper()
		fmt.Println("ready")
		if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil {
			t.Fatal(err)
		}
	}
	switch role {
	case "revoke":
		if err := EditSkillPreferences(func(p *SkillsConfig) {
			barrier()
			p.Approvals = nil
		}); err != nil {
			t.Fatal(err)
		}
	case "enable":
		barrier()
		if err := EditSkillPreferences(func(p *SkillsConfig) {
			p.DefaultOn = append(p.DefaultOn, "enabled")
		}); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unknown role %q", role)
	}
}

func TestSavePreservesCurrentSkillPreferences(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	stale := Default()
	stale.Skills.DefaultOn = []string{"removed"}
	stale.Skills.Approvals = []SkillApproval{{Name: "removed", Scope: "user", Digest: "old"}}
	if err := Save(stale, ""); err != nil {
		t.Fatal(err)
	}
	prefs, err := LoadSkillPreferences()
	if err != nil || !reflect.DeepEqual(prefs, stale.Skills) {
		t.Fatalf("first Save did not initialize skill settings: %+v, %v", prefs, err)
	}

	// Model/provider saves may carry a stale non-empty [skills] snapshot.
	// Keep the on-disk spelling, empty approvals, and future fields instead.
	const current = `[Skills]
Default_On = ["new"]
Approvals = []
future = [{ flag = true }]
`
	if err := os.WriteFile(path, []byte(current), 0o600); err != nil {
		t.Fatal(err)
	}
	before, _, err := readConfigDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	stale.Theme.Name = "nord"
	if err := Save(stale, ""); err != nil {
		t.Fatal(err)
	}
	after, _, err := readConfigDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(after["Skills"], before["Skills"]) {
		t.Fatalf("Save changed latest skill settings: got %#v, want %#v", after["Skills"], before["Skills"])
	}
	if got := after["theme"].(map[string]any)["name"]; got != "nord" {
		t.Fatalf("Save did not update theme: %v", got)
	}

	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Save(stale, ""); err != nil {
		t.Fatal(err)
	}
	after, _, err = readConfigDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := after["skills"]; exists {
		t.Fatalf("Save resurrected absent skill settings: %#v", after["skills"])
	}
}
