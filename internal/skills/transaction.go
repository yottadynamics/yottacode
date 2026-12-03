package skills

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// Lock the opened directory, not .lock.json (which is replaced on save).
// Independent opens of the same root, including aliases and other processes,
// contend on local Linux/macOS filesystems. Closing the returned file unlocks.
func lockSkillsRoot(root *os.Root) (*os.File, error) {
	f, err := root.Open(".")
	if err != nil {
		return nil, fmt.Errorf("open skills transaction lock: %w", err)
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("lock skills directory: %w", err)
	}
	return f, nil
}

// Don't publish into a detached root if someone moved or replaced it during
// staging. Keep using the guarded original descriptor for the actual writes.
func checkSkillsRoot(root *os.Root, dest string, scope Scope, project string) error {
	current, currentProject, err := openSkillsRoot(dest, scope, false)
	if err != nil {
		return fmt.Errorf("reopen skills directory: %w", err)
	}
	defer current.Close()
	before, err := root.Stat(".")
	if err != nil {
		return err
	}
	after, err := current.Stat(".")
	if err != nil {
		return err
	}
	if project != currentProject || !os.SameFile(before, after) {
		return errors.New("skills directory changed while staging; retry")
	}
	return nil
}

// commitBundle swaps a staged directory into place (or removes the skill if
// staged is empty). The caller holds the root lock and has checked the target.
// save must either commit the lockfile atomically or leave it unchanged.
// finish, if supplied, writes project approval only after that commit.
func commitBundle(root *os.Root, name, staged string, exists bool, save, finish func() error) (warning string, err error) {
	var backup, previous string
	if exists {
		backup, err = newRootDir(root, ".backup-")
		if err != nil {
			return "", err
		}
		previous = filepath.Join(backup, "previous")
		if err := root.Rename(name, previous); err != nil {
			_ = root.Remove(backup)
			return "", err
		}
	}
	preserved := func(err error) error {
		if previous == "" {
			return err
		}
		return fmt.Errorf("previous skill preserved at %s: %w", filepath.Join(root.Name(), previous), err)
	}
	// If a newly arrived entry is visible, don't remove it to restore the
	// backup. Writers that ignore the lock can still race these checks.
	restore := func(cause error) error {
		if previous == "" {
			return cause
		}
		if _, err := root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			return preserved(errors.Join(cause, fmt.Errorf("cannot restore previous skill: target %q is not known to be absent", name), err))
		}
		if err := root.Rename(previous, name); err != nil {
			return preserved(errors.Join(cause, fmt.Errorf("restore previous skill: %w", err)))
		}
		_ = root.Remove(backup)
		return cause
	}
	var published os.FileInfo
	if staged != "" {
		published, err = root.Lstat(staged)
		if err != nil {
			return "", restore(err)
		}
		if err := root.Rename(staged, name); err != nil {
			return "", restore(err)
		}
	}
	if err := save(); err != nil {
		if staged != "" {
			current, statErr := root.Lstat(name)
			if statErr == nil && os.SameFile(current, published) {
				// Move the failed publication back to its staging name. The
				// caller owns staging cleanup, not cleanup of the backup.
				if moveErr := root.Rename(name, staged); moveErr != nil {
					return "", preserved(errors.Join(err, fmt.Errorf("withdraw failed installation: %w", moveErr)))
				}
			} else if !errors.Is(statErr, os.ErrNotExist) {
				return "", preserved(errors.Join(err, errors.New("cannot withdraw failed installation: target changed"), statErr))
			}
		}
		return "", restore(err)
	}
	if finish != nil {
		if err := finish(); err != nil {
			return "", preserved(fmt.Errorf("skill and lockfile committed without updating project source approval: %w", err))
		}
	}
	if backup != "" {
		if err := root.RemoveAll(backup); err != nil {
			return "remove previous skill: " + err.Error(), nil
		}
	}
	return "", nil
}
