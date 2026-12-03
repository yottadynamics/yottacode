package skills

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yottadynamics/yottacode/internal/config"
)

func fingerprintHash(t *testing.T, dir string) string {
	t.Helper()
	hash, err := HashInstalledDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

func fingerprintStat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func fingerprintWrite(t *testing.T, dir, path, body string, mode os.FileMode) {
	t.Helper()
	file := filepath.Join(dir, path)
	if err := writeFile(file, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, mode); err != nil {
		t.Fatal(err)
	}
}

func TestFingerprintFramesPathsAndIgnoresCreationOrder(t *testing.T) {
	// The legacy line manifest could not distinguish two ordinary records
	// from a single record whose filename contained the first record's hash.
	one, two, reversed := t.TempDir(), t.TempDir(), t.TempDir()
	fingerprintWrite(t, one, fmt.Sprintf("a\t%x\nb", sha256.Sum256([]byte("first"))), "second", 0o600)
	fingerprintWrite(t, two, "a", "first", 0o600)
	fingerprintWrite(t, two, "b", "second", 0o600)
	fingerprintWrite(t, reversed, "b", "second", 0o600)
	fingerprintWrite(t, reversed, "a", "first", 0o600)
	if a, b, c := fingerprintHash(t, one), fingerprintHash(t, two), fingerprintHash(t, reversed); a == b || b != c {
		t.Fatalf("ambiguous or nondeterministic fingerprints: %s, %s, %s", a, b, c)
	}
}

func TestFingerprintDriftInvalidatesActivation(t *testing.T) {
	const script = "scripts/.private/.run"
	for _, tc := range []struct {
		name         string
		projectDrift bool
		edit         func(*testing.T, string)
	}{
		{"hidden script content", true, func(t *testing.T, dir string) {
			fingerprintWrite(t, dir, script, "changed", 0o700)
		}},
		{"group execute bit on an already executable file", false, func(t *testing.T, dir string) {
			if err := os.Chmod(filepath.Join(dir, script), 0o710); err != nil {
				t.Fatal(err)
			}
		}},
		{"directory traversal bits", false, func(t *testing.T, dir string) {
			if err := os.Chmod(filepath.Join(dir, "scripts", ".private"), 0o710); err != nil {
				t.Fatal(err)
			}
		}},
		{"empty hidden directory", false, func(t *testing.T, dir string) {
			if err := os.Mkdir(filepath.Join(dir, "scripts", ".empty"), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, project := t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("YOTTACODE_HOME", home)
			src := writeSkillSrc(t, "alpha", "body")
			fingerprintWrite(t, src, script, "original", 0o700)
			res, err := Install(InstallOptions{Source: src, Scope: ScopeProject, Cwd: project})
			if err != nil {
				t.Fatal(err)
			}
			sk := res.Skill
			if err := RecordInstall(project, res); err != nil {
				t.Fatal(err)
			}
			prefs, err := config.LoadSkillPreferences()
			if err != nil || !IsActive(project, sk, prefs) {
				t.Fatalf("initial activation failed: %v", err)
			}
			a, err := ActivationIdentity(project, sk)
			if err != nil {
				t.Fatal(err)
			}
			tc.edit(t, sk.Dir)
			dest := ProjectSkillsDir(project)
			wantCheck, wantUpdate := CheckOK, UpdateUnchanged
			if tc.projectDrift {
				wantCheck, wantUpdate = CheckModified, UpdateSkippedDirty
			}
			checks, err := Check(CheckOptions{DestRoot: dest})
			if err != nil || len(checks) != 1 || checks[0].Status != wantCheck || (checks[0].DiskHash != res.Lock.Hash) != tc.projectDrift {
				t.Fatalf("check = %+v, %v; want %s", checks, err, wantCheck)
			}
			rows, err := Update(UpdateOptions{DestRoot: dest})
			if err != nil || len(rows) != 1 || rows[0].Status != wantUpdate {
				t.Fatalf("update = %+v, %v; want %s", rows, err, wantUpdate)
			}
			if IsActive(project, sk, prefs) {
				t.Fatal("modified bundle retained activation")
			}
			if err := SetActivation(project, []ActivationChange{{Skill: &sk, On: true, Expected: &a}}); err == nil {
				t.Fatal("pending approval accepted the changed bundle")
			}
		})
	}
}

func TestFingerprintUpdatePreviewApplyAndNoOp(t *testing.T) {
	src, dest := stagedLocalSrc(t, "alpha")
	const modeScript = "scripts/.private/.mode"
	const contentScript = "scripts/.private/.content"
	const hiddenAsset = "assets/.data"
	fingerprintWrite(t, src, modeScript, "secret script body", 0o700)
	fingerprintWrite(t, src, contentScript, "secret script body", 0o700)
	fingerprintWrite(t, src, hiddenAsset, "asset body", 0o600)
	res, err := Install(InstallOptions{Source: src, DestRoot: dest})
	if err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(dest, LockfileName)
	originalLock := safetyRead(t, lockPath)
	installed := filepath.Join(res.Dir, modeScript)
	for _, update := range []struct {
		path, body string
		mode       os.FileMode
	}{
		{modeScript, "secret script body", 0o710},
		{contentScript, "new secret script body", 0o700},
		{hiddenAsset, "new asset body", 0o600},
	} {
		fingerprintWrite(t, src, update.path, update.body, update.mode)
	}
	opts := UpdateOptions{DestRoot: dest, DryRun: true, Diff: true}
	rows, err := Update(opts)
	if err != nil || len(rows) != 1 || rows[0].Status != UpdateAvailable || rows[0].NewHash == res.Lock.Hash {
		t.Fatalf("dry run: %+v, %v", rows, err)
	}
	for _, want := range []string{`modified "scripts/.private/.mode" (execute bits: 100 -> 110)`, `modified "scripts/.private/.content"`, `modified "assets/.data"`} {
		if !strings.Contains(rows[0].Diff, want) {
			t.Errorf("missing %q in preview:\n%s", want, rows[0].Diff)
		}
	}
	if strings.Contains(rows[0].Diff, "secret script body") || strings.Contains(rows[0].Diff, "asset body") {
		t.Fatal("preview disclosed payload content")
	}
	if fingerprintHash(t, res.Dir) != res.Lock.Hash || !bytes.Equal(originalLock, safetyRead(t, lockPath)) {
		t.Fatal("dry run changed the install or lockfile")
	}
	wantHash := rows[0].NewHash
	rows, err = Update(UpdateOptions{DestRoot: dest})
	if err != nil || len(rows) != 1 || rows[0].Status != UpdateUpdated || rows[0].NewHash != wantHash || fingerprintHash(t, res.Dir) != wantHash {
		t.Fatalf("apply: %+v, %v", rows, err)
	}
	before, lock := fingerprintStat(t, installed), fingerprintStat(t, lockPath)
	if before.Mode()&0o111 != 0o110 {
		t.Fatalf("installed execute bits: %03o", before.Mode()&0o111)
	}
	for _, opts := range []UpdateOptions{opts, {DestRoot: dest}} {
		rows, err := Update(opts)
		if err != nil || len(rows) != 1 || rows[0].Status != UpdateUnchanged || rows[0].Diff != "" || rows[0].NewHash != wantHash {
			t.Fatalf("no-op: %+v, %v", rows, err)
		}
	}
	if !os.SameFile(before, fingerprintStat(t, installed)) || !os.SameFile(lock, fingerprintStat(t, lockPath)) {
		t.Fatal("no-op replaced installed files or lockfile")
	}
}

func TestLegacyFingerprintRequiresFreshReview(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("YOTTACODE_HOME", home)
	src := writeSkillSrc(t, "alpha", "body")
	opts := InstallOptions{Source: src, Scope: ScopeProject, Cwd: project}
	res, err := Install(opts)
	if err != nil {
		t.Fatal(err)
	}
	// A one-file fixture's v1 lock baseline and approval digest.
	body := safetyRead(t, res.Skill.SourcePath)
	legacyHash := fmt.Sprintf("sha256:%x", sha256.Sum256(fmt.Appendf(nil, "SKILL.md\t%x\n", sha256.Sum256(body))))
	parsed, err := ParseSkillFile(body, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	definition, err := json.Marshal(parsed)
	if err != nil {
		t.Fatal(err)
	}
	oldApproval, err := activationKey(project, "alpha", ScopeProject)
	if err != nil {
		t.Fatal(err)
	}
	oldApproval.Digest = fmt.Sprintf("v1:%s:%x", legacyHash, sha256.Sum256(definition))
	prefs := config.SkillsConfig{Approvals: []config.SkillApproval{oldApproval}}
	if !isLegacySkillHash(legacyHash) || isLegacySkillHash(res.Lock.Hash) || IsActive(project, res.Skill, prefs) {
		t.Fatal("legacy fingerprint was not distinguished or still authorizes activation")
	}
	dest := ProjectSkillsDir(project)
	lf, err := LoadLockfile(dest)
	if err != nil {
		t.Fatal(err)
	}
	entry := res.Lock
	entry.Hash = legacyHash
	lf.Set(entry)
	if err := lf.Save(dest); err != nil {
		t.Fatal(err)
	}
	checks, err := Check(CheckOptions{DestRoot: dest})
	if err != nil || len(checks) != 1 || checks[0].Status == CheckOK {
		t.Fatalf("legacy check accepted old baseline: %+v, %v", checks, err)
	}
	rows, err := Update(UpdateOptions{DestRoot: dest})
	if err != nil || len(rows) != 1 || rows[0].Status == UpdateUpdated || rows[0].Status == UpdateUnchanged {
		t.Fatalf("legacy update accepted old baseline: %+v, %v", rows, err)
	}
	lf, err = LoadLockfile(dest)
	if err != nil || lf.Entries["alpha"].Hash != legacyHash {
		t.Fatalf("legacy baseline was silently rewritten: %+v, %v", lf, err)
	}
	opts.Force = true // explicitly reinstall from the reviewed source
	fresh, err := Install(opts)
	if err != nil || fresh.Lock.Hash != res.Lock.Hash || IsActive(project, fresh.Skill, prefs) {
		t.Fatalf("explicit reinstall failed or restored old approval: %+v, %v", fresh, err)
	}
	if err := SetActivation(project, []ActivationChange{{Skill: &fresh.Skill, On: true}}); err != nil {
		t.Fatal(err)
	}
	prefs, err = config.LoadSkillPreferences()
	if err != nil || !IsActive(project, fresh.Skill, prefs) {
		t.Fatalf("explicit reapproval failed: %v", err)
	}
}

func TestProjectFingerprintSurvivesCheckoutMetadata(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("YOTTACODE_HOME", home)
	src := writeSkillSrc(t, "alpha", "body")
	const script = "scripts/.run"
	const asset = "assets/.config"
	fingerprintWrite(t, src, script, "script", 0o700)
	// Git does not classify a group-executable but not owner-executable
	// regular file as executable.
	fingerprintWrite(t, src, asset, "config", 0o610)
	if err := os.Mkdir(filepath.Join(src, "scripts", ".empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	res, err := Install(InstallOptions{Source: src, Scope: ScopeProject, Cwd: project})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.Lock.Hash, projectSkillHashPrefix) {
		t.Fatalf("project lock hash = %s", res.Lock.Hash)
	}
	// Simulate checkout metadata without touching a Git index or requiring
	// another checkout-specific source approval.
	for path, mode := range map[string]os.FileMode{
		".": 0o755, "scripts": 0o755, "assets": 0o755,
		"SKILL.md": 0o644, script: 0o755, asset: 0o644,
	} {
		if err := os.Chmod(filepath.Join(res.Dir, path), mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(res.Dir, "scripts", ".empty")); err != nil {
		t.Fatal(err)
	}
	dest := ProjectSkillsDir(project)
	checks, err := Check(CheckOptions{DestRoot: dest, Remote: true})
	if err != nil || len(checks) != 1 || checks[0].Status != CheckOK || checks[0].DiskHash != res.Lock.Hash || checks[0].Outdated || checks[0].RemoteError != "" {
		t.Fatalf("checkout check = %+v, %v", checks, err)
	}
	inventory, warnings, err := Inventory(project, InventoryOptions{Scope: ScopeProject})
	if err != nil || len(warnings) != 0 || len(inventory) != 1 || inventory[0].Status != "ok" {
		t.Fatalf("checkout inventory = %+v, %v, %v", inventory, warnings, err)
	}
	rows, err := Update(UpdateOptions{DestRoot: dest})
	if err != nil || len(rows) != 1 || rows[0].Status != UpdateUnchanged {
		t.Fatalf("checkout update = %+v, %v", rows, err)
	}
	// The owner execute bit remains significant for a project baseline.
	if err := os.Chmod(filepath.Join(res.Dir, asset), 0o744); err != nil {
		t.Fatal(err)
	}
	checks, err = Check(CheckOptions{DestRoot: dest})
	if err != nil || len(checks) != 1 || checks[0].Status != CheckModified {
		t.Fatalf("owner execute drift = %+v, %v", checks, err)
	}
	rows, err = Update(UpdateOptions{DestRoot: dest})
	if err != nil || len(rows) != 1 || rows[0].Status != UpdateSkippedDirty {
		t.Fatalf("owner execute update = %+v, %v", rows, err)
	}
	if err := os.Chmod(filepath.Join(res.Dir, asset), 0o644); err != nil {
		t.Fatal(err)
	}
	fingerprintWrite(t, src, script, "script", 0o600)
	rows, err = Update(UpdateOptions{DestRoot: dest, DryRun: true, Diff: true})
	if err != nil || len(rows) != 1 || rows[0].Status != UpdateAvailable ||
		!strings.Contains(rows[0].Diff, `modified "scripts/.run" (execute bits: 100 -> 000)`) || strings.Contains(rows[0].Diff, ".empty") {
		t.Fatalf("project preview = %+v, %v", rows, err)
	}
	wantHash := rows[0].NewHash
	rows, err = Update(UpdateOptions{DestRoot: dest})
	if err != nil || len(rows) != 1 || rows[0].Status != UpdateUpdated || rows[0].NewHash != wantHash {
		t.Fatalf("project apply = %+v, %v", rows, err)
	}
	checks, err = Check(CheckOptions{DestRoot: dest})
	if err != nil || len(checks) != 1 || checks[0].Status != CheckOK || checks[0].DiskHash != wantHash {
		t.Fatalf("project check after apply = %+v, %v", checks, err)
	}
}

func TestRecordProjectInstallRejectsPostPublishMetadataChange(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("YOTTACODE_HOME", home)
	src := writeSkillSrc(t, "alpha", "body")
	fingerprintWrite(t, src, "scripts/run", "script", 0o700)
	res, err := Install(InstallOptions{Source: src, Scope: ScopeProject, Cwd: project})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(res.Dir, "scripts", "run"), 0o710); err != nil {
		t.Fatal(err)
	}
	if err := RecordInstall(project, res); err == nil || !strings.Contains(err.Error(), "changed after installation") {
		t.Fatalf("RecordInstall = %v; want strict post-publish mismatch", err)
	}
	prefs, err := config.LoadSkillPreferences()
	if err != nil || IsActive(project, res.Skill, prefs) {
		t.Fatalf("changed install was activated, preferences error: %v", err)
	}
}
