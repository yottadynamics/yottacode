package session

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// MinPruneAge is the shortest --older-than a prune accepts. Age is judged by
// file mtime (last save), so this is a guard against fat-fingered values like
// "0" or "1s" that would sweep the whole store, not a recency promise.
const MinPruneAge = 24 * time.Hour

// PruneKind says what a prune candidate is.
type PruneKind string

const (
	PruneSession  PruneKind = "session"
	PruneSnapshot PruneKind = "snapshot"
)

// PruneOptions selects what PrunePlan considers.
type PruneOptions struct {
	// OlderThan is the minimum age (now - file mtime) of a candidate.
	OlderThan time.Duration
	// SnapshotsOnly restricts the plan to pre-summary snapshots.
	SnapshotsOnly bool
	// IncludeNamed also considers sessions the user renamed, and the snapshots
	// of such sessions. By default those are kept: a name is the one explicit
	// signal that a session is worth keeping.
	IncludeNamed bool
	// Now is the clock; nil means time.Now. Injectable for tests.
	Now func() time.Time
}

// PruneItem is one file a prune would remove.
type PruneItem struct {
	Kind    PruneKind
	ID      string // file name without ".json"
	Path    string
	ModTime time.Time
	Size    int64
}

// PrunePlanResult is the outcome of planning: what would go, and how much was
// kept back because the owning session is named.
type PrunePlanResult struct {
	Items     []PruneItem // oldest first
	Cutoff    time.Time
	KeptNamed int // candidates spared because they (or their parent) are named
	// KeptUnreadable counts candidates spared because their session file (or
	// their snapshot's parent) exists but could not be parsed, so whether it is
	// named is unknown. Conservative: never delete what might be named.
	KeptUnreadable int
	TotalBytes     int64
	SnapshotOnly   bool
}

// PrunePlan lists the files in the user's sessions directory that PruneApply
// would delete. It never modifies anything.
func PrunePlan(opts PruneOptions) (*PrunePlanResult, error) {
	dir, err := sessionsDir()
	if err != nil {
		return nil, err
	}
	return planPrune(dir, opts)
}

func planPrune(dir string, opts PruneOptions) (*PrunePlanResult, error) {
	if opts.OlderThan < MinPruneAge {
		return nil, fmt.Errorf("older-than must be at least %s", MinPruneAge)
	}
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	cutoff := now().Add(-opts.OlderThan)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	res := &PrunePlanResult{Cutoff: cutoff, SnapshotOnly: opts.SnapshotsOnly}
	// owner classifies a session id once: named, unreadable (name unknown, so
	// protected like a named one), or neither. A missing owner file counts as
	// neither — an orphaned snapshot has nobody to protect it.
	type ownerInfo struct{ named, unreadable bool }
	owners := map[string]ownerInfo{}
	owner := func(id string) ownerInfo {
		if o, ok := owners[id]; ok {
			return o
		}
		name, err := readSessionName(filepath.Join(dir, id+".json"))
		var o ownerInfo
		switch {
		case err == nil:
			o.named = name != ""
		case !errors.Is(err, os.ErrNotExist):
			o.unreadable = true
		}
		owners[id] = o
		return o
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		var kind PruneKind
		var ownerID string
		switch {
		case isSnapshotFile(e.Name()):
			kind = PruneSnapshot
			ownerID = snapshotParentID(e.Name())
		case isSessionFile(e.Name()):
			if opts.SnapshotsOnly {
				continue
			}
			kind = PruneSession
			ownerID = strings.TrimSuffix(e.Name(), ".json")
		default:
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() || !info.ModTime().Before(cutoff) {
			continue
		}
		if !opts.IncludeNamed {
			if o := owner(ownerID); o.named {
				res.KeptNamed++
				continue
			} else if o.unreadable {
				res.KeptUnreadable++
				continue
			}
		}
		res.Items = append(res.Items, PruneItem{
			Kind:    kind,
			ID:      strings.TrimSuffix(e.Name(), ".json"),
			Path:    filepath.Join(dir, e.Name()),
			ModTime: info.ModTime(),
			Size:    info.Size(),
		})
		res.TotalBytes += info.Size()
	}
	sort.Slice(res.Items, func(i, j int) bool { return res.Items[i].ModTime.Before(res.Items[j].ModTime) })
	return res, nil
}

// readSessionName returns the user-assigned name of the session file at path
// ("" when the file is valid but unnamed). It distinguishes three outcomes the
// caller must treat differently:
//
//   - nil error: the file parsed; the name (possibly "") is authoritative.
//   - an error wrapping os.ErrNotExist: there is no such file (e.g. a snapshot
//     whose parent session was deleted), so nothing can be named.
//   - any other error: the file exists but could not be read or parsed. Its
//     name is UNKNOWN, so callers must not assume it is unnamed.
//
// The file is scanned as a token stream, descending only through top-level
// keys and skipping each value, so memory is bounded by the largest single
// JSON string rather than by the size of the message log.
func readSessionName(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	dec := json.NewDecoder(bufio.NewReaderSize(f, 64*1024))
	if tok, err := dec.Token(); err != nil {
		return "", fmt.Errorf("parse %s: %w", filepath.Base(path), err)
	} else if d, ok := tok.(json.Delim); !ok || d != '{' {
		return "", fmt.Errorf("parse %s: not a JSON object", filepath.Base(path))
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return "", fmt.Errorf("parse %s: %w", filepath.Base(path), err)
		}
		if key, _ := keyTok.(string); key == "name" {
			var name string
			if err := dec.Decode(&name); err != nil {
				return "", fmt.Errorf("parse %s: name: %w", filepath.Base(path), err)
			}
			return name, nil
		}
		if err := skipJSONValue(dec); err != nil {
			return "", fmt.Errorf("parse %s: %w", filepath.Base(path), err)
		}
	}
	// Reaching the closing brace proves the object was complete and has no name.
	if _, err := dec.Token(); err != nil {
		return "", fmt.Errorf("parse %s: %w", filepath.Base(path), err)
	}
	return "", nil
}

// skipJSONValue consumes exactly one JSON value from dec without retaining it.
func skipJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	d, ok := tok.(json.Delim)
	if !ok || (d != '{' && d != '[') {
		return nil // scalar
	}
	for depth := 1; depth > 0; {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
		}
	}
	return nil
}

// PruneResult reports what PruneApply did.
type PruneResult struct {
	Removed      int
	FreedBytes   int64
	SkippedFresh int // modified after the plan was made — a live session saved meanwhile
	Errors       []error
}

// PruneApply deletes the planned items. Each file is re-stat'ed first and
// skipped if it was modified after cutoff (a session resumed and saved between
// planning and applying), if it is no longer a regular file, or if it resolves
// outside the sessions directory. Failures are collected, not fatal, so one
// undeletable file doesn't strand the rest.
func PruneApply(plan *PrunePlanResult) *PruneResult {
	res := &PruneResult{}
	dir, err := sessionsDir()
	if err != nil {
		res.Errors = append(res.Errors, err)
		return res
	}
	return applyPrune(dir, plan)
}

func applyPrune(dir string, plan *PrunePlanResult) *PruneResult {
	res := &PruneResult{}
	for _, it := range plan.Items {
		if filepath.Dir(filepath.Clean(it.Path)) != filepath.Clean(dir) {
			res.Errors = append(res.Errors, fmt.Errorf("refusing %s: not inside %s", it.Path, dir))
			continue
		}
		info, err := os.Lstat(it.Path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			res.Errors = append(res.Errors, fmt.Errorf("skip %s: not a regular file", it.ID))
			continue
		}
		if !info.ModTime().Before(plan.Cutoff) {
			res.SkippedFresh++
			continue
		}
		if err := os.Remove(it.Path); err != nil {
			res.Errors = append(res.Errors, fmt.Errorf("remove %s: %w", it.ID, err))
			continue
		}
		res.Removed++
		res.FreedBytes += info.Size()
	}
	return res
}
