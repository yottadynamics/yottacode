package wizard

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yottadynamics/yottacode/internal/config"
)

// TestApplyAtomicAndPerms checks the canonical happy path: writes
// config.toml at 0644, .env at 0600, atomic via tmp+rename (no leftover
// .tmp file), and the result parses back via config.Load.
func TestApplyAtomicAndPerms(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.toml")
	envPath := filepath.Join(tmp, ".env")
	plan := newAnthropicPlan()
	out, err := Apply(plan, WriteOptions{
		ConfigPath: cfgPath,
		EnvPath:    envPath,
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !out.WroteConfig || !out.WroteEnv {
		t.Errorf("WroteConfig=%v WroteEnv=%v, want both true", out.WroteConfig, out.WroteEnv)
	}
	if out.WroteBackup {
		t.Errorf("first write should not back up")
	}

	// Permissions.
	if st, err := os.Stat(cfgPath); err != nil {
		t.Fatalf("stat cfg: %v", err)
	} else if perm := st.Mode().Perm(); perm != 0o644 {
		t.Errorf("config perm = %o, want 0644", perm)
	}
	if st, err := os.Stat(envPath); err != nil {
		t.Fatalf("stat env: %v", err)
	} else if perm := st.Mode().Perm(); perm != 0o600 {
		t.Errorf("env perm = %o, want 0600", perm)
	}

	// No stray .tmp files.
	if _, err := os.Stat(cfgPath + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("config.tmp leaked: err=%v", err)
	}
	if _, err := os.Stat(envPath + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("env.tmp leaked: err=%v", err)
	}

	// Round-trip: written config must Load + Validate cleanly.
	got, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if got.Active.Provider != "anthropic" {
		t.Errorf("Active.Provider = %q, want anthropic", got.Active.Provider)
	}
	if len(got.Providers) != 1 || got.Providers[0].Name != "anthropic" {
		t.Errorf("got Providers = %+v, want one anthropic entry", got.Providers)
	}

	// .env body has the expected key.
	body, _ := os.ReadFile(envPath)
	if !strings.Contains(string(body), "ANTHROPIC_API_KEY=sk-test") {
		t.Errorf(".env body missing key: %s", body)
	}
}

// TestApplyMergePreservesTunables: write once, then write again with
// a different plan, and confirm a hand-edited [retrieval] tunable
// from the first write is preserved (not steamrolled by the merge).
func TestApplyMergePreservesTunables(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.toml")
	envPath := filepath.Join(tmp, ".env")

	// First write: a plan whose to-disk render carries default tunables.
	first := newAnthropicPlan()
	if _, err := Apply(first, WriteOptions{ConfigPath: cfgPath, EnvPath: envPath}); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	// Hand-edit: customize retrieval.top_k to 7 to simulate the user
	// tweaking a tunable.
	body, _ := os.ReadFile(cfgPath)
	patched := strings.Replace(string(body), `[active]`, "[retrieval]\ntop_k = 7\n\n[active]", 1)
	if patched == string(body) {
		t.Fatalf("could not patch test fixture")
	}
	if err := os.WriteFile(cfgPath, []byte(patched), 0o644); err != nil {
		t.Fatalf("rewrite: %v", err)
	}

	gemini := *FindCatalogEntry("gemini")
	pp := PlanProvider{
		Name: gemini.Name, Kind: gemini.Kind, BaseURL: gemini.BaseURL,
		APIKeyEnv: gemini.APIKeyEnv, DefaultModel: "gemini-2.5-flash",
	}
	second := newAnthropicPlan()
	second.Providers = append(second.Providers, pp)

	if _, err := Apply(second, WriteOptions{ConfigPath: cfgPath, EnvPath: envPath}); err != nil {
		t.Fatalf("merge apply: %v", err)
	}

	got, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("Load after merge: %v", err)
	}
	if got.Retrieval.TopK != 7 {
		t.Errorf("merge dropped tunable: retrieval.top_k = %v, want 7", got.Retrieval.TopK)
	}
	names := []string{}
	for _, p := range got.Providers {
		names = append(names, p.Name)
	}
	wantNames := map[string]bool{"anthropic": true, "gemini": true}
	for _, n := range names {
		if !wantNames[n] {
			t.Errorf("merged providers contain unexpected %q", n)
		}
	}
	if len(names) != 2 {
		t.Errorf("merged providers = %v, want 2", names)
	}
}

// TestApplyForceBackup: --force replaces and backs up.
func TestApplyForceBackup(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.toml")
	envPath := filepath.Join(tmp, ".env")
	plan := newAnthropicPlan()
	if _, err := Apply(plan, WriteOptions{ConfigPath: cfgPath, EnvPath: envPath}); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	out, err := Apply(plan, WriteOptions{ConfigPath: cfgPath, EnvPath: envPath, Force: true})
	if err != nil {
		t.Fatalf("forced apply: %v", err)
	}
	if !out.WroteBackup || out.BackupPath == "" {
		t.Errorf("Force should produce a backup, got outcome %+v", out)
	}
	if _, err := os.Stat(out.BackupPath); err != nil {
		t.Errorf("backup path %q missing: %v", out.BackupPath, err)
	}
}

func TestApplyForceKeepsEarlierBackup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "config.toml")
		opts := WriteOptions{ConfigPath: path, EnvPath: filepath.Join(dir, ".env"), Force: true, SkipEnvWrite: true}
		const original = "# original config\n"
		if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
			t.Fatal(err)
		}
		plan := newAnthropicPlan()
		first, err := Apply(plan, opts)
		if err != nil || !first.WroteBackup {
			t.Fatalf("first Apply: %+v, %v", first, err)
		}
		intermediate, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		plan.EmbeddingModel = "setup-test-model"
		second, err := Apply(plan, opts)
		if err != nil || !second.WroteBackup || second.BackupPath == first.BackupPath {
			t.Fatalf("second Apply did not create a distinct backup: %+v, %v", second, err)
		}
		for _, file := range []struct{ path, want string }{
			{first.BackupPath, original},
			{second.BackupPath, string(intermediate)},
			{path, plan.RenderTOML()},
		} {
			body, err := os.ReadFile(file.path)
			if err != nil || string(body) != file.want {
				t.Fatalf("%s: unexpected content %q, %v", file.path, body, err)
			}
			info, err := os.Stat(file.path)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Errorf("%s: mode = %o, want 0600", file.path, info.Mode().Perm())
			}
		}
	})
}

func TestApplyPreservesLiveSkillPreferences(t *testing.T) {
	for _, tc := range []struct {
		name  string
		force bool
	}{
		{name: "merge"},
		{name: "force", force: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			path, err := config.DefaultPath()
			if err != nil {
				t.Fatal(err)
			}
			plan := newAnthropicPlan()
			opts := WriteOptions{ConfigPath: path, EnvPath: filepath.Join(filepath.Dir(path), ".env"), SkipEnvWrite: true}
			if _, err := Apply(plan, opts); err != nil {
				t.Fatal(err)
			}
			if err := config.EditSkillPreferences(func(p *config.SkillsConfig) {
				p.DefaultOn = []string{"removed"}
				p.Approvals = []config.SkillApproval{{Name: "revoked", Scope: "user", Digest: "old"}}
			}); err != nil {
				t.Fatal(err)
			}

			// Hold the writer lock with a preference edit in flight. Setup must
			// wait, then preserve the edit rather than the pre-edit snapshot.
			editing, release, edited := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			want := config.SkillsConfig{
				DefaultOn: []string{"enabled"},
				Approvals: []config.SkillApproval{{Name: "approved", Scope: "user", Digest: "new"}},
			}
			go func() {
				edited <- config.EditSkillPreferences(func(p *config.SkillsConfig) {
					close(editing)
					<-release
					*p = want
				})
			}()
			select {
			case <-editing:
			case err := <-edited:
				t.Fatalf("edit did not reach callback: %v", err)
			}
			opts.Force = tc.force
			plan.RetrievalStrategy = "auto"
			plan.EmbeddingModel = "setup-test-model"
			type result struct {
				out WriteOutcome
				err error
			}
			started, applied := make(chan struct{}), make(chan result, 1)
			go func() {
				close(started)
				out, err := Apply(plan, opts)
				applied <- result{out, err}
			}()
			<-started
			select {
			case r := <-applied:
				close(release)
				<-edited
				t.Fatalf("Apply returned while the edit held the config lock: %+v, %v", r.out, r.err)
			case <-time.After(100 * time.Millisecond):
				close(release)
			}
			if err := <-edited; err != nil {
				t.Fatal(err)
			}
			r := <-applied
			if r.err != nil || !r.out.WroteConfig || r.out.WroteBackup != tc.force {
				t.Fatalf("Apply: %+v, %v", r.out, r.err)
			}
			got, err := config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Skills, want) || got.Retrieval.EmbeddingModel != plan.EmbeddingModel {
				t.Fatalf("setup lost its config update or the live skill settings: skills=%+v model=%q", got.Skills, got.Retrieval.EmbeddingModel)
			}
			if tc.force {
				backup, err := config.Load(r.out.BackupPath)
				if err != nil || !reflect.DeepEqual(backup.Skills, want) || backup.Retrieval.EmbeddingModel == plan.EmbeddingModel {
					t.Fatalf("backup did not capture pre-setup config: skills=%+v model=%q error=%v", backup.Skills, backup.Retrieval.EmbeddingModel, err)
				}
			}
		})
	}
}

func TestApplyForceBacksUpMalformedConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	const malformed = "[invalid\n"
	if err := os.WriteFile(path, []byte(malformed), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := WriteOptions{ConfigPath: path, EnvPath: filepath.Join(dir, ".env"), SkipEnvWrite: true}
	plan := newAnthropicPlan()
	if out, err := Apply(plan, opts); err == nil || out.WroteConfig || out.WroteBackup {
		t.Fatalf("merge should refuse malformed TOML: %+v, %v", out, err)
	}
	opts.Force = true
	out, err := Apply(plan, opts)
	if err != nil || !out.WroteConfig || !out.WroteBackup {
		t.Fatalf("forced Apply: %+v, %v", out, err)
	}
	backup, err := os.ReadFile(out.BackupPath)
	if err != nil || string(backup) != malformed {
		t.Fatalf("backup = %q, %v; want original malformed bytes", backup, err)
	}
	if _, err := config.Load(path); err != nil {
		t.Fatalf("loading replacement: %v", err)
	}
}

func TestApplyForceRecoversInvalidSkills(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "malformed table", body: `skills = "not a table"`},
		{name: "invalid default_on", body: `[skills]
default_on = true

[[skills.approvals]]
name = "previously-approved"
scope = "user"
digest = "old"
`},
		{name: "unknown key", body: `[skills]
default_on = ["previously-enabled"]
unknown = true
`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.toml")
			original := "# preserve these original bytes\n" + tc.body
			if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
				t.Fatal(err)
			}
			opts := WriteOptions{ConfigPath: path, EnvPath: filepath.Join(dir, ".env"), SkipEnvWrite: true}
			plan := newAnthropicPlan()
			if out, err := Apply(plan, opts); err == nil || out.WroteConfig || out.WroteBackup {
				t.Fatalf("merge should refuse invalid skills: %+v, %v", out, err)
			}
			if body, err := os.ReadFile(path); err != nil || string(body) != original {
				t.Fatalf("merge changed original config: %q, %v", body, err)
			}

			opts.Force = true
			out, err := Apply(plan, opts)
			if err != nil || !out.WroteConfig || !out.WroteBackup {
				t.Fatalf("forced Apply: %+v, %v", out, err)
			}
			if backup, err := os.ReadFile(out.BackupPath); err != nil || string(backup) != original {
				t.Fatalf("backup = %q, %v; want original bytes", backup, err)
			}
			got, err := config.Load(path)
			if err != nil {
				t.Fatalf("loading replacement: %v", err)
			}
			if len(got.Skills.DefaultOn) != 0 || len(got.Skills.Approvals) != 0 {
				t.Errorf("replacement retained invalid skill settings: %+v", got.Skills)
			}
		})
	}
}

// TestApplySkipEnvWrite: keys collected but flag says don't persist.
// The .env should not exist on disk; config.toml still does.
func TestApplySkipEnvWrite(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.toml")
	envPath := filepath.Join(tmp, ".env")
	plan := newAnthropicPlan()
	out, err := Apply(plan, WriteOptions{ConfigPath: cfgPath, EnvPath: envPath, SkipEnvWrite: true})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if out.WroteEnv {
		t.Errorf("SkipEnvWrite=true but WroteEnv=true")
	}
	if _, err := os.Stat(envPath); !os.IsNotExist(err) {
		t.Errorf(".env should not exist when SkipEnvWrite, err=%v", err)
	}
}

// TestApplyMergeEnvKeepsExisting: pre-existing keys in .env that
// aren't in the plan are preserved.
func TestApplyMergeEnvKeepsExisting(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.toml")
	envPath := filepath.Join(tmp, ".env")
	if err := os.WriteFile(envPath, []byte("EXISTING_KEY=existing-val\n"), 0o600); err != nil {
		t.Fatalf("seed env: %v", err)
	}
	plan := newAnthropicPlan() // brings ANTHROPIC_API_KEY=sk-test
	if _, err := Apply(plan, WriteOptions{ConfigPath: cfgPath, EnvPath: envPath}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	body, _ := os.ReadFile(envPath)
	if !strings.Contains(string(body), "EXISTING_KEY=existing-val") {
		t.Errorf(".env merge dropped pre-existing key: %s", body)
	}
	if !strings.Contains(string(body), "ANTHROPIC_API_KEY=sk-test") {
		t.Errorf(".env merge dropped new key: %s", body)
	}
}

func TestMergePreservesRetrievalTunables(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.toml")
	envPath := filepath.Join(tmp, ".env")

	// Write an initial config with custom retrieval tunables.
	initial := newAnthropicPlan()
	if _, err := Apply(initial, WriteOptions{ConfigPath: cfgPath, EnvPath: envPath}); err != nil {
		t.Fatalf("initial Apply: %v", err)
	}
	// Load, tweak top_k, and re-save so the file has a custom tunable.
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cfg.Retrieval.TopK = 5
	cfg.Retrieval.MinScore = 0.3
	if err := config.Save(cfg, cfgPath); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Now merge a plan that sets retrieval strategy + embedding model.
	updated := newAnthropicPlan()
	updated.RetrievalStrategy = "auto"
	updated.EmbeddingModel = "nomic-embed-text"
	if _, err := Apply(updated, WriteOptions{ConfigPath: cfgPath, EnvPath: envPath}); err != nil {
		t.Fatalf("merge Apply: %v", err)
	}

	// Reload and check: strategy + model overridden, top_k + min_score preserved.
	merged, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("Load merged: %v", err)
	}
	if merged.Retrieval.Strategy != "auto" {
		t.Errorf("strategy = %q, want %q", merged.Retrieval.Strategy, "auto")
	}
	if merged.Retrieval.EmbeddingModel != "nomic-embed-text" {
		t.Errorf("embedding_model = %q, want %q", merged.Retrieval.EmbeddingModel, "nomic-embed-text")
	}
	if merged.Retrieval.TopK != 5 {
		t.Errorf("top_k = %d, want 5 (should be preserved from disk)", merged.Retrieval.TopK)
	}
	if merged.Retrieval.MinScore != 0.3 {
		t.Errorf("min_score = %.1f, want 0.3 (should be preserved from disk)", merged.Retrieval.MinScore)
	}
}
