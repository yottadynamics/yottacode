package skills

// Phase 2 surfaces: `skills check` reports drift between the
// installed bytes and the lockfile's recorded hash; `skills update`
// stages each tracked source, skipping any whose on-disk
// copy diverges from the recorded hash unless --force is set. The
// dirty-skip rule is the design note's "treat as user-modified and
// skip" — without it, an `update` could silently clobber a hand-edit
// the user made to tweak a vendored skill.

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
)

// CheckStatus enumerates the outcomes Check can report for one
// skill. Stable strings so CLI scripting can grep on them.
type CheckStatus string

const (
	// CheckOK — disk hash matches the lockfile entry; nothing to do.
	CheckOK CheckStatus = "ok"
	// CheckModified — disk hash differs from the lockfile entry.
	// User edited the installed copy in place.
	CheckModified CheckStatus = "modified"
	// CheckMissingLock — the skill exists on disk but has no
	// lockfile entry (installed pre-Phase 2, or the lockfile was
	// deleted). Update can't refresh it; user must reinstall to
	// re-record provenance.
	CheckMissingLock CheckStatus = "missing-lock"
	// CheckOrphanedLock — the lockfile has an entry but the dir is
	// gone (someone `rm -rf`'d the install). Update can refetch from
	// the recorded source.
	CheckOrphanedLock CheckStatus = "orphaned-lock"
	// CheckHashError — couldn't compute the disk hash (permissions,
	// truncated file, etc.). Surfaced verbatim so the user can fix
	// the underlying problem.
	CheckHashError CheckStatus = "hash-error"
	// CheckUnapprovedSource means project provenance cannot authorize a refresh.
	CheckUnapprovedSource CheckStatus = "unapproved-source"
)

// CheckResult is one line of the `skills check` report.
type CheckResult struct {
	Name       string
	Status     CheckStatus
	Lock       *LockEntry // nil when missing-lock
	DiskHash   string     // empty when missing-lock or orphaned-lock
	Dir        string     // absolute path under UserSkillsDir, even when missing
	Error      string     // local hash or approval error
	strictHash string     // also detect concurrent metadata changes ignored by the lock hash

	// Remote-check fields, only set when CheckOptions.Remote is true.
	Outdated    bool   // upstream bytes differ from the recorded lock hash
	RemoteError string // couldn't compare upstream to the lock hash
}

// CheckOptions tunes Check. DestRoot defaults to UserSkillsDir; tests
// inject a tempdir. Name filters to a single skill when non-empty.
//
// Remote additionally re-fetches each tracked skill into a scratch dir and
// compares it with the lockfile baseline independently of local drift. It is
// the only network-touching mode; nothing on disk under DestRoot is modified.
type CheckOptions struct {
	// Scope explicitly identifies a project destination when using DestRoot.
	Scope      Scope
	DestRoot   string
	Name       string
	Remote     bool
	HTTPClient *http.Client
}

// Check inspects every user-scope skill (or just the named one) and
// reports its drift status. The returned slice is name-sorted; an
// empty result means there are no user-installed skills at all (and
// no lockfile entries to compare against).
func Check(opts CheckOptions) ([]CheckResult, error) {
	if opts.Name != "" && !validSkillName(opts.Name) {
		return nil, fmt.Errorf("invalid skill name %q", opts.Name)
	}
	destRoot, err := checkUpdateRoot(opts.DestRoot, opts.Scope)
	if err != nil {
		return nil, err
	}
	root, project, err := openSkillsRoot(destRoot, opts.Scope, false)
	if errors.Is(err, os.ErrNotExist) {
		if opts.Name != "" {
			return nil, fmt.Errorf("no skill named %q found on disk or in lockfile", opts.Name)
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	lf, err := loadLockfile(root)
	if err != nil {
		return nil, err
	}
	scope := installScope(opts.Scope, destRoot)
	// Universe = union(on-disk dirs, lockfile entries). Either side
	// alone misses orphans (lockfile without dir) or missing-lock
	// (dir without lockfile).
	names := map[string]bool{}
	if entries, err := readDir(root); err == nil {
		for _, e := range entries {
			if (e.IsDir() || e.Type()&os.ModeSymlink != 0) && validSkillName(e.Name()) {
				names[e.Name()] = true
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for n := range lf.Entries {
		names[n] = true
	}
	if opts.Name != "" {
		if !names[opts.Name] {
			return nil, fmt.Errorf("no skill named %q found on disk or in lockfile", opts.Name)
		}
		names = map[string]bool{opts.Name: true}
	}
	out := make([]CheckResult, 0, len(names))
	for n := range names {
		r := checkAt(root, destRoot, n, lf, scope)
		if r.Lock != nil {
			var src installSource
			var sourceErr error
			if project != "" {
				src, sourceErr = requireApproval(project, *r.Lock)
			}
			obsolete := obsoleteLockHashNote(r.Lock.Hash, scope)
			var note string
			switch {
			case sourceErr != nil:
				if r.Status != CheckHashError {
					r.Status = CheckUnapprovedSource
				}
				note = sourceErr.Error()
				if obsolete != "" {
					note += "; " + obsolete
				}
			case obsolete != "":
				// Comparing fingerprints across versions cannot establish drift.
				note = obsolete
			case opts.Remote && r.Status == CheckHashError:
				// Invalid local paths must not trigger a fetch.
			case opts.Remote && r.Lock.Hash == "":
				note = "no hash recorded in lockfile; reinstall to record a baseline"
			case opts.Remote:
				if project == "" {
					src, sourceErr = resolveInstallSource(r.Lock.Source, r.Lock.SourceType)
					if sourceErr == nil {
						sourceErr = src.pinLocal("", "")
					}
				}
				if sourceErr == nil {
					installOpts := updateInstallOptions(destRoot, opts.Scope, opts.HTTPClient)
					staged, hashes, err := stageUpdate(installOpts, r.Name, src)
					sourceErr = err
					if err == nil {
						os.RemoveAll(staged.dir)
						r.Outdated = hashes.lockHash(scope) != r.Lock.Hash
					}
				}
				if sourceErr != nil {
					note = sourceErr.Error()
				}
			}
			if note != "" {
				if opts.Remote {
					r.RemoteError = note
				} else if r.Error == "" {
					r.Error = note
				} else {
					r.Error += "; " + note
				}
			}
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// checkOne produces the CheckResult for a single skill name. Pure
// function modulo filesystem reads — no mutation of lf.
func checkOne(destRoot, name string, lf *Lockfile) CheckResult {
	if !validSkillName(name) {
		return CheckResult{Name: name, Status: CheckHashError, Error: "invalid skill name"}
	}
	root, _, err := openSkillsRoot(destRoot, "", false)
	if err != nil {
		return CheckResult{Name: name, Status: CheckHashError, Error: err.Error()}
	}
	defer root.Close()
	return checkAt(root, destRoot, name, lf, installScope("", destRoot))
}

func checkAt(root *os.Root, destRoot, name string, lf *Lockfile, scope Scope) CheckResult {
	res := CheckResult{Name: name, Dir: filepath.Join(destRoot, name)}
	entry, hasLock := lf.Get(name)
	if hasLock {
		res.Lock = &entry
	}
	child, err := childDir(root, name, false)
	if errors.Is(err, os.ErrNotExist) {
		res.Status = CheckMissingLock
		if hasLock {
			res.Status = CheckOrphanedLock
		}
		return res
	}
	if err != nil {
		res.Status, res.Error = CheckHashError, err.Error()
		return res
	}
	defer child.Close()
	hashes, err := fingerprintBundle(child)
	if err != nil {
		res.Status, res.Error = CheckHashError, err.Error()
		return res
	}
	disk := hashes.lockHash(scope)
	res.DiskHash, res.strictHash = disk, hashes.strict
	switch {
	case !hasLock:
		res.Status = CheckMissingLock
	case entry.Hash == "":
		// Lockfile entry without a hash (older entry, or a prior
		// install where the hash computation failed). Treat as
		// modified — can't prove the copy is clean.
		res.Status = CheckModified
	case entry.Hash != disk:
		res.Status = CheckModified
	default:
		res.Status = CheckOK
	}
	return res
}

// UpdateStatus enumerates the outcomes Update can report for one
// skill. Mirrors CheckStatus where applicable; adds the
// installer-specific outcomes (updated, unchanged, skipped-dirty).
type UpdateStatus string

const (
	// UpdateUpdated — re-fetched and the new bytes differ from what
	// was on disk before. Lockfile entry refreshed.
	UpdateUpdated UpdateStatus = "updated"
	// UpdateUnchanged — re-fetched and the bytes are identical to
	// what was already installed. Nothing on disk changes.
	UpdateUnchanged UpdateStatus = "unchanged"
	// UpdateSkippedDirty — on-disk copy differs from the recorded
	// hash and --force was not set. The user-modified bytes are
	// preserved. No fetch happens if the drift is detected up front.
	UpdateSkippedDirty UpdateStatus = "skipped-user-modified"
	// UpdateSkippedNoLock — no lockfile entry, so Update can't know
	// where to refetch from. Surface the actionable hint
	// ("reinstall to record provenance").
	UpdateSkippedNoLock UpdateStatus = "skipped-no-lockfile"
	// UpdateAvailable — dry-run only: the upstream bytes differ from the
	// installed copy (or the install is missing), so a real update would
	// change something. Nothing on disk was modified.
	UpdateAvailable UpdateStatus = "update-available"
	// UpdateError — the re-fetch failed (network, parse, etc.).
	// Existing bytes are preserved when possible.
	UpdateError UpdateStatus = "error"
)

// UpdateResult is one line of the `skills update` report.
type UpdateResult struct {
	Name    string
	Status  UpdateStatus
	OldHash string
	NewHash string
	Message string
	Diff    string // terminal-safe preview when requested and an update is available
}

// UpdateOptions tunes Update. DestRoot defaults to UserSkillsDir;
// HTTPClient is forwarded to the installer for the URL/GitHub paths.
// Name filters to one skill (no-arg `skills update` updates every
// tracked entry). Force overrides the user-modified skip.
//
// DryRun fetches into a scratch dir and reports update-available / unchanged
// without touching the installed skill or the lockfile.
// Diff adds a preview of available changes and requires DryRun.
type UpdateOptions struct {
	// Scope explicitly identifies a project destination when using DestRoot.
	Scope      Scope
	DestRoot   string
	Name       string
	Force      bool
	DryRun     bool
	Diff       bool
	HTTPClient *http.Client
}

// Update stages each approved lockfile source, refreshing the
// installed bytes from the originally-recorded source. The dirty
// detection ensures we never clobber a hand-edit unless the user
// explicitly opts in via Force.
func Update(opts UpdateOptions) ([]UpdateResult, error) {
	if opts.Diff && !opts.DryRun {
		return nil, errors.New("--diff requires --dry-run")
	}
	if opts.Name != "" && !validSkillName(opts.Name) {
		return nil, fmt.Errorf("invalid skill name %q", opts.Name)
	}
	destRoot, err := checkUpdateRoot(opts.DestRoot, opts.Scope)
	if err != nil {
		return nil, err
	}
	root, project, err := openSkillsRoot(destRoot, opts.Scope, false)
	if errors.Is(err, os.ErrNotExist) {
		if opts.Name != "" {
			return nil, noTrackedSkill(opts.Name)
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	lf, err := func() (*Lockfile, error) {
		if !opts.DryRun {
			lock, err := lockSkillsRoot(root)
			if err != nil {
				return nil, err
			}
			defer lock.Close()
		}
		return loadLockfile(root)
	}()
	if err != nil {
		return nil, err
	}
	var names []string
	if opts.Name != "" {
		if _, ok := lf.Get(opts.Name); !ok {
			return nil, noTrackedSkill(opts.Name)
		}
		names = []string{opts.Name}
	} else {
		for name := range lf.Entries {
			names = append(names, name)
		}
		sort.Strings(names)
	}
	out := make([]UpdateResult, 0, len(names))
	for _, name := range names {
		out = append(out, updateOne(root, project, destRoot, name, lf.Entries[name], opts))
	}
	return out, nil
}

func checkUpdateRoot(dir string, scope Scope) (string, error) {
	if dir != "" {
		return dir, nil
	}
	return resolveScopeRoot(scope, "")
}

func noTrackedSkill(name string) error {
	return fmt.Errorf("no lockfile entry for %q — reinstall to record provenance", name)
}

// updateOne decides on the verified scratch copy once, for both preview and
// apply. An identical present install never reaches the publish path.
func updateOne(root *os.Root, project, destRoot, name string, entry LockEntry, opts UpdateOptions) UpdateResult {
	res := UpdateResult{Name: name, OldHash: entry.Hash}
	fail := func(err error) UpdateResult {
		res.Status, res.Message = UpdateError, err.Error()
		return res
	}
	installOpts := updateInstallOptions(destRoot, opts.Scope, opts.HTTPClient)
	var src installSource
	var installed *os.Root
	var diskBefore, strictBefore string
	inspect := func() error {
		if !opts.DryRun {
			lock, err := lockSkillsRoot(root)
			if err != nil {
				return err
			}
			defer lock.Close()
			if err := checkSkillsRoot(root, destRoot, opts.Scope, project); err != nil {
				return err
			}
			// The bulk snapshot selects names, not the provenance to fetch.
			lf, err := loadLockfile(root)
			if err != nil {
				return err
			}
			var ok bool
			entry, ok = lf.Get(name)
			if !ok {
				return noTrackedSkill(name)
			}
			res.OldHash = entry.Hash
		}
		var err error
		if project != "" {
			src, err = requireApproval(project, entry)
			if err != nil {
				return err
			}
		}
		// Force can overwrite edits, but cannot establish a trusted baseline
		// from an older fingerprint. Only an explicit reinstall can do that.
		if note := obsoleteLockHashNote(entry.Hash, installOpts.Scope); note != "" {
			return errors.New(note)
		}
		installed, err = childDir(root, name, false)
		if err == nil {
			hashes, err := fingerprintBundle(installed)
			if err != nil {
				return fmt.Errorf("hash current install: %w", err)
			}
			diskBefore, strictBefore = hashes.lockHash(installOpts.Scope), hashes.strict
			res.OldHash = diskBefore
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	err := inspect()
	if installed != nil {
		defer installed.Close()
	}
	if err != nil {
		return fail(err)
	}
	skipDirty := func() UpdateResult {
		res.Status = UpdateSkippedDirty
		res.Message = "on-disk hash differs from lockfile; pass --force to overwrite"
		return res
	}
	if !opts.Force && installed != nil && diskBefore != entry.Hash {
		return skipDirty()
	}
	if project == "" {
		src, err = resolveInstallSource(entry.Source, entry.SourceType)
		if err != nil {
			return fail(err)
		}
		if err := src.pinLocal("", ""); err != nil {
			return fail(err)
		}
	}
	staged, hashes, err := stageUpdate(installOpts, name, src)
	if err != nil {
		return fail(err)
	}
	defer os.RemoveAll(staged.dir)
	hash := hashes.lockHash(installOpts.Scope)
	res.NewHash = hash
	if opts.DryRun {
		if installed != nil && hash == res.OldHash {
			res.Status, res.Message = UpdateUnchanged, "up to date"
			return res
		}
		res.Status = UpdateAvailable
		if installed == nil {
			res.Message = "not installed on disk; update would reinstall it"
		}
		if opts.Diff {
			res.Diff = updatePreview(installed, staged, installOpts.Scope)
		}
		return res
	}
	lock, err := lockSkillsRoot(root)
	if err != nil {
		return fail(err)
	}
	defer lock.Close()
	if err := checkSkillsRoot(root, destRoot, opts.Scope, project); err != nil {
		return fail(err)
	}
	lf, err := loadLockfile(root)
	if err != nil {
		return fail(err)
	}
	if current, ok := lf.Get(name); !ok || !current.sameRevision(entry) {
		return fail(errors.New("lockfile entry changed during fetch; retry update"))
	}
	if project != "" {
		current, err := requireApproval(project, entry)
		if err != nil {
			return fail(err)
		}
		if current != src {
			return fail(errors.New("approved source changed during fetch; retry update"))
		}
	}
	checkTarget := func(allowUnchanged bool) error {
		current := checkAt(root, destRoot, name, lf, installOpts.Scope)
		if current.Status == CheckHashError {
			return fmt.Errorf("recheck current install: %s", current.Error)
		}
		if current.Status == CheckModified && !opts.Force {
			return errUpdateDirty
		}
		// Force opts into replacing drift observed before the fetch, not
		// overwriting a different edit or install that appeared during it.
		if current.strictHash != strictBefore {
			return errors.New("installed skill changed during fetch or staging; retry update")
		}
		if allowUnchanged && current.DiskHash == hash {
			return errUpdateUnchanged
		}
		return nil
	}
	if err := checkTarget(true); err != nil {
		switch err {
		case errUpdateDirty:
			return skipDirty()
		case errUpdateUnchanged:
			res.Status, res.Message = UpdateUnchanged, "up to date"
			return res
		default:
			return fail(err)
		}
	}
	published, err := publishInstall(root, installOpts, lf, staged, src, hashes, func() error {
		if err := checkSkillsRoot(root, destRoot, opts.Scope, project); err != nil {
			return err
		}
		return checkTarget(false)
	}, nil)
	if errors.Is(err, errUpdateDirty) {
		return skipDirty()
	}
	if err != nil {
		return fail(err)
	}
	res.Status = UpdateUpdated
	if len(published.Warnings) > 0 {
		res.Message = published.Warnings[0]
	}
	return res
}

var (
	errUpdateDirty     = errors.New("installed skill is modified")
	errUpdateUnchanged = errors.New("installed skill is unchanged")
)

func updateInstallOptions(destRoot string, scope Scope, client *http.Client) InstallOptions {
	return InstallOptions{
		Force:      true,
		DestRoot:   destRoot,
		Scope:      installScope(scope, destRoot),
		HTTPClient: client,
	}
}

// stageUpdate fetches and hashes the checked scratch copy. The caller owns
// cleanup on success; nothing is published and no lockfile is written.
func stageUpdate(opts InstallOptions, name string, src installSource) (stagedInstall, bundleHashes, error) {
	staged, err := prepareInstall(opts, name, src)
	if err != nil {
		return stagedInstall{}, bundleHashes{}, err
	}
	hashes, err := fingerprintDir(staged.dir)
	if err != nil {
		os.RemoveAll(staged.dir)
		return stagedInstall{}, bundleHashes{}, fmt.Errorf("hash staged install: %w", err)
	}
	return staged, hashes, nil
}

// Note is the short parenthetical shown after a check status. Local hash
// errors and remote outcomes can both be present.
func (r CheckResult) Note() string {
	var remote string
	switch {
	case r.Outdated:
		remote = "update available"
	case r.RemoteError != "":
		remote = "upstream check failed: " + r.RemoteError
	}
	if r.Error == "" {
		return remote
	}
	if remote == "" {
		return r.Error
	}
	return r.Error + "; " + remote
}
