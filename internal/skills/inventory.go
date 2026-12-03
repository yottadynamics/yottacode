package skills

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/yottadynamics/yottacode/internal/config"
	"github.com/yottadynamics/yottacode/internal/usercmd"
)

// ListScripts returns the files shipped under <dir>/scripts, as slash-separated
// paths relative to dir, sorted. Scripts are the part of a skill the model can
// execute via run_bash, so surfacing them lets a user judge an external skill
// before enabling it. Returns nil for embedded built-ins (dir == "") or when
// the skill has no scripts/ directory.
func ListScripts(dir string) []string {
	if dir == "" {
		return nil
	}
	root := filepath.Join(dir, "scripts")
	var out []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if rel, rerr := filepath.Rel(dir, p); rerr == nil {
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// InventoryEntry is one row of the state-aware skill listing: the loaded skill
// plus whether it starts enabled in new sessions and how its installed bytes
// compare to the lockfile.
type InventoryEntry struct {
	Name        string   `json:"name"`
	Scope       Scope    `json:"scope"`
	Enabled     bool     `json:"enabled"`
	Status      string   `json:"status,omitempty"` // lockfile drift for user/project skills: ok, modified, untracked, …
	Description string   `json:"description"`
	Path        string   `json:"path"`
	Scripts     []string `json:"scripts,omitempty"`
}

// LoadScoped discovers skills in just the requested scope, without applying
// precedence or consulting lockfiles. Unlike LoadAll, it includes definitions
// that would be shadowed by another scope.
func LoadScoped(cwd string, scope Scope) (LoadResult, error) {
	switch scope {
	case ScopeBuiltin:
		return LoadResult{Skills: LoadBuiltins()}, nil
	case ScopeUser, ScopeProject:
		root, err := resolveScopeRoot(scope, cwd)
		if err != nil {
			return LoadResult{}, err
		}
		loaded, warnings := loadDir(root, scope)
		slices.SortFunc(loaded, func(a, b Skill) int { return strings.Compare(a.Name, b.Name) })
		return LoadResult{Skills: loaded, Warnings: warnings}, nil
	default:
		return LoadResult{}, fmt.Errorf("invalid skill scope %q", scope)
	}
}

// InventoryOptions filters the listing. A zero value lists the effective skills.
type InventoryOptions struct {
	// Preferences defines "enabled" outside a live session.
	Preferences config.SkillsConfig
	// Scope lists definitions in that scope, even if shadowed by another scope.
	Scope Scope
	// EnabledOnly keeps only skills approved in their own scope.
	EnabledOnly bool
}

// Inventory annotates skills with default-on enablement and lockfile drift.
// Without a scope it lists the effective skills (project > user > bundled).
// It is the offline, read-only data source for `yottacode skills list`.
func Inventory(cwd string, opts InventoryOptions) ([]InventoryEntry, []string, error) {
	var res LoadResult
	var err error
	if opts.Scope == "" {
		res, err = LoadAll(cwd, usercmd.Reserved)
	} else {
		res, err = LoadScoped(cwd, opts.Scope)
	}
	if err != nil {
		return nil, nil, err
	}
	type inventoryRoot struct {
		root *os.Root
		lock *Lockfile
	}
	roots := map[Scope]inventoryRoot{}
	for _, scope := range []Scope{ScopeUser, ScopeProject} {
		if opts.Scope != "" && opts.Scope != scope {
			continue
		}
		dir, err := resolveScopeRoot(scope, cwd)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s skills: %v", scope, err))
			continue
		}
		root, _, err := openSkillsRoot(dir, scope, false)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s skills: %v (%s)", scope, err, filepath.Join(dir, LockfileName)))
			continue
		}
		defer root.Close()
		lf, err := loadLockfile(root)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s skills: %v (%s)", scope, err, filepath.Join(dir, LockfileName)))
			continue
		}
		roots[scope] = inventoryRoot{root, lf}
	}
	var out []InventoryEntry
	for _, sk := range res.Skills {
		enabled := !usercmd.Reserved[sk.Name] && IsActive(cwd, sk, opts.Preferences)
		if opts.EnabledOnly && !enabled {
			continue
		}
		var status string
		if state, ok := roots[sk.Source]; ok {
			status = inventoryStatus(checkAt(state.root, filepath.Dir(sk.Dir), sk.Name, state.lock, sk.Source).Status)
		}
		out = append(out, InventoryEntry{
			Name:        sk.Name,
			Scope:       sk.Source,
			Enabled:     enabled,
			Status:      status,
			Description: sk.Description,
			Path:        sk.SourcePath,
			Scripts:     ListScripts(sk.Dir),
		})
	}
	return out, res.Warnings, nil
}

// inventoryStatus renders a CheckStatus for the listing, using "untracked" for
// skills with no lockfile entry (hand-authored or pre-lockfile installs).
func inventoryStatus(s CheckStatus) string {
	if s == CheckMissingLock {
		return "untracked"
	}
	return string(s)
}

// DetailLines returns the human-facing metadata lines `skills show` prints
// above a skill's body: attribution, licensing, declared tool allowances, and
// any scripts it ships. Empty fields are omitted so bundled skills stay
// compact. Shared by the CLI and the /skills show slash so both stay in step.
func (s Skill) DetailLines() []string {
	var out []string
	add := func(label, val string) {
		if val = strings.TrimSpace(val); val != "" {
			out = append(out, label+": "+val)
		}
	}
	add("Author", s.Metadata["author"])
	add("Source", s.Metadata["source-url"])
	add("License", s.License)
	add("Compatibility", s.Compatibility)
	add("Allowed tools", strings.Join(s.AllowedTools, " "))
	if scripts := ListScripts(s.Dir); len(scripts) > 0 {
		add("Scripts", strings.Join(scripts, ", "))
	}
	return out
}
