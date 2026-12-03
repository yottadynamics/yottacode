package skills

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Folder trust is not source consent. Keep a separate, home-anchored record
// per canonical checkout and skill, independent of checkout config and
// YOTTACODE_HOME (which can point into a checkout).
const approvalsDir = "skill-source-approvals"

type sourceApproval struct {
	Project string     `json:"project"`
	Name    string     `json:"name"`
	Type    SourceType `json:"type"`
	Source  string     `json:"source"`
	Target  string     `json:"target"`
}

func approvalRoot(project string, create bool) (*os.Root, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	home, err = canonicalDir(home)
	if err != nil {
		return nil, err
	}
	rel := filepath.Join(".yottacode", approvalsDir)
	if under, err := filepath.Rel(project, filepath.Join(home, rel)); err == nil && filepath.IsLocal(under) {
		return nil, errors.New("skill source approvals must be stored outside the project")
	}
	root, err := openAbsoluteDir(home)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return descend(root, rel, create)
}

func approvalFilename(project, name string) string {
	key := sha256.Sum256([]byte(project + "\x00" + name))
	return hex.EncodeToString(key[:]) + ".json"
}

func (a sourceApproval) save() error {
	root, err := approvalRoot(a.Project, true)
	if err != nil {
		return err
	}
	defer root.Close()
	data, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return atomicWrite(root, approvalFilename(a.Project, a.Name), append(data, '\n'))
}

func revokeApproval(project, name string) error {
	root, err := approvalRoot(project, false)
	if err == nil {
		defer root.Close()
		err = root.Remove(approvalFilename(project, name))
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func requireApproval(project string, entry LockEntry) (installSource, error) {
	if err := validateProjectSource(entry.Source); err != nil {
		return installSource{}, err
	}
	refuse := func() (installSource, error) {
		return installSource{}, fmt.Errorf("no matching project source approval for %q; explicitly reinstall from a source you trust", entry.Name)
	}
	root, err := approvalRoot(project, false)
	if err != nil {
		return refuse()
	}
	defer root.Close()
	data, err := readRegular(root, approvalFilename(project, entry.Name))
	if err != nil {
		return refuse()
	}
	var a sourceApproval
	if json.Unmarshal(data, &a) != nil || a.Project != project || a.Name != entry.Name || a.Type != entry.SourceType || a.Source != entry.Source {
		return refuse()
	}
	// Resolve only after the approved type and locator match. In particular,
	// do not stat a shorthand from a project lockfile to classify it.
	src, err := resolveInstallSource(entry.Source, entry.SourceType)
	if err != nil || src.target != a.Target {
		return refuse()
	}
	return src, nil
}

type installSource struct {
	typ     SourceType
	locator string // recorded in the lockfile
	target  string // absolute local path or URL actually used for the fetch
	archive githubArchiveSource
}

// Explicit installs classify once. Updates use the approved discriminator,
// so a new local file cannot reinterpret a previously approved shorthand.
func resolveInstallSource(raw string, typ SourceType) (installSource, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return installSource{}, errors.New("source is required")
	}
	if typ == "" {
		if strings.HasPrefix(raw, OfficialPrefix) {
			typ = SourceOfficial
		} else {
			typ = classifySource(raw)
		}
	}
	src := installSource{typ: typ, locator: raw, target: raw}
	switch typ {
	case SourceLocal:
		if !filepath.IsAbs(raw) {
			abs, err := filepath.Abs(raw)
			if err != nil {
				return installSource{}, err
			}
			src.target = abs
		}
	case SourceURL:
		// The URL is also the fetch target.
	case SourceOfficial:
		slug := strings.TrimPrefix(raw, OfficialPrefix)
		if slug == raw || !validSkillName(slug) {
			return installSource{}, errors.New("invalid official skill source")
		}
		src.archive = githubArchiveSource{Owner: OfficialSkillsOwner, Repo: OfficialSkillsRepo, RefKind: "heads", Ref: "main", Subpath: "skills/" + slug}
	case SourceGitHub:
		parsed, err := parseGitHubArchiveSource(raw)
		if err != nil {
			return installSource{}, err
		}
		src.archive = parsed
	default:
		return installSource{}, errors.New("unrecognized skill source (want official/<name>, skills.sh URL, GitHub URL/shorthand, a local path, or https://.../SKILL.md)")
	}
	if typ == SourceGitHub || typ == SourceOfficial {
		a := src.archive
		src.target = githubCodeloadURL(a.Owner, a.Repo, a.RefKind, a.Ref)
	}
	return src, nil
}

func (s *installSource) pinLocal(project, destRoot string) error {
	if s.typ != SourceLocal {
		return nil
	}
	if project != "" {
		// For a project-relative locator, resolve only the project alias, not
		// aliases below it. The open will then refuse any linked component.
		abs, err := filepath.Abs(destRoot)
		if err != nil {
			return err
		}
		lexical, _ := projectForSkillsDir(abs)
		for _, base := range []string{lexical, project} {
			if rel, err := filepath.Rel(base, s.target); err == nil && filepath.IsLocal(rel) {
				s.target = filepath.Join(project, rel)
				s.locator = s.target
				return nil
			}
		}
	}
	// Explicit install may resolve aliases in the parent path, for example
	// macOS's /var. Record the actual absolute locator so that subsequent
	// refreshes never follow a retargeted parent alias.
	parent, err := canonicalDir(filepath.Dir(s.target))
	if err != nil {
		return err
	}
	s.target = filepath.Join(parent, filepath.Base(s.target))
	s.locator = s.target
	return nil
}
