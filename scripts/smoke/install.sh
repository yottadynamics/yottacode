#!/usr/bin/env bash
# Offline installer regression tests. Run with: bash scripts/smoke/install.sh
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
mkdir -p "$WORK/stubs" "$WORK/release"
export FIXTURE="$WORK/release" VERSION=9.8.7 NO_COLOR=1 SHELL=/bin/bash
BASE_PATH="$WORK/stubs:$PATH"
ARCHIVE=yottacode_9.8.7_linux_amd64.tar.gz

cat > "$WORK/stubs/uname" <<'EOF'
#!/bin/sh
case "$1" in
  -s) echo Linux ;;
  -m) echo x86_64 ;;
  *) exit 1 ;;
esac
EOF
cat > "$WORK/stubs/curl" <<'EOF'
#!/bin/sh
set -eu
case "$2" in
  */releases/latest) printf '%s\n' "${LATEST_RESPONSE:-'{"message": "no tag"}'}" > "$4" ;;
  */SHA256SUMS) cp "$FIXTURE/${SUMS_FILE:-SHA256SUMS}" "$4" ;;
  */*.tar.gz) cp "$FIXTURE/${2##*/}" "$4" ;;
  *) exit 1 ;;
esac
EOF
chmod +x "$WORK/stubs/uname" "$WORK/stubs/curl"

# A real tarball and checksum exercise download, verify, extract, and install.
cat > "$WORK/release/yottacode" <<'EOF'
#!/bin/sh
printf 'fixture invoked: %s\n' "$*"
EOF
tar -czf "$FIXTURE/$ARCHIVE" -C "$FIXTURE" yottacode
(
  cd "$FIXTURE"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$ARCHIVE" > SHA256SUMS
  else
    shasum -a 256 "$ARCHIVE" > SHA256SUMS
  fi
)
printf '%064d  %s\n' 0 "$ARCHIVE" > "$FIXTURE/wrong-sums"
printf '%s\n' '# no checksum for this platform' > "$FIXTURE/missing-sum"

fail() { printf '%s\n%s\n' "$1" "$output" >&2; exit 1; }
contains() { [[ "$output" == *"$1"* ]] || fail "Missing: $1"; }
excludes() { [[ "$output" != *"$1"* ]] || fail "Unexpected: $1"; }
run_installer() { PATH="$BASE_PATH" bash "$ROOT/install.sh" "$@" 2>&1; }

# Parse the actual printed command and run it from a different directory.
# This catches accidental reliance on PATH, cwd, or unquoted install paths.
check_command() {
  local args=$1 command
  command=$(printf '%s\n' "$output" | sed -n "s/^     \\(.* $args\\)$/\\1/p")
  [ -n "$command" ] || fail "No copy/paste command for: $args"
  (cd / && PATH="$BASE_PATH" bash -c "$command") | grep -Fxq "fixture invoked: $args" \
    || fail "Printed command did not run the installed binary: $command"
}

export HOME="$WORK/default home"
output=$(VERSION=latest LATEST_RESPONSE='{"tag_name": "v9.8.7"}' \
  PATH="$BASE_PATH" bash < "$ROOT/install.sh" 2>&1)
contains "added to $HOME/.bashrc"
check_command setup
check_command doctor
check_command '--permission-mode plan'
contains 'Do not edit files or run commands.'
output=$(run_installer)
contains "existing entry in $HOME/.bashrc"
[ "$(grep -Fc '# >>> yottacode >>>' "$HOME/.bashrc")" -eq 1 ]
output=$(BASE_PATH="$HOME/.yottacode/bin:$BASE_PATH" run_installer)
contains 'install directory is on PATH'
check_command setup

export HOME="$WORK/skip-rc" INSTALL_DIR="custom bin's"
# A different binary winning on PATH must not be used or removed.
printf '#!/bin/sh\nexit 7\n' > "$WORK/stubs/yottacode"
chmod +x "$WORK/stubs/yottacode"
output=$(cd "$WORK" && run_installer --no-modify-rc)
contains 'another yottacode is on PATH'
contains "add $WORK/$INSTALL_DIR to PATH if desired"
excludes 'sudo rm'
check_command setup
[ ! -e "$HOME/.bashrc" ]

# A custom directory is the one added to the rc file, if editing is enabled.
output=$(cd "$WORK" && run_installer)
check_command setup
[ "$(PATH="$BASE_PATH" bash -c '. "$HOME/.bashrc"; command -v yottacode')" = "$WORK/$INSTALL_DIR/yottacode" ]

# An rc edit failure must not hide the handoff to an installed binary.
export HOME="$WORK/blocked-rc"
mkdir -p "$HOME/.bashrc"
unset INSTALL_DIR
output=$(run_installer)
contains "could not update $HOME/.bashrc"
check_command setup

export HOME="$WORK/failed-install"
if output=$(VERSION=latest run_installer); then fail 'Malformed release response was accepted'; fi
contains 'latest release tag'
contains 'rerun with VERSION set'
excludes ' setup'
if output=$(SUMS_FILE=missing-sum run_installer); then fail 'Missing checksum was accepted'; fi
contains 'no SHA256SUMS entry'
contains 'choose a release with a matching checksum and retry'
if output=$(SUMS_FILE=wrong-sums run_installer); then fail 'Checksum mismatch was accepted'; fi
contains 'checksum mismatch'
contains 'do not install if it still fails verification'
excludes ' setup'
[ ! -e "$HOME/.yottacode/bin/yottacode" ]
if output=$(INSTALL_DIR="$FIXTURE/SHA256SUMS" run_installer); then fail 'Invalid install directory was accepted'; fi
contains 'choose a writable INSTALL_DIR and retry'
excludes ' setup'
[ ! -e "$HOME/.yottacode/cache/install.lock" ]

printf 'Installer regressions passed.\n'
