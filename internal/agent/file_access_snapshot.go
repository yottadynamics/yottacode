package agent

import "maps"

// restoreReadVersions starts a new access owner at the versions recorded by a
// finished run, not at the current clock. Each continuation gets its own map:
// refreshing a read in one branch must not refresh another branch's view.
func (r *MutationLockRegistry) restoreReadVersions(owner string, versions map[string]uint64) {
	if r == nil || len(versions) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.access.reads == nil {
		r.access.reads = make(map[string]map[string]uint64)
	}
	r.access.reads[owner] = maps.Clone(versions)
}

// takeReadVersions detaches a finished owner's view for resume. The global
// write clock and last writers stay live so future branches see intervening
// writes. Finished owners no longer occupy space in the active tracker.
func (r *MutationLockRegistry) takeReadVersions(owner string) map[string]uint64 {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	versions := r.access.reads[owner]
	delete(r.access.reads, owner)
	return versions
}
