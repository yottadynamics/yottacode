package skills

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type skillSafetyTransport func(*http.Request) (*http.Response, error)

func (fn skillSafetyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func skillSafetyResponse(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
}

func TestProjectInstallRejectsPrivateSourceBeforeFetch(t *testing.T) {
	const secret = "sentinel-secret"
	for name, source := range map[string]string{
		"userinfo":  "https://user:" + secret + "@github.com/org/repo/tree/main/skills/sample",
		"username":  "http://" + secret + "@example.test/SKILL.md",
		"query":     "https://raw.githubusercontent.com/org/repo/main/skills/sample/SKILL.md?token=" + secret,
		"signed":    "https://example.test/SKILL.md?unknown-signature=" + secret,
		"fragment":  "https://skills.sh/org/repo/sample#" + secret,
		"malformed": "https://user:" + secret + "@example.test/%zz",
	} {
		t.Run(name, func(t *testing.T) {
			cwd := t.TempDir()
			client := &http.Client{Transport: skillSafetyTransport(func(*http.Request) (*http.Response, error) {
				t.Fatal("rejected source was fetched")
				return nil, nil
			})}
			_, err := Install(InstallOptions{Source: source, Scope: ScopeProject, Cwd: cwd, HTTPClient: client})
			if err == nil || strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), "project skill source URL") {
				t.Fatalf("expected a redacted project URL error, got %v", err)
			}
			if _, err := os.Stat(ProjectSkillsDir(cwd)); !os.IsNotExist(err) {
				t.Fatalf("project skill root should not have been created: %v", err)
			}
		})
	}
}

func TestProjectRemoteInstallCannotInheritDefaultOn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("YOTTACODE_HOME", t.TempDir())
	cwd := t.TempDir()
	local := writeSafetySkill(t, "sample", "original")
	// Runtime uses the HOME config, not the YOTTACODE_HOME skill root.
	if err := EnableDefaultOn("sample"); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: skillSafetyTransport(func(*http.Request) (*http.Response, error) {
		return skillSafetyResponse(sampleSkillBody), nil
	})}
	opts := InstallOptions{Source: "https://example.test/SKILL.md", Scope: ScopeProject, Cwd: cwd, HTTPClient: client}
	if _, err := Install(opts); err == nil || !strings.Contains(err.Error(), "default_on") {
		t.Fatalf("stale default-on name should prevent a project install: %v", err)
	}
	root := ProjectSkillsDir(cwd)
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("rejected install created project root: %v", err)
	}
	if _, err := Install(InstallOptions{Source: local, Scope: ScopeProject, Cwd: cwd}); err != nil {
		t.Fatalf("local install should not be blocked: %v", err)
	}
	lockPath := filepath.Join(root, LockfileName)
	skillPath := filepath.Join(root, "sample", "SKILL.md")
	oldLock, oldSkill := safetyRead(t, lockPath), safetyRead(t, skillPath)
	opts.Force = true
	if _, err := Install(opts); err == nil || !strings.Contains(err.Error(), "default_on") {
		t.Fatalf("--force should not override the default-on guard: %v", err)
	}
	if !bytes.Equal(safetyRead(t, lockPath), oldLock) || !bytes.Equal(safetyRead(t, skillPath), oldSkill) {
		t.Fatal("rejected install changed the existing skill or lockfile")
	}
	if err := DisableDefaultOn("sample"); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(opts); err != nil {
		t.Fatalf("public URL without a default-on collision should install: %v", err)
	}
}

func TestUpdateRejectsRenamedFetchInAllModes(t *testing.T) {
	for _, mode := range []string{"update", "dry-run", "remote-check"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			const source = "https://example.test/SKILL.md"
			calls := 0
			body := sampleSkillBody
			client := &http.Client{Transport: skillSafetyTransport(func(*http.Request) (*http.Response, error) {
				calls++
				return skillSafetyResponse(body), nil
			})}
			if _, err := Install(InstallOptions{Source: source, DestRoot: root, HTTPClient: client}); err != nil {
				t.Fatal(err)
			}
			if _, err := Install(InstallOptions{Source: writeSafetySkill(t, "other", "keep me"), DestRoot: root}); err != nil {
				t.Fatal(err)
			}
			lockPath := filepath.Join(root, LockfileName)
			otherPath := filepath.Join(root, "other", "SKILL.md")
			samplePath := filepath.Join(root, "sample", "SKILL.md")
			oldLock, oldOther, oldSample := safetyRead(t, lockPath), safetyRead(t, otherPath), safetyRead(t, samplePath)
			body = strings.Replace(sampleSkillBody, "name: sample", "name: other", 1)
			calls = 0
			if mode == "remote-check" {
				rows, err := Check(CheckOptions{DestRoot: root, Name: "sample", Remote: true, HTTPClient: client})
				if err != nil || len(rows) != 1 || rows[0].Outdated || !strings.Contains(rows[0].RemoteError, "does not match tracked name") {
					t.Fatalf("check reported %v, %v", rows, err)
				}
			} else {
				rows, err := Update(UpdateOptions{DestRoot: root, Name: "sample", Force: true, DryRun: mode == "dry-run", HTTPClient: client})
				if err != nil || len(rows) != 1 || rows[0].Status != UpdateError || !strings.Contains(rows[0].Message, "does not match tracked name") {
					t.Fatalf("update reported %v, %v", rows, err)
				}
			}
			if calls != 1 || !bytes.Equal(safetyRead(t, lockPath), oldLock) || !bytes.Equal(safetyRead(t, otherPath), oldOther) || !bytes.Equal(safetyRead(t, samplePath), oldSample) {
				t.Fatal("mismatched payload was re-fetched or modified installed files")
			}
		})
	}
}

func TestUpdatePublishesOnlyTheCheckedFetch(t *testing.T) {
	root := t.TempDir()
	const source = "https://example.test/SKILL.md"
	calls := 0
	changed := sampleSkillBody + "Additional body.\n"
	client := &http.Client{Transport: skillSafetyTransport(func(*http.Request) (*http.Response, error) {
		calls++
		switch calls {
		case 1:
			return skillSafetyResponse(sampleSkillBody), nil
		case 2:
			return skillSafetyResponse(changed), nil
		default:
			return skillSafetyResponse(strings.Replace(sampleSkillBody, "name: sample", "name: other", 1)), nil
		}
	})}
	if _, err := Install(InstallOptions{Source: source, DestRoot: root, HTTPClient: client}); err != nil {
		t.Fatal(err)
	}
	rows, err := Update(UpdateOptions{DestRoot: root, Name: "sample", HTTPClient: client})
	if err != nil || len(rows) != 1 || rows[0].Status != UpdateUpdated {
		t.Fatalf("update reported %v, %v", rows, err)
	}
	if calls != 2 || string(safetyRead(t, filepath.Join(root, "sample", "SKILL.md"))) != changed {
		t.Fatal("update did not publish the exact payload it checked")
	}
}

func safetyRead(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestProjectUpdateAndCheckRejectPrivateLockSourceBeforeFetch(t *testing.T) {
	t.Setenv("YOTTACODE_HOME", t.TempDir())
	cwd := t.TempDir()
	root := ProjectSkillsDir(cwd)
	if _, err := Install(InstallOptions{Source: writeSafetySkill(t, "sample", "keep me"), Scope: ScopeProject, Cwd: cwd}); err != nil {
		t.Fatal(err)
	}
	lf, err := LoadLockfile(root)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ := lf.Get("sample")
	entry.SourceType = SourceURL
	entry.Source = "https://example.test/SKILL.md?token=sentinel-secret"
	lf.Set(entry)
	if err := lf.Save(root); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(root, LockfileName)
	original := safetyRead(t, lockPath)
	client := &http.Client{Transport: skillSafetyTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("rejected legacy lock source was fetched")
		return nil, nil
	})}
	checkError := func(message string) {
		t.Helper()
		if !strings.Contains(message, "project skill source URL") || strings.Contains(message, "sentinel-secret") {
			t.Errorf("expected a redacted project URL error, got %q", message)
		}
	}
	// Both callers currently supply just the resolved project root.
	for _, dryRun := range []bool{false, true} {
		rows, err := Update(UpdateOptions{DestRoot: root, DryRun: dryRun, HTTPClient: client})
		if err != nil || len(rows) != 1 || rows[0].Status != UpdateError {
			t.Fatalf("update reported %v, %v", rows, err)
		}
		checkError(rows[0].Message)
	}
	rows, err := Check(CheckOptions{DestRoot: root, Remote: true, HTTPClient: client})
	if err != nil || len(rows) != 1 || rows[0].Outdated {
		t.Fatalf("check reported %v, %v", rows, err)
	}
	checkError(rows[0].RemoteError)
	if !bytes.Equal(safetyRead(t, lockPath), original) {
		t.Fatal("rejected source changed the lockfile")
	}
}

func writeSafetySkill(t *testing.T, name, body string) string {
	t.Helper()
	dir := t.TempDir()
	data := "---\nname: " + name + "\ndescription: Test skill\n---\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}
