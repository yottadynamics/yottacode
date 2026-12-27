# TUI slash commands

Type `/` in the TUI to open the slash-command palette. The palette filters as you type, supports Tab completion, uses the same `❯` row cursor as the larger sub-pickers, renders above the cmdline, and can be dismissed with `Esc`. Command matching accepts prefixes, mid-name substrings, and short word-initial filters such as `/grp` for `/git-review-pr`. Commands that open a full picker (`/model`, `/theme`, `/sessions`, `/mcp`, and the rest) render as a centered floating window over the conversation rather than replacing the cmdline area — the transcript and status bar stay visible around it.

## Command reference

| Command | Args | What it does |
|---|---|---|
| `/help` | — | List all commands in a scrollable popup. Use ↑/↓, PgUp/PgDn, Home/End to scroll; Esc closes it. |
| `/quit` | — | Exit yottacode |
| `/clear` | — | Save the current session and start a fresh one |
| `/map` | `[query]` | Open the experimental code map. `/map here` shows a ranked suggested-context list — changed files, their direct import neighbors, likely tests, and likely docs — with `a` to attach every listed file as an `@path` ref in one keystroke; Enter inserts one selected file/symbol the same way. Filtering to an exact directory (e.g. `/map internal/codemap`) renders a subsystem overview (entry points, public surface, core types, tests, key dependencies) instead of a flat list. Other modes stay under the same command: `/map deps <path>`, `/map dependents <path>`, `/map impact [--depth N\|all] <path>` (proximity-ranked, includes likely tests/docs), `/map cycles [path]`, and `/map diagram [--export <path>] [path]` (`--export` writes the full, untruncated diagram to disk). Enable with `--experimental code_map`. |
| `/permissions` | — | Open the shared/local permission files and show advisory warnings for broad or shadowed rules |
| `/system` | — | Show the active system prompt, including injected memory |
| `/usage` | — | Show per-session token totals by model, a per-tool call/token/error breakdown, efficiency signals (low-signal turns, repeated identical tool calls, repeated-failure guidance, and a floor waste estimate), per-subagent task detail, cache hit rate, the session's largest turn, compaction history, today's sessions individually (largest first, current session marked with an inspectable short id), live rate-limit headroom (including both Codex quota windows on a ChatGPT subscription), and a per-provider billing-dashboard link. Scrolls with ↑/↓ or PgUp/PgDn when content exceeds the terminal. No dollar estimate — token counts are exact, but cost would need an unmaintainable price table. See [cost.md](cost.md). |
| `/inspect` | — | Open a paged picker over the live session plus saved sessions, then inspect the selected session in a read-only, scrollable turn-by-turn replay without resuming it. Direct `/inspect <session-id>` still works for known ids/names/unique short ids, but the command is picker-first in the TUI. The replay is an aligned table: a header with sparklines (input tokens per turn scaled against the model's context window with the peak percentage, plus cache-hit and cost when the provider reports them), a per-tool summary (calls, errors, average and max latency), then one row per turn (wall time, input colored by context-window fill (green, yellow from 60%, red from 85%), Δin — the change from the previous turn, highlighted for jumps of 20K or more and for compaction-sized drops — output, cache, a short `flag` (`low-out`, `trunc`, `filter`), and the tools with a `✗N` error count; a context drop shows as a green negative Δin). Every row has a `›` gutter marker (`▸` on the selected one) and failures are grouped in an `errors` section below the turns (same tool + message listed once with all its turn numbers). The tool table above the turns uses the same interface and ranks failing tools first; When there are more tools than fit, its last row (`N other tools · … · ↵ show all`) is selectable and expands the list in place (a `show top N only` row collapses it); `t` does the same from anywhere. Keys: ↑/↓ select a turn, ↵ opens an untruncated detail view (full user/assistant text, every tool call's args, latency and failure text, all flags; ←/→ step between turns, Esc back), `Tab` moves focus to the tool table where ↑/↓ select a tool and ↵ filters the turns to those that called it (↵ again or Esc clears; the active tool is marked `●`), `e`/`E` jump to the next/previous error, `f` shows only flagged turns, `c` folds runs of identical unflagged turns, `/` searches tool names and message text, Esc or `q` closes. Nothing switches the live conversation. Export sessions from `/sessions` instead. |
| `/sessions` | `[id\|name]` | Open the sessions picker or resume a known session directly |
| `/model` | `<name>` | Switch the active model for this session |
| `/provider` | — | Show resolved provider, API style, built-ins, capabilities, and diagnostics |
| `/context` | — | Show context-window diagnostics: resolved window, thresholds, tool-schema overhead, largest buckets, compaction status, and MCP/skills breakdowns. Use ↑/↓ or PgUp/PgDn to scroll through wrapped rows. Memory attribution reflects the composed prompt, including selected memory bodies, not the files currently on disk. |
| `/effort` | `[default\|low\|medium\|high]` | Set reasoning effort for this session on providers that support it. Bare opens a picker; a positional argument sets it directly. `default` (aliases `off`/`none`) injects no reasoning override — every provider behaves as if `/effort` were never used. Supported active models show the current level in the status bar. Session-only, mirroring `--reasoning-effort`. See [providers.md](providers.md#reasoning-effort). |
| `/advisor` | `[on\|off]` | Configure cache-safe role routing between an advisor model and an implementer model. Bare opens a picker with rows for Routing, Advisor model, Implementer, and Fallback; the picker stays open while rows act in place. The Routing row toggles on/off; model rows open a list of configured models (catalog + `providers.models`). You can enable routing first and pick the `advisor_model` / `implementer_model` below — routing turns on automatically once both are set — or pick the models and then toggle on. Choices **persist to `config.toml`** and apply live; picking a catalog model also adds it to that provider's `providers.models` so the write validates. `on`/`off` are quick shortcuts for the toggle (also persist); `on` means `auto` (default session and `/plan` → advisor; auto-mode work, summarization, and delegated subagents → implementer, unless an agent pins an explicit `model:`). Top-level implementer turns can call `consult_advisor`; advisor turns and plan mode do not expose it. Reasoning effort stays global via `/effort`; `/advisor` does not have per-role effort fields. The status bar keeps the active model **and the provider it is running on** visible (the provider label follows role switches) and shows `advisor: on` only while advisor routing is enabled; it shows no advisor field when routing is off. Disabling advisor routing also clears the configured advisor/implementer pair from `config.toml`, so re-enabling requires an explicit pair. |
| `/doctor` | — | Run bounded provider, GitHub, LSP, and media diagnostics, including actionable LSP install/probe hints. Sandbox/container checks are explicitly skipped by the TUI command; use CLI `yottacode doctor` for local sandbox/cache readiness. |
| `/redo` | — | Rewind the last user message and put it back in the input box |
| `/recall` | `<query>` | Search saved sessions in an interactive results overlay |
| `/summarize` | — | Compress the current session after snapshotting it. Successful automatic compaction lands as one compact system-message row with the before/after context size, `full history saved`, and a copyable `yottacode sessions resume <id>` command that reopens the full pre-compression transcript as a fresh session; warning color is reserved for failures or non-convergent summaries. |
| `/browser` | `[clear]` | Show the opt-in persistent browser profile (path and size), or `clear` it: closes the browser session and deletes the profile's cookies and logins. Needs `[browser] persistent_profile = true`; see [browser.md](browser.md#persistent-profile-opt-in) |
| `/checkpoints` | — | Open the checkpoints picker — also `Esc Esc`. Restore conversation, files, or both to any prior prompt |
| `/memory` | — | Edit curated memory or browse agent-managed memories |
| `/skills` | `[subcommand]` | Browse, inspect, enable, install, or update skills. See [Agent Skills](#agent-skills). |
| `/video` | `[edit\|analyze] <path>` or `prompt <goal>` | Guide media workflows: clean up one recording, or plan an asset-based marketing video from docs/screenshots/clips and render only after approval |
| `/setup` | — | Suspend the TUI and rerun setup |
| `/init` | — | Ask the agent to draft or refresh `.yottacode/YOTTACODE.md` |
| `/git-commit` | — | Compose and run a one-line commit on the staged changes. Procedural: control flow is in Go, the model only synthesizes the subject. Replaces the legacy markdown `/git:commit-message`. |
| `/git-push` | — | Push the current branch to origin. Procedural: deterministic upstream detection (adds `-u origin HEAD` only on first push), detached-HEAD early exit, no force-push surface. Surfaces "PR updated: `<url>`" when a PR exists for the branch, or points at `/git-create-pr` when one doesn't. |
| `/git-create-pr` | `[base]` | Open a pull request for the current branch. Procedural: base resolution, ahead-count gating, push-state detection, title validation, and gh-unavailable fall-through all live in Go. Replaces the legacy markdown `/git:create-pr`. |
| `/git-update-pr` | `[ref]` | Refresh an existing PR's title and body to match the current commit list. Ref is a number or branch; empty defaults to the current branch's PR. Keeps the existing title verbatim when scope hasn't materially changed (no cosmetic title churn); regenerates the body from the full commit log. Scope-pinned: only edits title and body — labels, reviewers, base, draft state are off-limits. |
| `/git-create-issue` | `[title]` | Create a GitHub issue in the current repo. Optional title arg; interactively composes if omitted. Uses `issue_context` + `issue_create` tools for template detection, validation, and creation. |
| `/git-review-pr` | `[ref]` | Self-review an existing pull request. Ref is a number (`17`) or branch (`feature/x`); empty defaults to the current branch's PR. Fetches PR metadata + diff + check rollup via the typed `internal/github.Interface`, surfaces failing CI at the top, emits a structured review (Failing checks / Blockers / Suggestions / Nits). Output to scrollback only — posting back to GitHub is deferred to a future `--post` flag. |
| `/code-review` | `[low\|medium\|high]` | Multi-agent review of the **local** diff (the current branch against its resolved base, or the uncommitted working tree when there are no commits ahead). The main agent reads the diff via the `code_review_context` tool, whose TUI card shows a digest (`base → head`, diff source, file/line counts, and true warnings only) while the model receives the full structured snapshot. It crafts review "angles", fans them out to read-only background subagents, dedups their candidate findings, verifies them, and emits one structured review (Blockers / Suggestions / Nits) to scrollback. Effort scales the fan-out: `low` (2 finders, no verification), `medium` (4 finders, verify uncertain findings), `high` (up to 8 finders, one verifier per finding). Background subagents are GA in the interactive TUI — no experimental flag required. Finders and verifiers are read-only by design — the `review` and `code-verifier` agent types carry no shell tool at all, so verification argues from the code rather than executing it. (For build/test probes, the separate `verification` agent type with `run_bash` remains available outside this command.) Output to scrollback only; the author owns the changes. |
| `/deep-research` | `[--breadth 2-6] <question>` | Research a question with parallel read-only web researchers, independently verify every claim, and write a cited report to `deep-research-<slug>.md` in the current directory (never overwrites; no approval prompt). Runs in the background in the TUI (you keep the prompt; progress in the subagents dock; `/subagents` `s` stops it). The TUI starts the run and prints the short cited summary itself, with no model turn at either end, so the cost line is the whole cost of the command. `/deep-research` is the explicit supported entry point; ordinary model turns, `yottacode run`, and ACP do not advertise the expensive `deep_research` tool. The orchestration is deterministic Go in the `deep_research` tool: ≤ 4 researchers and 2 verifiers, schema-checked JSON, validated citations. `--breadth` sets the most questions (and parallel researchers) the planner may use, default 4; out-of-range values are an error. The result ends with a cost line (agent runs, tokens, elapsed). Blocked in plan mode. See [deep-research.md](deep-research.md). |
| `/plan` | — | Toggle plan mode (also `Shift+Tab`). Type `/plan list` to open a picker and resume an earlier plan. Agent todo cards can mark abandoned steps as skipped (`✗`) so changed-course plans do not remain visually pending. |
| `/implement-plan` | `[@plan.md]` | Find, preview, and implement a saved plan. No skill installation needed. |
| `/auto` | — | Toggle auto mode (also `Shift+Tab` and `--permission-mode auto`). Edits auto-allow; shell and git-history operations still prompt. See [Auto mode](#auto-mode). |
| `/yolo` | — | Toggle yolo mode (also `Shift+Tab` and `--yolo` at startup). Auto-runs every tool with NO safety floor and raises the iteration cap to a large finite bound; explicit `deny` rules still win. Run `/yolo` again to restore approvals. See [Yolo mode](#yolo-mode). |
| `/subagents` | `[list \| view <id> \| stop <id> \| stop batch <batch-id> \| types]` | List subagent runs, view a transcript (`Enter`), stop a running task (`s`) or a whole dispatch batch, inject a finished task's result into the conversation (`i`), or list available agent types. See [subagents.md](subagents.md). |
| `/experimental` | — | List active experimental features and graduated compatibility flags. Graduated entries such as `background_subagents` and `lsp_code_intelligence` show as GA/no-op; active experiments such as `dispatch` show ON/off. Read-only; enabling active experiments happens via `--experimental <name>`, `YOTTACODE_EXPERIMENTAL`, or the `[experimental]` config block — see [experimental.md](experimental.md). |
| `/mcp` | `[logs <name>]` | List configured MCP servers (status + tool count), or dump a server's recent stderr with `logs <name>`. See [mcp.md](mcp.md). |
| `/theme` | `[set <name> \| <name>]` | Change the theme — opens the picker with arrow-key live preview across every registered palette (`terminal`, `catppuccin`, `dimmed`, `gruvbox`, `high-contrast`, `low-contrast`, `no-color`, `nord`, `one-dark`, `solarized-dark`, `studio-dark`, `tokyo-night`). Enter applies and persists to `~/.yottacode/config.toml`; Esc reverts. Scriptable shortcuts: `/theme set <name>` and `/theme <name>` bypass the picker. See [themes.md](themes.md). |
| `/loop` | `<interval> [Nx] [--budget <tokens>] [--verify] <prompt>` | Repeat a prompt or slash command on an explicit interval. `/loop 5m <prompt>` fires every 5 minutes; `/loop 30s /context` runs a slash command every 30 seconds; `/loop 3x <prompt>` is rejected because the interval is required; `/loop pause` / `/loop resume` hold and restart it; `--budget` caps its token spend; `--verify` makes the agent's stop wait for a passing verification; `/loop stop` (or `Esc` / `Ctrl+C`) ends it. Each iteration is an ordinary turn — output streams to scrollback and is saved to the session, and the standard per-tool approval gates apply. In-memory only (ends on quit). See [Recurring loops](#recurring-loops-loop). |

## `@` file references

Type `@` at the start of a word to open the file picker. The picker searches the current working directory and skips common generated/dependency directories. Use `↑`/`↓` to select, `Tab` or `Enter` to attach the highlighted file (or step into a directory), and `Esc` to close the picker without changing the input. With no match, `Enter` submits the prompt as typed.

Typing a slash scopes the search to that path: `@internal/tui/` shows only entries beneath `internal/tui/`, and a partial final segment prefix-matches (`@docs/RE` finds `docs/README.md`). The picker refreshes when the session enters or exits a worktree. It lists the project breadth-first with a bounded candidate list (2000 entries, at most 400 per directory); when a project is big enough to hit those bounds, a path-style query such as `@big/dir/na` lists that directory live, so nothing is unreachable. Directory references produce bounded listings.

### How attachments reach the model

Referenced files are attached to **your message**, not the system prompt: the model sees your text (with the leading `@` removed from each attached path) followed by a `## Referenced files` block holding the contents. Two consequences: file contents are treated as your data, not as instructions with system authority, and the provider's prompt cache stays valid because the system prompt is never edited. The attachment stays in the conversation, so later turns still see the file. The transcript, `/resume` and the ↑ history show only what you typed (history keeps the `@` tokens, so resending an entry re-attaches the files). A `@file` typed while a turn is running is resolved when the steering message is delivered (the `delivered` line is followed by the attach notices); pasted images cannot ride a queued message and are reported as dropped. When you press Enter on a message with `@` references, the files are loaded in the background: the transcript shows `· attaching files… (Esc to cancel)`, typing stays responsive, and the turn starts when loading finishes. `Esc` cancels the send and puts your text back in the input box (Enter is ignored while loading). The whole load has a 5-second limit, so a hung network mount produces an error notice instead of a stall.

### What can be referenced

- **Outside the project (interactive only).** `@~/Pictures/`, `@/var/log/` and `@../sibling/` browse that directory live in the picker (files newest first; dotfiles hidden unless you type a leading `.`). Absolute, `~/` and `../` paths can also be typed directly, and the attach notice says `outside project`. Credential locations (`~/.ssh`, `~/.aws`, `~/.gnupg`, `~/.npmrc`, `~/.pypirc`, `~/.git-credentials`, `~/.pgpass`, kube/docker/gh configs, `.env`, `*.tfstate`, key and certificate files) are never offered and never attached, including through symlinks. Inside the working directory symlinks are still not followed. `yottacode run` and ACP stay confined to the working directory, because a scripted prompt can embed untrusted text. The same applies inside the TUI to pasted text: only references you **typed** (or picked) may leave the project, while an `@/path` that merely appears inside a pasted block (a web page, a log, an email) stays confined and is reported as such.
- **Special characters.** Quote the path, `@"Screenshot from 2026-11-20.png"`, or escape it, `@my\ notes.md`, `@app/\[id\].tsx`. The picker inserts the right form for you, including for names with spaces, `[ ] ( )`, `@` or quotes (Next.js `[id].tsx` and `(group)` routes). A `file://` URL (percent-encoding decoded) also works, so a path copied from a file manager can be attached as `@file:///…`.
- **Sentence punctuation.** `explain @main.go.` works: if `main.go.` does not exist, the trailing dot is dropped and `main.go` is attached. An existing file whose name really ends in a dot always wins.
- **Fresh files.** The picker re-scans the project when it opens if its last scan is more than five seconds old, so newly created files appear.
- **Images.** `.png`, `.jpg`/`.jpeg`, `.gif` and `.webp` files are attached to the message as real images, not pasted as text, when the active model supports images; otherwise the reference is reported as not attached. Images over 5 MiB, or with a side over 8000 px, are resized and re-encoded as JPEG (transparency flattened to white, animated GIFs keep their first frame) instead of being refused, because a provider-rejected image would fail the whole request; the attach notice says `resized from … to …`. Sources up to 20 MiB and 64 megapixels are accepted; beyond that, or with more than 20 MiB of images or 10 images in one message, the extra images are reported as not attached. Image attachment is interactive-TUI only: `yottacode run` and ACP report an error for image refs. Other binary files are rejected.

For safety, common secret files such as `.env`, credential files, private-key files, and certificate containers are hidden from the picker and rejected if referenced directly. Put non-sensitive excerpts in a safe project file before attaching them.

Beyond the built-ins, you can ship your own slash commands by dropping markdown files in a `commands/` directory — see [Custom commands](#custom-commands).

> `Shift+Tab` cycles `normal → plan → auto → yolo → normal`. The same states are slash-addressable with `/auto`, `/plan`, and `/yolo`; `/auto` keeps the auto safety floor, while `/yolo` is the explicit always-approve path with no safety floor. See [Auto mode](#auto-mode) and [Yolo mode](#yolo-mode) below.

## Provider picker

`/provider` shows the resolved provider profile and diagnostics. `/provider use <name>` switches to a configured provider directly. The provider picker also supports adding and removing profiles; adding `openai-auth` starts the browser OAuth flow inline, and adding `copilot-auth` starts the GitHub device code flow inline. Both store account-specific model lists after login.

## Sessions and recall pickers

`/sessions` opens a picker with actions for loading, resuming, renaming, and exporting sessions.

- Recent sessions are shown newest first.
- `/sessions <id-or-name>` resumes directly.
- Press `s` in the list, or `Ctrl+S` in the resume input, to toggle summarized resume for large transcripts.
- Export writes `.md` Markdown transcripts for sharing or `.jsonl` schema-versioned structured activity logs for team audit/debugging, based on the path extension. Review JSONL files before sharing them because prompts, tool args/results, paths, command output, and image metadata can contain sensitive local context.

`/recall <query>` searches older saved sessions by content and opens a transient results overlay below the cmdline. Results are grouped by session with a hit count, so one noisy conversation does not fill the whole list. Use `↑`/`↓` to select a session, `Enter` to preview matches with the neighboring turn before and after each hit, `↑`/`↓` or `PgUp`/`PgDn` to scroll long previews, `s` to toggle summarized resume, `Enter` again to resume it, and `Esc` to go back or close. Results are not appended to the conversation transcript, so recall searches do not pollute session scrollback.

Compaction (auto or manual `/summarize`) snapshots the full pre-compression transcript before compressing and prints a copyable `yottacode sessions resume <id>` command in the receipt — run it (outside the TUI, or after quitting) to reopen that transcript verbatim as a fresh session, rather than parsing the snapshot filename by hand.

## Memory picker

`/memory` opens the memory picker:

- Project context: `./.yottacode/YOTTACODE.md`
- User preferences: `~/.yottacode/USER.md`
- Browse user memories (`~/.yottacode/memory/user/`)
- Browse project memories (`~/.yottacode/memory/projects/<slug>/`)
- Enable semantic memory search (shown when local embeddings are not active)

Opening a curated memory file (`USER.md`, `YOTTACODE.md`) suspends the TUI to `vim`; on exit, yottacode reloads memory and patches the active system prompt so the next turn sees your edits. The browse rows drop into a sub-list of agent-managed memories where `Enter` opens an entry in `vim`, `d` deletes it, `f` opens the folder in your file manager, and `Esc` returns to the root menu.

## Custom commands

Drop a markdown file in either location and it becomes a slash command:

- `~/.yottacode/commands/` — **user scope**, applies to every yottacode session for this user
- `<cwd>/.yottacode/commands/` — **project scope**, committable so a team can share commands via git

The filename (without `.md`) becomes the command name. Subdirectories namespace the name with `:` — `commands/frontend/component.md` → `/frontend:component`. Each path segment must be lowercase letters, digits, or hyphens, starting with a letter or digit; invalid segments cause the file to be skipped with a startup warning.

### Frontmatter

Optional YAML block at the top of the file sets metadata shown in the palette and `/help`:

```markdown
---
description: Review a PR and suggest changes
argument-hint: <pr-number>
---
You are reviewing PR #$1.

@docs/code-review.md

Fetch the PR diff with `gh pr diff $1`, then walk the checklist file by file.
```

- `description` — shown in the right column of `/help` and the palette. Defaults to `(custom command)` when omitted.
- `argument-hint` — shown after the command name and used by the palette: when set, pressing Enter on a highlighted command fills `/name ` and waits for input (matching how `/recall <query>` behaves) instead of firing immediately. Leave empty for commands that take no arguments.
  - **YAML gotcha:** if your hint uses square brackets (the common `[optional]` convention), quote the value: `argument-hint: '[base-branch]'`. Bare `[...]` is YAML flow-sequence syntax and will fail to parse as a string. Angle brackets like `<required>` don't need quoting.

Unknown frontmatter keys are silently ignored, so the file stays forward-compatible if more keys ship later.

### Argument substitution

Two forms are recognized in the body:

- `$ARGUMENTS` — the entire post-name remainder. For `/review-pr 123 force`, `$ARGUMENTS` expands to `123 force`.
- `$1` .. `$9` — positional arguments (whitespace-split). Missing positionals expand to the empty string.

`$10` is parsed as `$1` followed by a literal `0` — only single-digit positionals are recognized. This matches Claude Code's documented surface; if you need more arguments, use `$ARGUMENTS`.

A literal `$ABC` (not one of the recognized tokens) is left as-is.

### File references in the body

Any `@<path>` token in the resolved body is picked up by the same filerefs pipeline that handles user-typed `@` references. The file's contents are attached to that turn's user message (see [How attachments reach the model](#how-attachments-reach-the-model)), and the `@` is stripped from the message text so the model sees a plain path. This lets you pin a command to a specific spec or checklist file:

```markdown
---
description: Audit security-sensitive changes
---
Audit the staged diff against @docs/security-and-allow-lists.md.
List anything that violates the deny lists or skips approval gates.
```

### Conflict resolution

- **Same name in the same scope**: both copies are dropped with a startup error. The loader can't pick a winner safely — you should rename one of the files.
- **Same name across scopes**: project wins, user is shadowed. A startup notice tells you which file got shadowed.
- **Same name as a built-in** (e.g. you create `commands/help.md`): the custom command is dropped with a startup warning. Built-ins always win at the dispatcher.

Startup notices render in the same scrollback band as memory diagnostics — error lines in red, warnings in muted yellow.

### Permissions and approvals

Custom commands are a **prompt shortcut, not a permission bypass**. Typing `/release 0.2.0` does not pop an approval modal — the substituted body is sent to the agent immediately, the same way typing the prompt by hand would be. But every mutating tool the agent calls in response (`write_file`, `edit_file`, `apply_diff`, `git_commit`, `run_bash`, …) still goes through the normal per-tool approval system. A multi-step command like `/release` will surface multiple approval modals during execution, one per mutating tool call.

Three ways to reduce friction on commands you trust:

- **Auto mode** (`Shift+Tab` or `yottacode --permission-mode auto`) — edits auto-allow; `run_bash`, `git_commit`, `git_checkpoint`, and `rollback` remain in the safety floor and still prompt. See [Auto mode](#auto-mode).
- **`.yottacode/permissions.json` allow rules** — pre-approve specific typed tools or shell invocations (`allow: ["Tests(go *)", "Github(read_*)", "Edit(docs/**)"]`). Rules apply equally to commands the agent calls from a custom-command turn and to anything else.
- **`yottacode --yolo`** — everything auto-runs, with a high but finite iteration budget. Use only for fully-trusted scripted runs. See [Yolo mode](#yolo-mode).

Per-command `allowed-tools:` frontmatter (a Claude Code feature that scopes which tools a command can call) is **not** supported in v1; the closest equivalent today is auto mode plus an `.yottacode/permissions.json` allow list. See [Out of scope](#out-of-scope-for-now).

### Out of scope (for now)

To keep the v1 surface tight, two Claude Code features were deferred:

- **`` !`<bash cmd>` `` pre-execution** — embedding shell output in the prompt before send-off. Would require a per-command permission gate, output truncation, and timeout policy. Workaround: the body can tell the agent to call `run_bash` itself (one extra round-trip, but uses the existing approval gates).
- **Per-command `model:` / `allowed-tools:` frontmatter** — pinning a command to a specific model or tool subset.

Hot-reload is also deferred — changes to `commands/` files take effect the next time yottacode starts (same behavior as memory files).

### Worked example end-to-end

1. Create `~/.yottacode/commands/review-pr.md`:

   ```markdown
   ---
   description: Review a PR and suggest changes
   argument-hint: <pr-number>
   ---
   You are reviewing PR #$1.

   @docs/code-review.md

   Fetch the PR diff with `gh pr diff $1`, then walk the checklist file by file.
   Report findings in markdown.
   ```

2. Launch `yottacode`. The palette filter `/rev` shows `/review-pr <pr-number>   Review a PR and suggest changes` alongside built-ins.
3. Hit Enter on the row — the input fills `/review-pr ` (because `argument-hint` is set).
4. Type `123` and submit.
5. The user message that lands in scrollback reads `You are reviewing PR #123. docs/code-review.md …`, with `docs/code-review.md` attached to that message.
6. The agent runs the normal turn loop — tool calls, streaming reply, approvals all behave the same as if you'd typed the prompt by hand.

### Built-in defaults

Two markdown commands ship with the binary and are available on first launch — no setup, no `~/.yottacode/commands/` files needed. Both cover pre-commit / pre-PR correctness checks. They appear in the palette and `/help` under the **Custom commands:** section, tagged `(default)` so you can see they're shipped rather than authored.

```
/check:review        [base]           (default)
/check:verify        [task-or-hint]   (default)
```

> **Note:** the git workflows that used to ship as markdown defaults
> (`/git:commit-message`, `/git:create-pr`) are now the procedural
> built-ins `/git-commit` and `/git-create-pr` (see the command
> reference above). They're driven by composite Layer-1 tools so
> empty staging, ahead-count gating, oversize titles / subjects,
> trailing periods, push-state detection, gh-unavailable
> fall-through, and hook failures are caught deterministically
> rather than asked of the model in prose.
>
> Typing `/git` in the palette filters to every git-related
> built-in. The full family today is `/git-commit`,
> `/git-create-pr`, `/git-push`, `/git-update-pr`, and
> `/git-review-pr` — five procedural commands covering the
> commit → push → open PR → refresh PR → review PR workflow.
> The slugs are flat (`git-commit`, not `git:commit`) because the
> `:` namespace is reserved for custom-command path derivation;
> built-in slugs use the kebab prefix for the same palette-filter
> effect.

#### What each does

| Command | Role |
|---|---|
| `/check:review` `[base]` | Self-reviews the branch diff against the resolved base across six dimensions (correctness, scope, tests, style, security, performance). Emits findings grouped **Blocker / Suggestion / Nit** with `file:line` refs and a one-paragraph recommendation. |
| `/check:verify` `[task-or-hint]` | Detects the project's stack — **Go, Python, Java (Maven or Gradle), Rust**, plus `Makefile` as the universal fallback — and runs the appropriate build / test / lint commands. **Go runs with `-count=1` mandatory** to bypass the test cache (no stale-pass surprises). On failure, diagnoses by re-running the failing test in isolation AND checking `git log` to see if the test was touched in this branch — never declares "pre-existing" without that evidence. The argument is mixed-purpose free-form: a task description (cross-checked against the diff for scope drift) and/or a stack hint or command override (e.g., ``use `cargo make verify` ``) that single-turns unsupported stacks. Anything outside the four supported stacks falls through to "Unknown — ask the user" rather than guessing. Prints a structured **Verdict** (Done / Not done / Done with caveats / Inconclusive). |

Both use only existing tools (`run_bash`, `read_file`, `git_*`) — no new infrastructure. Each invocation runs through the normal per-tool approval gates; see [Permissions and approvals](#permissions-and-approvals).

#### Overriding a default

To customize a default's body (e.g. you want `/check:review` to enforce a team-specific checklist), drop a file at the **same name path** in user or project scope:

```
~/.yottacode/commands/check/review.md   → overrides the default for you everywhere
<repo>/.yottacode/commands/check/review.md  → overrides for anyone working in that repo
```

The override is **silent** — no startup warning fires when a user/project file shadows a default, because customizing the starter kit is the documented use case, not a misconfiguration. The override wins on every invocation; delete the file to fall back to the embedded default.

Precedence summary (highest priority first):

1. Project scope (`<cwd>/.yottacode/commands/`)
2. User scope (`~/.yottacode/commands/`)
3. Built-in defaults (embedded in the binary)

Built-in commands like `/help`, `/clear`, `/model`, `/plan` sit above all three tiers and cannot be shadowed.

## Agent Skills

A **skill** is a reusable capability playbook. The model sees the names and descriptions of enabled skills and can load their bodies on demand. Skills use the [Agent Skills format](https://agentskills.io/specification).

### Two ways to invoke

- **Model-side** — only enabled skills are exposed to the model. When the request matches a skill's description, the agent can call `Skill(skill="<name>")` to retrieve its body. With no saved preferences, no skills start enabled.
- **User-side** — type `/<skill-name>` to send the skill body as part of a user message, optionally with extra context. User and bundled skills can be invoked this way even when disabled for model use. **Project skills must be enabled first** to appear as slash commands or be invoked. An inactive project definition still shadows a same-named user or bundled skill; the slash command does not fall back. `metadata.slash: "false"` disables the slash entry in any scope.

### The `/skills` menu

`/skills` opens a top-level menu — pick a row to act on:

| Item | What it does |
|---|---|
| `Catalog` | Open the Official, Bundled, and Custom tabs. Official is the default browse/install view; effective project definitions appear under Custom. |
| `Install` | Inline textinput for the source string. Submit with Enter, cancel with Esc. |
| `Uninstall` | Focused list of installed (user-scope) skills; Enter removes the selected one. Built-in and project skills aren't listed. |
| `Check` | Check user installs for local drift. Output lands in the transcript. |
| `Update` | Apply updates to tracked user installs from their recorded sources. For a read-only preview, use `/skills update --dry-run --diff` instead. |

Inside the Catalog picker:

| Key | Action |
|---|---|
| `Up` / `Down` | Move cursor within the active tab |
| `Left` / `Right` / `Tab` | Cycle Official → Bundled → Custom (cursor resets; Left cycles backward) |
| `/` | Filter rows by substring (matches name + description) |
| `Space` | Toggle enablement for the selected definition. An uninstalled Official row shows the install hint instead. |
| `a` / `n` | Enable / disable all visible toggleable rows in the current tab |
| `Enter` | Official row: install if not installed. Otherwise, open the selected skill's body in `$PAGER`. |
| `u` | Uninstall the selected user-scope skill from Official or Custom; use `/skills uninstall <name> --project` for a project skill. |
| `r` | Official: refresh catalog metadata from `yottadynamics/yottacode-skills`. Bundled or Custom: rescan local skills and reload saved approvals. |
| `Esc` or `c` | Save changed activation choices and close. Uninstalls already took effect. |

While the filter is active: type to narrow rows, `Backspace` edits, `Enter` keeps the filter and resumes row navigation, `Esc` clears the filter and exits filter mode.

Official rows show `[not installed]`, `[installed]`, or `[installed/enabled]`. Bundled and Custom rows use checkboxes for enablement. Pending changes take effect on the next turn after you save them.

### Activation approvals

Catalog toggles and `/skills enable` or `/skills disable` save activation preferences under `skills.approvals` in `~/.yottacode/config.toml`. An approval is tied to the selected name and scope, the canonical checkout for a project skill, and the contents of an on-disk bundle. Bundled approvals stay with the embedded skill across releases, not with on-disk overrides of the same name. Enabling a skill does not grant extra tool permissions.

**After an edit or update:** If the approved bundle's contents change, including a script-only change, the old approval no longer matches. After editing files outside the TUI, rescan with `r` on the Custom or Bundled tab (or restart) before reviewing and re-enabling. Applying `/skills update` reloads the registry for you; review the resulting files before enabling the changed skill again.

**Migrating from `[skills] default_on`:** Legacy bare names still work for user and bundled skills that have no explicit activation record, but never activate a project skill. A stale explicit approval does not fall back to the bare name. Review the effective definition with `/skills show <name>`, then approve it with `/skills enable <name>` or the Catalog. Remove the old bare name from `default_on` if you don't want a fallback for other scopes. `show`, `enable`, and `disable` have no scope selector: run them where the intended definition wins. A project approval never enables another checkout's copy.

### Manage skills in the TUI

`/skills` without arguments opens the menu. Use the subcommands below to manage skills directly.

| Form | What it does |
|---|---|
| `/skills list` | Open the Catalog. For a scope-filtered inventory or JSON, use `yottacode skills list` in your shell. |
| `/skills install <source> [--force] [--project]` | Install a skill from `official/<name>`, a local path, `https://.../SKILL.md` URL, or `owner/repo[/path]` GitHub shorthand. Refuses to overwrite an existing slug unless `--force` is set. `--project` installs into `<cwd>/.yottacode/skills/` (committable, shared with the team) instead of `~/.yottacode/skills/`. If the skill ships scripts, the install reports how many; use `/skills show <name>` to see their paths for the effective definition. In the `/skills` menu, installs run with an inline spinner so network fetches do not look frozen. |
| `/skills official <name>` | Shortcut for installing from the public `yottadynamics/yottacode-skills` catalog. Equivalent to `/skills install official/<name>`. |
| `/skills catalog refresh` | Refresh the offline Official catalog metadata cache from `yottadynamics/yottacode-skills`. Browsing the Catalog itself never contacts GitHub; installs still fetch the selected skill. In the Catalog picker, refresh shows an inline spinner until GitHub responds. |
| `/skills show <name>` | Print the effective definition's metadata, shipped script paths, and full body, even when disabled. |
| `/skills uninstall <name> [--project]` | Remove the user install by default, or only the current checkout's install with `--project`. Clears activation for the removed definition; project removal also revokes its source approval. Same-named definitions in other scopes or checkouts keep their own approvals. Bundled skills cannot be removed. |
| `/skills enable <name>...` | Approve the effective definitions for this session and future sessions, without opening the Catalog. Every name must match a loaded skill; nothing is applied if one doesn't. |
| `/skills disable <name>...` | Disable the effective definitions without uninstalling them or revoking source approval. If no definition is loaded for a name, clear stale preferences for it (not project approvals in other checkouts). |
| `/skills new <slug> [--force]` | Scaffold a starter `SKILL.md` under `~/.yottacode/skills/<slug>/` and add it to the registry (not auto-enabled — fill in the TODO markers first). |
| `/skills validate <path>` | Parse a `SKILL.md` (or skill directory) with the same rules the loader applies and report `ok` or the first error. |
| `/skills check [name] [--remote] [--project]` | Compare the installed copy to its lockfile hash. Read-only and offline by default. `--remote` also compares the recorded source to the same lockfile hash, independently of local edits. `--project` checks project instead of user installs. See [Provenance and updates](#provenance-and-updates). |
| `/skills update [name] [--force] [--dry-run [--diff]] [--project]` | Re-fetch from the recorded source. `--dry-run` reports what would change without writing the install or lockfile; add `--diff` to review the changes. Existing local drift is skipped unless you pass `--force`; apply still checks for edits made during the fetch. `--project` targets project instead of user installs. |

Explicit `official/<name>` and local-path installs normally enable the installed definition. GitHub and direct URL installs (including skills.sh URLs) leave it disabled, even on a forced reinstall. Review the installed body and resources before enabling. An install changes activation only for the scope it installs into, not for a same-named definition that shadows it.

### The `yottacode skills` CLI

Use `yottacode skills` to manage skills outside a session. CLI `enable` and `disable` save the same activation preferences for future sessions; in an open TUI, rescan local skills to pick up CLI changes. See the [CLI skill management guide](cli.md#manage-agent-skills) for scope-filtered inventory, completion, and preview examples.

Source shapes:

```text
official/<name>            public yottacode-skills catalog
https://www.skills.sh/<owner>/<repo>/<skill>
                            skills.sh page URL; copies scripts/, references/, assets/
./path/to/skill           local directory containing SKILL.md
./path/to/skill/SKILL.md  local SKILL.md file; copies sibling resources
https://.../SKILL.md      non-GitHub single-file fetch — URL must end in /SKILL.md
owner/repo/path/to/skill  GitHub shorthand; copies resources from archive
https://github.com/owner/repo/tree/<ref>/path/to/skill
https://github.com/owner/repo/blob/<ref>/path/to/skill/SKILL.md
https://raw.githubusercontent.com/owner/repo/<ref>/path/to/skill/SKILL.md
                            GitHub URLs; copies resources from archive
```

GitHub-backed installs use repository archives rather than the GitHub Contents API, so they avoid the low unauthenticated REST rate limit while still copying full skill resource directories. Non-GitHub direct `SKILL.md` URLs remain single-file because plain HTTP has no standard directory listing for sibling resources.

### Provenance and updates

Each scope has its own lockfile: `~/.yottacode/skills/.lock.json` for user installs and `<cwd>/.yottacode/skills/.lock.json` for project installs. Installing a skill records its source and content hash there. For example, a project lockfile entry looks like this:

```json
{
  "version": 1,
  "entries": {
    "remote-ops": {
      "name": "remote-ops",
      "source_type": "official",
      "source": "official/remote-ops",
      "hash": "sha256-git-v1:…",
      "installed_at": "2026-05-27T12:00:00Z",
      "trust": "unverified"
    }
  }
}
```

The lockfile is dot-prefixed so the skill loader skips it. The `trust` field is not used to authorize fetching or activation. Project lockfiles can be shared; their source URLs must not contain user info, a query, or a fragment.

**In a fresh checkout, using the copy and fetching its source are separate decisions.** To use checked-in files, review the body with `/skills show <name>` and inspect shipped resources, then use `/skills enable <name>`. No reinstall is needed. To fetch from a project lockfile, however, you need a local source approval for that checkout, name, and source. Folder trust and activation do not count. If it is missing or the recorded source changed, verify the intended source independently, then use `/skills install <source> --project` (add `--force` if replacing the existing copy; preserve any edits first). This records source approval outside the checkout, under `~/.yottacode/skill-source-approvals/`. A fresh clone or another worktree does not inherit it.

If a GitHub/URL project install or update rejects a legacy name in `[skills] default_on`, remove the bare name from that list in `~/.yottacode/config.toml` before retrying. Disabling the effective project skill does not remove the legacy entry.

Project lockfiles use `sha256-git-v1:`. It hashes regular-file paths, exact contents, and the owner execute bit (Git’s `100644` vs. `100755`). It ignores directory modes, empty directories, and group/other execute bits so checkout metadata does not cause drift. It reads the bundle on disk, not the Git index: extra files, including hidden files, count, and checkout filters that change file bytes can still cause drift. User lockfiles and saved on-disk activation approvals use the stricter `sha256-v2:` fingerprint, which also covers empty directories and every execute bit on files and subdirectories. Neither format hashes timestamps or other permission bits. The lockfile and staging directories are beside the bundle, not inside it. The top-level lockfile `version` is the schema version, not the fingerprint format or a skill version. An author’s optional `metadata.version` is informational: yottacode re-fetches the recorded `source` and compares fingerprints, not version numbers.

**Migrating old fingerprints:** A `sha256:` entry predates hidden-file and execute-bit coverage; a project `sha256-v2:` entry relies on metadata Git does not preserve. Neither is a clean lockfile baseline for its scope. Verify the source, review its files, and preserve any local edits before explicitly reinstalling with `/skills install <source> --force` (add `--project` for a project install). `update --force` does not migrate old fingerprints. Saved activation approvals based on `sha256-v2:` do not need migration; older approvals based on `sha256:` no longer match. To approve the current copy, review it and run `/skills enable <name>`; you do not need to reinstall just to approve it. The normal auto-enable rules for explicit installs still apply.

- **Local drift:** `/skills check` compares the installed copy to the lockfile and reports `ok`, `modified`, `missing-lock`, `orphaned-lock`, or `hash-error`. With `--project`, it can also report `unapproved-source` without contacting the source. The CLI inventory's lockfile status is separate: `ok` there does not mean the source or contents are approved.
- **Upstream drift:** `/skills check --remote` also fetches tracked sources into scratch space and compares them to the lockfile, not to your working copy. A skill can be `modified` and have `(update available)` at the same time. An old fingerprint is not comparable to the current baseline, so check does not report an upstream change from it. A failed fetch is reported as `(upstream check failed: …)`, not as proof that the source is current. This check may use the network; for a local-path source it reads that path again.
- **Update preview:** `/skills update <name> --dry-run --diff` compares the current install with the fetched copy without changing the installed files or lockfile. Plain `--dry-run` reports statuses such as `update-available` and `unchanged`; `--diff` is opt-in and requires `--dry-run`. Unless you add `--force`, preview and apply report `skipped-user-modified` for installs with pre-existing local drift. Neither `check --remote --project` nor `update --project` fetches an unapproved project source, even with `--force` on update. Updates also reject a fetched skill whose name differs from the tracked name.

For an available update, the preview shows a bounded `SKILL.md` line diff, old and new `metadata.version` values when declared, and additions and removals in `allowed-tools`. It also summarizes added, removed, and modified paths under `scripts/` and elsewhere in the bundle, including hidden paths and execute-bit changes. Project previews follow the project lockfile rules, so they omit directory metadata and show only owner execute-bit changes. It doesn't print or run scripts, change tool permissions, or show a full content diff of other resources such as `assets/` and `references/`. Sections can be truncated or unavailable.

To apply, run `update` again without `--dry-run` or `--diff`. It fetches again, rechecks the local copy after fetching and before replacement, and refreshes the lockfile when it publishes a replacement. Both install and update verify the actual destination-side staging copy against the strict scratch fingerprint before publishing. A mismatch leaves the existing bundle and lockfile untouched. `--force` allows replacing drift already present before the fetch, not a new edit detected during fetch or staging. Newly detected drift is skipped without `--force`; with `--force`, a detected concurrent change reports `error`. Review the local edit before retrying. Review the installed result before re-enabling it; the preview does not pin the fetched content.

If apply reports `unchanged`, the fetched and installed bundles have the same lockfile fingerprint: no files or lockfile entries are rewritten, and no activation approval is added, changed, or removed. This is true even with `--force`; an unchanged apply does not fix a stale lockfile hash. The CLI prints the same per-skill results and [exits nonzero if any row reports `error`](cli.md#manage-agent-skills).

### Discovery

Three tiers, project wins:

1. **Project scope** — `<cwd>/.yottacode/skills/<slug>/SKILL.md` (committable)
2. **User scope** — `~/.yottacode/skills/<slug>/SKILL.md`, including official catalog installs from `yottadynamics/yottacode-skills`
3. **Bundled fallback** — skills compiled into the binary so yottacode has an offline starter set:
   - **Engineering loop**: `test-driven-development`, `verification-before-completion`, `diagnose`, `writing-plans`, `executing-plans`, `brainstorming`, `receiving-code-review`, `handoff`
   - **Architecture & perf**: `improve-codebase-architecture`, `prototype`, `performance-profiler`
   - **Targeted reviews**: `dockerfile-review`, `security-auditor`, `webapp-testing`
   - **Ops & history**: `remote-ops`, `git-investigation`

A skill's directory name must match its frontmatter `name` exactly. Names that would shadow a built-in slash command (`help`, `plan`, etc.) are dropped with a startup warning.

### SKILL.md format

```markdown
---
name: remote-ops
description: SSH/scp/rsync playbook for connecting to remote hosts.
license: MIT
metadata:
  author: you
  version: "1.0"
  slash: "true"
allowed-tools: Bash(ssh:*) Bash(scp:*) Read
---
# Remote operations

…body in markdown…
```

| Field | Required | Notes |
|---|---|---|
| `name` | yes | `[a-z0-9-]{1,64}`, must match parent dir |
| `description` | yes | 1-1024 chars; keyword-rich (drives matching) |
| `license` | no | string or LICENSE.txt reference |
| `compatibility` | no | ≤500 chars, documentation-only |
| `metadata` | no | free-form map of string keys to string values |
| `metadata.version` | no | author-supplied version label; the [Agent Skills specification](https://agentskills.io/specification#metadata-field) shows a string such as `"1.0"` and specifies neither SemVer nor version resolution |
| `metadata.slash` | no | `"false"` opts out of the `/<name>` palette entry; default is exposed |
| `allowed-tools` | no | **parsed but not enforced in v1** — gated on the per-tool sandbox direction |

A skill may ship `scripts/`, `references/`, `assets/` subdirectories. The body references them by relative path (`./scripts/check.sh`); the agent reads them via `read_file` or runs them via `run_bash` on demand.

### Out of scope (for now)

- `allowed-tools` enforcement — landing alongside the broader per-tool sandbox work.
- Ed25519-signed skills + a richer public registry/search API — post-v0.4.0 per the roadmap. The public `yottadynamics/yottacode-skills` repo is the official free catalog; paid/private skills and future runtime plugins intentionally live in separate repositories with their own access, signing, and compatibility rules.

## Plan mode

`/plan` (or `Shift+Tab`) toggles plan mode — a read-only research state that mirrors Claude Code's `/plan`. The active state is visible immediately: the status bar shows a foreground-only `plan` mode chip, and a `▸ plan mode` banner appears above the cmdline as soon as the mode is entered (it adds the plan filename once the slug resolves). The agent investigates the request, asks clarifying questions, and writes a plan file under `~/.yottacode/plans/<slug>.md`. While plan mode is on:

- Read-only tools (`read_file`, `grep`, `glob`, `list_*`, `git_log_file`, `fetch_url`, …) work normally.
- `todo_write` works normally.
- `write_file` / `edit_file` / `apply_diff` are blocked except when writing to the resolved plan file — writes to the plan file auto-allow without a prompt (it's the only legitimate mutation surface during planning).
- Every other mutating tool (`run_bash`, `git_commit`, `git_stage_files`, …) returns a "tool unavailable in plan mode" message to the model.
- A one-line banner immediately above the cmdline shows the mode right away, then the plan file name after the file exists, and the exit keys (`exit with /plan or Shift+Tab`) whenever there is room — so how to leave the mode stays visible after the entry card scrolls away. The same keys are echoed on the entry card's footer and (as re-entry keys) on the exit log line.

`/plan` and `Shift+Tab` take no arguments — the plan slug is derived from the first user message of the plan-mode session. The banner shows `▸ plan mode` immediately, then adds the resolved plan filename after that message arrives. You can also launch directly into plan mode with `yottacode --permission-mode plan`.

**Model-requested entry.** Asking the agent to plan in natural language ("make a plan first", "drop into plan mode") makes it call the `enter_plan_mode` tool, which renders a `[Y]/[N]` confirmation card. `[Y]` runs the same entry sequence as `/plan` and derives the plan file from the message you just sent — the agent can start writing the plan in the same turn. `[N]` declines; the agent continues in the current mode. This entry request never auto-approves — not in auto mode, not under `--yolo` — and there is no model-side equivalent for auto mode: the agent cannot escalate its own permissions, only ask to restrict them.

If the model surfaces material ambiguity during investigation — questions whose answers would change the plan's scope, approach, or target files — it is instructed to ask in its reply and end the turn *without* calling `exit_plan_mode`, so you can answer in your next message. The approval modal is hotkey-only ([A]/[M]/[L]/[K]); putting dangling questions next to it would leave you with no way to type answers. Trivia that doesn't change the plan's shape can still live in the plan's "Open questions" section.

When the model finishes investigating and the plan is unambiguous, it calls the `exit_plan_mode` tool — which takes no arguments; the TUI reads the plan body from the file on disk and renders it in an approval card with four hotkeys:

- **`[A]` auto-approval** — exits plan mode AND enters auto mode for the implementation. Edits auto-allow; `run_bash`, `git_commit`, `git_checkpoint`, and `rollback` still prompt (safety floor).
- **`[M]` manual approval** — exits plan mode and the agent immediately resumes execution. Per-tool approval prompts continue as normal, so you can review each step.
- **`[L]` later** — exits plan mode but signals the model to *end the turn now without implementing*. The plan file stays on disk; resume any time via `/plan list` or `yottacode --plan-resume <slug>`.
- **`[K]` keep planning** — stays in plan mode; the model gets refinement guidance and is expected to revise the plan file and call `exit_plan_mode` again.

With `/advisor on`, entering or resuming Plan selects the advisor. Approving with `[A]` (or Enter) selects the implementer for the next model request in the same turn, using that provider profile’s context window. Auto approval can extend the turn’s iteration budget once so implementation can start even if planning used its last iteration. The follow-up request includes the plan path and the reviewed text (a bounded preview for large plans), not a fresh read of the file. A round already preparing or streaming a request keeps its original model, prompt, and tool list, even if you switch modes during context compaction. The following round picks up the switch; tool execution still follows the live permission mode. `[M]` keeps the current model and does not enable Auto.

If the plan file is missing or empty when `exit_plan_mode` is called, the TUI auto-denies with a console notice.

## Auto mode

Type `/auto`, advance to auto through `Shift+Tab` (`normal → plan → auto`), use the plan-card `[A]` hotkey, or launch with `yottacode --permission-mode auto` to enter auto mode — a state where mutating tools auto-allow without the per-tool approval modal. Reduces friction during a multi-step implementation when you trust the plan, while keeping shell and git-history operations behind prompts.


Safety floor (always prompts even in auto mode):

- `run_bash` — arbitrary shell commands.
- `git_commit` — writes permanent git history.
- `git_checkpoint` — writes a checkpoint commit.
- `rollback` — resets the repo state.

**`run_bash` carve-out for read-only inspection.** The model habitually opens implementation work with `cd <project> && grep …` chains. To keep auto-mode flow uninterrupted, a `run_bash` call auto-allows (without showing the modal) when every segment uses a verb from a built-in read-only allowlist (`ls`, `cat`, `head`, `tail`, `wc`, `grep`, `rg`, `find`, `awk`, `cut`, `sort`, `uniq`, `diff`, `cd`, `pwd`, `which`, `echo`, `date`, `tree`, `stat`, `file`, `du`, `df`, …) AND no segment carries a risk flag (no `>` redirects, no pipe-into-shell, no sudo). Anything mutating (`rm`, `mv`, `touch`, `mkdir`, `curl`, `go test`, `sed -i`, …) still prompts.

Auto mode and plan mode are mutually exclusive; yolo is an always-approve overlay. The three share the `Shift+Tab` chord:

```
Shift+Tab cycle:  normal → plan → auto → yolo → normal
```

The chord works mid-turn too: the loop reads the mode flags on every tool dispatch, so the new mode applies from the agent's next tool call. Press once to pull the agent into read-only planning, press again to move into bounded auto mode, or press again to enter yolo when you explicitly want always-approve — all without cancelling the turn. The chord is consumed by an open palette, and while an approval modal is pending its own hotkeys own the keyboard.

The plan-approval card's `[A]` auto-approval hotkey is a shortcut: it approves the plan AND enters auto mode in one keystroke, so the agent can implement the approved plan with minimal friction. (Pick `[M]` instead if you want plan mode to exit but keep per-tool prompts.)

Auto mode persists across turns until you toggle it off. The foreground-only banner above the cmdline (`▸ auto mode · edits + read-only bash auto-allow; commits prompt · Shift+Tab cycles`) is always visible while active so the state isn't easy to forget — the trailing `Shift+Tab cycles` hint is how you leave (it drops first on narrow terminals). The entry log shows the full cycle (`auto → yolo → normal → plan`); the exit log shows the re-enter key.

The default per-turn iteration cap is 128; auto mode raises the effective cap to 512 (4×). If you still hit the cap on long implementations, run `/max-iterations 500` (sanity ceiling) or relaunch with `--yolo` (raises the cap to `max-iterations × 20`, 2560 by default and at least 1000; see [Yolo mode](#yolo-mode)).

## Yolo mode

Yolo mode is the unrestricted overlay — every tool auto-runs (`run_bash`, `git_commit`, edits, everything), and the iteration cap is raised to a generous but finite budget (`max-iterations × 20`, 2560 by default and at least 1000) so a runaway model still terminates. Intended for unattended long-running implementations where you've decided no further oversight is needed. The startup flag is `--yolo`; the slash command is `/yolo`; the in-TUI banner label reads "yolo mode" (the codebase calls the overlay state "yolo" internally).

There are three ways in:

- **`yottacode --yolo` at startup** — the startup opt-in. Running `/yolo` later can turn the overlay off.
- **`/yolo` slash command** — mid-session toggle; running `/yolo` again turns it off.
- **`Shift+Tab` cycle** — the final always-approve stop after auto mode (`normal → plan → auto → yolo → normal`).


The overlay is a **modifier**, not a mode — once active, it sits on top of normal, auto, or plan. Entering auto or plan via `Shift+Tab` does not turn yolo mode off. The yolo banner takes visual priority while it's on (it's the loudest signal), and when a mode (auto or plan) is also active, the mode banner picks up a `⚠ yolo mode` suffix instead.

Explicit `deny` rules in `.yottacode/permissions.json` still win — the yolo overlay is "skip prompts," not "ignore my policy." `Ctrl+C` is the escape hatch if a model goes into a runaway loop. The banner (`⚠ yolo mode · all tools auto-allow · no iteration cap`) renders as foreground-only red/bold text so the state is loud without relying on unreadable background blocks; when a mode (auto or plan) is also active, the mode banner picks up a `⚠ yolo mode` suffix instead.

Plan-mode state is per-launch — a new `yottacode` session starts in normal mode, and resuming an old session never re-enters plan mode automatically. Plan files persist on disk under `~/.yottacode/plans/`, sorted newest-first.

To resume an earlier plan:

- **`/plan list`** opens a picker over saved plans (newest first). Enter resumes; Esc closes. Resuming attaches the plan file to plan mode (creates the mode if it's off) and re-applies the per-tool write allowance.
- **`/implement-plan`** opens a searchable list of plans saved in `~/.yottacode/plans` (or `$YOTTACODE_HOME/plans`). It shows the current session's last plan first, then this project's saved plans and unscoped plans together, newest modified first (up to 50 plan entries total, with up to 16 choices visible at once). Plans known to belong to other projects are not listed. Type to filter by title, path, or status; use the arrow keys to select and Enter to preview. The footer shows the selected plan's filename, even when the list displays its Markdown title. Choose **Browse repository…** to look for other Markdown files, or skip selection with `/implement-plan @docs/my-plan.md` (quote names with spaces: `/implement-plan @"docs/my plan.md"`).
- Saved plans show their title (or filename if untitled) on one row. **Review required** appears only in the preview. The Markdown preview shows up to 20 plan lines at a time, depending on terminal height, and keeps the same frame size while you scroll. Use **↑/↓** or **PgUp/PgDn** to scroll and press **I** to **Implement this plan**. Enter alone does not start work. The agent receives the exact previewed snapshot and follows the bundled playbook for progress and verification. A file that changed since its recorded review is marked **Review required**. Confirmation does not change permission modes or bypass tool approvals; leave read-only plan mode before implementing.

- **`yottacode --plan-resume <slug-or-substring>`** at launch matches the substring against saved plans (case-insensitive) and resumes the most recent match. Unmatched values fall back to a fresh plan with a stderr warning.

Plans never expire automatically — clean up the directory manually if it gets crowded.

The plan-mode gate runs *before* permissions evaluation, so explicit deny rules in `.yottacode/permissions.json` still win. `--yolo` does not skip the `exit_plan_mode` approval card — that approval is the user-visible signal, not a safety gate.

## Checkpoints (`/checkpoints` / `Esc Esc`)

Every user prompt automatically creates a checkpoint *before* the agent responds: a snapshot of the conversation history plus the pre-edit contents of any files the agent is about to touch. `/checkpoints` or **`Esc Esc`** (double-tap within 500ms) opens a picker over those checkpoints, newest first.

Pick a checkpoint and choose one of four actions:

- **Restore code and conversation** — rewrite tracked files and rewind history to the moment that prompt was sent. The original prompt reappears in the input box so you can edit and resend.
- **Restore conversation only** — rewind history; files are left untouched.
- **Restore code only** — rewrite tracked files; conversation continues from where it is now.
- **Summarize from here** — compress history up to that prompt, then keep going. Files untouched.

**What's tracked.** Only file changes made through the `write_file`, `edit_file`, `apply_diff`, `delete_file`, `move_file`, and `copy_file` tools. Mirrors Claude Code's `/rewind`. **Bash mutations (`rm`, `sed`, `mv`, redirects), git operations, and external edits to files are NOT tracked** — those are off-checkpoint side effects.

**Storage.** `~/.yottacode/checkpoints/<session>/`. File pre-images are content-addressed and deduped across checkpoints, so editing the same file twice only stores its two distinct pre-images. Checkpoints expire 30 days after creation by default; configure with `[checkpoints] retention_days = N` in `~/.yottacode/config.toml`. Sweep runs opportunistically on session open.

**Caveats.** Directories (`mkdir`) aren't restored. Permission bits on restored files are limited to `0o777` (no setuid/setgid). Restoring code under an active turn is not allowed — the picker is gated until the turn ends.

## Interrupting a turn

Pressing **Enter** while the agent is thinking queues whatever you typed for delivery at the next safe tool boundary without cancelling the active tool call. If an approval or path-trust modal is open, the modal hotkeys still win, but any other non-empty Enter is queued visibly for delivery after the decision instead of being swallowed. If the model finishes before it reaches a tool boundary, yottacode starts a fresh turn with the queued message after the current turn ends. A second queued message stays in the textarea and shows a queue-full notice instead of interrupting the session.

Press **Esc** or **Ctrl+C** while a turn is running to cancel without submitting. Any queued message is dropped; the textarea contents are preserved so a draft survives an accidental Esc.

Slash commands typed mid-turn (e.g. `/clear`, `/model`) follow the same rule they always have — they cancel the turn and execute immediately. Slash commands that the codebase marks `PreservesTurn=true` (`/subagents`, `/help`) inspect without cancelling. Either way, a slash command mid-turn discards any plain-text message that was queued by an earlier Enter, so a `/clear` doesn't resurrect a stale follow-up message into a wiped session.

## Recurring loops (`/loop`)

`/loop` re-runs a prompt or slash command on an explicit interval until you stop it, the agent stops it (a prose loop can end itself via the `loop_control` tool once its goal is met — see below), or it expires. It's a **scheduler over the normal turn loop, not a cloud/background worker** — it spawns no durable job, never runs more than one agent turn at a time, and each iteration is an ordinary turn (output streams to scrollback and is saved to the session; the standard per-tool approval gates apply). Multiple loops can be active in one terminal session, each with a `loop-...` ID. Loops are local/in-memory: quitting yottacode stops them, and graceful exit shows a warning first.

Forms:

| Form | Behavior |
|---|---|
| `/loop 5m <prompt>` | Every 5 minutes, dispatch `<prompt>`. Any Go duration works (`30s`, `5m`, `1h`); the minimum interval is 5s. |
| `/loop 2m check current PR CI and stop when all checks are green` | Run a prose agent turn on an interval. Useful for polling CI or external state and stopping once the condition is met. |
| `/loop 30s /context` | Run a slash command on the interval instead of a prose prompt. |
| `/loop 30s 3x <prompt>` | Bounded: run three iterations, then disarm. |
| `/loop 2m --budget 200k <prompt>` | (Prose loops.) Stop the loop once its own iterations have spent 200k tokens (`k`/`m` suffixes and decimals work: `1.5m`, `50000`). See Token budget below. |
| `/loop 2m --verify <prompt>` | The agent can only stop the loop after the `verification` agent returns `VERDICT: PASS` this iteration. See Verify gate below. |
| `/loop 2m 3x --budget 50k --verify <prompt>` | Options combine; the count and flags may appear in any order before the prompt. |
| `/loop pause [<id>\|all]` / `/loop resume [<id>\|all]` | Hold or restart a loop. See Pause and resume below. |
| `/loop stop <id>` | Disarm one loop by ID, e.g. `/loop stop loop-a1b2c3`. |
| `/loop stop all` | Disarm every active loop. |
| `/loop` | Open a dismissable panel below the cmdline listing active loops (IDs, intervals, remaining count, expiry, payloads). Any key closes it; the loops keep running. |

### Pause and resume

`/loop pause` keeps a loop armed but stops it firing: it keeps its ID, iteration count, budget meter and expiry clock, and its heartbeat keeps running so the cadence resumes cleanly. `/loop resume` clears the pause and, when yottacode is idle, fires the next iteration right away rather than waiting out a long interval; mid-turn it waits for the next tick. Targeting matches `/loop stop`: an ID, `all`, or no argument when exactly one loop is armed. Pausing never cancels an iteration that is already running, it only prevents the next one. Paused loops show `paused` in the banner and status panel. Like every loop, pause state is in-memory and does not survive a restart.

### Token budget (`--budget`)

`--budget <tokens>` bounds what a loop may spend. After each prose iteration the loop is charged the session tokens spent during that iteration's own turn (main thread plus any subagents it ran, the same basis as `/usage`'s "session total"). When the running total reaches the budget the loop disarms and prints `[loop] <id> stopped — token budget reached (210K of 200K used)`. Things to know:

- **Only the loop's own turns count.** Your own turns and other loops don't drain it.
- **It is checked between iterations.** A turn already running is not cut short, so a single iteration can overshoot. A background subagent that finishes after the turn ends is not attributed.
- **The agent is told.** The per-iteration context states how much of the budget is used so it can prioritise.
- **Prose loops only.** `--budget` on a slash-command loop is rejected: a slash command's turns aren't owned or metered by the loop, so the flag could never trigger.

### Verify gate (`--verify`)

By default the model alone decides a loop is done (`loop_control stop`). With `--verify`, `loop_control stop` is refused until the `verification` agent has run during the same iteration and its last line is exactly `VERDICT: PASS`:

- A run that started before this iteration began never counts, so an old PASS can't approve new changes. If several runs exist, the latest wins.
- `FAIL`, `PARTIAL`, a missing verdict line, a still-running, errored or canceled run all keep the loop going. The refusal includes the tail of the report and tells the agent to fix, then verify again and pass the previous findings back so the re-check confirms each fix (see the `verification` agent's re-check rules).
- Why it was refused (`stop refused: verification FAIL`) shows in the status panel and is passed to the next iteration.
- **Escape hatch:** if something outside the agent's control blocks the work (missing credential, denied permission), it can call `loop_control` with `blocked: true`. The loop stops, and the notice is labelled `UNVERIFIED — blocked` with the reason, so a stop without verification is never silent.
- Only prose loops can be verify-gated (`--verify` on a slash loop is rejected), and it needs subagents available in the session.
- **Bounded loops can't end silently unverified.** With `3x --verify`, if the last iteration finishes without a verified stop, scrollback says `[loop] <id> ended after its final iteration without a verified stop — treat the work as unverified` (with the last refusal reason when there was one).
- **No budget, no count.** Arming `--verify` with neither prints a note, because a verifier that keeps failing keeps the loop spending until it is stopped or expires.
- **It needs the stock `verification` agent.** The gate looks for runs of the agent named `verification`. If a project overrides or removes it, the gate can only be left through `blocked: true`, the budget, `/loop stop`, or expiry; yottacode can't check this when you arm the loop.
- It adds the verification agent's token cost to every attempt, and the budget and the 5-day expiry still apply as backstops. It is only as reliable as the verifier model: a wrong PASS ends the loop early, a wrong FAIL keeps it spending until the budget.

### Task loops

When a loop's prompt asks the agent to get something done (fix, implement, migrate) rather than only watch for a condition, the per-iteration context adds four rules: tool call first and narration second (no "I ran…" without the matching call), don't ask permission to continue work already in flight, track steps with `todo_write`, and don't end an iteration with easy unblocked work left, stating the exact blocker instead when one is real. Polling loops are unaffected.

Behavior notes:

- **One agent turn at a time.** If an iteration's turn is still running when another loop's interval fires, that tick is skipped (not queued) and that loop re-arms its next interval — cadence holds without stacking turns.
- **Multiple local loops.** A terminal session can have multiple active loops. Each loop gets a `loop-...` ID; use `/loop` to list them. Loops are in-memory only and stop on quit, `/clear`, or session switch.
- **Default expiry.** Every loop auto-expires after 5 days. This is a safety cap for local loops, not durable cloud scheduling.
- **Always visible.** While loops are armed, a `loop · loop-a1b2c3 · every 5m` or `loops · 3 active` banner sits above the cmdline (like the auto/plan/yolo banners), so you can't forget one is running. Bounded loops also print a `[loop] loop-a1b2c3 iteration 2/3` line each cycle.
- **Arm card.** Arming a loop prints a gutter card to scrollback with the ID, cadence, remaining count, expiry, and the full payload, so a long prose prompt stays readable instead of being crammed onto one line:

  ```
  ╭ loop · loop-y7j152
  │ every 2m · unbounded · expires in 4d
  │ Research accountants in Apex and Cary. I need a good accountant for my
  │ personal taxes
  ╰ /loop stop loop-y7j152
  ```
- **Status panel.** Bare `/loop` (no args) opens a dismissable **menu below the cmdline** — one compact row per loop (`<id>   every 1m · unbounded · paused · iter 3 · 45K/200K tokens · verify · expires in 4d · <payload…>`; the optional facts appear when they apply), in the same picker style as `/model`, with a `2 active loops` header and the stop/dismiss hint. It does **not** write to the session/transcript, so checking your loops never clutters scrollback. Any key dismisses it (the loops keep running). With nothing armed, `/loop` just prints a one-line hint.
- **Stopping.** Use `/loop stop <id>` to stop one loop, `/loop stop all` to stop every loop, or `/loop stop` when exactly one loop is active. If the stopped loop is the one whose iteration is running, its turn is cancelled too; stopping a *different* loop leaves the running turn alone. `Esc` or a first `Ctrl+C` stops **all** active loops (and cancels a mid-flight turn). Graceful `/quit` or `Ctrl+D` warns before stopping active loops.
- **The loop assesses itself and can stop.** During a **prose** iteration the agent is offered a `loop_control` tool **and** a system addendum that tells it to evaluate, every iteration, whether the loop should keep running. It stops when the loop's stated stop-condition is met (e.g. `/loop 2m check CI and stop when green` and CI is now green) **or** when the request is effectively a one-off it has already answered and repeating would only reproduce the same result — it calls `loop_control` with `action: "stop"` and a one-line reason, the loop disarms after that turn, and prints `[loop] <id> stopped by the agent: <reason>`. It deliberately keeps running when you're *polling* for a change that hasn't happened yet (CI still red, deploy still running), so a monitor doesn't quit just because nothing changed this tick. The tool + addendum are present **only** during a prose loop iteration — hidden from ordinary turns and from slash-command loops, so the model can't stop a loop that isn't running. (Note: an open-ended payload with no goal, like `check for accountants in Apex`, is treated as a one-off — it answers once and stops rather than re-answering forever.)
- **Permissions are not bypassed.** An iteration that hits an un-allowlisted git command (or any gated tool) pauses on the normal approval prompt and waits — nothing runs unattended that wouldn't prompt interactively. To make a loop hands-off, pick "always allow" once, add an `.yottacode/permissions.json` allow rule, or run under `--yolo`.
- **In-memory only.** The loop lives on the session in memory; quitting yottacode ends it (the output already streamed is still saved). It does not persist across restarts.
- **Guarded payloads.** `/loop`, `/quit`, and `/clear` are refused as payloads — a loop must not re-arm, exit, or reset the very session it runs in — and an unknown slash command is rejected at arm time rather than looping "unknown command" forever.
- **Payloads that start no turn.** Interval prose loops disarm when the prose can't start an agent turn, such as when no provider is configured. Interval slash loops may be informational and are allowed to repeat.
- **No background handoff.** yottacode does not move local loops to a background/cloud scheduler on exit. If loops are active, exit shows the loops that will stop and asks whether to exit anyway or stay.

Examples:

| Use case | Command | Notes |
|---|---|---|
| Watch CI until it settles | `/loop 2m check current PR CI and stop when all checks are green` | Runs a normal agent turn every 2 minutes. The agent inspects the PR/checks, explains failures, and — once all checks are green — calls `loop_control{stop}` so the loop disarms itself instead of polling forever. |
| Keep nudging on a task at a safe cadence | `/loop 2m keep fixing the current test failure, run focused tests, and stop when green` | Each iteration starts on the interval only if the prior turn is idle. Stop one loop with `/loop stop <id>` or all loops with `/loop stop all`. |
| Poll status without starting an agent turn | `/loop 30s /context` | Interval slash commands can be informational/status checks and are allowed to repeat. |
| Run a bounded check | `/loop 30s 3x /git-review-pr` | Runs at most three iterations, then disarms automatically. |
| Periodically ask for a lightweight repo health check | `/loop 10m check git status, summarize risky changes, and do not edit files` | Use prose when you want an agent turn. Permission prompts still gate tools; add allow rules only for commands you intentionally want hands-off. |
| Cap what an unattended loop can spend | `/loop 5m --budget 300k keep fixing the failing integration tests` | Each iteration is charged the tokens its own turn used (main thread plus subagents). When 300k is reached the loop disarms with `token budget reached (312K of 300K used)`. Checked between iterations, so one iteration can overshoot. |
| Don't let the agent declare victory unchecked | `/loop 2m --verify --budget 300k fix the flaky test in internal/store and stop when it is reliable` | The agent can only stop after the `verification` agent returns `VERDICT: PASS` in the same iteration. A FAIL keeps the loop going with the report. Worked example below. |
| Bounded, verified attempt | `/loop 3m 4x --verify implement the TODOs in docs/plan.md` | At most four iterations. If the last one ends without a verified stop, scrollback says so instead of ending quietly. |
| Step away without losing the loop | `/loop pause` … `/loop resume` | Holds the only armed loop (use an ID or `all` with several). Keeps its count, meter and expiry; resume fires the next iteration right away when idle. |

### Worked example: a verify-gated loop

```
/loop 2m --verify --budget 300k fix the flaky test in internal/store and stop when it is reliable
```

1. **Iteration 1.** The agent finds a race, edits the code, and calls `loop_control stop` with "fixed". The call is refused: `stop refused: no verification has run this iteration`. Once the turn ends, the status panel row (bare `/loop`) carries the reason: `iter 1 · … · verify · stop refused: …`.
2. **Same turn.** The agent runs the `verification` agent with the task, the files it changed and its approach. The verifier runs the test 20 times, sees one failure, and ends with `VERDICT: FAIL`. The next stop attempt is refused with the report's tail and a reminder to pass the findings back on the re-check.
3. **Iteration 2.** The per-iteration context says `Last stop attempt: stop refused: verification FAIL`. The agent fixes the remaining race and runs verification again, passing the previous findings so the re-check confirms each one is fixed.
4. **Verified stop.** The verifier returns `VERDICT: PASS`. The agent calls `loop_control stop` and scrollback shows `[loop] loop-ab12cd stopped by the agent: fixed and verified`.

If a credential had been revoked at step 3, the agent could instead call `loop_control` with `blocked: true`, and the loop would stop with `[loop] loop-ab12cd stopped by the agent (UNVERIFIED — blocked): deploy key revoked`.

## Palette behavior

- Choosing a command with no args executes it immediately.
- Choosing a command that needs args fills the command prefix, such as `/model `, and waits for input.
- If you already typed a full command with args, Enter executes what you typed.

## Keyboard shortcuts

The TUI shows a compact contextual `keys · …` hint row above the cmdline after the first message. The row follows the active focus zone: idle input shows send/newline/palette shortcuts, palettes show movement and selection keys, approval/path-trust modals show their decision hotkeys, and active turns show queue/cancel keys.

- `Enter` submits (mid-turn: queue the new message for the next safe tool boundary; while an approval/path-trust modal is focused, non-empty text is queued instead of being swallowed)
- `Ctrl+J` inserts a newline
- `Esc` cancels the current turn (alias for Ctrl+C, mirrors Claude Code); also stops an armed `/loop`
- `Esc Esc` (idle, tapped within 500ms) opens the `/checkpoints` picker
- `Ctrl+C` cancels the current turn; stops an armed `/loop`; quits when neither is active
- `Ctrl+D` exits when input is empty
- `?` opens the cheatsheet when input is empty
- `Shift+Tab` cycles agent modes: normal → plan → auto → yolo → normal
- `PgUp` / `PgDn` scrolls the conversation transcript
- `Ctrl+Home` / `Ctrl+End` jumps to the top / bottom of the transcript

Bracketed paste is normalized before it reaches the input: CR/CRLF line endings become LF, large or multi-line text is collapsed behind a `[Pasted text #N: …]` marker and expanded on submit, and a trailing transport newline is trimmed so paste summaries do not count a phantom blank line.

Use the mouse wheel, `PgUp`/`PgDn`, and `Ctrl+Home`/`Ctrl+End` for transcript movement. Mouse support is wheel-only: yottacode does not handle clicks, hover, drag selection, popup controls, approval decisions, or cmdline focus. Terminal text selection may require the terminal's bypass modifier (commonly Shift-drag) while wheel reporting is active. When transcript history overflows the frame, a slim right-edge scrollbar shows the current position. Long ordinary approval previews and memory browsing also support the wheel; decisions and all other controls remain keyboard-only. Static scrollable popups such as `/usage` and `/inspect` use keyboard scrolling (↑/↓, PgUp/PgDn, Home/End where shown).

