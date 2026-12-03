package skills

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	skillHashPrefix        = "sha256-v2:"
	projectSkillHashPrefix = "sha256-git-v1:"
)

const legacySkillHashMessage = "legacy skill fingerprint does not cover hidden files or execute bits; review the source and reinstall to record a new baseline"

func obsoleteLockHashNote(hash string, scope Scope) string {
	if isLegacySkillHash(hash) {
		return legacySkillHashMessage
	}
	if scope == ScopeProject && strings.HasPrefix(hash, skillHashPrefix) {
		return "project fingerprint includes metadata not preserved by Git; review the source and reinstall to record a new baseline"
	}
	return ""
}

// Legacy hashes omitted hidden entries and execute bits. They cannot establish
// a clean baseline or be promoted to the current format without fresh review.
func isLegacySkillHash(hash string) bool {
	return strings.HasPrefix(hash, "sha256:")
}

// HashInstalledDir computes the strict fingerprint, including hidden and
// empty directories. The management lockfile and staging dirs live alongside
// dir, not inside it; a similarly named entry inside dir is skill content.
func HashInstalledDir(dir string) (string, error) {
	h, err := fingerprintDir(dir)
	return h.strict, err
}

type bundleEntry struct {
	kind   byte // 'd' for directories, 'f' for regular files
	exec   fs.FileMode
	digest [sha256.Size]byte
}

type bundleHashes struct {
	strict  string // local activation and publication integrity
	project string // shared lockfile baseline
}

func (h bundleHashes) lockHash(scope Scope) string {
	if scope == ScopeProject {
		return h.project
	}
	return h.strict
}

// projectEntry projects a validated bundle entry onto the metadata Git
// preserves for regular files. The walk still validates every entry.
func projectEntry(entry bundleEntry) (bundleEntry, bool) {
	entry.exec &= 0o100
	return entry, entry.kind == 'f'
}

func hashInstalled(root *os.Root) (string, error) {
	h, err := fingerprintBundle(root)
	return h.strict, err
}

func fingerprintDir(dir string) (bundleHashes, error) {
	root, err := openSkillDir(dir)
	if err != nil {
		return bundleHashes{}, err
	}
	defer root.Close()
	return fingerprintBundle(root)
}

func fingerprintBundle(root *os.Root) (bundleHashes, error) {
	type record struct {
		path string
		bundleEntry
	}
	var entries []record
	err := walkBundle(root, "", func(rel string, entry bundleEntry, f *os.File) error {
		if f != nil {
			digest, _, err := bundleDigest(f)
			if err != nil {
				return err
			}
			entry.digest = digest
		}
		entries = append(entries, record{rel, entry})
		return nil
	})
	if err != nil {
		return bundleHashes{}, err
	}
	slices.SortFunc(entries, func(a, b record) int { return cmp.Compare(a.path, b.path) })
	strict, project := sha256.New(), sha256.New()
	io.WriteString(strict, "skill-bundle-v2\x00")
	io.WriteString(project, "skill-bundle-git-v1\x00")
	for _, entry := range entries {
		// NUL cannot occur in a path. The rest of a record is fixed-width
		// for its kind, so tabs, newlines and arbitrary path bytes are safe.
		io.WriteString(strict, entry.path)
		strict.Write([]byte{0, entry.kind, byte(entry.exec)})
		if entry.kind == 'f' {
			strict.Write(entry.digest[:])
		}
		if gitEntry, ok := projectEntry(entry.bundleEntry); ok {
			io.WriteString(project, entry.path)
			project.Write([]byte{0, gitEntry.kind, byte(gitEntry.exec)})
			project.Write(gitEntry.digest[:])
		}
	}
	return bundleHashes{
		strict:  skillHashPrefix + hex.EncodeToString(strict.Sum(nil)),
		project: projectSkillHashPrefix + hex.EncodeToString(project.Sum(nil)),
	}, nil
}

// walkBundle shares the entry and mode rules between hashing and preview. The
// visitor receives a verified open descriptor for regular files only, valid
// until the visitor returns. Root/wrapper permissions are not bundle metadata.
func walkBundle(dir *os.Root, prefix string, visit func(string, bundleEntry, *os.File) error) error {
	entries, err := readDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		rel := filepath.ToSlash(filepath.Join(prefix, name))
		if e.IsDir() {
			child, err := childDir(dir, name, false)
			if err != nil {
				return err
			}
			info, err := child.Stat(".")
			if err == nil {
				err = visit(rel, bundleEntry{kind: 'd', exec: info.Mode() & 0o111}, nil)
			}
			if err == nil {
				err = walkBundle(child, rel, visit)
			}
			child.Close()
			if err != nil {
				return err
			}
			continue
		}
		f, err := openRegular(dir, name)
		if err != nil {
			return err
		}
		info, err := f.Stat()
		if err == nil {
			err = visit(rel, bundleEntry{kind: 'f', exec: info.Mode() & 0o111}, f)
		}
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func bundleDigest(r io.Reader) ([sha256.Size]byte, int64, error) {
	h := sha256.New()
	n, err := io.Copy(h, r)
	var digest [sha256.Size]byte
	h.Sum(digest[:0])
	return digest, n, err
}
