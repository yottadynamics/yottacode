package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var pruneNow = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// writeAged writes name under dir with the given JSON body and sets its mtime
// to ageDays before pruneNow.
func writeAged(t *testing.T, dir, name, body string, ageDays int) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	mt := pruneNow.Add(-time.Duration(ageDays) * 24 * time.Hour)
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatal(err)
	}
	return p
}

func pruneIDs(r *PrunePlanResult) []string {
	var ids []string
	for _, it := range r.Items {
		ids = append(ids, it.ID)
	}
	return ids
}

func opts(days int) PruneOptions {
	return PruneOptions{OlderThan: time.Duration(days) * 24 * time.Hour, Now: func() time.Time { return pruneNow }}
}

func TestPlanPrune_SelectsByAgeAndKind(t *testing.T) {
	dir := t.TempDir()
	writeAged(t, dir, "old.json", `{"id":"old"}`, 120)
	writeAged(t, dir, "fresh.json", `{"id":"fresh"}`, 5)
	writeAged(t, dir, "old-pre-summary-1.json", `{"session_id":"old"}`, 100)
	writeAged(t, dir, "fresh-pre-summary-1.json", `{"session_id":"fresh"}`, 10)
	writeAged(t, dir, "notes.txt", `x`, 400) // not a session file
	if err := os.Mkdir(filepath.Join(dir, "dir.json"), 0o700); err != nil {
		t.Fatal(err)
	}

	r, err := planPrune(dir, opts(90))
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(pruneIDs(r), ",")
	if got != "old,old-pre-summary-1" { // oldest first
		t.Errorf("plan = %q", got)
	}
	if r.Items[0].Kind != PruneSession || r.Items[1].Kind != PruneSnapshot {
		t.Errorf("kinds wrong: %+v", r.Items)
	}

	snaps, err := planPrune(dir, PruneOptions{OlderThan: 90 * 24 * time.Hour, SnapshotsOnly: true, Now: opts(90).Now})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(pruneIDs(snaps), ","); got != "old-pre-summary-1" {
		t.Errorf("snapshots-only plan = %q", got)
	}
}

func TestPlanPrune_KeepsNamedSessionsAndTheirSnapshots(t *testing.T) {
	dir := t.TempDir()
	writeAged(t, dir, "named.json", `{"id":"named","name":"keep-me"}`, 200)
	writeAged(t, dir, "named-pre-summary-1.json", `{"session_id":"named"}`, 200)
	// Snapshot of a session that no longer exists: unnamed, so prunable.
	writeAged(t, dir, "gone-pre-summary-1.json", `{"session_id":"gone"}`, 200)

	r, err := planPrune(dir, opts(90))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(pruneIDs(r), ","); got != "gone-pre-summary-1" {
		t.Errorf("plan = %q; named session and its snapshot must be kept", got)
	}
	if r.KeptNamed != 2 {
		t.Errorf("KeptNamed = %d, want 2", r.KeptNamed)
	}

	o := opts(90)
	o.IncludeNamed = true
	r, err = planPrune(dir, o)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Items) != 3 || r.KeptNamed != 0 {
		t.Errorf("IncludeNamed should plan all 3, got %d (kept %d)", len(r.Items), r.KeptNamed)
	}
}

// A session whose name can't be determined may well be a named one; deleting it
// by default would destroy exactly what the name protection exists to keep.
func TestPlanPrune_KeepsFilesWhoseNameIsUnknown(t *testing.T) {
	dir := t.TempDir()
	writeAged(t, dir, "truncated.json", `{"id":"truncated","name":"keep","messages":[{"role":"user","con`, 200)
	writeAged(t, dir, "truncated-pre-summary-1.json", `{"session_id":"truncated"}`, 200)
	writeAged(t, dir, "garbage.json", `not json at all`, 200)
	writeAged(t, dir, "array.json", `[1,2,3]`, 200)
	writeAged(t, dir, "badname.json", `{"id":"badname","name":42}`, 200)
	writeAged(t, dir, "empty.json", ``, 200)
	writeAged(t, dir, "orphan-pre-summary-1.json", `{"session_id":"orphan"}`, 200) // parent missing: prunable
	writeAged(t, dir, "ok.json", `{"id":"ok"}`, 200)                               // valid, unnamed: prunable

	r, err := planPrune(dir, opts(90))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(pruneIDs(r), ","); got != "ok,orphan-pre-summary-1" && got != "orphan-pre-summary-1,ok" {
		t.Errorf("plan = %q; only the valid unnamed session and the orphaned snapshot may be planned", got)
	}
	// truncated.json (and its snapshot) is cut off AFTER its name, which the
	// streaming reader still sees, so it is protected as named; the other four
	// (garbage, array, wrong-typed name, empty) have an unknown name.
	if r.KeptUnreadable != 4 || r.KeptNamed != 2 {
		t.Errorf("KeptUnreadable=%d KeptNamed=%d, want 4 and 2", r.KeptUnreadable, r.KeptNamed)
	}

	o := opts(90)
	o.IncludeNamed = true
	r, err = planPrune(dir, o)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Items) != 8 || r.KeptUnreadable != 0 {
		t.Errorf("IncludeNamed should plan all 8, got %d (unreadable kept %d)", len(r.Items), r.KeptUnreadable)
	}
}

func TestPlanPrune_KeepsPermissionDeniedSession(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	dir := t.TempDir()
	p := writeAged(t, dir, "locked.json", `{"id":"locked","name":"keep"}`, 200)
	if err := os.Chmod(p, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(p, 0o600) })
	r, err := planPrune(dir, opts(90))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Items) != 0 || r.KeptUnreadable != 1 {
		t.Errorf("unreadable file must be kept: items=%d keptUnreadable=%d", len(r.Items), r.KeptUnreadable)
	}
}

func TestReadSessionName(t *testing.T) {
	dir := t.TempDir()
	// A large message log, so the name placed after it can only be found by
	// walking past it.
	bigMessages := `[` + strings.Repeat(`{"role":"user","content":"`+strings.Repeat("x", 1000)+`","tool_calls":[{"a":[1,2,{"b":null}]}]},`, 3000) + `{}]`
	cases := []struct {
		name, body, want string
		wantErr          bool
	}{
		{"named first", `{"id":"a","name":"alpha","messages":[]}`, "alpha", false},
		{"unnamed", `{"id":"a","messages":[{"x":[1,{"y":2}]}]}`, "", false},
		{"explicit empty name", `{"name":"","id":"a"}`, "", false},
		{"name after huge log", `{"id":"a","messages":` + bigMessages + `,"name":"late"}`, "late", false},
		{"unnamed with huge log", `{"id":"a","messages":` + bigMessages + `}`, "", false},
		{"nested name is not the session name", `{"messages":[{"name":"tool-name"}]}`, "", false},
		{"truncated", `{"id":"a","messages":[{"x":`, "", true},
		{"truncated before close", `{"id":"a"`, "", true},
		{"not an object", `["name"]`, "", true},
		{"name wrong type", `{"name":{"x":1}}`, "", true},
		{"empty file", ``, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".json")
			if err := os.WriteFile(p, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := readSessionName(p)
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Errorf("got (%q, %v), want (%q, err=%v)", got, err, tc.want, tc.wantErr)
			}
		})
	}
	if _, err := readSessionName(filepath.Join(dir, "absent.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing file must report os.ErrNotExist, got %v", err)
	}
}

func TestPlanPrune_RejectsTooShortAge(t *testing.T) {
	for _, d := range []time.Duration{0, time.Second, 23 * time.Hour, -time.Hour} {
		if _, err := planPrune(t.TempDir(), PruneOptions{OlderThan: d}); err == nil {
			t.Errorf("OlderThan=%s should be rejected", d)
		}
	}
}

func TestApplyPrune_DeletesAndRechecksFreshness(t *testing.T) {
	dir := t.TempDir()
	stale := writeAged(t, dir, "stale.json", `{"id":"stale"}`, 120)
	resumed := writeAged(t, dir, "resumed.json", `{"id":"resumed"}`, 120)
	keep := writeAged(t, dir, "keep.json", `{"id":"keep"}`, 5)

	plan, err := planPrune(dir, opts(90))
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Items) != 2 {
		t.Fatalf("want 2 planned, got %d", len(plan.Items))
	}
	// The session is resumed and saved between plan and apply.
	if err := os.Chtimes(resumed, pruneNow, pruneNow); err != nil {
		t.Fatal(err)
	}

	res := applyPrune(dir, plan)
	if res.Removed != 1 || res.SkippedFresh != 1 || len(res.Errors) != 0 {
		t.Errorf("result = %+v", res)
	}
	if res.FreedBytes != int64(len(`{"id":"stale"}`)) {
		t.Errorf("FreedBytes = %d", res.FreedBytes)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale file should be gone")
	}
	for _, p := range []string{resumed, keep} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s must survive: %v", filepath.Base(p), err)
		}
	}
}

func TestApplyPrune_RefusesPathsOutsideDirAndSymlinks(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	victim := writeAged(t, other, "victim.json", `{}`, 400)
	target := writeAged(t, other, "target.json", `{}`, 400)
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	plan := &PrunePlanResult{
		Cutoff: pruneNow,
		Items: []PruneItem{
			{ID: "victim", Path: victim},
			{ID: "link", Path: link},
		},
	}
	res := applyPrune(dir, plan)
	if res.Removed != 0 || len(res.Errors) != 2 {
		t.Errorf("result = %+v", res)
	}
	for _, p := range []string{victim, target} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s must not be deleted: %v", filepath.Base(p), err)
		}
	}
}
