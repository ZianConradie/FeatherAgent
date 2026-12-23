#!/usr/bin/env bash
set -euo pipefail
archive="${1:?archive path required}"
archive="$(CDPATH= cd -- "$(dirname -- "$archive")" && pwd)/$(basename -- "$archive")"
script_dir="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
work="$(mktemp -d "${TMPDIR:-/tmp}/fa-package-independent.XXXXXX")"
trap 'rm -rf "$work"' EXIT
(cd "$(dirname "$archive")" && sha256sum -c "$(basename "$archive").sha256")
tar -tzf "$archive" > "$work/list"
! grep -Eiq 'credentials|/\.git/|/\.venv/|rssmeasure' "$work/list"
tar -xzf "$archive" -C "$work"
pkg="$work/featheragent"
file "$pkg/bin/featheragent" | grep -q 'x86-64'
file "$pkg/bin/feather-rtk" | grep -q 'x86-64'
test -f "$pkg/share/ddgs/ddgs_bridge.py" -a -f "$pkg/LICENSE-rtk" -a -f "$pkg/FeatherAgent-SKILL.md"
test -f "$pkg/README.md" -a -f "$pkg/SERVICE.md" -a -f "$pkg/PROTOCOL.md" -a -f "$pkg/RELEASE_NOTES_v0.7.2.md"
test -f "$pkg/THIRD_PARTY_NOTICES.md" -a -f "$pkg/share/licenses/featherbrowser/THIRD_PARTY_NOTICES.md" -a -f "$pkg/share/licenses/featherbrowser/LICENSE"
test -f "$pkg/share/licenses/featherbrowser/licenses/BurntSushi-toml-COPYING.txt"
test -x "$pkg/uninstall.sh"
test ! -e "$pkg/bin/rssmeasure"
user="$work/user data"; mkdir -p "$user"
export FEATHERAGENT_PREFIX="$work/install path"
export FEATHERAGENT_CONFIG_HOME="$user"
cd "$work"
bash "$pkg/install.sh"
"$FEATHERAGENT_PREFIX/bin/featheragent" --help >/dev/null
test "$("$FEATHERAGENT_PREFIX/bin/featheragent" --version)" = "v0.7.2"
"$FEATHERAGENT_PREFIX/bin/featheragent" --demo --help >/dev/null
! ldd "$FEATHERAGENT_PREFIX/lib/featheragent/bin/featheragent" | grep -q 'not found'
test -f "$FEATHERAGENT_PREFIX/lib/featheragent/THIRD_PARTY_NOTICES.md" -a -f "$FEATHERAGENT_PREFIX/lib/featheragent/share/licenses/featherbrowser/THIRD_PARTY_NOTICES.md"
# Run a real RTK compression invocation independent of the source checkout.
printf 'package smoke line\n%.0s' {1..100} | "$FEATHERAGENT_PREFIX/lib/featheragent/bin/feather-rtk" pipe -f go-test > "$work/rtk-output"
test -s "$work/rtk-output"
printf preserve > "$FEATHERAGENT_PREFIX/lib/featheragent/credentials.json"
printf session > "$FEATHERAGENT_PREFIX/lib/featheragent/sessions"
mkdir -p "$FEATHERAGENT_CONFIG_HOME/featheragent"
printf 'config-preserve' > "$FEATHERAGENT_CONFIG_HOME/featheragent/config.yaml"
bash "$pkg/install.sh"
test "$(cat "$FEATHERAGENT_PREFIX/lib/featheragent/credentials.json")" = preserve
test "$(cat "$FEATHERAGENT_PREFIX/lib/featheragent/sessions")" = session
test -x "$FEATHERAGENT_PREFIX/lib/featheragent/uninstall.sh"
bash "$pkg/uninstall.sh"
test ! -e "$FEATHERAGENT_PREFIX/bin/featheragent"
test ! -e "$FEATHERAGENT_PREFIX/lib/featheragent"
test "$(cat "$FEATHERAGENT_CONFIG_HOME/featheragent/config.yaml")" = config-preserve

# Independent isolated runs of the installed Full, Terminal, Desktop and
# Headless modes, each with its own package extraction and install prefix.
bash "$script_dir/mode-smoke.sh" "$archive"
