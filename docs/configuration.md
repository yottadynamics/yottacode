# Configuration

`yottacode` does not ship with built-in defaults for the required provider
settings. If `--model` or `--base-url` is missing, startup fails immediately
with a clear error.

## Flags And Environment Variables

Every flag below works for both `yottacode` and `yottacode run`.
The same provider flags also apply to `yottacode doctor`.

| Flag | Env var | Required | Notes |
|---|---|---|---|
| `--model`, `-m` | `YOTTACODE_MODEL` | yes | Provider-specific model id (run `/model list` to see what your account allows) |
| `--base-url` | `YOTTACODE_BASE_URL` | yes | OpenAI-compatible base URL such as `http://localhost:11434/v1` or `https://api.openai.com/v1` |
| `--api-key` | `YOTTACODE_API_KEY` | no | Bearer token for authenticated providers |
| `--provider` | `YOTTACODE_PROVIDER` | no | Provider profile name or provider kind hint |
| `--reasoning-effort` | `YOTTACODE_REASONING_EFFORT` | no | Reasoning effort for providers that support it: `low`, `medium`, or `high` (unset = provider default). Applies to OpenAI, Anthropic, Gemini, and xAI via each one's native knob — see [providers.md](providers.md#reasoning-effort). Change it mid-session with [`/effort`](tui-slash-commands.md). |
| `--enable-web-search` | `YOTTACODE_ENABLE_WEB_SEARCH` | no | Enable provider-native web search when supported |
| `--disable-web-search` | `YOTTACODE_DISABLE_WEB_SEARCH` | no | Disable provider-native web search even when OpenAI/xAI would enable it by default |
| `--enable-x-search` | `YOTTACODE_ENABLE_X_SEARCH` | no | Enable xAI `x_search` when supported (xAI enables it by default; kept for explicit opt-in on older configs) |
| `--enable-code-interpreter` | `YOTTACODE_ENABLE_CODE_INTERPRETER` | no | Enable provider-native code interpreter when supported |
| `--search-allowed-domains` | `YOTTACODE_SEARCH_ALLOWED_DOMAINS` | no | Comma-separated allowlist for provider-native web search |
| `--search-excluded-domains` | `YOTTACODE_SEARCH_EXCLUDED_DOMAINS` | no | Comma-separated blocklist for provider-native web search |
| `--x-search-allowed-handles` | `YOTTACODE_X_SEARCH_ALLOWED_HANDLES` | no | Comma-separated X handle allowlist for xAI `x_search` |
| `--x-search-excluded-handles` | `YOTTACODE_X_SEARCH_EXCLUDED_HANDLES` | no | Comma-separated X handle blocklist for xAI `x_search` |
| `--x-search-from-date` | `YOTTACODE_X_SEARCH_FROM_DATE` | no | Inclusive lower bound for xAI `x_search` in `YYYY-MM-DD` form |
| `--x-search-to-date` | `YOTTACODE_X_SEARCH_TO_DATE` | no | Inclusive upper bound for xAI `x_search` in `YYYY-MM-DD` form |
| `--system` | — | no | Override the default system prompt |
| `--resume` | — | no | Resume a session by id or name |
| `--continue` / `-c` | — | no | Resume the most recent session whose cwd matches the current directory. Mirrors Claude Code's `--continue`. Mutually exclusive with `--resume`. |
| `--yolo` | — | no | DANGEROUS: auto-approve every tool call without prompting and raise the iteration cap to a large finite bound (`deny` rules in `permissions.json` still apply). Mirrors Claude Code's flag. Also toggleable mid-session with `/yolo` — restart without the flag, or run `/yolo` again, to recover. |
| `--max-iterations` | — | no | Tool-call cap per turn; defaults to `128`. Auto mode raises the effective cap to 4× (512). `--yolo` raises it to `max-iterations × 20` (2560 by default, minimum 1000). |
| `--allow-paths` | `YOTTACODE_ALLOW_PATHS` | no | Comma-separated extra write roots in addition to the current working directory |
| `--permission-mode` | — | no | Startup permission mode: `default` (no startup mode), `plan` (read-only research; describe the task as your first message), or `auto` (edits auto-allow; bash & commits still prompt). Mirrors Claude Code's `--permission-mode`. No-op for `yottacode run`. |
| `--plan-resume` | — | no | Resume an existing plan by slug or substring (matched against `~/.yottacode/plans/`, newest-first). Implies `--permission-mode plan`. No-op for `yottacode run`. |
| — | `YOTTACODE_NO_UPDATE_CHECK` | no | Set to `1` to disable the once-a-day GitHub release check on TUI startup. |

Precedence is:

1. Explicit flags
2. Environment variables
3. Matching provider profile in `~/.yottacode/config.toml`
4. Error for missing required values

Resolution lives in [`internal/cli/options.go`](../internal/cli/options.go).

### Provider request headers

A provider profile can attach non-secret metadata to supported upstream HTTP requests:

```toml
[[providers]]
name = "gateway"
kind = "openai-compatible"
base_url = "https://gateway.example/v1"
api_key_env = "GATEWAY_API_KEY"

  [providers.headers]
  "X-Project-Id" = "engineering"
```

Header names must use valid HTTP token characters, and values cannot contain control characters such as CR or LF. Header values are stored in plaintext in `config.toml`. Do not put API keys, tokens, or other secrets in this map; keep credentials in the environment through `api_key_env`. OpenAI-family and Ollama chat requests, active diagnostics, live model discovery, and Ollama context discovery consume the map. Provider families with different HTTP/auth clients retain the configuration but warn that the headers are ignored.

## Examples

```bash
# Local Ollama (no API key) — flags form
yottacode --provider ollama --model <your-model-id> --base-url http://localhost:11434/v1

# Same thing through env vars
export YOTTACODE_PROVIDER=ollama
export YOTTACODE_MODEL=<your-model-id>
export YOTTACODE_BASE_URL=http://localhost:11434/v1
yottacode

# OpenAI API key
export YOTTACODE_PROVIDER=openai
export YOTTACODE_MODEL=<your-model-id>
export YOTTACODE_BASE_URL=https://api.openai.com/v1
export YOTTACODE_API_KEY=sk-...
yottacode

# ChatGPT OAuth (first run: yottacode openai-auth login)
export YOTTACODE_PROVIDER=openai-auth
export YOTTACODE_MODEL=<your-model-id>     # /model list shows what your account allows
export YOTTACODE_BASE_URL=https://chatgpt.com/backend-api/codex
yottacode

# GitHub Copilot (first run: yottacode copilot-auth login)
export YOTTACODE_PROVIDER=copilot
export YOTTACODE_MODEL=claude-haiku-4.5
export YOTTACODE_BASE_URL=https://api.githubcopilot.com
yottacode

# Anthropic
export YOTTACODE_PROVIDER=anthropic
export YOTTACODE_MODEL=<your-model-id>
export YOTTACODE_BASE_URL=https://api.anthropic.com
export YOTTACODE_API_KEY=sk-ant-...
yottacode

# Claude on Google Vertex AI (first run: gcloud auth application-default login)
# No API key — Application Default Credentials mint a fresh token per request.
export YOTTACODE_PROVIDER=vertex-anthropic
export YOTTACODE_MODEL=claude-sonnet-4-5@20250929   # Vertex needs the @version suffix
export YOTTACODE_BASE_URL=https://aiplatform.googleapis.com/v1/projects/<your-project>/locations/global
yottacode

# Gemini on Google Vertex AI (same credentials, different surface)
export YOTTACODE_PROVIDER=vertex
export YOTTACODE_MODEL=google/gemini-2.5-pro        # publisher-namespaced on the shim
export YOTTACODE_BASE_URL=https://us-central1-aiplatform.googleapis.com/v1/projects/<your-project>/locations/us-central1/endpoints/openapi
yottacode

# xAI with default web_search + x_search
export YOTTACODE_PROVIDER=xai
export YOTTACODE_MODEL=<your-model-id>
export YOTTACODE_BASE_URL=https://api.x.ai/v1
export YOTTACODE_API_KEY=xai-...
export YOTTACODE_SEARCH_ALLOWED_DOMAINS=docs.x.ai,arxiv.org
export YOTTACODE_X_SEARCH_ALLOWED_HANDLES=xai
yottacode

# Opt out of default hosted web search
export YOTTACODE_DISABLE_WEB_SEARCH=1
yottacode

# Allow writes into sibling repos too
export YOTTACODE_ALLOW_PATHS=/home/me/shared-configs,/home/me/other-repo
yottacode
```

## Isolation

There is no *in-process* sandbox, and there will not be one — yottacode
keeps its core small and does not ship bwrap/firejail/landlock backends.
By default `run_bash` and every other tool run directly on the host, with
approval plus a hardline blocklist as the only guardrails.

Two ways to add real isolation, at different granularities:

- **Run yottacode itself inside a container or devcontainer** — protects
  every tool (not just shell commands), portable across host distros, but
  all-or-nothing and external to the binary.
- **The command sandbox** (`[sandbox] backend = "podman"`) — yottacode
  itself keeps running on the host, but `run_bash`, `run_tests`, and document
  subprocess paths execute inside lazy rootless Podman profile containers with
  a host-networked sandbox (temporarily, until egress allowlists land) and
  project-dir-only mounts. See [sandbox.md](sandbox.md).

## Provider Diagnostics

At startup, `yottacode` resolves a provider profile from the configured
endpoint, model, and feature flags. That profile drives:

- adapter routing (`chat.completions` vs Responses API)
- which provider-native tools are actually enabled
- static diagnostics shown in the startup card, footer, and `/provider`

Examples of diagnostics:

- unsupported built-in tool flags on the selected provider
- `x_search` filters used on a non-xAI endpoint
- empty API keys for remote providers
- suspicious provider/model mismatches such as `grok-*` on `openai`
- provider headers configured for an adapter family that cannot consume them

Use `/provider` to inspect the resolved static state, or `/doctor` to run an
active `/models` probe against the configured endpoint.

### Default Hosted Web Search

`yottacode` enables provider-native `web_search` by default for:

- OpenAI
- xAI

That default can be disabled with `--disable-web-search` or
`YOTTACODE_DISABLE_WEB_SEARCH=1`. xAI also enables provider-native
`x_search` by default so Grok can search X posts, users, and threads; use the
`YOTTACODE_X_SEARCH_*` filters below to narrow that surface.

For Ollama and generic OpenAI-compatible endpoints, hosted provider tools stay
off by default. Those models can use the local `fetch_url` tool instead.

For shell and CI usage:

```bash
yottacode doctor
yottacode doctor --json
```

`yottacode doctor` exits non-zero when blocking issues are found. Its text output is a grep-friendly report with a top-level `Summary:` and consistent `Provider:`, `GitHub:`, `LSP Code Intelligence:`, `Media Editing:`, and `Sandbox:` sections. Warnings are non-blocking and show as `status: warning`; intentional skips such as `--no-github` show as `status: skipped`. Provider model lists are bounded in text output with a count plus a short sample. `--json` emits a stable machine-readable payload.

### `doctor --json` shape

Top-level fields:

- `profile`
- `base_url`
- `model`
- `http_status`
- `endpoint_reachable`
- `auth_ok`
- `model_visible`
- `available_models`
- `issues`
- `warnings`
- `summary`
- `provider_section`
- `github`
- `lsp_code_intelligence`
- `media_editing`
- `sandbox`

The nested `summary`, `provider_section`, `github`, `lsp_code_intelligence`, `media_editing`, and `sandbox` objects are additive. Existing scripts that read provider fields such as `endpoint_reachable`, `auth_ok`, `model_visible`, `issues`, and `warnings` from the top level keep working.

The nested `profile` object includes:

- `provider`
- `uses_responses_api`
- `supports_reasoning`
- `supports_web_search`
- `supports_x_search`
- `supports_code_interpreter`
- `enabled_builtin_tools`
- `issues`
- `warnings`

Example:

```json
{
  "profile": {
    "provider": "openai",
    "uses_responses_api": true,
    "supports_reasoning": true,
    "supports_web_search": true,
    "supports_x_search": false,
    "supports_code_interpreter": true,
    "enabled_builtin_tools": ["web_search"],
    "warnings": ["API key is empty for a remote provider"]
  },
  "base_url": "https://api.openai.com/v1",
  "model": "<your-model-id>",
  "http_status": 200,
  "endpoint_reachable": true,
  "auth_ok": true,
  "model_visible": true,
  "available_models": ["<model-a>", "<model-b>"],
  "warnings": ["API key is empty for a remote provider"]
}
```

## On-Disk State

Most state lives under `~/.yottacode/`:

```text
~/.yottacode/
  auth/openai-auth.json          ChatGPT OAuth token store (0600; denied to model tools)
  auth/openai-auth-models.json   per-account `openai-auth` model scan (0600)
  auth/copilot.json              GitHub Copilot OAuth token store (0600; denied to model tools)
  auth/copilot-models.json       per-account `copilot` model cache (0600)
  sessions/<id>.json             saved conversations
  checkpoints/<session>/         /checkpoints + Esc Esc snapshot store
  index.sqlite                   FTS5 index for /recall
  USER.md                        optional global user memory (human-only)
  memory/user/<name>.md          agent-managed user-scope memories
  memory/user/MEMORY.md          auto-generated index of user-scope memories
  memory/projects/<slug>/        agent-managed project-scope memories (per-user);
                                 subagent run transcripts nest in subagents/
  config.toml                    tunables (context watermarks, retrieval, memory, checkpoints)
```

### Commit and PR attribution

Commits and pull-request descriptions drafted through yottacode carry honest,
default-on attribution. Commit messages end with GitHub's standard co-author
trailer, using the ID-based noreply address associated with the public
[`yottacode-agent`](https://github.com/yottacode-agent) account:

```text
Co-authored-by: yottacode <325888353+yottacode-agent@users.noreply.github.com>
```

Created and updated PR descriptions end with:

```markdown
---
Drafted with [yottacode](https://yottacode.ai)
```

Repeated PR updates do not duplicate an exact footer already present as the
final block. Disable both attribution surfaces globally, or replace only the
commit trailer, in `~/.yottacode/config.toml`:

```toml
[attribution]
disabled = true
# trailer = "Co-authored-by: my-agent <noreply@example.com>"
```

An absent block means enabled. `trailer` is used verbatim for commits only; the
PR footer remains the standard human-readable yottacode link. Changes apply on
the next session start.

### Context watermarks

The `[context]` block controls how aggressively yottacode reacts as the active model's context window fills:

```toml
[context]
warn_threshold = 0.65
                         # status-bar warning + reminder

auto_threshold = 0.85
                         # turn-boundary auto-summarize; 1.0 disables

compaction_target_ratio = 0.35
                         # recent-tail share retained after mid-turn compaction

default_window = 128000
                         # fallback tokens for unknown models
```

`auto_threshold` runs between turns and writes a pre-summary snapshot before replacing old conversation with a summary. A second, earlier safety net runs *inside* a long busy turn, at clean loop boundaries after tool results have landed and before the next model request, so long-running tool loops compact before hitting a provider hard limit rather than waiting for post-turn recovery. Unlike every other value in this block, its trigger fraction is **not configurable** — it's derived automatically from `auto_threshold` (kept a fixed margin below it, so it always fires first) with a hard absolute-token floor enforced underneath regardless of the derived fraction. This is deliberate: the right fraction depends on how accurate the model's resolved context window actually is — some backends enforce well under their advertised limit — and on tool-schema overhead, which scales with the registered toolset, not the model. Neither is something a user can see or reliably hand-pick, so it isn't exposed as a knob. Setting `auto_threshold = 1.0` disables both the turn-boundary summarizer and this derived in-loop safety net. If a provider still rejects a request for context length before any assistant content streams, yottacode force-compacts once and retries. Interactive mid-turn compaction also writes a `~/.yottacode/sessions/<id>-pre-summary-*.json` snapshot before rewriting history.

Mid-turn compaction works in stages, cheapest first. When the trigger fires it first **prunes stale tool output**: results older than the newest ~40k tokens of tool output, and `read_file` results made redundant by a later read of the same lines (an identical window, or a later unbounded read from the start; reads of *different* line ranges are never treated as superseded), are replaced in place with `[Output pruned: <tool> - N tokens]` (call/result pairing is kept). Error results and `Skill`/plan/todo output are never pruned. Pruning only happens when it saves at least ~20k tokens, and if it brings the request to 80% of the trigger or below, no summary call is made (the transcript shows `pruned`). Otherwise the older history is summarized. Repeated compactions are **iterative**: the previous progress note is handed to the summarizer as `<previous-summary>` and replaced, not stacked, and the summarizer sees each tool call's arguments (truncated). The note ends with a deterministic `<files>` block (up to 20 files, modified first, labelled `Read` / `Write` / `RW`) built from the dropped read/edit/write tool calls and merged across compactions. These behaviors are not configurable. The same engine (`internal/compaction`) backs the turn-boundary `/summarize` and auto-summarize, so both paths produce one **six-section summary** (Goal and progress, Decisions made, Code changes, Open questions, Preferences expressed, Next step) followed by the `<files>` block, and both update the previous summary instead of summarizing a summary. Auto-summarize also tries pruning first: if blanking stale tool output alone brings the context to 80% of `auto_threshold`, the whole conversation is kept and no summary call is made (the transcript shows `pruned stale tool output`). An explicit `/summarize` always summarizes. The retained tail never opens on a tool result: the cut snaps *back* to the assistant message that issued the call, keeping that whole round (it can overshoot the tail budget by one round, which is then capped). When the user request that started the current work falls in the summarized part of a long tool loop, it is kept **verbatim** in a `<latest-request>` block on the task message (capped at 8,000 characters) rather than surviving only as a summary; later compactions replace it. Trigger accuracy is **self-calibrating**: after every response the loop compares the provider-reported prompt size (input + cache read + cache write) with its own chars/4 estimate and keeps a smoothed correction ratio (clamped to 0.5x–2x, ignored for prompts under ~4k tokens). The trigger, the retained-tail budget and the context-usage figure are scaled by it, so a model whose tokenizer is denser than the estimate compacts earlier and one that is lighter doesn't compact needlessly. If summarizing fails, no summarizer is available, or it could not bring the request under the trigger anyway, whatever pruning and tail-capping already achieved is kept and the transcript shows `summary skipped: <reason>`; if nothing at all could be reduced, a single warning is shown (not one per iteration) until the context drops back under the trigger.

Use `/context` in the TUI to inspect the active state: resolved model window, effective thresholds, tool-schema overhead, largest context buckets, compaction enabled/disabled reason, and the latest summarize/compaction outcome. The memory breakdown shows only files attributed in the current composed system prompt (including retrieved bodies), not the memory inventory on disk. Compaction diagnostics include the full system prompt, even though memory is displayed separately.

`compaction_target_ratio` controls how much of the active window is kept verbatim as the recent tail after mid-turn compaction; the rest is reserved for the system prompt, original task, compacted progress note, tool schemas, and the next model response. When the configured ratio would leave no room once that fixed overhead is accounted for, it's shrunk automatically (down to a floor) rather than disabling compaction outright. `/recall` indexes the compacted session slice, not compacted-away messages; the pre-summary snapshot is the recovery record for full history.

### Checkpoints retention

`/checkpoints` and `Esc Esc` capture a per-prompt snapshot under `~/.yottacode/checkpoints/`. By default, snapshots expire 30 days after creation; the sweep runs opportunistically when a session opens. Override the window in `~/.yottacode/config.toml`:

```toml
[checkpoints]
retention_days = 30   # set to 0 to fall back to the 30-day default; smaller values prune more aggressively
```

See [`tui-slash-commands.md`](tui-slash-commands.md#checkpoints---checkpoints--esc-esc) for the full feature.

### Browser profile

The experimental `browser_*` tools use a fresh throwaway Chrome profile per session. Opt in to keep logins and cookies across sessions:

```toml
[browser]
persistent_profile = false   # true keeps one profile in ~/.yottacode/browser-profile (or $YOTTACODE_HOME); cleared only by /browser clear
```

See [`browser.md`](browser.md#persistent-profile-opt-in).

### Final memory turn on quit

A graceful exit (`/quit` or `Ctrl+D` while idle) runs one last agent turn prompting the model to persist durable learnings via `memory_save` before the session context is gone. The turn renders in the transcript like any other; `Esc` or `Ctrl+C` skips it and completes the quit, and `Ctrl+C` as the quit gesture itself always exits immediately. A session with no turns started this launch quits instantly. Disable for always-instant exits:

```toml
[memory]
final_turn_on_quit = false
```

### Periodic capture reminder

Every Nth user message carries a mid-session reminder to persist anything durable the model hasn't saved yet. It covers the sessions the other reinforcement points miss: those that never reach the auto-summarize watermark, and those ended with `Ctrl+C` (which never runs the final turn above). It is appended to a message you were sending anyway — not an extra turn, and not a per-turn nudge — and it stands down when a pre-compaction reminder is already pending.

```toml
[memory]
capture_reminder_every_turns = 6   # 0 disables
```

See [`memory.md`](memory.md#proactive-saving--reinforcement-points) for the other proactive-save reinforcement points.

### Theme

`/theme` switches the TUI color palette and persists the choice. Pin a non-default theme in `~/.yottacode/config.toml`:

```toml
[theme]
name = "catppuccin"
# one of: terminal, catppuccin, dimmed, gruvbox, high-contrast,
#         low-contrast, no-color, nord, one-dark, solarized-dark,
#         tokyo-night
```

Omit the section to ride the default (`terminal`). Unknown names are rejected at load time — see [themes.md](themes.md) for the full palette catalog.

Per-repo state lives under `<repo>/.yottacode/`:

```text
<repo>/.yottacode/
  YOTTACODE.md                  optional per-repo project memory
  permissions.json               committable project-shared permission rules
  permissions.local.json         gitignored personal additions
```

An optional machine-wide administrator policy is read from:

```text
/etc/yottacode/permissions.json
```

The system policy is never created or modified by yottacode. Automatic permission decisions write only to the project-local `permissions.local.json`. All loaded rules use `deny > ask > allow > session allow > normal approval` precedence.
See [`memory.md`](memory.md) for how the agent-managed memory layer
works and how to inspect or prune it.

`USER.md`, `YOTTACODE.md`, and both `permissions*.json` files are safe to
edit directly — opening either memory file via `/memory` (yottacode
suspends to `vim`) reloads on exit, and opening `/permissions` reloads
both permission files from disk before showing paths or policy warnings.
Session files and the FTS index are application-managed.

`USER.md` is in the agent's write-deny list (global preferences are
out of scope for a project-scoped agent to curate). `YOTTACODE.md` is
**not** in the deny list: the agent updates it through `edit_file` /
`write_file` with the standard approval modal gating each change. To
make `YOTTACODE.md` human-only on a specific project, add a deny rule
to `<repo>/.yottacode/permissions.json`:

```json
{ "permissions": { "deny": ["Edit(.yottacode/YOTTACODE.md)", "Write(.yottacode/YOTTACODE.md)"] } }
```

Add `**/.yottacode/permissions.local.json` to your `.gitignore` so
personal allow rules don't leak into the team-shared file.

A missing, empty, or whitespace-only `permissions.json` /
`permissions.local.json` is treated as "no rules" — yottacode no longer
fails to start when either file exists but has no content. Opening
either path from `/permissions` seeds the file with the full
`{allow, ask, deny}` skeleton before vim launches, so you always edit a
fully-shaped file instead of an empty buffer. Files that already have
content are never overwritten.

### Rule Prefixes

Each rule has the shape `<Tool>(<pattern>)`. Supported tool prefixes:

| Prefix | Applies to | Pattern matches against |
|---|---|---|
| `Bash` | `run_bash` | Full shell command text |
| `Read` | `read_file`, `read_many_files` | cwd-relative path (doublestar) |
| `Write` | `write_file` | cwd-relative path (doublestar) |
| `Edit` | `edit_file`, `apply_diff` | cwd-relative path (doublestar) |
| `Mkdir` | `mkdir` | cwd-relative path (doublestar) |
| `Copy` / `Move` / `Delete` | the same-named tools | path or `src -> dst` (string) |
| `List` | `list_dir`, `list_project_structure` | cwd-relative path (doublestar) |
| `Glob` / `Grep` | the same-named tools | pattern string |
| `Fetch` | `fetch_url` | URL (string) |
| `Media` | `media_probe`, `media_analyze`, `media_render` | action plus path, e.g. `probe raw/demo.mp4` or `render out/demo.mp4` |
| `Git` | unified `git` + discrete `git_*` helpers | joined args (string) |
| `Github` | native GitHub PR/issue workflow tools (`pr_*`, `issue_*`) | canonical verb name (string) |
| `Memory` | `memory_save` / `memory_forget` | `op scope:name` (string) |
| `Tests` / `Rollback` | the same-named tools | empty descriptor (binary allow/deny) |
| `Browser` | the approval-gated `browser_*` tools | the verb (`inspect`, `click`, `type`, `screenshot`, `hotkey`, `scroll`, `handoff`, `upload`, `download`, `console_logs`, `network_requests`), or `navigate <host>` for `browser_navigate` (exact host, lowercase, no port) |

`Github(...)` descriptors are the canonical verb name extracted from
the tool name (independent of the resource-first tool naming so the
roadmap's `Github(read_*)` style works):

| Tool | Verb |
|---|---|
| `pr_context` | `read_pr_context` |
| `pr_read` | `read_pr` |
| `pr_review_context` | `read_pr_review_context` |
| `pr_watch_checks` | `read_pr_checks` |
| `pr_create` | `create_pr` |
| `pr_update` | `update_pr` |
| `pr_add_comment` | `add_pr_comment` |
| `issue_context` | `read_issue_context` |
| `issue_read` | `read_issue` |
| `issue_list` | `list_open_issues` |
| `issue_create` | `create_issue` |

Wildcards work as in any other rule, so:

- `Github(read_*)` covers every read/context verb
- `Github(*_pr)` covers every PR-targeting verb
- `Github(*)` is the catch-all (use sparingly — `Allow` it and writes auto-approve)

Owner/repo scoping (`Github(create_pr owner/repo)`) is not yet
implemented — every call currently resolves against the cwd's git
remote. The roadmap tracks per-repo scoping for the cloud bot work
(SaaS Phase 2).

### Starter Rule Set

The default skeleton ships with empty arrays — yottacode is unopinionated
about which rules a project wants. The set below is a curated starting
point you can paste into `<repo>/.yottacode/permissions.json` and prune
to taste. Decision precedence is `Deny > Ask > Allow > Default`, so the
`deny` block always wins even if a broader `allow` is added later.

```json
{
  "permissions": {
    "allow": [
      "Bash(git status)",
      "Bash(git status *)",
      "Bash(git diff)",
      "Bash(git diff *)",
      "Bash(git log)",
      "Bash(git log *)",
      "Bash(git show *)",
      "Bash(git branch)",
      "Bash(git branch -*)",
      "Bash(git remote -v)",
      "Bash(ls)",
      "Bash(ls *)",
      "Bash(pwd)",
      "Bash(echo *)",
      "Bash(which *)",
      "Bash(head *)",
      "Bash(tail *)",
      "Bash(wc *)",
      "Github(read_*)",
      "Github(list_open_issues)"
    ],
    "ask": [
      "Bash(git push *)",
      "Bash(git reset --hard *)",
      "Bash(git rebase *)",
      "Bash(gh pr create *)",
      "Bash(gh pr merge *)",
      "Bash(gh pr close *)",
      "Bash(gh issue create *)",
      "Github(create_pr)",
      "Github(create_issue)",
      "Github(update_pr)",
      "Github(add_pr_comment)",
      "Bash(gh release *)",
      "Bash(npm publish*)",
      "Bash(cargo publish*)",
      "Bash(docker push *)",
      "Read(**/.env)",
      "Read(**/.env.*)",
      "Read(**/*.pem)",
      "Read(**/id_rsa)",
      "Read(**/credentials*)"
    ],
    "deny": [
      "Bash(rm -rf /*)",
      "Bash(rm -rf ~*)",
      "Bash(sudo rm -rf *)",
      "Bash(curl * | sh)",
      "Bash(curl * | bash)",
      "Bash(wget * | sh)",
      "Bash(wget * | bash)",
      "Bash(* | sudo sh)",
      "Bash(* | sudo bash)",
      "Bash(dd if=* of=/dev/*)",
      "Bash(mkfs.*)",
      "Bash(chmod -R 777 /)",
      "Bash(chmod -R 777 /*)",
      "Edit(/etc/**)",
      "Edit(/usr/**)",
      "Edit(/bin/**)",
      "Edit(/sbin/**)",
      "Edit(/boot/**)",
      "Write(/etc/**)",
      "Write(/usr/**)",
      "Delete(/etc/**)",
      "Delete(/usr/**)"
    ]
  }
}
```

Pattern semantics that catch new authors out:

- `*` matches the empty sequence too, so `Bash(rm -rf /*)` covers both
  `rm -rf /` and `rm -rf /home/user` with one rule — you don't need a
  separate `rm -rf /` entry.
- The space before `*` is literal: `Bash(git status *)` matches
  `git status -s` but not the bare `git status`. Add both forms when
  you want to cover the command with and without arguments.
- Path-typed rules (`Read`, `Write`, `Edit`, `Delete`, …) use
  doublestar; `Read(**/.env)` matches both top-level `.env` and nested
  `services/api/.env`.

Personal additions go in `permissions.local.json` (gitignored). A
common starter for a Go project:

```json
{
  "permissions": {
    "allow": [
      "Bash(go *)",
      "Bash(make *)",
      "Bash(gofmt *)",
      "Bash(goimports *)"
    ],
    "ask": [],
    "deny": []
  }
}
```

## MCP servers

yottacode is a client for Anthropic's Model Context Protocol. Each `[[mcp_servers]]` block in `~/.yottacode/config.toml` launches a server at session start (stdio subprocess, streamable HTTP, or SSE) and registers its tools under the `mcp/<name>/<tool>` namespace. A separate `[mcp]` block sets global policy: how much yottacode trusts server-declared annotations, and bounds on call time and result size.

```toml
[[mcp_servers]]
name    = "filesystem"
command = "npx"
args    = ["-y", "@modelcontextprotocol/server-filesystem", "/home/me/workspace"]

[[mcp_servers]]
name     = "github"
command  = "npx"
args     = ["-y", "@modelcontextprotocol/server-github"]
env      = { GITHUB_PERSONAL_ACCESS_TOKEN = "$GITHUB_PAT" }

[mcp]
approval_mode        = "ask"
call_timeout_seconds  = 60
max_result_bytes      = 262144
```

`env` values support `$VAR` substitution from yottacode's process environment so secrets stay out of the config file. See [`mcp.md`](mcp.md) for the full reference, including transports, the `[mcp]` policy block, permission rules (`MCP(...)`), the `/mcp` slash command, and a curated server list.

## Subagents

The `[subagents]` block bounds cumulative subagent spend AND concurrency
per session — a backstop against an enthusiastic (or adversarial) prompt
fanning out unbounded child loops on your API key.

```toml
[subagents]
session_token_budget    = 8000000   # estimated tokens; default 8M
max_concurrent_subagents = 8        # concurrent running subagents; default 8
```

`session_token_budget` is in **estimated** tokens (the same
4-chars-per-token heuristic the status bar uses), counted across every
finished subagent in the session. Once the budget is exhausted, new
spawns return a recoverable error to the model instead of running. The
cap is always on: values `<= 0` fall back to the 8M default rather
than disabling it — a deliberate floor, since the budget exists
precisely for sessions nobody is watching. Completed spend is counted,
so one in-flight wave can overshoot by at most the concurrency cap.

`max_concurrent_subagents` bounds how many subagents — standalone
`Agent`-tool spawns and `dispatch` workers together, foreground and
background alike — may be running at once. They share one cap because
they contend for the same resource: concurrent provider streams (and,
with the [command sandbox](sandbox.md) enabled, concurrent containers).
The default of 8 is conservative; raise it if your API rate-limit tier
and machine can support more concurrent work, lower it if either is
tighter. Values `<= 0` fall back to the default rather than disabling
the cap. This does NOT change how many subtasks a single `dispatch`
call may request in one decomposition (see
[dispatch.md](dispatch.md#limits--notes)) — that stays fixed
independently of this session-wide total.

### Dispatch

```toml
[dispatch]
max_workers = 4   # subtasks per dispatch call; default and ceiling 8
```

`max_workers` lowers how many subtasks one `dispatch` call may request.
It can only reduce the built-in ceiling of 8, never raise it; values
`<= 0` use the ceiling. The session-wide concurrency cap above still
applies. `dispatch` itself remains behind the `dispatch` experimental
flag. Concurrent `integrate` calls are serialized (one at a time).

See [subagents.md](subagents.md) for the agent types, background
dispatch, and `notify_on_done` wake semantics these bounds guard.

## Media (video/audio tools)

The `[media]` block bounds the `ffmpeg`/`ffprobe` subprocesses launched by
`media_analyze`, `media_render`, and `media_compose` — real CPU-bound work
on your machine, not sandboxed or metered by default.

```toml
[media]
max_threads = 2              # ffmpeg decode/filter/encode thread cap; default 2
render_timeout_seconds = 1800 # per-invocation wall-clock timeout; default 30 min
```

`max_threads` bounds `-threads`/`-filter_threads`/`-filter_complex_threads`
so one render can't unilaterally claim every core on the host. Every
ffmpeg/ffprobe child process also runs at a lowered OS scheduling
priority (best-effort, silently skipped if the OS refuses it) so it
yields to your desktop compositor and other interactive work under
contention. `render_timeout_seconds` bounds a single invocation so a
malformed filter graph or unexpectedly huge input can't hang a tool call
indefinitely. Values `<= 0` fall back to the defaults above. See
[video-tools.md](video-tools.md#resource-usage).

## Model routing

The `[router]` block hosts two independent, opt-in features.

**Cache-safe role routing** assigns isolated work to an advisor/implementer pair:

```toml
[router]
  mode              = "auto"                          # off | manual | auto (default off)
  advisor_model     = "anthropic:claude-opus-4-6"     # planning/design/reasoning
  implementer_model = "anthropic:claude-haiku-4-5"    # fast coding/subagents/summarization
```

- `mode = "off"` (or absent) — disabled; fully backward compatible.
- `mode = "manual"` — only routes subagents that declare an explicit `model:`.
- `mode = "auto"` — starts the session and `/plan` on `advisor_model`, switches auto-mode work and delegated subagents to `implementer_model`, and routes summarization to `implementer_model` (an explicit `model:` on an agent overrides this).

In `auto` mode, top-level turns driven by `implementer_model` can call
`consult_advisor` for bounded no-tools guidance from `advisor_model`. Advisor
turns, including plan mode, do not expose that tool.

`advisor_model` / `implementer_model` are required when `mode` is not
`off` and use the `"<provider>"` or `"<provider>:<model>"` grammar; the
model must exist in that provider's `models`. Legacy `smart_model` and
`fast_model` still load as aliases for advisor and implementer, but new
writes use the role-named keys. Reasoning effort stays session-wide:
use `/effort` (or `--reasoning-effort`) rather than per-role fields.
These keys can also be set from the TUI with the **`/advisor`** picker,
which persists them here.

Either slot can be a **failover chain** via the plural form
`advisor_models` / `implementer_models = ["<primary>", "<fallback>", …]`, which
fails over primary → fallbacks in written order (sharing the health
knobs; `policy` orders the multi-provider candidates router only) when
the primary errors before producing output. A slot uses the singular or
the plural form, not both. See
[`models.md`](models.md#cache-safe-task-routing) for the cost
rationale, the auto heuristic, the picker, and failover chains.

**Multi-provider failover** (separate feature, same block) dispatches
each main-thread turn across an ordered candidate list, falling through
on early failure:

```toml
[router]
  enabled                  = true
  policy                   = "fallback-chain"   # fallback-chain | cheap-first
  candidates               = ["anthropic:claude-haiku-4-5", "openai:gpt-4o"]
  health_window_seconds    = 60
  health_failure_threshold = 3
```

The two are orthogonal: `enabled`/`candidates` control failover across
providers; `mode`/`advisor_model`/`implementer_model` control task routing. You
can set either, both, or neither.

## LSP code intelligence

LSP Code Intelligence adds LSP-backed code navigation tools for Go,
TypeScript/JavaScript, Python, and Rust. The tools are registered by default, but
servers start lazily only when semantic code intelligence is requested. yottacode
detects supported files in the workspace and tells the user exactly which server
binary is missing, but it does **not** install language servers automatically.

Install the servers for the languages you use:

- Go: `go install golang.org/x/tools/gopls@latest` and put `$(go env GOPATH)/bin` on `PATH`
- TypeScript/JavaScript: `npm install -g typescript typescript-language-server`
- Python: `npm install -g pyright`
- Rust: install `rust-analyzer` through rustup, your package manager, or upstream docs

Use the `lsp_status` tool in-session to see detected languages, installed/missing
servers, install hints, and session manager stats. Interactive sessions also show
a startup **LSP Code Intelligence** advisory card when supported files are detected
but the matching server is missing; it names the language, explains which semantic
features stay offline, and includes the install command. See [lsp.md](lsp.md) for setup,
troubleshooting, and production-status notes, and [tools.md](tools.md#lsp_status)
for the full tool reference. Use `yottacode doctor` for command-line setup
diagnostics. Customize commands when needed:

```toml
[lsp.servers]
go = ["/nix/store/.../bin/gopls"]
typescript = ["typescript-language-server", "--stdio"]
python = ["pyright-langserver", "--stdio"]
rust = ["rust-analyzer"]
```

## Runtime Reconfiguration

The TUI supports changing the active session configuration without restarting:

- `/model <name>`
- `/provider` (use `/provider use <name>` to swap endpoint + key in one step)
- `/doctor`
- `/permissions` (prints the shared + local rule file paths; edit either file directly)
- `/memory` (edit `USER.md` / `YOTTACODE.md`, browse user-scope and project-scope memories)

These changes apply to the current session only. They do not rewrite your
shell configuration or future launch defaults.
