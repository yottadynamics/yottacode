package wizard

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/yottadynamics/yottacode/internal/memory"
)

// EnvSnapshot is what the wizard learns from the live OS environment
// before any prompt: which provider keys are already exported, and a
// suggestion list so the multi-select can pre-check those rows.
type EnvSnapshot struct {
	// Present maps env-var name → true for every key in os.Environ
	// that matches a known catalog entry's APIKeyEnv. Used to skip
	// the key-prompt step and to render "key present in env" badges.
	Present map[string]bool

	// SuggestedProviders is the set of catalog entry names whose key
	// is in Present, plus "ollama" if the local probe responded.
	// Order follows Catalog so the UI is deterministic.
	SuggestedProviders []string
}

// SnapshotEnv inspects os.Environ for every catalog entry's APIKeyEnv
// and builds an EnvSnapshot. Pure read, no side effects.
func SnapshotEnv() EnvSnapshot {
	snap := EnvSnapshot{Present: map[string]bool{}}
	for _, e := range Catalog {
		if e.APIKeyEnv == "" {
			continue
		}
		if v, ok := os.LookupEnv(e.APIKeyEnv); ok && strings.TrimSpace(v) != "" {
			snap.Present[e.APIKeyEnv] = true
			snap.SuggestedProviders = append(snap.SuggestedProviders, e.Name)
		}
	}
	return snap
}

// OllamaProbeResult is the output of probing an Ollama server.
type OllamaProbeResult struct {
	Reachable       bool
	DetectedLocally bool     // both the requested and responding endpoints are loopback
	BaseURL         string   // the URL probed
	Models          []string // models reported by /api/tags, if any
	Err             error    // last error encountered (for diagnostics)
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

// ollamaOrigin is safe to display: no userinfo, path, query or fragment.
func ollamaOrigin(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func (p OllamaProbeResult) embeddingEndpoint() string {
	if p.Reachable && p.DetectedLocally {
		origin := ollamaOrigin(p.BaseURL)
		if origin != "" && p.BaseURL == origin {
			return origin
		}
	}
	return ""
}

func (p OllamaProbeResult) hasChatModel(model string) bool {
	if !p.Reachable || isEmbeddingModel(model) || model == "" {
		return false
	}
	for _, id := range p.assistantModels() {
		if strings.TrimSuffix(id, ":latest") == strings.TrimSuffix(model, ":latest") {
			return true
		}
	}
	return false
}

// ProbeOllama hits <base>/api/tags with a short timeout and returns
// the installed model names. The default base URL is
// http://localhost:11434 (or $OLLAMA_HOST). The wizard uses this
// result to (a) auto-suggest the Ollama provider and (b) populate the
// model picker for it.
//
// Failure is silent — the wizard offers recovery instead of an unverified model.
func ProbeOllama(ctx context.Context, base string) OllamaProbeResult {
	base = memory.NewEmbedClient(base, "").BaseURL
	res := OllamaProbeResult{BaseURL: base}
	probeCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, base+"/api/tags", nil)
	if err != nil {
		res.Err = err
		return res
	}
	resp, err := ollamaRequest(req)
	if err != nil {
		res.Err = err
		return res
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		res.Err = fmt.Errorf("http %d", resp.StatusCode)
		return res
	}
	var body struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		res.Err = err
		return res
	}
	res.Reachable = true
	res.DetectedLocally = resp.Request != nil && resp.Request.URL.String() == req.URL.String() && isLoopbackHost(req.URL.Hostname())
	res.Models = make([]string, 0, len(body.Models))
	for _, m := range body.Models {
		if m.Name != "" {
			res.Models = append(res.Models, m.Name)
		}
	}
	return res
}

// EmbeddingModelInfo describes a known Ollama embedding model that the
// wizard can offer to pull for semantic memory search.
type EmbeddingModelInfo struct {
	Name string
	Desc string
	Size string
}

// KnownEmbeddingModels lists the Ollama embedding models the wizard
// recognizes. Order is preference order: the first match in a probe
// result wins auto-detection.
var KnownEmbeddingModels = []EmbeddingModelInfo{
	{Name: "nomic-embed-text", Desc: "recommended", Size: "~274 MB"},
	{Name: "all-minilm", Desc: "lightweight", Size: "~45 MB"},
}

// modelFamily strips the registry namespace, tag, and version from a model ID.
func modelFamily(id string) string {
	family := strings.ToLower(strings.TrimSpace(id))
	if i := strings.LastIndexByte(family, '/'); i >= 0 {
		family = family[i+1:]
	}
	if i := strings.IndexAny(family, ":@"); i >= 0 {
		family = family[:i]
	}
	return family
}

// isEmbeddingModel recognizes embedding IDs, including tagged or qualified
// forms. Ollama's /api/tags does not report capabilities, so unknown names
// remain selectable rather than guessing that they cannot chat.
func isEmbeddingModel(id string) bool {
	family := modelFamily(id)
	for _, model := range KnownEmbeddingModels {
		if family == model.Name {
			return true
		}
	}
	if family == "bge-m3" || family == "bge-large" || family == "snowflake-arctic-embed2" || family == "embeddinggemma" {
		return true
	}
	for _, part := range strings.FieldsFunc(family, func(r rune) bool {
		return r == '-' || r == '_' || r == '.'
	}) {
		switch part {
		case "embed", "embedding", "embeddings", "embedder":
			return true
		}
	}
	return false
}

func (p OllamaProbeResult) assistantModels() []string {
	var models []string
	for _, id := range p.Models {
		if strings.TrimSpace(id) != "" && !isEmbeddingModel(id) {
			models = append(models, id)
		}
	}
	return models
}

// DetectEmbeddingModels returns installed embedding models, preferring the
// recommended families. Keep exact non-default tags so retrieval can call an
// installed variant even when that family's :latest is absent.
func DetectEmbeddingModels(installed []string) []string {
	var found []string
	seen := map[string]bool{}
	add := func(id string) {
		id = strings.TrimSuffix(strings.TrimSpace(id), ":latest")
		if !seen[id] {
			found = append(found, id)
			seen[id] = true
		}
	}
	for _, known := range KnownEmbeddingModels {
		for _, id := range installed {
			if modelFamily(id) == known.Name {
				add(id)
			}
		}
	}
	for _, id := range installed {
		if isEmbeddingModel(id) {
			add(id)
		}
	}
	return found
}

func ollamaRequest(req *http.Request) (*http.Response, error) {
	client := *http.DefaultClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client.Do(req)
}

// OllamaPull sends POST /api/pull to the Ollama server and blocks until
// the pull completes or the context expires. Returns nil on success.
func OllamaPull(ctx context.Context, baseURL, model string) error {
	if baseURL == "" {
		baseURL = "http://localhost:11434"
		if h := strings.TrimSpace(os.Getenv("OLLAMA_HOST")); h != "" {
			if !strings.HasPrefix(h, "http") {
				h = "http://" + h
			}
			baseURL = strings.TrimSuffix(h, "/")
		}
	}
	baseURL = strings.TrimSuffix(baseURL, "/v1")
	baseURL = strings.TrimSuffix(baseURL, "/")

	body, err := json.Marshal(struct {
		Name string `json:"name"`
	}{Name: model})
	if err != nil {
		return fmt.Errorf("pull: marshal: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/pull", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("pull: request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := ollamaRequest(req)
	if err != nil {
		return fmt.Errorf("pull: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("pull: http %d", resp.StatusCode)
	}

	dec := json.NewDecoder(resp.Body)
	for {
		var progress struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		if err := dec.Decode(&progress); err != nil {
			if err == io.EOF {
				return fmt.Errorf("pull: ended before Ollama reported success")
			}
			return fmt.Errorf("pull: %w", err)
		}
		if progress.Error != "" {
			return fmt.Errorf("pull: %s", progress.Error)
		}
		if progress.Status == "success" {
			return nil
		}
	}
}

// ValidationStatus reports whether a provided API key works against
// the provider's models endpoint. The wizard surfaces this inline
// next to the key input as a glyph (✓ / ✗ / ⏳) — informational only;
// validation never blocks the wizard.
type ValidationStatus int

const (
	// ValidationUnknown means we haven't probed yet, or probing was
	// skipped (e.g. --skip-validation, no key, no internet).
	ValidationUnknown ValidationStatus = iota
	ValidationOK
	ValidationFailed
)

// ValidationResult bundles the outcome of one provider+key validation.
type ValidationResult struct {
	Status     ValidationStatus
	HTTPStatus int    // 0 when no response (DNS / timeout)
	Detail     string // short message — "ok", "401 Unauthorized", "timeout", …
}

// ValidateKey runs a 3-second-bounded HEAD/GET against a known
// "list-models" endpoint for the given catalog entry. The response is
// not parsed; we only care whether the key was accepted (2xx/3xx) or
// rejected (401/403). DNS / network / timeout failures land as
// ValidationUnknown — we don't pretend a flaky network is a bad key.
//
// Per-kind endpoint:
//   - anthropic        → GET https://api.anthropic.com/v1/models
//     (header x-api-key + anthropic-version)
//   - openai           → GET https://api.openai.com/v1/models
//   - openai-compatible → GET <base>/models
//   - gemini           → GET https://generativelanguage.googleapis.com/v1/models?key=…
//   - ollama           → never validated (no key)
func ValidateKey(ctx context.Context, e CatalogEntry, key string) ValidationResult {
	if strings.TrimSpace(key) == "" || e.Kind == "ollama" {
		return ValidationResult{Status: ValidationUnknown, Detail: "no key"}
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	url, headerKey, headerVal, extraHeaders := keyValidationRequest(e, key)
	if url == "" {
		return ValidationResult{Status: ValidationUnknown, Detail: "no validation endpoint"}
	}
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, url, nil)
	if err != nil {
		return ValidationResult{Status: ValidationUnknown, Detail: err.Error()}
	}
	for k, v := range e.Headers {
		req.Header.Set(k, v)
	}
	if headerKey != "" {
		req.Header.Set(headerKey, headerVal)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return ValidationResult{Status: ValidationUnknown, Detail: classifyNetErr(err)}
	}
	defer resp.Body.Close()
	res := ValidationResult{HTTPStatus: resp.StatusCode}
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 400:
		res.Status = ValidationOK
		res.Detail = "ok"
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		res.Status = ValidationFailed
		res.Detail = fmt.Sprintf("%d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	default:
		// 5xx, 429, etc. — provider is unhappy but the key isn't
		// definitively bad. Don't block; mark unknown.
		res.Status = ValidationUnknown
		res.Detail = fmt.Sprintf("%d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	return res
}

// keyValidationRequest returns the URL + auth header for a quick
// list-models probe. Extracted as a separate function so tests can
// drive the URL through httptest.NewServer by overriding e.BaseURL.
func keyValidationRequest(e CatalogEntry, key string) (url, headerKey, headerVal string, extra map[string]string) {
	switch e.Kind {
	case "anthropic":
		base := strings.TrimRight(e.BaseURL, "/")
		return base + "/v1/models", "x-api-key", key, map[string]string{
			"anthropic-version": "2023-06-01",
		}
	case "gemini":
		base := strings.TrimRight(e.BaseURL, "/")
		return base + "/v1/models", "x-goog-api-key", key, nil
	case "openai", "openai-compatible":
		base := strings.TrimRight(e.BaseURL, "/")
		// Many OpenAI-compatible endpoints expect /v1/models; the
		// catalog's BaseURL already includes /v1 for those, so we
		// just append /models. The "openai" kind also has /v1 in its
		// catalog BaseURL.
		return base + "/models", "Authorization", "Bearer " + key, nil
	}
	return "", "", "", nil
}

// classifyNetErr produces a short, user-readable description of a
// network failure. Reading "context deadline exceeded" in the wizard
// is jarring; "timeout" reads cleanly.
func classifyNetErr(err error) string {
	if err == nil {
		return "ok"
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "context deadline exceeded"):
		return "timeout"
	case strings.Contains(msg, "no such host"):
		return "no DNS"
	case strings.Contains(msg, "connection refused"):
		return "refused"
	}
	return msg
}
