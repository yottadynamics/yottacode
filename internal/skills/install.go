package skills

// Phase 1 installer: bring a SKILL.md into ~/.yottacode/skills/<slug>/
// from one of three source shapes:
//
//   1. local path        ./remote-ops/ or /abs/path/SKILL.md
//   2. URL               https://.../SKILL.md (single-file for non-GitHub)
//   3. GitHub source     owner/repo[/path], github.com URLs, raw GitHub URLs
//   4. skills.sh page    https://www.skills.sh/<owner>/<repo>/<skill>
//
// The installer checks fetched files in private scratch space, then stages
// the verified copy in a sibling tempdir and renames it into
// <DestRoot>/<slug>. The slug on
// disk is the frontmatter `name`, not the source-side directory name —
// install rewrites the wrapping so the spec's "name == parent dir"
// invariant always holds for the loaded skill regardless of how the
// source was laid out.
//
import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/yottadynamics/yottacode/internal/config"
)

// SourceType classifies an install source. Surfaced in InstallResult
// so the CLI/TUI can render "installed remote-ops from github" and so
// Phase 2's lockfile has the discriminator it needs.
type SourceType string

const (
	SourceLocal    SourceType = "local"
	SourceURL      SourceType = "url"
	SourceGitHub   SourceType = "github"
	SourceOfficial SourceType = "official"
)

// InstallOptions configures one install attempt.
type InstallOptions struct {
	// Source is the user-supplied locator. classifySource picks the
	// SourceType based on shape and (for ambiguous bare names) a stat.
	Source string

	// Force overwrites an existing skill dir of the same slug. Without
	// it, an existing install is a hard error — matches the notes'
	// "Refuse overwrite unless --force".
	Force bool

	// DestRoot is the parent dir installs go into. When empty it is
	// derived from Scope: UserSkillsDir() by default, or
	// ProjectSkillsDir(Cwd) for ScopeProject. Tests inject a tempdir.
	DestRoot string

	// Scope selects the install target when DestRoot is empty: ScopeUser
	// (default, ~/.yottacode/skills) or ScopeProject (<Cwd>/.yottacode/skills,
	// committable and shared with the team). Any other value is rejected.
	Scope Scope

	// Cwd is the project root for ScopeProject installs. Required when
	// DestRoot is empty; if both are supplied, they must agree.
	Cwd string

	// HTTPClient overrides the default client. Tests inject an
	// httptest server's client; production callers pass nil.
	HTTPClient *http.Client
}

// InstallResult describes a completed install. Returned so the
// surface (CLI / TUI) can render "installed remote-ops (github) at
// /home/.../skills/remote-ops" without re-parsing the SKILL.md.
//
// Warnings carries non-fatal cleanup issues after a committed install.
type InstallResult struct {
	Skill      Skill
	Dir        string
	SourceType SourceType
	Lock       LockEntry
	Warnings   []string
	// Scripts lists the executable payload shipped under scripts/
	// (slash-separated, relative to Dir). Surfaced so callers can tell the
	// user what an external skill can run before they enable it.
	Scripts []string

	verifiedHash string // strict digest verified on the destination-side copy
}

// resolveScopeRoot maps a Scope (+ Cwd for project scope) to the directory
// installs, uninstalls, checks, and updates operate on. The zero Scope means
// user scope.
func resolveScopeRoot(scope Scope, cwd string) (string, error) {
	switch scope {
	case "", ScopeUser:
		return UserSkillsDir()
	case ScopeProject:
		if strings.TrimSpace(cwd) == "" {
			return "", errors.New("project scope requires a working directory")
		}
		return ProjectSkillsDir(cwd), nil
	default:
		return "", fmt.Errorf("cannot manage %s-scope skills (only user and project)", scope)
	}
}

// ScopeRoot is the exported form of resolveScopeRoot for callers (CLI/TUI)
// that pass the resulting directory as DestRoot to Check/Update.
func ScopeRoot(scope Scope, cwd string) (string, error) { return resolveScopeRoot(scope, cwd) }

// AlreadyInstalledError reports that an install target already exists. CLI callers
// surface this as a hard error, while interactive Catalog installs can treat it
// as an idempotent no-op.
type AlreadyInstalledError struct {
	Name string
	Dir  string
}

func (e *AlreadyInstalledError) Error() string {
	return fmt.Sprintf("skill %q is already installed at %s — pass --force to overwrite", e.Name, e.Dir)
}

// IsAlreadyInstalled reports whether err came from the install overwrite guard.
func IsAlreadyInstalled(err error) (*AlreadyInstalledError, bool) {
	var already *AlreadyInstalledError
	if errors.As(err, &already) {
		return already, true
	}
	return nil, false
}

// Install resolves Source, validates its SKILL.md and publishes it at
// <DestRoot>/<slug>. Refuses to overwrite an existing slug unless Force is set.
func Install(opts InstallOptions) (InstallResult, error) {
	if opts.DestRoot == "" || (opts.Scope == ScopeProject && opts.Cwd != "") {
		d, err := resolveScopeRoot(opts.Scope, opts.Cwd)
		if err != nil {
			return InstallResult{}, err
		}
		if opts.DestRoot != "" {
			want, wantErr := filepath.Abs(d)
			got, gotErr := filepath.Abs(opts.DestRoot)
			if wantErr != nil || gotErr != nil || want != got {
				return InstallResult{}, errors.New("project skill destination does not match its working directory")
			}
		}
		opts.DestRoot = d
	}
	opts.Scope = installScope(opts.Scope, opts.DestRoot)
	if opts.Scope == ScopeProject {
		if err := validateProjectSource(opts.Source); err != nil {
			return InstallResult{}, err
		}
	}
	root, project, err := openSkillsRoot(opts.DestRoot, opts.Scope, false)
	if err == nil {
		defer root.Close()
	} else if !errors.Is(err, os.ErrNotExist) {
		return InstallResult{}, err
	}
	if root != nil {
		// Fail before fetching from an invalid destination, but don't retain
		// this snapshot (or the lock) across the fetch.
		lock, err := lockSkillsRoot(root)
		if err != nil {
			return InstallResult{}, err
		}
		_, err = loadLockfile(root)
		lock.Close()
		if err != nil {
			return InstallResult{}, err
		}
	}
	src, err := resolveInstallSource(opts.Source, "")
	if err != nil {
		return InstallResult{}, err
	}
	if err := src.pinLocal(project, opts.DestRoot); err != nil {
		return InstallResult{}, err
	}
	staged, err := prepareInstall(opts, "", src)
	if err != nil {
		return InstallResult{}, err
	}
	defer os.RemoveAll(staged.dir)
	hashes, err := fingerprintDir(staged.dir)
	if err != nil {
		return InstallResult{}, err
	}
	// Open the destination for creation only after the source was validated.
	if root == nil {
		createAt := opts.DestRoot
		if project != "" {
			createAt = ProjectSkillsDir(project)
		}
		root, project, err = openSkillsRoot(createAt, opts.Scope, true)
		if err != nil {
			return InstallResult{}, err
		}
		defer root.Close()
	}
	lock, err := lockSkillsRoot(root)
	if err != nil {
		return InstallResult{}, err
	}
	defer lock.Close()
	if err := checkSkillsRoot(root, opts.DestRoot, opts.Scope, project); err != nil {
		return InstallResult{}, err
	}
	lf, err := loadLockfile(root)
	if err != nil {
		return InstallResult{}, err
	}
	var approve func() error
	if project != "" {
		a := sourceApproval{Project: project, Name: staged.skill.Name, Type: src.typ, Source: src.locator, Target: src.target}
		approve = a.save
	}
	return publishInstall(root, opts, lf, staged, src, hashes, func() error { return checkSkillsRoot(root, opts.DestRoot, opts.Scope, project) }, approve)
}

// publishInstall never fetches. The caller holds the root lock and supplies
// a freshly loaded lockfile. beforeSwap is an optional last check after the
// local staging copy; approve is only used by explicit project installs.
func publishInstall(root *os.Root, opts InstallOptions, lf *Lockfile, staged stagedInstall, src installSource, expected bundleHashes, beforeSwap, approve func() error) (InstallResult, error) {
	sk := staged.skill
	destDir := filepath.Join(opts.DestRoot, sk.Name)
	info, err := root.Lstat(sk.Name)
	exists := err == nil
	if exists {
		if !info.IsDir() {
			return InstallResult{}, fmt.Errorf("install target %q is not a real directory", destDir)
		}
		if !opts.Force {
			return InstallResult{}, &AlreadyInstalledError{Name: sk.Name, Dir: destDir}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return InstallResult{}, err
	}
	temp, err := newRootDir(root, ".staging-")
	if err != nil {
		return InstallResult{}, err
	}
	defer root.RemoveAll(temp)
	from, err := openSkillDir(staged.dir)
	if err != nil {
		return InstallResult{}, err
	}
	defer from.Close()
	into, err := childDir(root, temp, false)
	if err != nil {
		return InstallResult{}, err
	}
	defer into.Close()
	if err := copyTree(from, into, false); err != nil {
		return InstallResult{}, fmt.Errorf("stage verified skill: %w", err)
	}
	if beforeSwap != nil {
		if err := beforeSwap(); err != nil {
			return InstallResult{}, err
		}
	}
	actual, err := fingerprintBundle(into)
	if err != nil {
		return InstallResult{}, fmt.Errorf("verify destination staging copy: %w", err)
	}
	if actual != expected {
		return InstallResult{}, errors.New("destination staging copy does not match the verified skill; retry")
	}
	// The pathname to be renamed must still refer to the verified copy.
	verified, err := into.Stat(".")
	if err != nil {
		return InstallResult{}, err
	}
	staging, err := root.Lstat(temp)
	if err != nil || !os.SameFile(verified, staging) {
		return InstallResult{}, errors.New("destination staging directory changed; retry")
	}

	current, err := root.Lstat(sk.Name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return InstallResult{}, err
	}
	if exists != (err == nil) || (exists && !os.SameFile(info, current)) {
		return InstallResult{}, fmt.Errorf("install target %q changed during staging; retry", destDir)
	}
	sk.Source, sk.Dir, sk.SourcePath = opts.Scope, destDir, filepath.Join(destDir, "SKILL.md")
	entry := LockEntry{Name: sk.Name, SourceType: src.typ, Source: src.locator, Hash: actual.lockHash(opts.Scope), InstalledAt: time.Now().UTC(), Trust: TrustUnverified}
	lf.Set(entry)
	warning, err := commitBundle(root, sk.Name, temp, exists, func() error { return lf.save(root) }, approve)
	if err != nil {
		return InstallResult{}, fmt.Errorf("install %s: %w", destDir, err)
	}
	res := InstallResult{Skill: sk, Dir: destDir, SourceType: src.typ, Lock: entry, verifiedHash: actual.strict, Scripts: ListScripts(staged.dir)}
	if warning != "" {
		res.Warnings = append(res.Warnings, warning)
	}
	return res, nil
}

// installScope also recognizes project roots passed as DestRoot by Check
// and Update, which receive a resolved path rather than the scope flag.
func installScope(scope Scope, destRoot string) Scope {
	if scope != "" && scope != ScopeUser {
		return scope
	}
	root, err := filepath.Abs(destRoot)
	if err == nil && filepath.Base(root) == "skills" && filepath.Base(filepath.Dir(root)) == ".yottacode" {
		userRoot, userErr := UserSkillsDir()
		userRoot, absErr := filepath.Abs(userRoot)
		if userErr != nil || absErr != nil || root != userRoot {
			return ScopeProject
		}
	}
	return ScopeUser
}

// validateProjectSource rejects URL components that can carry credentials.
// Don't try to identify secret query parameter names: signed links can use
// arbitrary parameters. Never include the original URL or a parser error.
func validateProjectSource(source string) error {
	src := strings.TrimSpace(source)
	lower := strings.ToLower(src)
	if !strings.HasPrefix(lower, "http:") && !strings.HasPrefix(lower, "https:") {
		return nil
	}
	u, err := url.Parse(src)
	if err != nil || u.Hostname() == "" {
		return errors.New("invalid project skill source URL")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(src, "#") {
		return errors.New("project skill source URLs must not contain user info, a query, or a fragment; the lockfile is shared")
	}
	return nil
}

type stagedInstall struct {
	dir   string
	skill Skill
}

// prepareInstall fetches one copy into private scratch space and checks the
// scratch bytes for hashing and eventual publication (or preview).
func prepareInstall(opts InstallOptions, expectedName string, src installSource) (stagedInstall, error) {
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	tempDir, err := os.MkdirTemp("", "yottacode-skill-")
	if err != nil {
		return stagedInstall{}, fmt.Errorf("create scratch dir: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tempDir)
		}
	}()

	var sk Skill
	if opts.Scope == ScopeProject && src.typ != SourceLocal {
		if err := validateProjectSource(src.target); err != nil {
			return stagedInstall{}, err
		}
	}
	switch src.typ {
	case SourceLocal:
		sk, err = stageLocal(src.target, tempDir)
	case SourceURL:
		sk, err = stageURL(src.target, tempDir, client)
	case SourceGitHub, SourceOfficial:
		sk, err = stageGitHubArchive(src.archive, src.target, tempDir, client)
	}
	if err != nil {
		return stagedInstall{}, err
	}
	if expectedName != "" && sk.Name != expectedName {
		return stagedInstall{}, fmt.Errorf("fetched skill name %q does not match tracked name %q", sk.Name, expectedName)
	}
	if opts.Scope == ScopeProject && (src.typ == SourceURL || src.typ == SourceGitHub) {
		prefs, err := config.LoadSkillPreferences()
		if err != nil {
			return stagedInstall{}, errors.New("cannot verify [skills] default_on; check your config before installing an external project skill")
		}
		if slices.Contains(prefs.DefaultOn, sk.Name) {
			return stagedInstall{}, fmt.Errorf("external project skill %q would inherit [skills] default_on; disable the name before installing", sk.Name)
		}
	}
	cleanup = false
	return stagedInstall{dir: tempDir, skill: sk}, nil
}

// Uninstall removes a user-scope skill by name. Returns the path
// removed (for logging). Intentionally scoped to UserSkillsDir() — a
// project-scope skill is committed source, the user removes that via
// git/rm directly; a built-in is embedded in the binary and can't be
// removed at runtime.
func Uninstall(name string) (string, error) {
	return UninstallScoped(name, ScopeUser, "")
}

// UninstallScoped removes a skill from the user or project skills dir. Project
// removal is explicit opt-in (callers pass ScopeProject + cwd) because those
// files are usually committed; the default Uninstall never touches them.
func UninstallScoped(name string, scope Scope, cwd string) (string, error) {
	if name == "" {
		return "", errors.New("name is required")
	}
	if !validSkillName(name) {
		return "", fmt.Errorf("invalid name %q", name)
	}
	dir, err := resolveScopeRoot(scope, cwd)
	if err != nil {
		return "", err
	}
	label := string(scope)
	if label == "" {
		label = string(ScopeUser)
	}
	target := filepath.Join(dir, name)
	missing := func() error { return fmt.Errorf("no %s skill named %q at %s", label, name, target) }
	root, project, err := openSkillsRoot(dir, scope, false)
	if errors.Is(err, os.ErrNotExist) {
		return "", missing()
	}
	if err != nil {
		return "", err
	}
	defer root.Close()
	lock, err := lockSkillsRoot(root)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	if err := checkSkillsRoot(root, dir, scope, project); err != nil {
		return "", err
	}
	child, err := childDir(root, name, false)
	if errors.Is(err, os.ErrNotExist) {
		return "", missing()
	}
	if err != nil {
		return "", err
	}
	child.Close()
	// Revoke first and fail closed: a later lockfile failure restores the
	// bundle, but does not automatically grant project source consent again.
	if project != "" {
		if err := revokeApproval(project, name); err != nil {
			return "", fmt.Errorf("revoke project source approval: %w", err)
		}
	}
	// Removing the skill does not require trusting its lockfile. If the
	// lockfile can be read, remove only this row and roll back on save error.
	lf, loadErr := loadLockfile(root)
	warning, err := commitBundle(root, name, "", true, func() error {
		if loadErr == nil {
			if _, tracked := lf.Get(name); tracked {
				lf.Remove(name)
				return lf.save(root)
			}
		}
		return nil
	}, nil)
	if err != nil {
		return "", fmt.Errorf("uninstall %s: %w", target, err)
	}
	if warning != "" {
		return target, errors.New(warning)
	}
	return target, nil
}

// classifySource picks the right source type. Order matters: an
// existing local path wins over the shape-based GitHub-shorthand
// check, so `./owner/repo/skill` resolves to local even though it
// parses as a three-segment slash form.
func classifySource(src string) SourceType {
	src = strings.TrimSpace(src)
	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
		if isRawGitHubBlobURL(src) {
			return SourceURL
		}
		if isGitHubLikeURL(src) || isSkillsSHURL(src) {
			return SourceGitHub
		}
		return SourceURL
	}
	if filepath.IsAbs(src) || strings.HasPrefix(src, "./") ||
		strings.HasPrefix(src, "../") || src == "." || src == ".." {
		return SourceLocal
	}
	if _, err := os.Lstat(src); err == nil {
		return SourceLocal
	}
	if ghShorthandRE.MatchString(src) {
		return SourceGitHub
	}
	return ""
}

// ghShorthandRE matches `owner/repo` or `owner/repo/path/...`. The
// charset accepts GitHub-legal owner/repo characters (`-`, `_`, `.`)
// plus typical path characters for the trailing path segment.
var ghShorthandRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+(/.+)?$`)

// stageLocal copies SKILL.md plus the optional resource dirs from a
// local path into tempDir. Accepts either a directory or a direct
// `.../SKILL.md` file pointer for ergonomic CLI use.
func stageLocal(src, tempDir string) (Skill, error) {
	if !filepath.IsAbs(src) {
		return Skill{}, errors.New("local skill source must resolve to an absolute path")
	}
	parent, err := openAbsoluteDir(filepath.Dir(src))
	if err != nil {
		return Skill{}, fmt.Errorf("read source: %w", err)
	}
	defer parent.Close()
	name := filepath.Base(src)
	info, err := parent.Lstat(name)
	if err != nil {
		return Skill{}, fmt.Errorf("read source: %w", err)
	}
	from := parent
	if info.IsDir() {
		from, err = childDir(parent, name, false)
		if err != nil {
			return Skill{}, err
		}
		defer from.Close()
	} else if name != "SKILL.md" {
		return Skill{}, fmt.Errorf("file source must be a SKILL.md, got %s", name)
	}
	data, err := readRegular(from, "SKILL.md")
	if err != nil {
		return Skill{}, fmt.Errorf("read SKILL.md: %w", err)
	}
	// Parse with expectedName="" — the source-side dir name doesn't
	// have to match the frontmatter; install rewrites the wrapping so
	// the on-disk slug is always sk.Name.
	sk, err := ParseSkillFile(data, "")
	if err != nil {
		return Skill{}, fmt.Errorf("parse SKILL.md: %w", err)
	}
	into, err := openSkillDir(tempDir)
	if err != nil {
		return Skill{}, err
	}
	defer into.Close()
	if err := writeNewFile(into, "SKILL.md", data, 0o600); err != nil {
		return Skill{}, err
	}
	if err := copyResourceDirs(from, into); err != nil {
		return Skill{}, err
	}
	return sk, nil
}

// githubArchiveSource identifies one skill directory inside a GitHub repository
// archive. RefKind is "heads" or "tags", matching GitHub codeload paths.
type githubArchiveSource struct {
	Owner   string
	Repo    string
	RefKind string
	Ref     string
	Subpath string
}

func isGitHubLikeURL(src string) bool {
	u, err := url.Parse(src)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "github.com" || host == "www.github.com" || host == "raw.githubusercontent.com"
}

// isRawGitHubBlobURL reports whether src is a raw.githubusercontent.com URL
// carrying a query string. GitHub attaches a short-lived `?token=...` to raw
// URLs for files in private/access-controlled repos — that token authorizes
// only this one blob fetch, not the codeload.github.com archive endpoint the
// GitHub-shorthand/archive path uses (and codeload never receives it, so a
// private-repo raw URL 404s there regardless). Routing these through the
// single-file stageURL fetch instead preserves the query string verbatim on
// a plain GET, at the cost of not fetching sibling scripts/references/assets
// — the same trade-off any other single-file URL install already accepts.
func isRawGitHubBlobURL(src string) bool {
	u, err := url.Parse(src)
	if err != nil {
		return false
	}
	return strings.ToLower(u.Hostname()) == "raw.githubusercontent.com" && u.RawQuery != ""
}

func isSkillsSHURL(src string) bool {
	u, err := url.Parse(src)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "skills.sh" || host == "www.skills.sh"
}

func parseGitHubArchiveSource(src string) (githubArchiveSource, error) {
	trimmed := strings.TrimSpace(src)
	if isSkillsSHURL(trimmed) {
		return parseSkillsSHSource(trimmed)
	}
	if isGitHubLikeURL(trimmed) {
		return parseGitHubURLSource(trimmed)
	}
	return parseGitHubShorthandSource(trimmed)
}

func parseSkillsSHSource(src string) (githubArchiveSource, error) {
	u, err := url.Parse(src)
	if err != nil {
		return githubArchiveSource{}, fmt.Errorf("parse skills.sh URL: %w", err)
	}
	parts := pathParts(u.Path)
	if len(parts) != 3 {
		return githubArchiveSource{}, fmt.Errorf("skills.sh URL must identify one skill as /<owner>/<repo>/<skill>")
	}
	if !githubNameRE.MatchString(parts[0]) || !githubNameRE.MatchString(parts[1]) || !skillNamePattern.MatchString(parts[2]) {
		return githubArchiveSource{}, fmt.Errorf("invalid skills.sh skill URL %q", src)
	}
	return githubArchiveSource{Owner: parts[0], Repo: parts[1], RefKind: "heads", Ref: "main", Subpath: "skills/" + parts[2]}, nil
}

func parseGitHubShorthandSource(src string) (githubArchiveSource, error) {
	parts := strings.SplitN(strings.Trim(src, "/"), "/", 3)
	if len(parts) < 2 || !githubNameRE.MatchString(parts[0]) || !githubNameRE.MatchString(parts[1]) {
		return githubArchiveSource{}, fmt.Errorf("github shorthand needs owner/repo[/path]")
	}
	subpath := ""
	if len(parts) == 3 {
		subpath = cleanSkillSubpath(parts[2])
	}
	if subpath == "" {
		return githubArchiveSource{}, fmt.Errorf("github source must include a skill path, e.g. %s/%s/skills/<name>", parts[0], parts[1])
	}
	return githubArchiveSource{Owner: parts[0], Repo: parts[1], RefKind: "heads", Ref: "main", Subpath: subpath}, nil
}

func parseGitHubURLSource(src string) (githubArchiveSource, error) {
	u, err := url.Parse(src)
	if err != nil {
		return githubArchiveSource{}, fmt.Errorf("parse GitHub URL: %w", err)
	}
	host := strings.ToLower(u.Hostname())
	parts := pathParts(u.Path)
	if host == "raw.githubusercontent.com" {
		return parseRawGitHubURLParts(src, parts)
	}
	if len(parts) < 5 || !githubNameRE.MatchString(parts[0]) || !githubNameRE.MatchString(parts[1]) {
		return githubArchiveSource{}, fmt.Errorf("GitHub URL must identify a skill path")
	}
	kind := parts[2]
	if kind != "tree" && kind != "blob" {
		return githubArchiveSource{}, fmt.Errorf("GitHub URL must use /tree/<ref>/<path> or /blob/<ref>/<path>/SKILL.md")
	}
	ref, subparts := splitGitHubRefAndPath(parts[3:])
	if ref == "" || len(subparts) == 0 {
		return githubArchiveSource{}, fmt.Errorf("GitHub URL must include a ref and skill path")
	}
	subpath := cleanSkillSubpath(strings.Join(subparts, "/"))
	if kind == "blob" && !strings.HasSuffix(strings.Join(subparts, "/"), "/SKILL.md") {
		return githubArchiveSource{}, fmt.Errorf("GitHub blob URL must point at SKILL.md")
	}
	return githubArchiveSource{Owner: parts[0], Repo: parts[1], RefKind: "heads", Ref: ref, Subpath: subpath}, nil
}

func parseRawGitHubURLParts(src string, parts []string) (githubArchiveSource, error) {
	if len(parts) < 5 || !githubNameRE.MatchString(parts[0]) || !githubNameRE.MatchString(parts[1]) {
		return githubArchiveSource{}, fmt.Errorf("raw GitHub URL must identify a SKILL.md file")
	}
	if parts[len(parts)-1] != "SKILL.md" {
		return githubArchiveSource{}, fmt.Errorf("raw GitHub URL must point at SKILL.md")
	}
	owner, repo := parts[0], parts[1]
	if len(parts) >= 6 && parts[2] == "refs" && (parts[3] == "heads" || parts[3] == "tags") {
		ref, rest := splitGitHubRefAndPath(parts[4:])
		if ref == "" || len(rest) == 0 {
			return githubArchiveSource{}, fmt.Errorf("raw GitHub URL must include a ref and SKILL.md path")
		}
		return githubArchiveSource{Owner: owner, Repo: repo, RefKind: parts[3], Ref: ref, Subpath: cleanSkillSubpath(strings.Join(rest, "/"))}, nil
	}
	ref, rest := splitGitHubRefAndPath(parts[2:])
	if ref == "" || len(rest) == 0 {
		return githubArchiveSource{}, fmt.Errorf("raw GitHub URL must include a ref and SKILL.md path")
	}
	return githubArchiveSource{Owner: owner, Repo: repo, RefKind: "heads", Ref: ref, Subpath: cleanSkillSubpath(strings.Join(rest, "/"))}, nil
}

func splitGitHubRefAndPath(parts []string) (string, []string) {
	for i := 1; i < len(parts); i++ {
		candidatePath := strings.Join(parts[i:], "/")
		base := path.Base(candidatePath)
		if base == "SKILL.md" || strings.HasPrefix(candidatePath, "skills/") {
			return strings.Join(parts[:i], "/"), parts[i:]
		}
	}
	if len(parts) >= 2 {
		return parts[0], parts[1:]
	}
	return "", nil
}

func cleanSkillSubpath(p string) string {
	p = strings.Trim(strings.TrimSpace(p), "/")
	p = strings.TrimSuffix(p, "/SKILL.md")
	if p == "SKILL.md" {
		return ""
	}
	return path.Clean(p)
}

func pathParts(p string) []string {
	var out []string
	for _, part := range strings.Split(strings.Trim(p, "/"), "/") {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

var githubNameRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// stageURL fetches a single SKILL.md from an HTTPS URL. Arbitrary URLs
// cannot enumerate sibling directories, so resource dirs are not
// attempted — body-only install. Use the GitHub shorthand or a local
// path when you need scripts/references/assets.
func stageURL(src, tempDir string, client *http.Client) (Skill, error) {
	u, err := url.Parse(src)
	if err != nil {
		return Skill{}, fmt.Errorf("parse url: %w", err)
	}
	if !strings.EqualFold(path.Base(u.Path), "SKILL.md") {
		return Skill{}, fmt.Errorf("URL must point at a SKILL.md (got %s); resources are not fetched from arbitrary URLs", u.Path)
	}
	data, err := httpGet(client, src, "application/octet-stream")
	if err != nil {
		return Skill{}, err
	}
	sk, err := ParseSkillFile(data, "")
	if err != nil {
		return Skill{}, fmt.Errorf("parse SKILL.md: %w", err)
	}
	root, err := openSkillDir(tempDir)
	if err != nil {
		return Skill{}, err
	}
	defer root.Close()
	if err := writeNewFile(root, "SKILL.md", data, 0o600); err != nil {
		return Skill{}, err
	}
	return sk, nil
}

// stageGitHubArchive downloads a GitHub repository archive and extracts exactly
// one skill directory from it. This supports skills.sh and Vercel-style repos
// without using GitHub's rate-limited Contents API.
func stageGitHubArchive(src githubArchiveSource, zipURL, tempDir string, client *http.Client) (Skill, error) {
	subpath := cleanSkillSubpath(src.Subpath)
	if subpath == "" {
		return Skill{}, fmt.Errorf("github source must include a skill path")
	}
	body, err := httpGet(client, zipURL, "application/zip")
	if err != nil {
		return Skill{}, err
	}
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return Skill{}, fmt.Errorf("read GitHub archive: %w", err)
	}
	root, err := openSkillDir(tempDir)
	if err != nil {
		return Skill{}, err
	}
	defer root.Close()
	prefix := strings.Trim(subpath, "/") + "/"
	found := false
	for _, f := range zr.File {
		// Codeload wraps the repository in one top-level directory.
		_, inner, ok := strings.Cut(f.Name, "/")
		if !ok {
			continue
		}
		rel, ok := strings.CutPrefix(inner, prefix)
		if !ok || rel == "" {
			continue
		}
		if strings.Contains(rel, "\\") || !filepath.IsLocal(filepath.FromSlash(rel)) || !validArchivePath(rel) {
			return Skill{}, fmt.Errorf("invalid skill archive entry %q", rel)
		}
		top, _, _ := strings.Cut(rel, "/")
		if rel != "SKILL.md" && !isResourceDir(top) {
			continue
		}
		found = true
		if f.Mode().Type() == os.ModeDir {
			dir, err := descend(root, filepath.FromSlash(strings.TrimSuffix(rel, "/")), true)
			if err != nil {
				return Skill{}, err
			}
			dir.Close()
			continue
		}
		if !f.Mode().IsRegular() {
			return Skill{}, fmt.Errorf("archive entry %q is not a regular file", rel)
		}
		rc, err := f.Open()
		if err != nil {
			return Skill{}, err
		}
		data, readErr := io.ReadAll(io.LimitReader(rc, maxSkillDownload+1))
		if err := errors.Join(readErr, rc.Close()); err != nil {
			return Skill{}, err
		}
		if len(data) > maxSkillDownload {
			return Skill{}, fmt.Errorf("archive entry %q exceeds size limit", rel)
		}
		mode := os.FileMode(0o600)
		if isUnderScripts(rel) {
			mode = 0o755
		}
		local := filepath.FromSlash(rel)
		dir, err := descend(root, filepath.Dir(local), true)
		if err != nil {
			return Skill{}, err
		}
		err = writeNewFile(dir, filepath.Base(local), data, mode)
		dir.Close()
		if err != nil {
			return Skill{}, err
		}
	}
	if !found {
		return Skill{}, fmt.Errorf("skill path %q not found in %s/%s archive", subpath, src.Owner, src.Repo)
	}
	skillBody, err := readRegular(root, "SKILL.md")
	if err != nil {
		return Skill{}, fmt.Errorf("skill path %q has no SKILL.md: %w", subpath, err)
	}
	sk, err := ParseSkillFile(skillBody, path.Base(subpath))
	if err != nil {
		return Skill{}, fmt.Errorf("parse %s/SKILL.md: %w", subpath, err)
	}
	return sk, nil
}

func githubCodeloadURL(owner, repo, refKind, ref string) string {
	base := "https://codeload.github.com"
	if v := strings.TrimSpace(os.Getenv("YOTTACODE_GITHUB_CODELOAD_URL")); v != "" {
		base = strings.TrimRight(v, "/")
	}
	return base + "/" + owner + "/" + repo + "/zip/refs/" + refKind + "/" + ref
}

// copyResourceDirs copies the spec's three optional subdirs from
// srcDir into destDir. Other top-level entries (README, LICENSE,
// .git, etc.) are intentionally ignored — the installer's contract
// is "produce a spec-shaped skill directory," not "mirror an
// arbitrary source tree."
func copyResourceDirs(from, into *os.Root) error {
	for _, sub := range resourceDirs {
		if _, err := from.Lstat(sub); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if err := copySubtree(from, into, sub, sub == "scripts"); err != nil {
			return err
		}
	}
	return nil
}

// resourceDirs enumerates the spec's optional per-skill subdirectories.
var resourceDirs = []string{"scripts", "references", "assets"}

func isResourceDir(name string) bool {
	return slices.Contains(resourceDirs, name)
}

func copySubtree(from, into *os.Root, name string, scripts bool) error {
	src, err := childDir(from, name, false)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := childDir(into, name, true)
	if err != nil {
		return err
	}
	defer dst.Close()
	return copyTree(src, dst, scripts)
}

func copyTree(from, into *os.Root, scripts bool) error {
	entries, err := readDir(from)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			if err := copySubtree(from, into, name, scripts || name == "scripts"); err != nil {
				return err
			}
			continue
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		mode := info.Mode().Perm()
		if mode == 0 {
			mode = 0o600
			if scripts {
				mode = 0o755
			}
		}
		data, err := readRegular(from, name)
		if err != nil {
			return err
		}
		if err := writeNewFile(into, name, data, mode); err != nil {
			return err
		}
	}
	return nil
}

func validArchivePath(rel string) bool {
	for part := range strings.SplitSeq(strings.TrimSuffix(rel, "/"), "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// isUnderScripts reports whether target lives under a `scripts/` path
// segment. Used when copying from sources that don't preserve the
// executable bit (e.g. files written through httpGet from the GitHub
// Contents API).
func isUnderScripts(target string) bool {
	for seg := range strings.SplitSeq(filepath.ToSlash(target), "/") {
		if seg == "scripts" {
			return true
		}
	}
	return false
}
