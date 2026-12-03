package skills

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const transactionURL = "https://example.test/SKILL.md"

func transactionClient(body string, duringFetch func()) *http.Client {
	return &http.Client{Transport: skillSafetyTransport(func(*http.Request) (*http.Response, error) {
		if duringFetch != nil {
			duringFetch()
		}
		return skillSafetyResponse(body), nil
	})}
}

func transactionInstall(t *testing.T, root, source string, client *http.Client) InstallResult {
	t.Helper()
	res, err := Install(InstallOptions{DestRoot: root, Source: source, HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestTransactionRechecksEditsDuringFetch(t *testing.T) {
	for _, tc := range []struct {
		name, fetched string
		force         bool
		want          UpdateStatus
	}{
		{"changed upstream", sampleSkillBody + "new\n", false, UpdateSkippedDirty},
		{"unchanged upstream", sampleSkillBody, false, UpdateSkippedDirty},
		{"force still checks for new edits", sampleSkillBody + "new\n", true, UpdateError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			res := transactionInstall(t, root, transactionURL, transactionClient(sampleSkillBody, nil))
			lock := filepath.Join(root, LockfileName)
			before := string(safetyRead(t, lock))
			edited := sampleSkillBody + "edit during fetch\n"
			client := transactionClient(tc.fetched, func() {
				if err := os.WriteFile(res.Skill.SourcePath, []byte(edited), 0o600); err != nil {
					t.Fatal(err)
				}
			})
			rows, err := Update(UpdateOptions{DestRoot: root, Force: tc.force, HTTPClient: client})
			if err != nil || len(rows) != 1 || rows[0].Status != tc.want {
				t.Fatalf("update = %+v, %v", rows, err)
			}
			if string(safetyRead(t, lock)) != before || string(safetyRead(t, res.Skill.SourcePath)) != edited {
				t.Fatal("update overwrote the edit or changed its lock entry")
			}
		})
	}
}

// Run a real second writer during staging. It must complete before the
// response is released, so holding the lock across fetch fails this test.
func transactionChild(t *testing.T, action, root, arg string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestTransactionChild$")
	cmd.Env = append(os.Environ(), "SKILLS_TRANSACTION_TEST="+action, "SKILLS_TRANSACTION_ROOT="+root, "SKILLS_TRANSACTION_ARG="+arg, "YOTTACODE_HOME="+filepath.Dir(root))
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child %s: %v\n%s", action, err, data)
	}
}

func TestTransactionChild(t *testing.T) {
	action := os.Getenv("SKILLS_TRANSACTION_TEST")
	if action == "" {
		return // Only the subprocess has a requested operation.
	}
	root, arg := os.Getenv("SKILLS_TRANSACTION_ROOT"), os.Getenv("SKILLS_TRANSACTION_ARG")
	switch action {
	case "install":
		if _, err := Install(InstallOptions{DestRoot: root, Source: arg, Force: true}); err != nil {
			t.Fatal(err)
		}
	case "uninstall":
		if _, err := Uninstall(arg); err != nil {
			t.Fatal(err)
		}
	case "locked", "unlocked":
		f, err := os.Open(root)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if action == "locked" && !errors.Is(err, syscall.EWOULDBLOCK) || action == "unlocked" && err != nil {
			t.Fatalf("flock with root %s: %v", action, err)
		}
	default:
		t.Fatalf("unknown action: %s", action)
	}
}

func TestTransactionRootLockAcrossProcesses(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	lock, err := lockSkillsRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	transactionChild(t, "locked", dir, "")
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	transactionChild(t, "unlocked", dir, "")
}

func TestTransactionInstallMergesConcurrentInstall(t *testing.T) {
	root := t.TempDir()
	transactionInstall(t, root, writeSafetySkill(t, "original", "original"), nil)
	other := writeSafetySkill(t, "other", "concurrent")
	transactionInstall(t, root, transactionURL, transactionClient(sampleSkillBody, func() {
		transactionChild(t, "install", root, other)
	}))
	assertTransactionEntries(t, root, "original", "other", "sample")
}

func TestTransactionBulkUpdateMergesAndDoesNotResurrect(t *testing.T) {
	root := filepath.Join(t.TempDir(), "skills")
	transactionInstall(t, root, transactionURL, transactionClient(sampleSkillBody, nil))
	transactionInstall(t, root, writeSafetySkill(t, "z-removed", "original"), nil)
	other := writeSafetySkill(t, "other", "concurrent")
	client := transactionClient(sampleSkillBody+"release\n", func() {
		transactionChild(t, "install", root, other)
		transactionChild(t, "uninstall", root, "z-removed")
	})
	rows, err := Update(UpdateOptions{DestRoot: root, HTTPClient: client, Force: true})
	if err != nil || len(rows) != 2 || rows[0].Status != UpdateUpdated || rows[1].Status != UpdateError {
		t.Fatalf("update = %+v, %v", rows, err)
	}
	assertTransactionEntries(t, root, "other", "sample")
	if _, err := os.Lstat(filepath.Join(root, "z-removed")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("uninstalled bundle was resurrected: %v", err)
	}
}

func TestTransactionUpdateRejectsConcurrentReplacement(t *testing.T) {
	root := filepath.Join(t.TempDir(), "skills")
	res := transactionInstall(t, root, transactionURL, transactionClient(sampleSkillBody, nil))
	for _, action := range []string{"install", "uninstall"} {
		t.Run(action, func(t *testing.T) {
			// Reinstall the URL before each race to give the update a clean baseline.
			_, err := Install(InstallOptions{DestRoot: root, Source: transactionURL, Force: true, HTTPClient: transactionClient(sampleSkillBody, nil)})
			if err != nil {
				t.Fatal(err)
			}
			arg := res.Skill.Name
			if action == "install" {
				arg = writeSafetySkill(t, "sample", "replacement")
			}
			client := transactionClient(sampleSkillBody+"stale\n", func() { transactionChild(t, action, root, arg) })
			rows, err := Update(UpdateOptions{DestRoot: root, HTTPClient: client, Force: true})
			if err != nil || len(rows) != 1 || rows[0].Status != UpdateError || !strings.Contains(rows[0].Message, "lockfile entry changed") {
				t.Fatalf("update = %+v, %v", rows, err)
			}
			if action == "install" {
				assertTransactionEntries(t, root, "sample")
				if got := string(safetyRead(t, res.Skill.SourcePath)); !strings.Contains(got, "replacement") {
					t.Fatalf("replacement lost: %q", got)
				}
			} else {
				assertTransactionEntries(t, root)
				if _, err := os.Lstat(res.Dir); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("uninstalled bundle was resurrected: %v", err)
				}
			}
		})
	}
}

func assertTransactionEntries(t *testing.T, root string, names ...string) {
	t.Helper()
	lf, err := LoadLockfile(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(lf.Entries) != len(names) {
		t.Fatalf("lockfile = %+v; want %v", lf.Entries, names)
	}
	for _, name := range names {
		entry, ok := lf.Get(name)
		hashes, err := fingerprintDir(filepath.Join(root, name))
		disk := hashes.lockHash(installScope("", root))
		if !ok || err != nil || disk != entry.Hash {
			t.Fatalf("entry %q = %+v, disk hash = %s, err = %v", name, entry, disk, err)
		}
	}
}

func TestTransactionStaleLockfileSave(t *testing.T) {
	root := t.TempDir()
	lf, err := LoadLockfile(root)
	if err != nil {
		t.Fatal(err)
	}
	transactionChild(t, "install", root, writeSafetySkill(t, "other", "concurrent"))
	lf.Set(LockEntry{Name: "stale"})
	if err := lf.Save(root); err == nil || !strings.Contains(err.Error(), "changed since load") {
		t.Fatalf("stale save error = %v", err)
	}
	assertTransactionEntries(t, root, "other")
}

func TestTransactionRollsBackOnLockfileSaveFailure(t *testing.T) {
	for _, action := range []string{"install", "overwrite", "update", "uninstall"} {
		t.Run(action, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("YOTTACODE_HOME", home)
			root := filepath.Join(home, "skills")
			transactionInstall(t, root, writeSafetySkill(t, "other", "keep"), nil)
			oldPath := filepath.Join(root, "sample", "SKILL.md")
			var oldInfo os.FileInfo
			if action != "install" {
				transactionInstall(t, root, transactionURL, transactionClient(sampleSkillBody, nil))
				var err error
				oldInfo, err = os.Stat(oldPath)
				if err != nil {
					t.Fatal(err)
				}
			}
			// time.Time accepts this offset on read but rejects it on JSON
			// write; poison an unrelated row to fail only at metadata save.
			path := filepath.Join(root, LockfileName)
			lf, err := LoadLockfile(root)
			if err != nil {
				t.Fatal(err)
			}
			other, _ := lf.Get("other")
			before := strings.Replace(string(safetyRead(t, path)), other.InstalledAt.Format(time.RFC3339Nano), "2026-01-01T00:00:00+24:00", 1)
			if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
				t.Fatal(err)
			}
			var message string
			client := transactionClient(sampleSkillBody+"replacement\n", nil)
			switch action {
			case "install", "overwrite":
				_, err := Install(InstallOptions{DestRoot: root, Source: transactionURL, Force: action == "overwrite", HTTPClient: client})
				if err != nil {
					message = err.Error()
				}
			case "uninstall":
				_, err := Uninstall("sample")
				if err != nil {
					message = err.Error()
				}
			case "update":
				rows, err := Update(UpdateOptions{DestRoot: root, Name: "sample", HTTPClient: client})
				if err != nil || len(rows) != 1 || rows[0].Status != UpdateError {
					t.Fatalf("update = %+v, %v", rows, err)
				}
				message = rows[0].Message
			}
			if !strings.Contains(message, "MarshalJSON") {
				t.Fatalf("expected metadata save failure, got %q", message)
			}
			if string(safetyRead(t, path)) != before {
				t.Fatal("metadata changed on failed save")
			}
			if oldInfo == nil {
				if _, err := os.Lstat(filepath.Dir(oldPath)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("failed first install left a bundle: %v", err)
				}
			} else if info, err := os.Stat(oldPath); err != nil || !os.SameFile(info, oldInfo) || string(safetyRead(t, oldPath)) != sampleSkillBody {
				t.Fatalf("old bundle not restored: %v, %v", info, err)
			}
			entries, err := os.ReadDir(root)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".") && e.Name() != LockfileName {
					t.Errorf("left temporary entry %q after rollback", e.Name())
				}
			}
		})
	}
}

func TestTransactionKeepsBackupOnApprovalSaveFailure(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	old, err := Install(InstallOptions{Scope: ScopeProject, Cwd: project, Source: writeSafetySkill(t, "sample", "keep this")})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".yottacode", approvalsDir)
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = Install(InstallOptions{Scope: ScopeProject, Cwd: project, Source: writeSafetySkill(t, "sample", "replacement"), Force: true})
	if err == nil || !strings.Contains(err.Error(), "without updating project source approval") {
		t.Fatalf("approval save error = %v", err)
	}
	root := ProjectSkillsDir(project)
	backups, globErr := filepath.Glob(filepath.Join(root, ".backup-*", "previous", "SKILL.md"))
	if globErr != nil || len(backups) != 1 || !strings.Contains(err.Error(), filepath.Base(filepath.Dir(filepath.Dir(backups[0])))) || !strings.Contains(string(safetyRead(t, backups[0])), "keep this") {
		t.Fatalf("previous bundle recovery path: %v, %v; install error: %v", backups, globErr, err)
	}
	if got := string(safetyRead(t, old.Skill.SourcePath)); !strings.Contains(got, "replacement") {
		t.Fatalf("expected committed bundle with recoverable backup; got %q", got)
	}
	assertTransactionEntries(t, root, "sample")
}

func TestTransactionRejectsRootReplacementDuringFetch(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "skills")
	transactionInstall(t, root, transactionURL, transactionClient(sampleSkillBody, nil))
	moved := filepath.Join(parent, "moved")
	client := transactionClient(sampleSkillBody+"new release\n", func() {
		if err := os.Rename(root, moved); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(root, 0o700); err != nil {
			t.Fatal(err)
		}
	})
	rows, err := Update(UpdateOptions{DestRoot: root, HTTPClient: client})
	if err != nil || len(rows) != 1 || rows[0].Status != UpdateError || !strings.Contains(rows[0].Message, "skills directory changed") {
		t.Fatalf("update = %+v, %v", rows, err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("replacement root was modified: %v, %v", entries, err)
	}
	if got := string(safetyRead(t, filepath.Join(moved, "sample", "SKILL.md"))); got != sampleSkillBody {
		t.Fatalf("detached bundle was modified: %s", got)
	}
	assertTransactionEntries(t, moved, "sample")
}

func TestTransactionRejectsDestinationStagingMismatch(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("YOTTACODE_HOME", home)
	dest := ProjectSkillsDir(project)
	original, err := Install(InstallOptions{Source: writeSkillSrc(t, "alpha", "original"), Scope: ScopeProject, Cwd: project})
	if err != nil {
		t.Fatal(err)
	}
	oldFile := fingerprintStat(t, original.Skill.SourcePath)
	oldBody := string(safetyRead(t, original.Skill.SourcePath))
	lockPath := filepath.Join(dest, LockfileName)
	oldLock := string(safetyRead(t, lockPath))
	oldLockFile := fingerprintStat(t, lockPath)
	for _, change := range []string{"bytes", "group execute bit"} {
		t.Run(change, func(t *testing.T) {
			// stageUpdate expects the canonical source normally supplied by Install.
			source, err := filepath.EvalSymlinks(writeSkillSrc(t, "alpha", "replacement"))
			if err != nil {
				t.Fatal(err)
			}
			fingerprintWrite(t, source, "scripts/run", "script", 0o700)
			opts := InstallOptions{Source: source, DestRoot: dest, Scope: ScopeProject, Cwd: project, Force: true}
			src, err := resolveInstallSource(source, SourceLocal)
			if err != nil {
				t.Fatal(err)
			}
			staged, hashes, err := stageUpdate(opts, "alpha", src)
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(staged.dir)
			root, _, err := openSkillsRoot(dest, ScopeProject, false)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			lock, err := lockSkillsRoot(root)
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			lf, err := loadLockfile(root)
			if err != nil {
				t.Fatal(err)
			}
			_, err = publishInstall(root, opts, lf, staged, src, hashes, func() error {
				copies, err := filepath.Glob(filepath.Join(dest, ".staging-*"))
				if err != nil || len(copies) != 1 {
					t.Fatalf("destination staging directories = %v, %v", copies, err)
				}
				if change == "bytes" {
					return os.WriteFile(filepath.Join(copies[0], "SKILL.md"), []byte("corrupted copy"), 0o600)
				}
				return os.Chmod(filepath.Join(copies[0], "scripts", "run"), 0o710)
			}, func() error {
				t.Fatal("mismatch reached approval commit")
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), "destination staging copy does not match") {
				t.Fatalf("publishInstall = %v; want destination-side mismatch", err)
			}
			if string(safetyRead(t, original.Skill.SourcePath)) != oldBody || !os.SameFile(oldFile, fingerprintStat(t, original.Skill.SourcePath)) ||
				string(safetyRead(t, lockPath)) != oldLock || !os.SameFile(oldLockFile, fingerprintStat(t, lockPath)) {
				t.Fatal("mismatch replaced the original bundle or lockfile")
			}
			entries, err := os.ReadDir(dest)
			if err != nil || len(entries) != 2 {
				t.Fatalf("unexpected entries after mismatch: %v, %v", entries, err)
			}
		})
	}
}
