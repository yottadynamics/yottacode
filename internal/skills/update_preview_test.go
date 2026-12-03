package skills

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
)

func previewWrite(t *testing.T, root, path, data string) {
	t.Helper()
	if err := writeFile(filepath.Join(root, path), []byte(data), 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestUpdatePreviewChangesWithoutWriting(t *testing.T) {
	src, dest := stagedLocalSrc(t, "alpha")
	const frontmatter = "---\nname: alpha\ndescription: update preview\nmetadata:\n  version: 1.0\nallowed-tools: "
	previewWrite(t, src, "SKILL.md", frontmatter+"Read Old\n---\nOld body\nSame line\nOld last line\n")
	marker := filepath.Join(t.TempDir(), "SHOULD_NOT_RUN")
	script := "#!/bin/sh\ntouch '" + strings.ReplaceAll(marker, "'", "'\"'\"'") + "'\n"
	previewWrite(t, src, "scripts/modified.sh", script)
	previewWrite(t, src, "scripts/removed.sh", script)
	previewWrite(t, src, "scripts/same.sh", script)
	if _, err := Install(InstallOptions{Source: src, DestRoot: dest}); err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(dest, "alpha")
	lock := string(safetyRead(t, filepath.Join(dest, LockfileName)))
	installedHash, err := HashInstalledDir(installed)
	if err != nil {
		t.Fatal(err)
	}
	previewWrite(t, src, "SKILL.md", frontmatter+"New Read\n---\nNew body\nSame line\nNew last line")
	previewWrite(t, src, "scripts/modified.sh", script+"echo new\n")
	previewWrite(t, src, "scripts/nested/added.sh", script)
	if err := os.Remove(filepath.Join(src, "scripts", "removed.sh")); err != nil {
		t.Fatal(err)
	}
	rows, err := Update(UpdateOptions{DestRoot: dest, DryRun: true, Diff: true})
	if err != nil || len(rows) != 1 || rows[0].Status != UpdateAvailable || rows[0].OldHash != installedHash || rows[0].NewHash == installedHash {
		t.Fatalf("update reported %v, %v", rows, err)
	}
	diff := rows[0].Diff
	for _, want := range []string{
		`metadata.version: "1.0" -> "1.0"`, `allowed-tools:`, `added "New"`, `removed "Old"`,
		`modified "scripts/modified.sh"`, `removed "scripts/removed.sh"`, `added "scripts/nested/added.sh"`,
		`- "Old body"`, `+ "New body"`, `- "Old last line"`, `+ "New last line" [no final newline]`,
	} {
		if !strings.Contains(diff, want) {
			t.Errorf("missing %q in preview:\n%s", want, diff)
		}
	}
	for _, unwanted := range []string{"same.sh", "touch", "echo new", "Same line"} {
		if strings.Contains(diff, unwanted) {
			t.Errorf("unexpected %q in preview:\n%s", unwanted, diff)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("script marker should not exist: %v", err)
	}
	if hash, err := HashInstalledDir(installed); err != nil || hash != installedHash || string(safetyRead(t, filepath.Join(dest, LockfileName))) != lock {
		t.Fatalf("preview changed installed state: hash=%q err=%v", hash, err)
	}
	rows, err = Update(UpdateOptions{DestRoot: dest, DryRun: true})
	if err != nil || len(rows) != 1 || rows[0].Status != UpdateAvailable || rows[0].Diff != "" {
		t.Fatalf("plain dry run reported %v, %v", rows, err)
	}
}

func TestUpdatePreviewFetchesOnceAndPreservesSafety(t *testing.T) {
	dest := t.TempDir()
	const source = "https://example.test/SKILL.md"
	body, calls := sampleSkillBody, 0
	client := &http.Client{Transport: skillSafetyTransport(func(*http.Request) (*http.Response, error) {
		calls++
		return skillSafetyResponse(body), nil
	})}
	if _, err := Install(InstallOptions{Source: source, DestRoot: dest, HTTPClient: client}); err != nil {
		t.Fatal(err)
	}
	lock := string(safetyRead(t, filepath.Join(dest, LockfileName)))
	const path = "sample/SKILL.md"
	opts := UpdateOptions{DestRoot: dest, HTTPClient: client, Diff: true}
	if _, err := Update(opts); err == nil || !strings.Contains(err.Error(), "--diff requires --dry-run") || calls != 1 {
		t.Fatalf("invalid option performed a fetch or did not return the validation error: calls=%d err=%v", calls, err)
	}
	opts.DryRun = true
	rows, err := Update(opts)
	if err != nil || len(rows) != 1 || rows[0].Status != UpdateUnchanged || rows[0].Diff != "" || calls != 2 {
		t.Fatalf("unchanged preview: %v, %v (calls=%d)", rows, err, calls)
	}
	dirty := sampleSkillBody + "Local edit\n"
	previewWrite(t, dest, path, dirty)
	body = sampleSkillBody + "Upstream edit\n"
	rows, err = Update(opts)
	if err != nil || len(rows) != 1 || rows[0].Status != UpdateSkippedDirty || rows[0].Diff != "" || calls != 2 {
		t.Fatalf("dirty preview: %v, %v (calls=%d)", rows, err, calls)
	}
	opts.Force = true
	rows, err = Update(opts)
	if err != nil || len(rows) != 1 || rows[0].Status != UpdateAvailable || !strings.Contains(rows[0].Diff, `- "Local edit"`) || !strings.Contains(rows[0].Diff, `+ "Upstream edit"`) || calls != 3 {
		t.Fatalf("forced preview: %v, %v (calls=%d)", rows, err, calls)
	}
	body = strings.Replace(body, "name: sample", "name: other", 1)
	rows, err = Update(opts)
	if err != nil || len(rows) != 1 || rows[0].Status != UpdateError || rows[0].Diff != "" || !strings.Contains(rows[0].Message, "does not match tracked name") || calls != 4 {
		t.Fatalf("mismatched preview: %v, %v (calls=%d)", rows, err, calls)
	}
	if string(safetyRead(t, filepath.Join(dest, path))) != dirty || string(safetyRead(t, filepath.Join(dest, LockfileName))) != lock {
		t.Fatal("preview changed installed bytes or lockfile")
	}
}

func TestUpdatePreviewBoundsAndEscapesUntrustedText(t *testing.T) {
	src, dest := stagedLocalSrc(t, "alpha")
	if _, err := Install(InstallOptions{Source: src, DestRoot: dest}); err != nil {
		t.Fatal(err)
	}
	const hostile = "x\x1b[31m\a\r\u009b\u202e\u2028"
	badPath := "scripts/bad\n" + hostile + ".sh"
	previewWrite(t, src, badPath, "script")
	body := "---\nname: alpha\ndescription: update preview\nmetadata:\n  version: " + hostile + "\nallowed-tools: Tool(" + hostile + ")\n---\n" +
		hostile + "\n" + strings.Repeat(strings.Repeat("x", 500)+"\n", 100)
	previewWrite(t, src, "SKILL.md", body)
	rows, err := Update(UpdateOptions{DestRoot: dest, DryRun: true, Diff: true})
	if err != nil || len(rows) != 1 || rows[0].Status != UpdateAvailable {
		t.Fatalf("preview reported %v, %v", rows, err)
	}
	diff := rows[0].Diff
	for _, want := range []string{`metadata.version: (not set) -> "x\x1b`, `added "Tool(x\x1b`, `added "scripts/bad\nx\x1b`, `+ "x\x1b`, "[preview truncated]"} {
		if !strings.Contains(diff, want) {
			t.Errorf("preview missing %q", want)
		}
	}
	for _, r := range diff {
		if r != '\n' && (!unicode.IsPrint(r) || r == '\u2028' || r == '\u2029') {
			t.Fatalf("raw nonprinting rune in preview: %U", r)
		}
	}
	if len(diff) > 20<<10 {
		t.Fatalf("preview exceeded per-skill output bound: %d", len(diff))
	}
}

func TestCheckRemoteUsesLockBaselineRatherThanLocalBytes(t *testing.T) {
	src, dest := stagedLocalSrc(t, "alpha")
	const header = "---\nname: alpha\ndescription: remote baseline\nmetadata:\n  version: same\n---\n"
	previewWrite(t, src, "SKILL.md", header+"Baseline\n")
	if _, err := Install(InstallOptions{Source: src, DestRoot: dest}); err != nil {
		t.Fatal(err)
	}
	lock := string(safetyRead(t, filepath.Join(dest, LockfileName)))
	const path = "alpha/SKILL.md"
	previewWrite(t, dest, path, header+"Edited\n")
	opts := CheckOptions{DestRoot: dest, Remote: true}
	for _, tc := range []struct {
		name, upstream string
		outdated       bool
	}{
		{"unchanged upstream, dirty disk", "Baseline", false},
		{"changed upstream matches dirty disk", "Edited", true},
		{"changed upstream differs from dirty disk", "Different", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			previewWrite(t, src, "SKILL.md", header+tc.upstream+"\n")
			rows, err := Check(opts)
			if err != nil || len(rows) != 1 || rows[0].Status != CheckModified || rows[0].Outdated != tc.outdated || rows[0].RemoteError != "" {
				t.Fatalf("check reported %v, %v, want modified and outdated=%v", rows, err, tc.outdated)
			}
		})
	}
	if string(safetyRead(t, filepath.Join(dest, path))) != header+"Edited\n" || string(safetyRead(t, filepath.Join(dest, LockfileName))) != lock {
		t.Fatal("remote check changed installed bytes or lockfile")
	}

	if err := os.RemoveAll(filepath.Join(dest, "alpha")); err != nil {
		t.Fatal(err)
	}
	rows, err := Check(opts)
	if err != nil || len(rows) != 1 || rows[0].Status != CheckOrphanedLock || !rows[0].Outdated || rows[0].RemoteError != "" {
		t.Fatalf("orphaned remote check reported %v, %v", rows, err)
	}
	lf, err := LoadLockfile(dest)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ := lf.Get("alpha")
	entry.Hash = ""
	lf.Set(entry)
	if err := lf.Save(dest); err != nil {
		t.Fatal(err)
	}
	rows, err = Check(opts)
	if err != nil || len(rows) != 1 || rows[0].Status != CheckOrphanedLock || rows[0].Outdated || !strings.Contains(rows[0].RemoteError, "no hash recorded") {
		t.Fatalf("remote check with missing baseline reported %v, %v", rows, err)
	}
}
