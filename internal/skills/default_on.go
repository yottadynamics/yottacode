package skills

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/yottadynamics/yottacode/internal/config"
	"github.com/yottadynamics/yottacode/internal/usercmd"
)

// EnableDefaultOn adds a legacy non-project default. New activation paths
// should use SetActivation so the choice applies only to the selected skill.
func EnableDefaultOn(name string) error {
	return config.EditSkillPreferences(func(p *config.SkillsConfig) {
		if !slices.Contains(p.DefaultOn, name) {
			p.DefaultOn = append(p.DefaultOn, name)
			slices.Sort(p.DefaultOn)
		}
	})
}

// DisableDefaultOn removes a legacy non-project default.
func DisableDefaultOn(name string) error {
	return config.EditSkillPreferences(func(p *config.SkillsConfig) { removeLegacy(p, name) })
}

func removeLegacy(p *config.SkillsConfig, name string) {
	p.DefaultOn = slices.DeleteFunc(p.DefaultOn, func(n string) bool { return n == name })
}

// activationKey identifies the slot an approval applies to, not its contents.
func activationKey(cwd, name string, scope Scope) (config.SkillApproval, error) {
	key := config.SkillApproval{Name: name, Scope: string(scope)}
	switch scope {
	case ScopeProject:
		if cwd == "" {
			return key, fmt.Errorf("project approval requires a working directory")
		}
		project, err := canonicalDir(cwd)
		if err != nil {
			return key, err
		}
		path, err := config.DefaultPath()
		if err != nil {
			return key, err
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return key, err
		}
		home, err = canonicalDir(home)
		if err != nil {
			return key, err
		}
		for _, candidate := range []string{path, filepath.Join(home, ".yottacode", "config.toml")} {
			abs, err := filepath.Abs(candidate)
			if err != nil {
				return key, err
			}
			if rel, err := filepath.Rel(project, abs); err == nil && filepath.IsLocal(rel) {
				return key, fmt.Errorf("skill approvals must be stored outside the project")
			}
		}
		key.Project = project
	case ScopeBuiltin, ScopeUser:
	default:
		return key, fmt.Errorf("cannot activate skill %q in scope %q", name, scope)
	}
	return key, nil
}

func approvalKey(a config.SkillApproval) config.SkillApproval {
	a.Digest = ""
	return a
}

// ActivationIdentity fingerprints the definition that was actually loaded and
// the on-disk bundle. Bundle hashing is independent of the project lockfile:
// a repository must not be able to grant or transfer its own approval.
func ActivationIdentity(cwd string, sk Skill) (config.SkillApproval, error) {
	id, err := activationKey(cwd, sk.Name, sk.Source)
	if err != nil {
		return id, err
	}
	return activationIdentity(id, sk, "")
}

func activationIdentity(id config.SkillApproval, sk Skill, installedHash string) (config.SkillApproval, error) {
	if sk.Source == ScopeBuiltin {
		// Embedded skills are controlled by the binary; keep prefs across
		// releases without letting them carry over to any on-disk override.
		id.Digest = "bundled"
		return id, nil
	}
	rootDir := ProjectSkillsDir(id.Project)
	if sk.Source == ScopeUser {
		var err error
		rootDir, err = UserSkillsDir()
		if err != nil {
			return id, err
		}
	}
	actualRoot, err := canonicalDir(filepath.Dir(sk.Dir))
	if err != nil {
		return id, err
	}
	expectedRoot, err := canonicalDir(rootDir)
	if err != nil {
		return id, err
	}
	if actualRoot != expectedRoot || filepath.Base(sk.Dir) != sk.Name {
		return id, fmt.Errorf("skill %q no longer belongs to this %s scope", sk.Name, sk.Source)
	}
	root, _, err := openSkillsRoot(rootDir, sk.Source, false)
	if err != nil {
		return id, err
	}
	defer root.Close()
	dir, err := childDir(root, sk.Name, false)
	if err != nil {
		return id, err
	}
	defer dir.Close()
	data, err := readRegular(dir, "SKILL.md")
	if err != nil {
		return id, err
	}
	parsed, err := ParseSkillFile(data, sk.Name)
	if err != nil {
		return id, err
	}
	if parsed.Body != sk.Body || parsed.Description != sk.Description || parsed.License != sk.License ||
		parsed.Compatibility != sk.Compatibility || !maps.Equal(parsed.Metadata, sk.Metadata) || !slices.Equal(parsed.AllowedTools, sk.AllowedTools) {
		return id, fmt.Errorf("skill %q changed on disk; review the current definition", sk.Name)
	}
	bundle, err := hashInstalled(dir)
	if err != nil {
		return id, err
	}
	if installedHash != "" && bundle != installedHash {
		return id, fmt.Errorf("skill %q changed after installation", sk.Name)
	}
	// Include the loaded fields independently, so even a concurrent edit
	// during the bundle hash cannot pair a new body with an old approval.
	parsed.Source, parsed.Dir, parsed.SourcePath = "", "", ""
	definition, err := json.Marshal(parsed)
	if err != nil {
		return id, err
	}
	id.Digest = fmt.Sprintf("v1:%s:%x", bundle, sha256.Sum256(definition))
	return id, nil
}

// IsActive evaluates an individual definition. A mismatched explicit record
// never falls back to a legacy name, and project definitions have no fallback.
func IsActive(cwd string, sk Skill, p config.SkillsConfig) bool {
	var matches []config.SkillApproval
	for _, a := range p.Approvals {
		if a.Name == sk.Name && a.Scope == string(sk.Source) {
			matches = append(matches, a)
		}
	}
	if len(matches) > 0 {
		key, err := activationKey(cwd, sk.Name, sk.Source)
		if err != nil {
			return false
		}
		var digest string
		found := false
		for _, a := range matches {
			if approvalKey(a) != key {
				continue
			}
			if found || a.Digest == "" {
				return false // ambiguous or explicitly disabled
			}
			found, digest = true, a.Digest
		}
		if found {
			id, err := activationIdentity(key, sk, "")
			return err == nil && id.Digest == digest
		}
	}
	return (sk.Source == ScopeBuiltin || sk.Source == ScopeUser) && slices.Contains(p.DefaultOn, sk.Name)
}

func ActiveSet(cwd string, loaded []Skill, p config.SkillsConfig) map[string]bool {
	on := make(map[string]bool)
	for _, sk := range loaded {
		if IsActive(cwd, sk, p) {
			on[sk.Name] = true
		}
	}
	return on
}

// ActivationChange applies to the selected loaded definition. Name is used
// only for disabling a stale entry when no definition is loaded.
type ActivationChange struct {
	Skill *Skill
	Name  string
	On    bool
	// Expected is an optional fingerprint captured when the picker displayed
	// the row. It prevents a pending approval from following a modified bundle.
	Expected *config.SkillApproval
}

func SetActivation(cwd string, changes []ActivationChange) error {
	type edit struct {
		key   config.SkillApproval
		stale bool
	}
	edits := make([]edit, 0, len(changes))
	for _, c := range changes {
		if c.Skill == nil {
			if c.On {
				return fmt.Errorf("no skill named %s", c.Name)
			}
			key, err := activationKey(cwd, c.Name, ScopeProject)
			if err != nil {
				return err
			}
			edits = append(edits, edit{key: key, stale: true})
			continue
		}
		var key config.SkillApproval
		var err error
		if c.On {
			key, err = ActivationIdentity(cwd, *c.Skill)
			if err == nil && c.Expected != nil && key != *c.Expected {
				err = fmt.Errorf("skill %q changed on disk; rescan and review before enabling", c.Skill.Name)
			}
		} else {
			key, err = activationKey(cwd, c.Skill.Name, c.Skill.Source)
		}
		if err != nil {
			return err
		}
		edits = append(edits, edit{key: key})
	}
	if len(edits) == 0 {
		return nil
	}
	return config.EditSkillPreferences(func(p *config.SkillsConfig) {
		for _, e := range edits {
			if e.stale {
				removeLegacy(p, e.key.Name)
				deleteApproval(p, e.key)
				deleteApproval(p, config.SkillApproval{Name: e.key.Name, Scope: string(ScopeUser)})
				deleteApproval(p, config.SkillApproval{Name: e.key.Name, Scope: string(ScopeBuiltin)})
				continue
			}
			setApproval(p, e.key)
		}
	})
}

func setApproval(p *config.SkillsConfig, a config.SkillApproval) {
	key := approvalKey(a)
	matching := 0
	for _, old := range p.Approvals {
		if approvalKey(old) == key {
			matching++
		}
	}
	keep := a.Digest != "" || (a.Scope != string(ScopeProject) && slices.Contains(p.DefaultOn, a.Name))
	if keep && matching == 1 && slices.Contains(p.Approvals, a) {
		return
	}
	deleteApproval(p, key)
	if keep {
		p.Approvals = append(p.Approvals, a)
	}
}

func deleteApproval(p *config.SkillsConfig, key config.SkillApproval) {
	p.Approvals = slices.DeleteFunc(p.Approvals, func(a config.SkillApproval) bool { return approvalKey(a) == key })
}

func AutoEnableInstall(res InstallResult) bool {
	return res.SourceType == SourceLocal || res.SourceType == SourceOfficial
}

// RecordInstall only touches the slot that was installed. A shadowing skill
// in another scope gets neither a new approval nor a revocation. External
// installs explicitly lose even a legacy preference, including --force of
// identical bytes. The install result carries the strict hash verified before publication.
func RecordInstall(cwd string, res InstallResult) error {
	sk := res.Skill
	key, err := activationKey(cwd, sk.Name, sk.Source)
	if err != nil {
		return err
	}
	var approvalErr error
	if AutoEnableInstall(res) && !usercmd.Reserved[sk.Name] {
		if res.verifiedHash == "" {
			approvalErr = fmt.Errorf("missing verified content hash for %q", sk.Name)
		} else {
			key, approvalErr = activationIdentity(key, sk, res.verifiedHash)
		}
	}
	if err := config.EditSkillPreferences(func(p *config.SkillsConfig) { setApproval(p, key) }); err != nil {
		return err
	}
	return approvalErr
}

// ForgetActivation is shared by CLI and all TUI uninstall paths. Removing a
// project definition revokes only that project's approval. Removing a user
// definition preserves any independent bundled preference of the same name.
func ForgetActivation(cwd, name string, scope Scope) error {
	key, err := activationKey(cwd, name, scope)
	if err != nil {
		return err
	}
	return config.EditSkillPreferences(func(p *config.SkillsConfig) {
		if scope == ScopeUser && slices.Contains(p.DefaultOn, name) {
			if Find(LoadBuiltins(), name) == nil {
				removeLegacy(p, name)
			}
		}
		setApproval(p, key)
	})
}

// LegacyWarnings preserves the startup typo diagnostics without implying a
// bare name can activate the project's definition.
func LegacyWarnings(loaded []Skill, p config.SkillsConfig) []string {
	var out []string
	for _, name := range p.DefaultOn {
		if Find(loaded, name) == nil {
			out = append(out, "[skills] default_on references unknown skill "+name+" — ignoring")
		}
	}
	return out
}
