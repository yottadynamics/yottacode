package agent

import (
	"encoding/json"
	"path/filepath"
)

// mainAccessOwner is the owner id of the parent session's own loop.
const mainAccessOwner = "main"

func accessOwnerOf(cfg LoopConfig) string {
	if cfg.AccessOwner == "" {
		return mainAccessOwner
	}
	return cfg.AccessOwner
}

// fileAccess is the stale-read bookkeeping carried by MutationLockRegistry.
// seq is a logical clock; lastWrite maps a canonical path to its most recent
// writer, reads maps owner -> path -> the clock value of that owner's last
// look at (or write to) the file.
type fileAccess struct {
	seq       uint64
	lastWrite map[string]fileWrite
	reads     map[string]map[string]uint64
}

type fileWrite struct {
	owner string
	seq   uint64
}

// NoteRead records that owner has just seen the current contents of paths.
func (r *MutationLockRegistry) NoteRead(owner string, paths []string) {
	if r == nil || len(paths) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.access.seq++
	for _, p := range paths {
		r.markSeenLocked(owner, canonicalMutationPath(p), r.access.seq)
	}
}

// readVersion takes a lower bound on the version the read can observe. A
// write recorded during the call may have landed after the bytes were read.
func (r *MutationLockRegistry) readVersion() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.access.seq
}

// noteReadResult records only returned paths (canonicalized before opening),
// using the start version rather than the version current at tool completion.
func (r *MutationLockRegistry) noteReadResult(owner string, keys []string, version uint64) {
	if len(keys) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, key := range keys {
		r.markSeenLocked(owner, key, version)
	}
}

// NoteWrite records that owner changed paths. The writer's own view is
// current afterwards; every other owner's earlier read becomes stale.
func (r *MutationLockRegistry) NoteWrite(owner string, paths []string) {
	if r == nil || len(paths) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.access.seq++
	if r.access.lastWrite == nil {
		r.access.lastWrite = map[string]fileWrite{}
	}
	for _, p := range paths {
		key := canonicalMutationPath(p)
		r.access.lastWrite[key] = fileWrite{owner: owner, seq: r.access.seq}
		r.markSeenLocked(owner, key, r.access.seq)
	}
}

func (r *MutationLockRegistry) markSeenLocked(owner, key string, seq uint64) {
	if r.access.reads == nil {
		r.access.reads = map[string]map[string]uint64{}
	}
	m := r.access.reads[owner]
	if m == nil {
		m = map[string]uint64{}
		r.access.reads[owner] = m
	}
	m[key] = seq
}

// CheckStale reports the first path owner has read that a DIFFERENT owner has
// written since. A path the owner never read is not stale (a new file or a
// deliberate blind write is the owner's own call), so this only ever blocks an
// overwrite based on a view the owner knows it has.
func (r *MutationLockRegistry) CheckStale(owner string, paths []string) (stalePath, writer string, stale bool) {
	if r == nil {
		return "", "", false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range paths {
		key := canonicalMutationPath(p)
		seen, ok := r.access.reads[owner][key]
		if !ok {
			continue
		}
		if w, ok := r.access.lastWrite[key]; ok && w.owner != owner && w.seq > seen {
			return filepath.Clean(p), describeAccessOwner(w.owner), true
		}
	}
	return "", "", false
}

func describeAccessOwner(owner string) string {
	if owner == mainAccessOwner {
		return "the parent agent"
	}
	if len(owner) > 8 {
		owner = owner[:8]
	}
	return "another subagent (" + owner + ")"
}

// readToolPaths returns the paths requested of a tracked file reader. A
// request alone is not evidence that the caller saw a file's contents.
func readToolPaths(name, argsJSON, cwd string) []string {
	switch name {
	case "read_file":
		var a struct {
			Path string `json:"path"`
		}
		if json.Unmarshal([]byte(argsJSON), &a) == nil && a.Path != "" {
			return []string{resolvePath(cwd, a.Path)}
		}
	case "read_many_files":
		paths, _, _, _, err := parseReadManyFilesArgs(argsJSON)
		if err != nil {
			return nil
		}
		out := make([]string, 0, len(paths))
		for _, p := range paths {
			if p != "" {
				out = append(out, resolvePath(cwd, p))
			}
		}
		return out
	}
	return nil
}
