#!/usr/bin/env bash
# Independently qualifies the installed Linux distribution in Full, Terminal,
# Desktop and Headless modes. Each mode gets its own temporary package,
# install prefix, HOME and configuration directory under a single disposable
# root; no user data or source-tree state is touched.
set -euo pipefail

archive="${1:?archive path required}"
archive="$(CDPATH= cd -- "$(dirname -- "$archive")" && pwd)/$(basename -- "$archive")"
for required in tar sha256sum script stty timeout ldd; do
  if ! command -v "$required" >/dev/null 2>&1; then
    echo "required tool missing for mode smoke checks: $required" >&2
    exit 1
  fi
done
if [ -f "$archive.sha256" ]; then
  (cd "$(dirname "$archive")" && sha256sum -c "$(basename "$archive").sha256")
fi

base="$(mktemp -d "${TMPDIR:-/tmp}/fa-modes.XXXXXX")"
cleanup() {
  for root in "$base"/*; do
    [ -d "$root" ] || continue
    local launcher="$root/install path/bin/featheragent"
    if [ -x "$launcher" ]; then
      env HOME="$root/home" FEATHERAGENT_CONFIG_HOME="$root/user data" \
        FEATHERAGENT_PREFIX="$root/install path" "$launcher" gateway stop >/dev/null 2>&1 || true
    fi
  done
  rm -rf "$base"
}
trap cleanup EXIT

prepare_root() {
  local root="$1"
  mkdir -p "$root/home" "$root/project" "$root/user data" "$root/install path"
  tar -xzf "$archive" -C "$root"
}

# Extracts the package, installs into this mode's isolated prefix and checks the
# installed payload and launcher resolution shared by every mode.
install_mode() {
  local root="$1" pkg prefix
  prepare_root "$root"
  pkg="$root/featheragent"
  prefix="$root/install path"
  test -x "$pkg/install.sh"
  test -x "$pkg/bin/featheragent"
  test -x "$pkg/bin/feather-rtk"
  test -f "$pkg/share/ddgs/ddgs_bridge.py"
  test -f "$pkg/share/ddgs/setup.sh"
  test -f "$pkg/LICENSE-rtk"
  test -f "$pkg/rtk-ATTRIBUTION.md"
  test -f "$pkg/FeatherAgent-SKILL.md"
  test -f "$pkg/README.md"
  test -f "$pkg/SERVICE.md"
  test -f "$pkg/PROTOCOL.md"
  test -f "$pkg/RELEASE_NOTES_v0.7.1.md"
  test -f "$pkg/INSTALL.md"
  test -f "$pkg/THIRD_PARTY_NOTICES.md"
  test -f "$pkg/share/licenses/featherbrowser/THIRD_PARTY_NOTICES.md"
  test -f "$pkg/share/licenses/featherbrowser/licenses/BurntSushi-toml-COPYING.txt"

  if ! env HOME="$root/home" FEATHERAGENT_CONFIG_HOME="$root/user data" \
    FEATHERAGENT_PREFIX="$prefix" bash "$pkg/install.sh" >"$root/install.log" 2>&1; then
    cat "$root/install.log" >&2
    return 1
  fi

  test -x "$prefix/bin/featheragent"
  test -x "$prefix/lib/featheragent/bin/featheragent"
  test -x "$prefix/lib/featheragent/bin/feather-rtk"
  test -f "$prefix/lib/featheragent/share/ddgs/ddgs_bridge.py"
  test -f "$prefix/lib/featheragent/share/ddgs/requirements.lock"
  test -f "$prefix/lib/featheragent/share/ddgs/setup.sh"
  test -f "$prefix/lib/featheragent/LICENSE-rtk"
  test -f "$prefix/lib/featheragent/rtk-ATTRIBUTION.md"
  test -f "$prefix/lib/featheragent/README.md"
  test -f "$prefix/lib/featheragent/SERVICE.md"
  test -f "$prefix/lib/featheragent/PROTOCOL.md"
  test -f "$prefix/lib/featheragent/RELEASE_NOTES_v0.7.1.md"
  test -x "$prefix/lib/featheragent/uninstall.sh"
  test -f "$prefix/lib/featheragent/THIRD_PARTY_NOTICES.md"
  test -f "$prefix/lib/featheragent/share/licenses/featherbrowser/THIRD_PARTY_NOTICES.md"
  test -f "$prefix/lib/featheragent/share/licenses/featherbrowser/licenses/BurntSushi-toml-COPYING.txt"

  test "$(env HOME="$root/home" FEATHERAGENT_CONFIG_HOME="$root/user data" \
    "$prefix/bin/featheragent" --version)" = "v0.7.1"
  env HOME="$root/home" FEATHERAGENT_CONFIG_HOME="$root/user data" \
    "$prefix/bin/featheragent" --help >/dev/null 2>&1
  ! ldd "$prefix/lib/featheragent/bin/featheragent" | grep -q 'not found'
  test "$(env HOME="$root/home" FEATHERAGENT_CONFIG_HOME="$root/user data" \
    "$prefix/lib/featheragent/bin/feather-rtk" --version)" = "feather-rtk 0.1.0"
}

run_installed() {
  local root="$1" prefix="$2"
  shift 2
  env HOME="$root/home" FEATHERAGENT_CONFIG_HOME="$root/user data" \
    FEATHERAGENT_PREFIX="$prefix" "$prefix/bin/featheragent" "$@"
}

write_local_config() {
  local root="$1"
  mkdir -p "$root/user data/featheragent"
  cat >"$root/user data/featheragent/config.yaml" <<'EOF'
providers:
  local:
    base_url: http://127.0.0.1:1/v1
    api_key_env: FEATHER_LOCAL_TEST_KEY
models:
  main: main
subagents:
  main:
    model: local-test-model
    provider: local
    description: Local test model
EOF
  chmod 0600 "$root/user data/featheragent/config.yaml"
}

run_tui_pty() {
  local root="$1" prefix="$2" typescript="$3" ready="$4" schedule="$5"
  shift 5
  # The shell command receives literal paths; all paths are under mktemp dirs.
  local cmd="export TERM=xterm-256color; stty rows 30 cols 100; cd '$root/project' && env HOME='$root/home' FEATHERAGENT_CONFIG_HOME='$root/user data' FEATHERAGENT_PREFIX='$prefix' FEATHER_LOCAL_TEST_KEY=dummy '$prefix/bin/featheragent' $*"
  # Wait for the TUI to render its ready screen before sending keystrokes.
  # Under script(1) with no terminal emulator, terminal capability queries
  # can delay first render by several seconds; fixed input sleeps are flaky.
  (
    for _ in $(seq 1 600); do
      if grep -aq "$ready" "$typescript" 2>/dev/null; then
        break
      fi
      sleep 0.1
    done
    sleep 0.3
    TUI_TYPESCRIPT="$typescript" bash -c "$schedule"
  ) | timeout 120 script -qefc "$cmd" "$typescript" >/dev/null || {
    local status=$?
    echo "TUI smoke timed out or failed (status $status, expected $ready). Transcript tail:" >&2
    tail -c 8192 "$typescript" >&2 || true
    return "$status"
  }
}

# Full: complete installed payload, full runtime mock turn, RTK helper, gateway
# lifecycle and the live fullscreen TUI routed through the local gateway.
exercise_full() {
  local root="$base/full" prefix typescript
  install_mode "$root"
  prefix="$root/install path"
  mkdir -p "$root/rtk"
  printf 'package mode full line\n%.0s' {1..100} | \
    "$prefix/lib/featheragent/bin/feather-rtk" pipe -f go-test >"$root/rtk/output"
  test -s "$root/rtk/output"

  # Full runtime turn without starting a TUI or contacting a provider.
  run_installed "$root" "$prefix" --mock "$root/project" \
    >"$root/mock.out" 2>"$root/mock.err"
  grep -q 'hello from mock tool' "$root/mock.err"
  grep -Eq '^\[session [0-9a-f]{32}\]$' "$root/mock.err"
  run_installed "$root" "$prefix" --list-sessions >"$root/sessions.out"
  grep -q 'project' "$root/sessions.out"

  test "$(run_installed "$root" "$prefix" gateway status)" = "Gateway stopped"
  local started
  started="$(run_installed "$root" "$prefix" gateway start)"
  printf '%s\n' "$started" | grep -Eq '^Gateway running at http://127\.0\.0\.1:[0-9]+ \(pid [0-9]+\)$'
  local pid
  pid="$(printf '%s\n' "$started" | awk '{print $NF}' | tr -d ')')"
  run_installed "$root" "$prefix" gateway status | grep -q "pid $pid"
  run_installed "$root" "$prefix" gateway restart | grep -q '^Gateway restarted at '
  run_installed "$root" "$prefix" gateway status | grep -q '^Gateway running at '
  run_installed "$root" "$prefix" gateway stop
  test "$(run_installed "$root" "$prefix" gateway status)" = "Gateway stopped"
  if kill -0 "$pid" 2>/dev/null; then
    echo "gateway process $pid still alive after stop" >&2
    return 1
  fi

  # Live fullscreen TUI through the gateway, using an isolated local config.
  # /quit detaches only the client; no model request is issued.
  write_local_config "$root"
  typescript="$root/live-tui.log"
  run_tui_pty "$root" "$prefix" "$typescript" 'mode gateway' 'printf "/quit\r"; sleep 2'
  grep -aq 'mode gateway' "$typescript"
  grep -aq 'local-test-model' "$typescript"
  run_installed "$root" "$prefix" gateway status | grep -q '^Gateway running at '
  run_installed "$root" "$prefix" gateway stop
  test "$(run_installed "$root" "$prefix" gateway status)" = "Gateway stopped"
  echo "Full mode: passed"
}

# Terminal: deterministic TUI modes (`--mock --tui` and `--demo`) exercised in
# a pseudo-terminal, including a resolved mock turn and clean exit.
exercise_terminal() {
  local root="$base/terminal" prefix typescript
  install_mode "$root"
  prefix="$root/install path"

  typescript="$root/mock-tui.log"
  run_tui_pty "$root" "$prefix" "$typescript" 'mode mock' \
    'printf "hello\r"; for _ in $(seq 1 600); do grep -aq "FeatherAgent mock run" "$TUI_TYPESCRIPT" 2>/dev/null && break; sleep 0.1; done; printf "/quit\r"; sleep 2' --mock --tui
  grep -aq 'mode mock' "$typescript"
  grep -aq 'FeatherAgent mock run' "$typescript"

  typescript="$root/demo-tui.log"
  run_tui_pty "$root" "$prefix" "$typescript" 'mode demo' '
    for _ in $(seq 1 900); do
      if tail -c 65536 "$TUI_TYPESCRIPT" 2>/dev/null | grep -a "Demo complete" >/dev/null; then
        # Let the final streamed event finish before sending the command.
        sleep 1
        printf "/quit\r"
        sleep 2
        exit 0
      fi
      sleep 0.1
    done
    echo "Demo completion was not observed" >&2
    exit 1
  ' --demo
  grep -aq 'mode demo' "$typescript"
  grep -aq 'simulated' "$typescript"
  grep -aq 'Demo complete' "$typescript"

  # Mock and demo use in-process runtimes and must not start a gateway.
  test "$(run_installed "$root" "$prefix" gateway status)" = "Gateway stopped"
  test ! -e "$root/user data/featheragent/gateway/connection.json"
  echo "Terminal mode: passed"
}

# Desktop: installed routing rejects arguments, and the native desktop route
# reaches Wails/GTK and fails cleanly when no display is available. Interactive
# window rendering is intentionally left to the manual checklist.
exercise_desktop() {
  local root="$base/desktop" prefix
  install_mode "$root"
  prefix="$root/install path"
  write_local_config "$root"

  set +e
  local arg_error
  arg_error="$(run_installed "$root" "$prefix" desktop extra 2>&1)"
  local arg_rc=$?
  set -e
  if [ "$arg_rc" -eq 0 ] || ! printf '%s' "$arg_error" | grep -q 'desktop does not accept arguments'; then
    echo "desktop argument routing failed (rc=$arg_rc): $arg_error" >&2
    return 1
  fi

  set +e
  env -i PATH="$PATH" HOME="$root/home" \
    FEATHERAGENT_CONFIG_HOME="$root/user data" FEATHERAGENT_PREFIX="$prefix" \
    FEATHER_LOCAL_TEST_KEY=dummy DISPLAY=:9999 WAYLAND_DISPLAY= \
    timeout 20 "$prefix/bin/featheragent" desktop >"$root/desktop.out" 2>&1
  local display_rc=$?
  set -e
  run_installed "$root" "$prefix" gateway stop >/dev/null 2>&1 || true
  if [ "$display_rc" -eq 0 ] || [ "$display_rc" -eq 124 ]; then
    echo "desktop display failure check unexpected rc=$display_rc" >&2
    cat "$root/desktop.out" >&2
    return 1
  fi
  grep -q 'Platform Info' "$root/desktop.out"
  grep -Eiq 'display|gtk' "$root/desktop.out"
  test "$(run_installed "$root" "$prefix" gateway status)" = "Gateway stopped"
  echo "Desktop mode: passed (routing and headless-display failure; interactive GUI remains manual)"
}

# Headless: single explicit mock turn completes without a TUI or gateway and
# persists its session under the isolated configuration root.
exercise_headless() {
  local root="$base/headless" prefix
  install_mode "$root"
  prefix="$root/install path"

  run_installed "$root" "$prefix" --headless --mock "safe local prompt" \
    >"$root/headless.out" 2>"$root/headless.err"
  grep -q 'FeatherAgent mock run complete\.' "$root/headless.out"
  grep -Eq '^\[session [0-9a-f]{32}\]$' "$root/headless.err"
  ! grep -q $'\x1b\[?1049h' "$root/headless.out" "$root/headless.err"
  local id
  id="$(grep -E '^\[session [0-9a-f]{32}\]$' "$root/headless.err" | awk '{print $2}' | tr -d ']')"
  run_installed "$root" "$prefix" --list-sessions | grep -q "$id"
  test -d "$root/user data/featheragent/sessions/$id"
  test "$(run_installed "$root" "$prefix" gateway status)" = "Gateway stopped"
  test ! -e "$root/user data/featheragent/gateway/connection.json"
  echo "Headless mode: passed"
}

exercise_full
exercise_terminal
exercise_desktop
exercise_headless
