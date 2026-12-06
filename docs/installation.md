# Installation

This page covers every install path plus post-install configuration. For the fastest path (pre-built binary + setup wizard), see the [Try it in 60 seconds](../README.md#try-it-in-60-seconds) in the project README.

## Requirements

- Go 1.25+ for building from source
- A modern terminal for the interactive TUI
- A model provider: Ollama, OpenAI, Anthropic, Gemini, xAI, ChatGPT OAuth through `openai-auth`, GitHub Copilot through `copilot-auth`, or any OpenAI-compatible `/v1` API

## Installer script (recommended)

```bash
curl -fsSL https://raw.githubusercontent.com/yottadynamics/yottacode/main/install.sh | bash
```

The script detects your OS/arch (Linux + macOS, amd64 + arm64), resolves the latest GitHub release (or honors `VERSION=0.4.0` if set), verifies the archive against `SHA256SUMS`, and installs to `$HOME/.yottacode/bin/yottacode`. No `sudo` required. If the install directory is not on `PATH`, the script attempts to add it to your shell startup file, backing up the existing file first. It prints a full-path setup command that works immediately without restarting your shell.

Useful flags and env:

- `VERSION=0.4.0` — pin a version instead of "latest".
- `INSTALL_DIR=/custom/path` — override the install location.
- `--no-modify-rc` — skip the rc-file edit (pass it to the piped installer with `| bash -s -- --no-modify-rc`).
- `NO_COLOR=1` — disable ANSI colors and animations.

Re-running the installer upgrades in place. If it finds an existing installer entry in your shell startup file, it leaves the entry alone. If you changed `INSTALL_DIR`, check that the existing entry points to the new directory.

If installation fails:

- **Release lookup or download:** check access to GitHub and pick a tag with an archive for your platform from the [releases page](https://github.com/yottadynamics/yottacode/releases). Pipe the installer into `VERSION=0.4.0 bash`, substituting your chosen version.
- **Checksum missing or mismatched:** retry the download or pick a release with a matching `SHA256SUMS` entry. Do not bypass verification.
- **Install directory not writable:** pick a writable `INSTALL_DIR` and rerun; you do not need `sudo`.

## Homebrew

```bash
brew install yottadynamics/yottacode/yottacode
```

That taps `yottadynamics/homebrew-yottacode` on first use and installs the latest stable release binary for your CPU (macOS Apple silicon and Intel). It is a Homebrew formula: Homebrew downloads the same release archive the installer script uses and checks its pinned SHA-256; it never builds from source or from `main`. The binary is linked into Homebrew's `PATH` (`$(brew --prefix)/bin`), so no rc-file edit is needed.

Tap contents are generated as a formula under `Formula/yottacode.rb`.
The release workflow validates the generated archive matrix and updates the tap
only for stable tags.

On Linux, use the installer script above.

Equivalent two-step form:

```bash
brew tap yottadynamics/yottacode
brew install yottacode
```

Upgrade and remove with the usual commands:

```bash
brew upgrade yottacode
brew uninstall yottacode
```

Only stable releases reach the tap. Pre-release tags such as `v0.5.0-rc.2` are GitHub prereleases only; use the installer script with `VERSION=` to try one. Uninstalling leaves `~/.yottacode` (config, memory, sessions) in place.

Pick one install method per machine. The installer script keeps its own copy in `$HOME/.yottacode/bin`, and whichever directory comes first on `PATH` wins.

## Updating

`yottacode` checks GitHub for a newer release once per day on TUI startup. The check runs in the background after the TUI starts, is cached at `~/.yottacode/cache/update-check.json`, and runs **only** when the root interactive command launches into a real terminal — `yottacode run`, `yottacode --version`, scripts, and pipes never trigger it. GitHub, DNS, or network slowness never blocks first paint. When a newer release exists, you'll see a one-line in-session notice:

```
⚠ update · new release · 0.4.0 available · current 0.3.0 · https://github.com/yottadynamics/yottacode/releases/tag/v0.4.0
```

To upgrade, re-run the installer, run `brew upgrade yottacode` if you installed with Homebrew (the tap picks up a new stable release shortly after it is tagged), or download the new release from the linked release notes.

To disable the check entirely (CI, privacy, sandboxes): `export YOTTACODE_NO_UPDATE_CHECK=1`. To force a refresh: `rm ~/.yottacode/cache/update-check.json`.

## Manual binary install

<details><summary>Pinned download + manual extract</summary>

```bash
VERSION=0.2.0
# Swap linux/darwin and amd64/arm64 to match your machine
curl -fsSL https://github.com/yottadynamics/yottacode/releases/download/v${VERSION}/yottacode_${VERSION}_linux_amd64.tar.gz \
  | tar -xz
install -m 0755 ./yottacode "$HOME/.yottacode/bin/yottacode"
```

Archive matrix: `yottacode_${VERSION}_{linux,darwin}_{amd64,arm64}.tar.gz`. Each release also publishes a `SHA256SUMS` file for verification.

</details>

## Build from source

```bash
git clone https://github.com/yottadynamics/yottacode.git
cd yottacode
go build -o yottacode ./cmd/yottacode
```

Run it from the repo:

```bash
./yottacode --help
```

Install it onto your `PATH`:

```bash
sudo install -m 0755 ./yottacode /usr/local/bin/yottacode
```

Or install into a user-local bin directory:

```bash
mkdir -p ~/.local/bin
install -m 0755 ./yottacode ~/.local/bin/yottacode
```

Make sure `~/.local/bin` is on your `PATH`.

## Go install from a local checkout

From the repository root:

```bash
go install ./cmd/yottacode
```

This writes the binary to `$(go env GOPATH)/bin`.

## Cross-compile

```bash
GOOS=darwin GOARCH=arm64 go build -o yottacode-darwin-arm64 ./cmd/yottacode
GOOS=darwin GOARCH=amd64 go build -o yottacode-darwin-amd64 ./cmd/yottacode
GOOS=linux  GOARCH=arm64 go build -o yottacode-linux-arm64  ./cmd/yottacode
GOOS=linux  GOARCH=amd64 go build -o yottacode-linux-amd64  ./cmd/yottacode
```

## Supported platforms

- Linux: supported by source builds and release binaries
- macOS: supported by source builds and release binaries
- Windows: not a release target; run yottacode under WSL

## Sandbox image packages

The optional Podman command sandbox pulls two GHCR images when enabled:

- `ghcr.io/yottadynamics/yottacode-sandbox:latest` for `run_bash` and `run_tests`
- `ghcr.io/yottadynamics/yottacode-documents:latest` for document subprocess helpers

Published releases also tag both images with the release tag (for example
`ghcr.io/yottadynamics/yottacode-sandbox:v0.4.0`) plus a UTC date tag. If a pull
returns `401` or `not found`, the image package is private or not linked for
anonymous pulls; the image workflows verify anonymous pulls after publish so that
misconfiguration fails CI.

## Run the setup wizard (recommended)

yottacode does not guess a default model or endpoint. The fastest post-install path is the interactive wizard:

```bash
yottacode setup
```

On the welcome screen, press **Enter** on **> Next** to begin, or **Esc** to quit. Each provider appears on one line with a short description. The green `❯` follows the focused row. Use the arrow keys to move it and **Enter** to configure the provider. A separate `✓` means the provider is ready.

The wizard opens in a centered, thin-bordered frame that grows with the terminal up to 100 columns by 34 rows. Most screens center their content as a block, with options left-aligned for easy scanning. The frame stays the same size and position between steps and adjusts only when the terminal resizes. Semantic memory search centers its explanation and left-aligns the choices within a centered group. The final Review aligns its summary and actions to the left. It uses the same default theme as the main TUI (`yottacode-dark`) or the theme saved in your config. Themes with a background paint the entire wizard screen, inside and outside the frame, without changing your terminal’s background setting. Transparent themes leave your terminal background visible. On small terminals, the wizard drops the frame when needed and scrolls to keep the selected option or input visible. Use `Page Up` and `Page Down` to read more of a long screen.

The wizard writes `~/.yottacode/config.toml` and `~/.yottacode/.env` and probes providers where possible. Keyword memory search works by default without Ollama. The **Semantic memory search (optional)** step, immediately before **Review**, adds matching by meaning with a local embedding model without changing your assistant. The green `❯` marks the focused choice. **Skip for now (keyword search only)** is preselected on a fresh setup; on a rerun that preserves memory-search settings, it reads **Skip for now (keep existing settings)**.

As an assistant, Ollama must report an installed chat model before setup can select it. If it cannot, check `OLLAMA_HOST` or start Ollama, pull a chat model if needed, and press **r** to refresh or **Esc** to choose another provider. A normal rerun leaves existing provider profiles you did not configure alone.

For semantic search, setup offers only a verified loopback endpoint. If Ollama is remote, unverified, or unreachable, setup does not enable new embeddings. When you select an installed model (or explicitly select a download), setup shows the destination and asks before letting yottacode send prompts, memory notes, and past conversations used for automatic recall indexing. The endpoint you approve is saved with the model. Flag-driven setup never enables embeddings by detection: fresh configs use BM25, and reruns preserve retrieval settings, including on `--force` when the old config is valid. After changing embeddings with `/setup`, restart yottacode, then run `/memory reindex` for existing notes.

On the final **Review** screen, **Selected Configuration** lists your assistant and memory-search choice. A fresh setup that skips semantic search shows **Keyword only (semantic search skipped)**; a rerun that preserves memory-search settings shows **Keep existing settings**. **Changes to Apply** shows the config destination and whether setup will create, merge, or back up and replace the file. It also shows where newly entered API keys will be saved, if any, without displaying the keys. The green `❯` marks the focused action, as in the main TUI pickers: **Save and finish**, **Back** (returns to the semantic memory step), or **Quit without saving**.

If the installer script's binary is not on `PATH`, use the full path it printed. For the default install:

```bash
"$HOME/.yottacode/bin/yottacode" setup
```

Choose a chat or coding model as the active assistant. An embedding model is only for memory search; it cannot answer prompts.

If setup or the first session fails, run `yottacode doctor` (using the full binary path if needed). Fix the reported issue—for example, start Ollama and pull your chat model, or check your hosted provider's credentials, endpoint, and model access—then rerun `setup`. See [provider configuration](providers.md) for provider-specific help.

## Explore your first repository

After setup, start in plan mode from a repository you want to explore. Use the same full path if `yottacode` is still off `PATH`:

```bash
cd your-repo
yottacode --permission-mode plan
```

Try: “Summarize this repository and point me to its main entry points and tests. Do not edit files or run commands.”

## Or configure manually

### Local Ollama (no API key)

```bash
ollama serve
ollama pull <your-model-id>

export YOTTACODE_PROVIDER=ollama
export YOTTACODE_MODEL=<your-model-id>
export YOTTACODE_BASE_URL=http://localhost:11434/v1

yottacode
```

### ChatGPT OAuth (`openai-auth`)

```bash
yottacode openai-auth login

export YOTTACODE_PROVIDER=openai-auth
export YOTTACODE_MODEL=<your-model-id>     # /model list shows what your account allows
export YOTTACODE_BASE_URL=https://chatgpt.com/backend-api/codex

yottacode
```

`openai-auth` stores tokens under `~/.yottacode/auth/` with restrictive permissions; that directory is blocked from model reads and writes.

### GitHub Copilot (`copilot`)

```bash
yottacode copilot-auth login

export YOTTACODE_PROVIDER=copilot
export YOTTACODE_MODEL=claude-haiku-4.5
export YOTTACODE_BASE_URL=https://api.githubcopilot.com

yottacode
```

`copilot` uses GitHub's device code flow and bills against your Copilot subscription. Tokens and model cache live under `~/.yottacode/auth/`.

Other OpenAI-compatible endpoints (NVIDIA NIM's free tier, Groq, vLLM, ...) work the same way — see [Configuring providers](providers.md).
