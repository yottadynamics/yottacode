package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/BurntSushi/toml"
	"golang.org/x/sys/unix"
)

func configLockPath(path string) string { return path + ".lock" }

// withConfigLock serializes writers across processes. Lock the sidecar, not
// config.toml: every atomic replacement changes the config file's inode.
// Leave the sidecar in place so current and future waiters use the same inode.
func withConfigLock(path string, write func() error) error {
	dir := filepath.Dir(path)
	if err := checkConfigDir(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lock, _, err := openConfigFile(configLockPath(path), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close() // Closing the descriptor releases flock, even on error.
	for {
		err := unix.Flock(int(lock.Fd()), unix.LOCK_EX)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return fmt.Errorf("lock %s: %w", lock.Name(), err)
		}
		break
	}
	return write()
}

// WriteSetupConfig writes a setup-generated config under the same lock as
// Save and EditSkillPreferences. render is called with merge=true only for
// an existing file without force. It must render without [skills] and must
// not call another config writer. A forced replacement backs up the old file
// before replacing it. If its skill preferences cannot be carried forward
// safely, the replacement has no skill preferences.
func WriteSetupConfig(path string, force bool, render func(merge bool) (string, error)) (backup string, err error) {
	err = withConfigLock(path, func() error {
		f, info, err := openConfigFile(path, os.O_RDONLY, 0)
		if errors.Is(err, os.ErrNotExist) {
			body, err := render(false)
			if err != nil {
				return err
			}
			return writeConfigFile(path, []byte(body), 0o644)
		}
		if err != nil {
			return err
		}
		defer f.Close()
		original, err := io.ReadAll(f)
		if err != nil {
			return err
		}
		body, err := render(!force)
		if err != nil {
			return err
		}
		replacement := []byte(body)
		var doc map[string]any
		if err := toml.Unmarshal(original, &doc); err != nil {
			if !force {
				return err
			}
		} else {
			withSkills, err := appendSkillPreferences(replacement, doc)
			if !force && err != nil {
				return err
			}
			// A syntactically valid document can still contain invalid skill
			// preferences. In force mode, keep the entire section or none of
			// it: salvaging individual entries could change authorizations.
			if err == nil && (!force || validSetupSkills(withSkills[len(replacement):])) {
				replacement = withSkills
			}
		}
		mode := info.Mode().Perm()
		if force {
			// Leave the old config in place until the replacement is ready.
			backup, err = backupConfigFile(path, original, mode)
			if err != nil {
				return fmt.Errorf("backup config: %w", err)
			}
		}
		return writeConfigFile(path, replacement, mode)
	})
	return backup, err
}

// Check the encoded skill section using the same type and unknown-key rules
// as Load, without letting errors in unrelated sections prevent recovery.
func validSetupSkills(body []byte) bool {
	var cfg struct {
		Skills SkillsConfig `toml:"skills"`
	}
	meta, err := toml.Decode(string(body), &cfg)
	return err == nil && len(meta.Undecoded()) == 0
}

// Check the immediate parent, but allow HOME itself to be a user-configured alias.
func checkConfigDir(dir string) error {
	info, err := os.Lstat(dir)
	if err == nil && !info.IsDir() {
		return fmt.Errorf("user config directory must be a real directory: %s", dir)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func openConfigFile(path string, flags int, mode os.FileMode) (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(path, flags|unix.O_NOFOLLOW|unix.O_NONBLOCK, mode)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, nil, fmt.Errorf("user config or lock must be a regular file: %s", path)
	}
	return f, info, nil
}

func writeConfigFile(path string, body []byte, mode os.FileMode) error {
	tmp, err := stageConfigFile(filepath.Dir(path), body, mode)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	return os.Rename(tmp, path)
}

func backupConfigFile(path string, body []byte, mode os.FileMode) (string, error) {
	tmp, err := stageConfigFile(filepath.Dir(path), body, mode)
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp)
	base := fmt.Sprintf("%s.bak-%d", path, time.Now().Unix())
	for n, target := 1, base; ; n++ {
		// Publish the complete backup without replacing one left by an
		// earlier --force invocation in the same second.
		err := os.Link(tmp, target)
		if err == nil {
			return target, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
		target = fmt.Sprintf("%s-%d", base, n)
	}
}

// stageConfigFile returns the name of a closed temporary file. The caller
// owns its cleanup on success.
func stageConfigFile(dir string, body []byte, mode os.FileMode) (name string, err error) {
	tmp, err := os.CreateTemp(dir, ".config-*.toml")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err := tmp.Write(body); err != nil {
		return "", err
	}
	if err := tmp.Chmod(mode); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	return tmp.Name(), nil
}
