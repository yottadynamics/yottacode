package skills

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestSkillDownloadCredentialPolicy(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "test-token")
	for _, tc := range []struct {
		name, start, redirect string
		wantAuth, wantError   bool
	}{
		{"public API", "https://API.GITHUB.COM:443/SKILL.md", "/next", true, false},
		{"anonymous origin", "https://example.test/SKILL.md", "/next", false, false},
		{"alternate port", "https://api.github.com:444/SKILL.md", "", false, false},
		{"cleartext", "http://api.github.com/SKILL.md", "", false, false},
		{"other host", "https://example.test/api.github.com/SKILL.md", "", false, false},
		{"different origin", "https://api.github.com/SKILL.md", "https://example.test/next", true, true},
		{"different HTTPS port", "https://api.github.com/SKILL.md", "https://api.github.com:444/next", true, true},
		{"downgrade", "https://api.github.com/SKILL.md", "http://api.github.com/next", true, true},
		{"redirect user info", "https://api.github.com/SKILL.md", "https://user@api.github.com/next", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: skillSafetyTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				want := ""
				if tc.wantAuth {
					want = "Bearer test-token"
				}
				if req.Header.Get("Authorization") != want || req.Header.Get("Referer") != "" {
					t.Errorf("incorrect authorization or referer on request %d", calls)
				}
				if calls == 1 && tc.redirect != "" {
					return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {tc.redirect}}, Body: io.NopCloser(strings.NewReader(""))}, nil
				}
				return skillSafetyResponse(sampleSkillBody), nil
			})}
			_, err := httpGet(client, tc.start, "text/plain")
			wantCalls := 1
			if tc.redirect != "" && !tc.wantError {
				wantCalls++
			}
			if (err != nil) != tc.wantError || calls != wantCalls {
				t.Fatalf("calls=%d (want %d), err=%v", calls, wantCalls, err)
			}
		})
	}
}

func TestProjectSourceApprovalBoundToCheckoutNameAndLocator(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("YOTTACODE_HOME", filepath.Join(project, "user-state"))
	const source = "https://example.test/SKILL.md"
	calls := 0
	body := sampleSkillBody
	client := &http.Client{Transport: skillSafetyTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.String() != source {
			t.Fatalf("unexpected skill source %v", req.URL)
		}
		return skillSafetyResponse(body), nil
	})}
	res, err := Install(InstallOptions{Scope: ScopeProject, Cwd: project, Source: source, HTTPClient: client})
	if err != nil || len(res.Warnings) != 0 || calls != 1 {
		t.Fatalf("install: %v (%v), calls=%d", err, res.Warnings, calls)
	}
	root := ProjectSkillsDir(project)
	if _, err := os.Stat(filepath.Join(home, ".yottacode", approvalsDir)); err != nil {
		t.Fatalf("home approval store: %v", err)
	}
	alias := filepath.Join(t.TempDir(), "project")
	if err := os.Symlink(project, alias); err != nil {
		t.Fatal(err)
	}
	body += "Fresh bytes.\n"
	rows, err := Update(UpdateOptions{DestRoot: ProjectSkillsDir(alias), DryRun: true, HTTPClient: client})
	if err != nil || len(rows) != 1 || rows[0].Status != UpdateAvailable || calls != 2 {
		t.Fatalf("approved preview through project alias: %+v, %v, calls=%d", rows, err, calls)
	}
	rows, err = Update(UpdateOptions{DestRoot: root, HTTPClient: client})
	if err != nil || len(rows) != 1 || rows[0].Status != UpdateUpdated || calls != 3 {
		t.Fatalf("approved update: %+v, %v, calls=%d", rows, err, calls)
	}
	assertDenied := func(t *testing.T, root, name string) {
		t.Helper()
		beforeCalls := calls
		lock := safetyRead(t, filepath.Join(root, LockfileName))
		for _, remote := range []bool{false, true} {
			checks, err := Check(CheckOptions{DestRoot: root, Name: name, Remote: remote, HTTPClient: client})
			if err != nil || len(checks) != 1 || checks[0].Status != CheckUnapprovedSource || !strings.Contains(checks[0].Note(), "explicitly reinstall") {
				t.Fatalf("check: %+v, %v", checks, err)
			}
		}
		for _, dry := range []bool{false, true} {
			rows, err := Update(UpdateOptions{DestRoot: root, Name: name, Force: true, DryRun: dry, HTTPClient: client})
			if err != nil || len(rows) != 1 || rows[0].Status != UpdateError || !strings.Contains(rows[0].Message, "explicitly reinstall") {
				t.Fatalf("update: %+v, %v", rows, err)
			}
		}
		if calls != beforeCalls || !bytes.Equal(lock, safetyRead(t, filepath.Join(root, LockfileName))) {
			t.Fatal("unapproved source fetched or changed the lockfile")
		}
	}
	for _, tc := range []struct {
		name string
		edit func(*LockEntry)
	}{
		{"other checkout", func(*LockEntry) {}},
		{"other name", func(e *LockEntry) { e.Name = "different" }},
		{"other network source", func(e *LockEntry) { e.Source = "https://other.test/SKILL.md" }},
		{"other local source", func(e *LockEntry) { e.Source, e.SourceType = writeSafetySkill(t, "sample", "different"), SourceLocal }},
		{"other source type", func(e *LockEntry) { e.SourceType = SourceGitHub }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dest := root
			if tc.name == "other checkout" {
				dest = ProjectSkillsDir(t.TempDir())
			}
			entry := res.Lock
			tc.edit(&entry)
			lf := newLockfile()
			lf.Set(entry)
			if err := lf.Save(dest); err != nil {
				t.Fatal(err)
			}
			assertDenied(t, dest, entry.Name)
		})
	}
}

func TestProjectLocalSourceRefusesLinkAfterInstall(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	project := t.TempDir()
	source := writeSafetySkill(t, "sample", "original source")
	res, err := Install(InstallOptions{Scope: ScopeProject, Cwd: project, Source: source})
	if err != nil || len(res.Warnings) != 0 {
		t.Fatalf("install: %v (%v)", err, res.Warnings)
	}
	if err := os.RemoveAll(source); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(writeSafetySkill(t, "sample", "different source"), source); err != nil {
		t.Fatal(err)
	}
	rows, err := Update(UpdateOptions{DestRoot: ProjectSkillsDir(project), Force: true})
	if err != nil || len(rows) != 1 || rows[0].Status != UpdateError || !strings.Contains(string(safetyRead(t, res.Skill.SourcePath)), "original source") {
		t.Fatalf("update: %+v, %v", rows, err)
	}
}

func TestProjectCoreRefusesLinkedManagementDirectories(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, component := range []string{".yottacode", ".yottacode/skills"} {
		t.Run(component, func(t *testing.T) {
			project, outside := t.TempDir(), t.TempDir()
			link := filepath.Join(project, component)
			if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, link); err != nil {
				t.Fatal(err)
			}
			root := ProjectSkillsDir(project)
			if _, err := Install(InstallOptions{Scope: ScopeProject, Cwd: project, Source: writeSafetySkill(t, "sample", "body"), Force: true}); err == nil {
				t.Error("install accepted linked management directory")
			}
			if err := newLockfile().Save(root); err == nil {
				t.Error("lock save accepted linked management directory")
			}
			if _, err := Check(CheckOptions{DestRoot: root}); err == nil {
				t.Error("check accepted linked management directory")
			}
			if _, err := Update(UpdateOptions{DestRoot: root, Force: true}); err == nil {
				t.Error("update accepted linked management directory")
			}
			if _, err := UninstallScoped("sample", ScopeProject, project); err == nil {
				t.Error("uninstall accepted linked management directory")
			}
			if _, warnings := loadDir(root, ScopeProject); len(warnings) == 0 {
				t.Error("registry accepted linked management directory")
			}
			if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
				t.Fatalf("outside directory modified: %v, %v", entries, err)
			}
		})
	}
}

func TestSkillReadsRejectLinksAndSpecialFiles(t *testing.T) {
	for _, kind := range []string{"symlink", "hardlink", "fifo"} {
		t.Run(kind, func(t *testing.T) {
			project := t.TempDir()
			root := ProjectSkillsDir(project)
			skill := filepath.Join(root, "sample")
			if err := os.MkdirAll(skill, 0o700); err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(writeSafetySkill(t, "sample", "regular file"), "SKILL.md")
			for _, file := range []string{filepath.Join(skill, "SKILL.md"), filepath.Join(root, LockfileName)} {
				var err error
				switch kind {
				case "symlink":
					err = os.Symlink(outside, file)
				case "hardlink":
					err = os.Link(outside, file)
				case "fifo":
					err = syscall.Mkfifo(file, 0o600)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if _, err := HashInstalledDir(skill); err == nil {
				t.Error("hash accepted non-regular SKILL.md")
			}
			if loaded, warnings := loadDir(root, ScopeProject); len(loaded) != 0 || len(warnings) == 0 {
				t.Errorf("registry: %+v, %v", loaded, warnings)
			}
			if _, err := Install(InstallOptions{DestRoot: t.TempDir(), Source: skill}); err == nil {
				t.Error("local stager accepted non-regular SKILL.md")
			}
			if _, err := LoadLockfile(root); err == nil {
				t.Error("lock load accepted non-regular file")
			}
			if err := newLockfile().Save(root); err == nil {
				t.Error("lock save accepted non-regular file")
			}
		})
	}
}

func TestLockfileValidatesKeys(t *testing.T) {
	for _, name := range []string{"bad/name", "wrong-name", strings.Repeat("a", maxNameLen+1)} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			data := fmt.Sprintf(`{"version":1,"entries":{%q:{"name":"sample"}}}`, name)
			if err := os.WriteFile(filepath.Join(root, LockfileName), []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadLockfile(root); err == nil {
				t.Error("accepted invalid lockfile key")
			}
		})
	}
}

func TestUnchangedApplyKeepsInstalledFilesAndLock(t *testing.T) {
	source, root := stagedLocalSrc(t, "alpha")
	res, err := Install(InstallOptions{Source: source, DestRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(root, LockfileName)
	original := safetyRead(t, lock)
	before, err := os.Stat(res.Skill.SourcePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, dry := range []bool{true, false} {
		rows, err := Update(UpdateOptions{DestRoot: root, DryRun: dry, Force: true})
		if err != nil || len(rows) != 1 || rows[0].Status != UpdateUnchanged || rows[0].NewHash != rows[0].OldHash {
			t.Fatalf("update: %+v, %v", rows, err)
		}
	}
	after, err := os.Stat(res.Skill.SourcePath)
	if err != nil || !os.SameFile(before, after) || !bytes.Equal(original, safetyRead(t, lock)) {
		t.Fatal("unchanged update replaced the installed file or rewrote the lockfile")
	}
}

func TestLocalResourceCopyRefusesNonRegularEntries(t *testing.T) {
	for _, kind := range []string{"linked directory", "linked file", "fifo"} {
		t.Run(kind, func(t *testing.T) {
			source := writeSafetySkill(t, "sample", "body")
			resources := filepath.Join(source, "scripts")
			outside := t.TempDir()
			file := filepath.Join(outside, "fixture.txt")
			if err := os.WriteFile(file, []byte("fixture"), 0o600); err != nil {
				t.Fatal(err)
			}
			var err error
			if kind == "linked directory" {
				err = os.Symlink(outside, resources)
			} else {
				if err := os.Mkdir(resources, 0o700); err != nil {
					t.Fatal(err)
				}
				name := filepath.Join(resources, "fixture.txt")
				if kind == "linked file" {
					err = os.Symlink(file, name)
				} else {
					err = syscall.Mkfifo(name, 0o600)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			dest := t.TempDir()
			if _, err := Install(InstallOptions{DestRoot: dest, Source: source}); err == nil {
				t.Error("install accepted non-regular resource")
			}
			if entries, err := os.ReadDir(dest); err != nil || len(entries) != 0 {
				t.Fatalf("failed install published files: %v, %v", entries, err)
			}
		})
	}
}

func TestProjectRemovalDoesNotFollowResourceLink(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cwd := t.TempDir()
	src := writeSafetySkill(t, "sample", "body")
	res, err := Install(InstallOptions{Scope: ScopeProject, Cwd: cwd, Source: src})
	if err != nil || len(res.Warnings) != 0 {
		t.Fatalf("install: %v (%v)", err, res.Warnings)
	}
	if err := os.Symlink(src, filepath.Join(res.Dir, "scripts")); err != nil {
		t.Fatal(err)
	}
	if _, err := UninstallScoped("sample", ScopeProject, cwd); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(src, "SKILL.md")); err != nil {
		t.Fatalf("outside directory was modified: %v", err)
	}
	lf := newLockfile()
	lf.Set(res.Lock)
	root := ProjectSkillsDir(cwd)
	if err := lf.Save(root); err != nil {
		t.Fatal(err)
	}
	rows, err := Update(UpdateOptions{DestRoot: root, Force: true})
	if err != nil || len(rows) != 1 || rows[0].Status != UpdateError || !strings.Contains(rows[0].Message, "explicitly reinstall") {
		t.Fatalf("restoring lockfile restored approval: %v, %v", rows, err)
	}
}

func TestProjectInstallRefusesLinkedLocalSourceParent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	project := t.TempDir()
	source := writeSafetySkill(t, "sample", "body")
	alias := filepath.Join(project, "sources")
	if err := os.Symlink(source, alias); err != nil {
		t.Fatal(err)
	}
	_, err := Install(InstallOptions{Scope: ScopeProject, Cwd: project, Source: filepath.Join(alias, "SKILL.md")})
	if err == nil {
		t.Fatal("project install followed a local source parent link")
	}
	if _, err := os.Stat(ProjectSkillsDir(project)); !os.IsNotExist(err) {
		t.Fatalf("failed source read created project skill files: %v", err)
	}
}
