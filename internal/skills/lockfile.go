package skills

// Phase 2 provenance: ~/.yottacode/skills/.lock.json records where
// every user-installed skill came from, when it was installed, the
// content hash at install time, and a placeholder trust tag.
//
// The lockfile is loaded on demand (by check/update), not at session
// start — the runtime never blocks startup on it. The skill registry
// (registry.go:loadDir) already skips dot-prefixed entries, so the
// lockfile sitting alongside the per-skill dirs is invisible to the
// normal scan.
//
// Schema is forward-compatible: a Version field lets future
// migrations spot old layouts; unknown JSON fields are ignored on
// read so a future Phase 3 (Ed25519 signatures) can add fields
// without breaking older binaries.

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"time"
)

// LockfileName is the on-disk filename inside DestRoot. Dot-prefixed
// so registry.loadDir's existing hidden-entry skip already excludes
// it from skill enumeration.
const LockfileName = ".lock.json"

// CurrentLockfileVersion is the schema version this binary writes.
// Loaders accept any version <= this; newer files are still parsed
// but a warning is logged so users know their newer client wrote it.
const CurrentLockfileVersion = 1

// LockEntry is one installed skill's provenance row. Fields mirror
// the bullet list in the Phase 2 design notes verbatim.
type LockEntry struct {
	Name        string     `json:"name"`
	SourceType  SourceType `json:"source_type"`
	Source      string     `json:"source"`
	Hash        string     `json:"hash"`
	InstalledAt time.Time  `json:"installed_at"`
	Trust       string     `json:"trust"`
}

// JSON timestamps with a numeric offset can decode to distinct Location
// pointers on every read. Compare instants rather than pointer identity.
func (e LockEntry) sameRevision(other LockEntry) bool {
	if !e.InstalledAt.Equal(other.InstalledAt) {
		return false
	}
	e.InstalledAt, other.InstalledAt = time.Time{}, time.Time{}
	return e == other
}

// Lockfile is the top-level JSON document. Entries are keyed by skill
// name so lookups are O(1) and order on disk is stable.
type Lockfile struct {
	Version int                  `json:"version"`
	Entries map[string]LockEntry `json:"entries"`

	// Only the public load/edit/save API needs snapshot validation. Internal
	// writers load and save within one exclusive root lock.
	snapshot *[sha256.Size]byte
}

// newLockfile returns an empty lockfile at the current schema
// version. Used by LoadLockfile when no file exists.
func newLockfile() *Lockfile {
	return &Lockfile{
		Version: CurrentLockfileVersion,
		Entries: map[string]LockEntry{},
	}
}

// LoadLockfile reads <destRoot>/.lock.json. Missing file is not an
// error — first-time install can create it. A malformed
// file is an error so we never silently overwrite half-broken state.
func LoadLockfile(destRoot string) (*Lockfile, error) {
	root, _, err := openSkillsRoot(destRoot, "", false)
	if errors.Is(err, os.ErrNotExist) {
		lf := newLockfile()
		snapshot := sha256.Sum256(nil)
		lf.snapshot = &snapshot
		return lf, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return loadLockfile(root)
}

func loadLockfile(root *os.Root) (*Lockfile, error) {
	data, err := readLockfile(root)
	if err != nil {
		return nil, fmt.Errorf("read skill lockfile: %w", err)
	}
	lf := newLockfile()
	snapshot := sha256.Sum256(data)
	lf.snapshot = &snapshot
	if data != nil {
		if err := json.Unmarshal(data, lf); err != nil {
			return nil, fmt.Errorf("parse skill lockfile: %w", err)
		}
	}
	if lf.Entries == nil {
		lf.Entries = map[string]LockEntry{}
	}
	return lf, lf.validateNames()
}

// A nil slice denotes absence, distinct from an invalid empty file.
func readLockfile(root *os.Root) ([]byte, error) {
	data, err := readRegular(root, LockfileName)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

func (l *Lockfile) validateNames() error {
	for name, entry := range l.Entries {
		if !validSkillName(name) || name != entry.Name {
			return fmt.Errorf("invalid skill lockfile key or name %q", name)
		}
	}
	return nil
}

// Save writes the lockfile atomically (tempfile + rename). A lockfile returned
// by LoadLockfile can only be saved if its on-disk snapshot is still current;
// reload and reapply the intended changes after a conflict. A new, unbound
// Lockfile explicitly replaces the document.
func (l *Lockfile) Save(destRoot string) error {
	if err := l.validateNames(); err != nil {
		return err
	}
	root, project, err := openSkillsRoot(destRoot, "", true)
	if err != nil {
		return err
	}
	defer root.Close()
	lock, err := lockSkillsRoot(root)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := checkSkillsRoot(root, destRoot, "", project); err != nil {
		return err
	}
	if l.snapshot != nil {
		data, err := readLockfile(root)
		if err != nil {
			return fmt.Errorf("read skill lockfile: %w", err)
		}
		if (data != nil && len(data) == 0) || sha256.Sum256(data) != *l.snapshot {
			return errors.New("skill lockfile changed since load; reload before saving")
		}
	}
	return l.save(root)
}

func (l *Lockfile) save(root *os.Root) error {
	if err := l.validateNames(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return fmt.Errorf("encode skill lockfile: %w", err)
	}
	data = append(data, '\n')
	if err := atomicWrite(root, LockfileName, data); err != nil {
		return fmt.Errorf("save skill lockfile: %w", err)
	}
	snapshot := sha256.Sum256(data)
	l.snapshot = &snapshot
	return nil
}

// Set inserts or replaces an entry. Mutates the receiver in place;
// caller must Save() to persist.
func (l *Lockfile) Set(entry LockEntry) {
	if l.Entries == nil {
		l.Entries = map[string]LockEntry{}
	}
	l.Entries[entry.Name] = entry
}

// Remove drops an entry by name. No-op when the entry doesn't exist.
func (l *Lockfile) Remove(name string) {
	if l.Entries != nil {
		delete(l.Entries, name)
	}
}

// Get looks up an entry by name. The bool mirrors map-lookup
// convention so callers can distinguish "missing" from "zero value."
func (l *Lockfile) Get(name string) (LockEntry, bool) {
	if l.Entries == nil {
		return LockEntry{}, false
	}
	e, ok := l.Entries[name]
	return e, ok
}

// AllSorted returns entries in name order. Used by `skills check` /
// `skills update` (no-name forms) so output is deterministic.
func (l *Lockfile) AllSorted() []LockEntry {
	out := make([]LockEntry, 0, len(l.Entries))
	for _, e := range l.Entries {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// TrustUnverified is the v2 trust tag. Every installed entry receives
// it; the field is reserved for a future signing/trust subsystem
// (Ed25519 verification, trusted-publisher allowlists) that can
// upgrade installed entries without rewriting the lockfile schema.
const TrustUnverified = "unverified"
