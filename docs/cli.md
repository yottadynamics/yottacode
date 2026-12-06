# CLI usage

`yottacode` has two primary entry points:

- `yottacode` — launch the interactive TUI
- `yottacode run "<prompt>"` — run one prompt non-interactively

Both use the same agent, tools, provider configuration, memory, and sessions.

## Global provider flags

These work for the TUI and `run` mode.

| Flag | Env var | Required | Purpose |
|---|---|---:|---|
| `--model`, `-m` | `YOTTACODE_MODEL` | yes | Model id to use |
| `--base-url` | `YOTTACODE_BASE_URL` | yes | Provider base URL |
| `--api-key` | `YOTTACODE_API_KEY` | no | Bearer token |
| `--provider` | `YOTTACODE_PROVIDER` | no | Provider override |
| `--reasoning-effort` | `YOTTACODE_REASONING_EFFORT` | no | Reasoning hint: `low`, `medium`, `high` |
| `--enable-web-search` | `YOTTACODE_ENABLE_WEB_SEARCH` | no | Enable hosted web search when supported |
| `--disable-web-search` | `YOTTACODE_DISABLE_WEB_SEARCH` | no | Disable default hosted web search |
| `--enable-x-search` | `YOTTACODE_ENABLE_X_SEARCH` | no | Enable xAI `x_search` |
| `--enable-code-interpreter` | `YOTTACODE_ENABLE_CODE_INTERPRETER` | no | Enable hosted code interpreter when supported |
| `--allow-paths` | `YOTTACODE_ALLOW_PATHS` | no | Extra write roots |
| `--yolo` | — | no | Dangerous: skip approval prompts and raise the iteration cap (yolo mode overlay). Explicit deny rules still apply. Launch-only; use `/yolo` to toggle mid-session. |
| `--max-iterations` | — | no | Tool-call cap per turn; default `128` (auto raises to `512`; `--yolo` raises to `2560` by default) |
| `--permission-mode` | — | no | TUI only — startup mode: `default` \| `plan` \| `auto`. Mirrors Claude Code's `--permission-mode`. |
| `--plan-resume` | — | no | TUI only — resume a saved plan by slug/substring (implies `--permission-mode plan`) |
| `--resume` | — | no | Resume a session by id or name |
| `--continue` / `-c` | — | no | Resume the most recent session in the current directory (mirrors `claude --continue`). Mutually exclusive with `--resume`. |
| — | `YOTTACODE_NO_UPDATE_CHECK` | no | Set to `1` to disable the once-a-day GitHub release check on TUI startup. |

Precedence is flags, then environment variables, then config file where supported, then a clean error for missing required values.

## Interactive TUI

```bash
yottacode
```

The TUI is best for multi-turn coding work. It provides streaming output, slash commands, approval modals, session controls, and inline scrollback.

Fresh sessions open on a keyboard-driven welcome card. Use the shortcut shown at the right edge of each row; the cmdline placeholder invites users to build anything:

- `Ctrl+W` — New worktree
- `Ctrl+R` — Resume session
- `Ctrl+P` — Enter plan mode
- `?` — Help / cheatsheet when input is empty

The welcome card intentionally stays action-only. Runtime state such as model, provider, branch, directory, memory, context, and tool status lives in the cmdline/status bar instead of being duplicated in the card.

Terminal tab/window titles use the compact form `<icon> · yottacode · <branch-or-worktree> · <dir>` so multiple sessions are distinguishable without opening each tab. The first icon is live-updated when the terminal supports title updates:

- `◐` / `◓` / `◑` / `◒` — working; cycles while the agent turn, tool call, or summarizer is active
- `◆` — needs input; an approval, path-trust prompt, or exit decision is waiting
- `↵` — queued input; a follow-up message is waiting to be consumed
- `○` — idle and ready for input

Managed worktree names are shown as `wt:<name>` and take precedence over the branch label.

Useful keys:

- `Enter` — submit
- `Ctrl+J` — insert newline
- `Ctrl+C` — cancel an in-flight turn
- `Ctrl+D` — quit when input is empty
- `?` — show cheatsheet when input is empty
- `/` — open slash-command palette

See [TUI slash commands](tui-slash-commands.md).

## One-shot mode

```bash
yottacode run "summarize this repo"
```

Use `run` for scripts, CI jobs, and shell pipelines. The run-specific output
flags are:

| Flag | Default | Purpose |
|---|---|---|
| `--format text\|json` | `text` | Select answer-only text or one structured stdout object |
| `--json` | off | Append the legacy status receipt to stderr; retained for compatibility |

### Text output

Text mode preserves the existing streamed assistant-content stdout contract, including
its terminating newline. Reasoning and consistently prefixed operational status
lines go to stderr, so redirects remain clean:

```bash
yottacode run "write a changelog entry for the current git diff" > draft.md
```

### Structured JSON output

`--format json` buffers the answer and emits exactly one newline-terminated JSON
object to stdout after the turn:

```bash
yottacode run --format json "triage the failures in test-output.txt" | jq .
```

```json
{
  "content": "The failure starts in...",
  "tool_calls": [
    {"name": "read_file", "summary": "read_file(test-output.txt)"}
  ],
  "usage": {
    "input_tokens": 1240,
    "output_tokens": 380,
    "cache_read_tokens": 900
  },
  "exit_reason": "ok",
  "error": null,
  "session_id": "20260908-143012.123456"
}
```

All six top-level fields are always present. `usage` is the shared
`adapter.Usage` shape; individual zero-value counters are omitted and should be
read as zero. `tool_calls` is an empty array when no yottacode tool ran. Each
summary is the bounded, human-readable call preview and deliberately excludes
full tool results.

Stable `exit_reason` values are:

- `ok` — the turn reached a final answer.
- `error` — the turn failed; `error` contains the message.
- `iter_cap` — the agent exhausted `--max-iterations` before a final answer.

`--format json` does not change process exit behavior. Failed turns still return
a non-zero shell status, while iteration-cap behavior remains unchanged. Capture
the status explicitly when a script needs to parse failed results:

```bash
set +e
yottacode run --format json "inspect the failing build" > result.json
run_status=$?
set -e
jq . result.json
exit "$run_status"
```

Operational progress remains on stderr and never contaminates the JSON stdout
object. Errors that occur before an agent turn starts, such as invalid flags or
missing provider configuration, retain the normal CLI error output because no
run result or session exists yet.

### Legacy `--json` receipt

The older `--json` flag remains compatible: stdout is still answer-only text and
a final receipt is appended to stderr with statuses such as `success`,
`approval_required`, `tests_failed`, or `iteration_cap`. Do not combine it with
`--format json`; new integrations should use the structured stdout contract.

See [the five `yottacode run` recipes](run-recipes.md) for PR descriptions,
codemods, test triage, dependency-audit summaries, and changelog drafting.

## Setup

```bash
yottacode setup
```

Runs the first-run configuration wizard. It can write `~/.yottacode/config.toml` and help configure provider profiles.

## Provider commands

```bash
yottacode provider list
yottacode provider add openai
yottacode provider use openai
yottacode provider remove old-provider
yottacode provider refresh
yottacode provider refresh openai
```

Provider profiles live in `~/.yottacode/config.toml` as `[[providers]]` blocks.

## Model commands

```bash
yottacode model list
yottacode model list --all
yottacode model use <your-model-id>
yottacode model fetch
yottacode model fetch openai
```

`model use` updates the active `default_model` in config. In the TUI, `/model <name>` switches only the running session.

## Diagnostics

```bash
yottacode doctor
yottacode doctor --json
```

`doctor` prints a grep-friendly report with a top-level summary and consistent sections for provider, GitHub, LSP, media, and sandbox checks. It probes the provider `/models` endpoint for reachability, auth status, model visibility, provider capabilities, and bounded model-list samples; GitHub can be skipped with `--no-github`. The JSON form is intended for scripts and keeps the provider fields at the top level for compatibility while adding nested section/status objects.

### Host Go caches

Host `run_tests` and `run_bash` (when they detect a Go command), and Go LSP
servers, use `~/.yottacode/host-go-cache/repo-<hash>/{cache,modcache}`. The
SHA-256 key is based on the absolute, symlink-resolved Git common directory:
linked worktrees share the caches, but separate clones do not. `HOME`, XDG
cache/config/data/state, and `TMPDIR`/`GOTMPDIR` stay under a separate private
`~/.yottacode/host-go-scratch/workspace-<hash>/` keyed by the canonical checkout
root. Host Go disables `GOENV` and inherited `GOCACHEPROG`, puts `GOPLSCACHE`
under scratch, and sets Go's actual telemetry mode to `off` there. Without Git,
both caches are scoped to the canonical workspace path. If the base would be
inside any checkout of the repository, that worktree family uses
`/var/tmp/yottacode-<uid>/` instead. The sandbox mount and your terminal's own
Go caches are unchanged.

A direct Go command, a literal `go -C <dir> ...`, and a simple literal
`cd <dir> && go ...` use the effective checkout's caches. A detected Go call
whose directory can't be determined statically (for example `go -C "$dir"`
or a more complex shell script) uses fresh, unshared temporary caches. This
is not a shell sandbox: Go launched indirectly by arbitrary scripts/build
systems or through computed command names is not intercepted, and commands
can explicitly override the environment.

`yottacode doctor` shows the resolved host paths for the current directory
(`host_go` in JSON). Its LSP check inventories available servers without
starting them; use `lsp_status` in a session to probe initialization. To review the old host-only cache layout, run:

```sh
yottacode go-cache legacy
yottacode go-cache legacy --json
```

The report is always a dry run. It lists legacy build/test and module cache
paths and their separate logical file sizes. It covers the old `host-go`
locations under `~/.yottacode` and `/var/tmp/yottacode-<uid>`, plus the old
Go LSP caches under `/var/tmp/yottacode-<uid>/lsp`. Nothing is migrated or
deleted automatically. After stopping any older yottacode sessions and Go
processes using them, you can manually delete just the exact legacy cache
directories you verified in the report. Deleting a module cache means modules
will need to be downloaded again if that cache is reused.

## ChatGPT OAuth

```bash
yottacode openai-auth login
yottacode openai-auth status
yottacode openai-auth status --json
yottacode openai-auth logout
```

These commands manage the `openai-auth` provider's browser OAuth credentials and account-specific model list.

## GitHub Copilot auth

```bash
yottacode copilot-auth login
yottacode copilot-auth models
yottacode copilot-auth models --raw
yottacode copilot-auth status
yottacode copilot-auth status --json
yottacode copilot-auth logout
```

These commands manage the `copilot` provider's GitHub device-code OAuth credentials and model cache. `login` runs the device code flow and caches available models. `models` lists cached models and marks plan-gated ones with `[upgrade plan]`.

## Sessions

```bash
yottacode sessions list
yottacode sessions list --json
yottacode sessions resume <id-or-name>
yottacode sessions resume <id-or-name> --summarized
yottacode sessions rename <id-or-name> <new-name>
yottacode sessions export <id-or-name>
yottacode sessions export <id-or-name> path.md --force
yottacode sessions export <id-or-name> path.jsonl --force
yottacode sessions prune --older-than 90d                  # dry run: lists what would be deleted
yottacode sessions prune --older-than 90d --yes            # actually delete
yottacode sessions prune --older-than 90d --snapshots-only # only /summarize snapshots
```

Sessions are saved automatically after completed turns in `~/.yottacode/sessions/`. Export paths ending in `.jsonl` write a schema-versioned structured activity log for team audit and debugging; review it before sharing because prompts, tool args/results, paths, command output, and image metadata can contain sensitive local context.

## Memory

```bash
yottacode memory list                              # default scope: project
yottacode memory list --scope user
yottacode memory recall --query "testing preferences"
yottacode memory recall --query "deployment" --scope project --top-k 3 --format json
yottacode memory audit                             # read-only curation report
yottacode memory forget --scope <user|project> <name>
```

Use the TUI `/memory` picker to edit `USER.md` / `YOTTACODE.md` and browse agent-managed memories in `vim`. See [Memory](../memory.md) for the full layout and the `memory_save` / `memory_forget` tools the agent uses to curate this layer.

## Manage Agent Skills

Use `yottacode skills` to install, inspect, check, or update skills without opening a session. Run `yottacode skills --help` for subcommands and `yottacode skills update --help` for update flags. In a session, see [Agent Skills in the TUI](tui-slash-commands.md#agent-skills).

```bash
yottacode skills list
yottacode skills list --scope project --enabled --json
yottacode skills check --project                       # local drift and source-approval status; offline
yottacode skills check --project --remote              # also check recorded sources
yottacode skills update --project --dry-run --diff     # preview tracked project updates
```

`list` is offline and read-only. By default it shows the effective definition for each name: project overrides user, and user overrides bundled, even if the winning definition is disabled. Use `--scope user`, `--scope project`, or `--scope bundled` to see that scope's definitions, including shadowed ones. `--enabled` tests each listed definition against saved activation preferences and its current contents, not live session state. An enabled row in a scope-filtered listing can still be shadowed.

The table shows name, scope, enablement, local lockfile status, and description. For installed skills, `ok` means the files match the lockfile, `modified` means they differ, `untracked` means there's no entry, and `hash-error` means the files couldn't be hashed. This column measures drift, not source approval or activation. `--json` writes inventory records to stdout, including the full description, path, and any shipped scripts. Inventory warnings go to stderr, not into the JSON. If a lockfile can't be read or parsed, status is unknown for that scope; other scopes can still report their status. The plain-text table omits its header when piped.

Set up shell completion with `yottacode completion --help`. For `skills uninstall`, completion suggests user installs by default. Type `--project` before completing the name to see only project installs, including those with the same name as a user install. `show` resolves the effective definition.

`check` and `update` default to user installs; pass `--project` to use the current checkout's installs and lockfile. Add a skill name to target just that skill. `check --remote` compares the recorded source to the lockfile hash independently of local drift. `update --dry-run --diff` instead previews the fetched changes against the current install without writing the skill or lockfile. `--diff` requires `--dry-run`. An apply that reports `unchanged` leaves the installed files, lockfile, and approvals alone, even with `--force`. For preview details, see [Provenance and updates](tui-slash-commands.md#provenance-and-updates).

Project lockfiles use `sha256-git-v1:`. It hashes regular-file paths, exact contents, and the owner execute bit (Git’s `100644` vs. `100755`). It ignores directory modes, empty directories, and group/other execute bits so checkout metadata does not cause drift. It reads the bundle on disk, not the Git index: extra files, including hidden files, count, and checkout filters that change file bytes can still cause drift. User lockfiles and saved on-disk activation approvals use the stricter `sha256-v2:` fingerprint, which also covers empty directories and every execute bit on files and subdirectories. Neither format hashes timestamps or other permission bits. The lockfile and staging directories are beside the bundle, not inside it.

**Migrating old fingerprints:** A `sha256:` entry predates hidden-file and execute-bit coverage; a project `sha256-v2:` entry relies on metadata Git does not preserve. Neither is a clean lockfile baseline for its scope. Verify the source, review its files, and preserve any local edits before explicitly reinstalling with `yottacode skills install <source> --force` (add `--project` for a project install). `update --force` does not migrate old fingerprints. Saved activation approvals based on `sha256-v2:` do not need migration; older approvals based on `sha256:` no longer match. To approve the current copy, review it and run `yottacode skills enable <name>`; you do not need to reinstall just to approve it. The normal auto-enable rules for explicit installs still apply.

**Update results:** `updated` means a replacement was installed; `unchanged` means the fetched fingerprint matched the installed copy; `update-available` is a dry-run result; `skipped-user-modified` means local drift prevented the update. Apply rechecks the install after fetching and again before replacement. Install and update also verify the actual destination-side staging copy against the strict scratch fingerprint before publishing. A mismatch aborts without replacing the bundle or lockfile. `--force` allows overwriting drift already present before the fetch, not a new edit detected during fetch or staging. Without `--force`, newly detected drift is skipped; with `--force`, a detected concurrent change reports `error` and asks you to retry after reviewing the local copy.

`skills update` prints per-skill results and exits nonzero if any row reports `error`, including in a dry run. An ordinary `unchanged` or `skipped-user-modified` result does not cause failure. In a mixed batch, successful updates are not undone because another skill failed.

### Use or update skills in a fresh checkout

The same steps apply to existing project installs made before source and activation approvals were tracked.

- **To use the checked-in copy:** Review it with `yottacode skills show <name>` from the checkout and inspect its scripts and other resources. Then run `yottacode skills enable <name>` for future sessions. You don't need to reinstall or approve a source to use the checked-in files. Activation is saved in `~/.yottacode/config.toml` for the selected definition and, for project skills, this checkout only. A local edit or an update that changes an explicitly approved bundle requires review and re-enablement; a matching lockfile hash does not grant activation.
- **To fetch from its recorded source:** Project lockfiles record provenance, not permission to fetch. `check --project` can report `unapproved-source` even when offline; `check --project --remote` and `update --project` (including `--dry-run`) won't fetch without a matching local approval. Verify the source independently, preserve any local changes you want to keep, then explicitly reinstall with `yottacode skills install --project <source>` (add `--force` to replace the existing copy). The approval is stored under `~/.yottacode/skill-source-approvals/` and binds the canonical checkout, skill name, source type, locator, and resolved target. Trusting the folder or enabling the skill does not grant source approval; `update --force` does not bypass it.

Explicit local-path and `official/<name>` installs normally enable the installed definition. GitHub and direct URL installs (including skills.sh URLs) start disabled, even when replacing the same definition; review the new copy and enable it separately. Project source URLs must not contain user info, a query, or a fragment. Skill downloads reject cross-origin redirects and send `GITHUB_TOKEN` only to the public HTTPS GitHub API origin. Use real directories for a project's `.yottacode/skills/` path, not symlinks.

**Migrating from `[skills] default_on`:** Bare names remain a compatibility fallback for user and bundled skills, not project skills. To migrate, use `show` and `enable` in the directory where the intended definition wins, then remove the migrated name from `default_on` if you no longer want that fallback in other scopes. `show`, `enable`, and `disable` have no scope selector: they resolve the effective definition, and disabling a loaded skill does not turn off every same-named copy. To target a shadowed user or bundled definition, work from a directory where it is effective. If a GitHub/URL project install or update rejects a legacy `default_on` name, remove that name from the legacy list in `~/.yottacode/config.toml` before retrying; disabling the project definition does not clear the bare entry.

## Worktrees

```bash
yottacode --worktree <name>           # start a session in a git worktree
yottacode -w <name>                   # short form
yottacode run --worktree <name>       # one-shot in a worktree
yottacode worktree list               # list active worktrees
yottacode worktree status             # show worktree state
yottacode worktree remove <name>      # remove a worktree
yottacode worktree prune              # clean up stale worktrees
```

See [Worktrees](worktrees.md) for the full workflow and `.worktreeinclude` format.

## GitHub setup

```bash
yottacode setup github                # interactive PAT setup (or use $GITHUB_TOKEN / gh auth)
```

See [GitHub integration](github.md) for the full auth chain and available slash commands.

## Version

```bash
yottacode version
```
