# Refreshing model catalogs

Use this guide when a provider releases, removes, or renames models, or when an OAuth account gains access to a different model set.

Model discovery has several separate paths. The correct command depends on whether the models are embedded in the yottacode binary, tied to an OAuth account, or fetched live from a configured endpoint.

## Quick reference

| Source | Refresh command | Result |
|---|---|---|
| Anthropic API | `ANTHROPIC_API_KEY=... go run ./cmd/yotta-models refresh` | Updates the embedded catalog |
| OpenAI API | `OPENAI_API_KEY=... go run ./cmd/yotta-models refresh` | Updates the embedded catalog |
| Gemini API | `GEMINI_API_KEY=... go run ./cmd/yotta-models refresh` | Updates the embedded catalog |
| xAI API | `XAI_API_KEY=... go run ./cmd/yotta-models refresh` | Updates the embedded catalog |
| Public models.dev data | `go run ./cmd/yotta-models refresh-modelsdev` | Updates the embedded models.dev snapshot only |
| ChatGPT OAuth (`openai-auth`) | `yottacode openai-auth login` | Re-discovers models available to the signed-in ChatGPT account |
| GitHub Copilot OAuth | `yottacode copilot-auth models` | Refreshes the signed-in account's Copilot model cache |
| Ollama or OpenAI-compatible endpoint | `yottacode model fetch <provider>` | Prints the live endpoint catalog; does not rewrite embedded files |
| Google Vertex AI access | `yottacode provider scan <provider>` | Updates the project/location-specific access cache |

## Refresh the embedded API-provider catalog

The maintainer catalog for Anthropic, OpenAI API, Gemini, and xAI is stored in:

```text
internal/catalog/catalog.gen.json
```

The refresh command reads API keys directly from the process environment:

```bash
ANTHROPIC_API_KEY=... \
OPENAI_API_KEY=... \
GEMINI_API_KEY=... \
XAI_API_KEY=... \
go run ./cmd/yotta-models refresh
```

The command also refreshes the public models.dev snapshot:

```text
internal/catalog/models-dev.gen.json
```

The normal output looks like this:

```text
fetched anthropic: <count> models
fetched openai: <count> models
fetched gemini: <count> models
fetched xai: <count> models
wrote internal/catalog/models-dev.gen.json (<count> providers from models.dev)
wrote internal/catalog/catalog.gen.json (<count> models total)
```

### Refresh one vendor at a time

Set only the key for the vendor being refreshed:

```bash
OPENAI_API_KEY=... go run ./cmd/yotta-models refresh
```

Providers without keys are skipped, and their existing entries in `catalog.gen.json` are preserved:

```text
skip anthropic: ANTHROPIC_API_KEY not set
skip gemini: GEMINI_API_KEY not set
skip xai: XAI_API_KEY not set
fetched openai: <count> models
```

If every vendor is skipped, the command still refreshes models.dev and rewrites the generated files, but it does **not** fetch a new vendor catalog. For example:

```text
skip anthropic: ANTHROPIC_API_KEY not set
skip openai: OPENAI_API_KEY not set
skip gemini: GEMINI_API_KEY not set
skip xai: XAI_API_KEY not set
wrote internal/catalog/models-dev.gen.json (323 providers from models.dev)
wrote internal/catalog/catalog.gen.json (22 models total)
```

This means the 22 existing curated models were preserved; Anthropic, OpenAI, Gemini, and xAI were not refreshed from their APIs.

### Refresh models.dev only

No API key is required:

```bash
go run ./cmd/yotta-models refresh-modelsdev
```

This updates only:

```text
internal/catalog/models-dev.gen.json
```

Use this when public provider metadata or context-window data changed but the four curated vendor catalogs do not need to be queried. If the feed omits Vertex `gemini-2.5-pro` or NVIDIA `deepseek-ai/deepseek-v4-pro` while still listing the provider, the refresh carries forward their previous embedded metadata for offline discovery and window sizing. Fresh upstream records take precedence. Retained metadata does not confirm live access.

### Output override

The generated catalog path can be overridden for inspection or testing:

```bash
go run ./cmd/yotta-models refresh \
  --output /tmp/catalog.gen.json
```

The models.dev snapshot is written beside the selected catalog output.

## Refresh ChatGPT OAuth models

The `openai-auth` provider does not use `OPENAI_API_KEY` and does not read its model list from `catalog.gen.json`. Its available models depend on the signed-in ChatGPT account.

Run:

```bash
yottacode openai-auth login
```

After authentication, yottacode:

1. Fetches the live ChatGPT/Codex model catalog without restricting it to a specific GPT generation.
2. Keeps entries that the backend lists for API use.
3. Probes every candidate against `https://chatgpt.com/backend-api/codex/responses` for the signed-in account.
4. Saves only models whose probe confirms access (HTTP 200, or HTTP 429 when access exists but quota is temporarily exhausted).

The catalog request includes a Codex CLI `client_version`. OpenAI can use that value to hide models that require a newer client before the per-account probe runs. Keep `modelsClientVersion` in `internal/auth/openai/scanner.go` aligned with a recent upstream Codex release when a model appears in the official Codex picker but not in yottacode.

Model IDs are treated as members of the versioned GPT family rather than a fixed `gpt-5` allow-list. Future `gpt-6`, `gpt-7`, and later catalog entries still have to pass the same per-account API probe before they are persisted or offered.

The discovered list is stored at:

```text
~/.yottacode/auth/openai-auth-models.json
```

The account cache is the authoritative selectable-model list for ChatGPT OAuth and Copilot. The picker does not list stale TOML-only entries, and `yottacode model use` rejects models absent from the cache or marked unavailable. If the list is empty, refresh it using the account commands in this guide. A model discovered after the TOML was written can be selected without editing the file.

Re-running `openai-auth login` is currently the model-refresh operation. There is no separate `openai-auth models refresh` command.

Check authentication state with:

```bash
yottacode openai-auth status
yottacode openai-auth status --json
```

## Refresh GitHub Copilot models

Copilot models depend on the signed-in GitHub account and subscription tier.

Refresh and print the available models:

```bash
yottacode copilot-auth models
```

Inspect the full upstream response when debugging model metadata:

```bash
yottacode copilot-auth models --raw
```

A new login also verifies Copilot access and refreshes the model cache:

```bash
yottacode copilot-auth login
```

The cache is stored under:

```text
~/.yottacode/auth/copilot-models.json
```

## Refresh live endpoint models

Ollama and generic `openai-compatible` providers are runtime endpoints rather than maintainer-curated catalogs. Fetch their current model list with:

```bash
yottacode model fetch <provider-name>
```

Examples:

```bash
yottacode model fetch ollama
yottacode model fetch openrouter
yottacode model fetch nvidia-nim
```

This prints the merged live list and can discover a context window for the selected model. It does not update `internal/catalog/catalog.gen.json`.

To print all configured providers without changing persisted state:

```bash
yottacode provider refresh
```

## Refresh Vertex AI access

Vertex model existence comes from the embedded models.dev snapshot, but actual availability depends on the configured GCP project and location.

After enabling models or changing location, run:

```bash
yottacode provider scan <vertex-provider-name>
```

Examples:

```bash
yottacode provider scan vertex-claude
yottacode provider scan vertex-gemini
```

The scan writes a project/location-specific access cache under `~/.yottacode/auth/vertex-models/`. It does not rewrite the embedded catalog.

## Validate an embedded catalog refresh

Review the generated changes before committing:

```bash
git diff --stat -- \
  internal/catalog/catalog.gen.json \
  internal/catalog/models-dev.gen.json

git diff -- \
  internal/catalog/catalog.gen.json \
  internal/catalog/models-dev.gen.json
```

Check for:

- Newly announced chat or reasoning models appearing under the correct provider.
- Retired models disappearing only when the vendor no longer lists them.
- Embedding, image, audio, realtime, and other non-chat models remaining filtered out.
- Context-window and maximum-output values changing only when supported by provider data or models.dev.
- No API keys, bearer tokens, account identifiers, or other secrets in the generated files.

Then run the catalog tests and normal project verification:

```bash
go test ./cmd/yotta-models ./internal/catalog
go test ./...
go vet ./...
```

Commit both generated files when both changed. Do not hand-edit generated catalog entries unless the refresh implementation itself needs a correction; update the relevant fetch/filter logic and regenerate instead.

## Troubleshooting

### A provider says `API_KEY not set`

The refresh tool reads the current process environment. Export the key or provide it inline:

```bash
export OPENAI_API_KEY=...
go run ./cmd/yotta-models refresh
```

Keys stored only in `~/.yottacode/.env` are not automatically loaded by the maintainer refresh command.

### A new OpenAI or xAI model is missing

The vendor may return the model while yottacode's chat-model filter excludes its new name. Inspect:

```text
cmd/yotta-models/fetch_openai.go
cmd/yotta-models/fetch_xai.go
```

Update the filter with a test, then regenerate the catalog.

### OAuth models are missing

For ChatGPT OAuth, rerun:

```bash
yottacode openai-auth login
```

For Copilot, rerun:

```bash
yottacode copilot-auth models
```

OAuth model availability is account-specific and should not be added manually to the embedded API-provider catalog.
