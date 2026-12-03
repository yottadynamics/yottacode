package skills

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func validSkillName(name string) bool {
	return len(name) <= maxNameLen && skillNamePattern.MatchString(name)
}

// Project destinations have a fixed shape. Resolve aliases only for the
// project itself, never for anything beneath it.
func projectForSkillsDir(dir string) (string, bool) {
	return filepath.Dir(filepath.Dir(dir)), filepath.Base(dir) == "skills" && filepath.Base(filepath.Dir(dir)) == ".yottacode"
}

func canonicalDir(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

func openSkillsRoot(dir string, scope Scope, create bool) (*os.Root, string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, "", err
	}
	project, shaped := projectForSkillsDir(abs)
	switch installScope(scope, abs) {
	case ScopeProject:
		if !shaped {
			return nil, "", errors.New("project skill root must be <project>/.yottacode/skills")
		}
		project, err = canonicalDir(project)
		if err != nil {
			return nil, "", err
		}
		root, err := openAbsoluteDir(project)
		if err != nil {
			return nil, "", err
		}
		defer root.Close()
		skills, err := descend(root, filepath.Join(".yottacode", "skills"), create)
		return skills, project, err
	case ScopeUser:
		// The configured home path may itself be an alias. The skills
		// directory and its descendants must not be aliases.
		if abs == filepath.Dir(abs) {
			return nil, "", errors.New("filesystem root cannot be a skills directory")
		}
		parent := filepath.Dir(abs)
		if create {
			if err := os.MkdirAll(parent, 0o700); err != nil {
				return nil, "", err
			}
		}
		parent, err = canonicalDir(parent)
		if err != nil {
			return nil, "", err
		}
		root, err := openAbsoluteDir(parent)
		if err != nil {
			return nil, "", err
		}
		defer root.Close()
		skills, err := childDir(root, filepath.Base(abs), create)
		return skills, "", err
	default:
		return nil, "", fmt.Errorf("cannot manage %s-scope skills (only user and project)", scope)
	}
}

// openAbsoluteDir walks a canonical path without accepting any symlink that
// was introduced after canonicalization.
func openAbsoluteDir(abs string) (*os.Root, error) {
	base := filepath.VolumeName(abs) + string(os.PathSeparator)
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	rel, err := filepath.Rel(base, abs)
	if err != nil {
		return nil, err
	}
	return descend(root, rel, false)
}

func descend(root *os.Root, rel string, create bool) (*os.Root, error) {
	if !filepath.IsLocal(rel) {
		return nil, fmt.Errorf("invalid directory path %q", rel)
	}
	if rel == "." {
		return root.OpenRoot(".")
	}
	var current *os.Root
	for name := range strings.SplitSeq(rel, string(os.PathSeparator)) {
		next, err := childDir(root, name, create)
		if current != nil {
			current.Close()
		}
		if err != nil {
			return nil, err
		}
		current, root = next, next
	}
	return current, nil
}

func childDir(root *os.Root, name string, create bool) (*os.Root, error) {
	info, err := root.Lstat(name)
	if create && errors.Is(err, fs.ErrNotExist) {
		if err := root.Mkdir(name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		info, err = root.Lstat(name)
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%q is not a real directory", name)
	}
	child, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := child.Stat(".")
	if err == nil && os.SameFile(info, opened) {
		return child, nil
	}
	child.Close()
	if err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("directory %q changed while opening it", name)
}

func readDir(root *os.Root) ([]os.DirEntry, error) {
	f, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}

// openRegular checks the entry and then the opened descriptor. O_NONBLOCK
// prevents a swapped-in FIFO from hanging the read before the second check.
func openRegular(root *os.Root, name string) (*os.File, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !singleLinkRegular(info) {
		return nil, fmt.Errorf("%q is not a regular file with a single link", name)
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err == nil && singleLinkRegular(opened) && os.SameFile(info, opened) {
		return f, nil
	}
	f.Close()
	if err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("file %q changed while opening it", name)
}

// Hard links are indistinguishable from regular files by mode alone. Never
// read them as skill data: another name may point outside the managed tree.
func singleLinkRegular(info fs.FileInfo) bool {
	if !info.Mode().IsRegular() {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}

func readRegular(root *os.Root, name string) ([]byte, error) {
	f, err := openRegular(root, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func newRootDir(root *os.Root, prefix string) (string, error) {
	for {
		name := prefix + rand.Text()
		err := root.Mkdir(name, 0o700)
		if !errors.Is(err, fs.ErrExist) {
			return name, err
		}
	}
}

func writeNewFile(root *os.Root, name string, data []byte, mode fs.FileMode) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

func atomicWrite(root *os.Root, name string, data []byte) error {
	if info, err := root.Lstat(name); err == nil && !singleLinkRegular(info) {
		return fmt.Errorf("%q is not a regular file", name)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tmp := ".tmp-" + rand.Text()
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = f.Write(data)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return root.Rename(tmp, name)
}

// openSkillDir is for standalone consumers of a skill path. Core operations
// that already hold a skills root use childDir directly instead.
func openSkillDir(dir string) (*os.Root, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	parent := filepath.Dir(abs)
	if _, ok := projectForSkillsDir(parent); ok {
		root, _, err := openSkillsRoot(parent, "", false)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		return childDir(root, filepath.Base(abs), false)
	}
	return openLocalDir(abs)
}

func openLocalDir(abs string) (*os.Root, error) {
	parent, err := canonicalDir(filepath.Dir(abs))
	if err != nil {
		return nil, err
	}
	return openAbsoluteDir(filepath.Join(parent, filepath.Base(abs)))
}
