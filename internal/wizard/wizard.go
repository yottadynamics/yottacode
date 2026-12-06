package wizard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/yottadynamics/yottacode/internal/config"
)

// Options is what the cobra command translates flags into. Both the
// interactive and non-interactive paths receive the same struct; the
// interactive program reads from it for pre-fills (so re-running with
// `--provider anthropic` skips the picker), and the non-interactive
// path treats it as the complete answer set.
type Options struct {
	// Force replaces an existing config.toml (after backing up).
	// Without this flag, the wizard merges into the existing file.
	Force bool

	// PrintOnly renders the would-be config.toml + .env plan to
	// out and returns without writing anything.
	PrintOnly bool

	// SkipValidation suppresses the per-key validation pings.
	SkipValidation bool

	// NonInteractive accepts defaults and never prompts. Required
	// fields that can't be resolved from flags + env + catalog
	// produce an error rather than a prompt.
	NonInteractive bool

	// FromEnv pre-enables every catalog entry whose API key is in
	// the live environment, with the catalog's default model.
	// Useful in CI / dotfile bootstrap. Composes with -y.
	FromEnv bool

	// Providers is the comma-separated list passed via --provider.
	// Empty means "let the wizard ask."
	Providers []string

	// Active is the "<provider>" or "<provider>:<model>" form passed
	// via --active.
	Active string

	// EnableRouter / RouterPolicy / NoRouter mirror the flags. The
	// EnableRouter+NoRouter pair is enforced mutually-exclusive at
	// the cobra layer.
	EnableRouter bool
	RouterPolicy string
	NoRouter     bool

	// ConfigPath / EnvPath override defaults (~/.yottacode/...).
	ConfigPath string
	EnvPath    string

	// SkipEnvWrite prevents .env from being written. The wizard
	// still records api_key_env names on each provider so the
	// runtime knows where to look.
	SkipEnvWrite bool

	// Out is where stdout-style messages go: "wrote /path", the
	// print-only TOML body, the post-write hint. nil → os.Stdout.
	Out io.Writer
}

// Resolve fills in defaults and returns the canonical option set.
// Specifically: ConfigPath / EnvPath default to the standard
// locations under $HOME, RouterPolicy defaults to "fallback-chain",
// and Out defaults to os.Stdout.
func (o Options) Resolve() (Options, error) {
	if o.Out == nil {
		o.Out = os.Stdout
	}
	if o.RouterPolicy == "" {
		o.RouterPolicy = "fallback-chain"
	}
	if o.ConfigPath == "" {
		path, err := config.DefaultPath()
		if err != nil {
			return o, err
		}
		o.ConfigPath = path
	}
	if o.EnvPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return o, fmt.Errorf("wizard: home dir: %w", err)
		}
		o.EnvPath = filepath.Join(home, ".yottacode", ".env")
	}
	if o.EnableRouter && o.NoRouter {
		return o, errors.New("--router and --no-router are mutually exclusive")
	}
	return o, nil
}

// Run is the top-level entry point. It dispatches to the interactive
// Bubbletea program or the non-interactive resolver based on opts,
// then writes (or prints) the resulting Plan.
//
// The non-interactive path is also exercised by `--print-only` —
// even an interactive `yottacode setup --print-only` skips the UI and
// just reports what defaults would produce, since printing is its
// own use case (CI bootstrap, "what would this do" inspection).
func Run(ctx context.Context, opts Options) error {
	resolved, err := opts.Resolve()
	if err != nil {
		return err
	}
	out := resolved.Out

	if !resolved.NonInteractive && !resolved.PrintOnly && !resolved.FromEnv {
		plan, outcome, err := runInteractive(ctx, resolved)
		if err != nil {
			return err
		}
		reportOutcome(out, outcome, plan)
		return nil
	}

	plan, err := buildPlanFromOptions(ctx, resolved)
	if err != nil {
		return err
	}

	if resolved.PrintOnly {
		body, err := renderReplacement(plan, resolved.ConfigPath)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, "# config.toml")
		fmt.Fprint(out, body)
		if envBody := plan.RenderEnv(); envBody != "" {
			fmt.Fprintln(out)
			fmt.Fprintln(out, "# .env")
			fmt.Fprint(out, envBody)
		}
		return nil
	}

	outcome, err := Apply(plan, WriteOptions{
		ConfigPath:   resolved.ConfigPath,
		EnvPath:      resolved.EnvPath,
		Force:        resolved.Force,
		SkipEnvWrite: resolved.SkipEnvWrite || plan.SkipEnvWrite,
	})
	if err != nil {
		return err
	}
	reportOutcome(out, outcome, plan)
	return nil
}

// reportOutcome prints a plain summary after the wizard has returned to the
// regular terminal buffer. Provider/model uses a mid-dot because Ollama model
// tags already contain colons.
func reportOutcome(out io.Writer, oc WriteOutcome, plan Plan) {
	const labelW = 9 // "wrote" / "active" / "router" + padding to align

	fmt.Fprintln(out)
	fmt.Fprintln(out, "  ✓ Setup complete.")
	fmt.Fprintln(out)

	writeLine := func(verb, body string) {
		fmt.Fprintf(out, "    ✓ %-*s %s\n", labelW, verb, body)
	}

	if oc.WroteBackup {
		writeLine("backed up", oc.BackupPath)
	}
	if oc.WroteConfig {
		writeLine("wrote", oc.ConfigPath)
	}
	if oc.WroteEnv {
		writeLine("wrote", oc.EnvPath+" (0600)")
	}
	if plan.ActiveProvider != "" {
		body := plan.ActiveProvider
		if plan.ActiveModel != "" {
			body += " · " + plan.ActiveModel
		}
		writeLine("active", body)
	}
	if plan.EnableRouter && len(plan.RouterCandList) > 0 {
		body := plan.RouterPolicy + " [" + strings.Join(plan.RouterCandList, ", ") + "]"
		writeLine("router", body)
	}

	fmt.Fprintln(out)
	fmt.Fprintln(out, "  Launch with: yottacode")
	fmt.Fprintln(out)
}

// providersForOptions returns the catalog entries that should be
// enabled given opts. Logic:
//
//   - explicit --provider list wins, with unknown names rejected
//   - else if --from-env, every catalog entry whose APIKeyEnv is in
//     the live environment plus Ollama if it has an installed chat model
//   - else use the first provider with a detected API key
func providersForOptions(opts Options, probe OllamaProbeResult) ([]CatalogEntry, error) {
	if len(opts.Providers) > 0 {
		out := make([]CatalogEntry, 0, len(opts.Providers))
		for _, name := range opts.Providers {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			e := FindCatalogEntry(name)
			if e == nil {
				return nil, fmt.Errorf("unknown provider %q (known: %s)", name, knownProviders())
			}
			out = append(out, *e)
		}
		return out, nil
	}
	if opts.FromEnv {
		out := []CatalogEntry{}
		snap := SnapshotEnv()
		seen := map[string]bool{}
		for _, name := range snap.SuggestedProviders {
			if seen[name] {
				continue
			}
			seen[name] = true
			if e := FindCatalogEntry(name); e != nil {
				// Custom OpenAI-compatible providers require an endpoint before
				// non-interactive plans can be validated. Interactive setup fills it
				// in later, but --from-env must not select the placeholder entry.
				if e.Name == "custom" && strings.TrimSpace(e.BaseURL) == "" {
					continue
				}
				out = append(out, *e)
			}
		}
		// Ollama can be auto-enabled without an API key, but only if
		// it has an installed assistant model.
		if probe.Reachable && len(probe.assistantModels()) > 0 {
			if !seen["ollama"] {
				if e := FindCatalogEntry("ollama"); e != nil {
					out = append(out, *e)
				}
			}
		}
		if len(out) == 0 {
			if probe.Reachable {
				return nil, noOllamaChatError()
			}
			return nil, fmt.Errorf("--from-env: no provider keys detected in environment (set ANTHROPIC_API_KEY / OPENAI_API_KEY / OPENROUTER_API_KEY / GEMINI_API_KEY / XAI_API_KEY / NVIDIA_API_KEY, or run Ollama)")
		}
		return out, nil
	}
	// Default: pick the first catalog entry whose key is in env. If
	// none, error out asking for explicit --provider.
	snap := SnapshotEnv()
	if len(snap.SuggestedProviders) > 0 {
		if e := FindCatalogEntry(snap.SuggestedProviders[0]); e != nil {
			return []CatalogEntry{*e}, nil
		}
	}
	return nil, fmt.Errorf("--non-interactive: no provider chosen (pass --provider <name> or set a known *_API_KEY env var)")
}

func knownProviders() string {
	names := make([]string, 0, len(Catalog))
	for _, e := range Catalog {
		names = append(names, e.Name)
	}
	return strings.Join(names, ", ")
}

// buildPlanFromOptions assembles a Plan from flags + env without
// opening the UI. This is the path -y, --from-env, and --print-only
// take.
func buildPlanFromOptions(ctx context.Context, opts Options) (Plan, error) {
	var probe OllamaProbeResult
	if (opts.FromEnv && len(opts.Providers) == 0) || hasProviderOption(opts.Providers, "ollama") {
		probe = ProbeOllama(ctx, "")
	}
	entries, err := providersForOptions(opts, probe)
	if err != nil {
		return Plan{}, err
	}
	plan := Plan{
		EnvKeys:           map[string]string{},
		SkipEnvWrite:      opts.SkipEnvWrite,
		RetrievalStrategy: "bm25",
		preserveRetrieval: true,
	}
	snap := SnapshotEnv()
	for _, e := range entries {
		pp := PlanProvider{
			Name:      e.Name,
			Kind:      e.Kind,
			BaseURL:   e.BaseURL,
			APIKeyEnv: e.APIKeyEnv,
			Headers:   cloneHeaders(e.Headers),
		}
		// Only Ollama has a live list of installed models. Don't guess
		// a model for other providers in non-interactive mode.
		if e.Kind == "ollama" {
			if probe.BaseURL != "" {
				pp.BaseURL = strings.TrimSuffix(probe.BaseURL, "/v1") + "/v1"
			}
			if models := probe.assistantModels(); probe.Reachable && len(models) > 0 {
				pp.DefaultModel = models[0]
			} else {
				return Plan{}, noOllamaChatError()
			}
		}
		if e.APIKeyEnv != "" && snap.Present[e.APIKeyEnv] {
			pp.EnvAlreadySet = true
		}
		if e.Name == "custom" && strings.TrimSpace(pp.BaseURL) == "" {
			// Environment presence alone must not create an invalid custom
			// profile; interactive setup is required to supply its endpoint.
			continue
		}
		plan.Providers = append(plan.Providers, pp)
	}

	// Active resolution — explicit flag, else first enabled, else err.
	if opts.Active != "" {
		provider, model, err := config.ParseCandidate(opts.Active)
		if err != nil {
			return Plan{}, fmt.Errorf("--active: %w", err)
		}
		plan.ActiveProvider = provider
		plan.ActiveModel = model
		// Validate provider was actually enabled.
		hit := false
		for _, pp := range plan.Providers {
			if pp.Name == provider {
				hit = true
				if model == "" {
					plan.ActiveModel = pp.DefaultModel
				} else if pp.Kind == "ollama" && !isEmbeddingModel(model) && !probe.hasChatModel(model) {
					return Plan{}, fmt.Errorf("--active: Ollama chat model %q was not reported by the server; check OLLAMA_HOST and the installed chat models", model)
				}
				break
			}
		}
		if !hit {
			return Plan{}, fmt.Errorf("--active provider %q not in --provider list", provider)
		}
	} else {
		// Default: first enabled with a default_model. Free-form
		// without a model is a hard error in -y mode.
		for _, pp := range plan.Providers {
			if pp.DefaultModel != "" {
				plan.ActiveProvider = pp.Name
				plan.ActiveModel = pp.DefaultModel
				break
			}
		}
		if plan.ActiveProvider == "" {
			return Plan{}, fmt.Errorf("--non-interactive: no provider has a default model (pass --active <provider>:<model>)")
		}
	}

	// Router: --router enables, --no-router disables, neither leaves it off.
	if opts.EnableRouter {
		plan.EnableRouter = true
		plan.RouterPolicy = opts.RouterPolicy
		// Candidate list = enabled providers in the order they appear,
		// each with their default model.
		for _, pp := range plan.Providers {
			if pp.DefaultModel != "" {
				plan.RouterCandList = append(plan.RouterCandList, pp.Name+":"+pp.DefaultModel)
			} else {
				plan.RouterCandList = append(plan.RouterCandList, pp.Name)
			}
		}
	}

	if err := plan.Validate(); err != nil {
		return Plan{}, err
	}
	return plan, nil
}

func hasProviderOption(providers []string, name string) bool {
	for _, provider := range providers {
		if strings.TrimSpace(provider) == name {
			return true
		}
	}
	return false
}

func noOllamaChatError() error {
	return errors.New("no Ollama chat model detected: check OLLAMA_HOST, start Ollama and run `ollama pull llama3.1:8b`, or choose another provider with --provider and --active")
}
