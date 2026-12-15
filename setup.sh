#!/usr/bin/env bash
# FeatherAgent development setup: builds and provisions every required component.
#
# Usage:
#   ./setup.sh              build FeatherAgent and feather-rtk, provision DDGS
#   ./setup.sh --dist       additionally assemble a self-contained Arch Linux
#                           x86-64 distribution under dist/featheragent/
#   ./setup.sh --verify     additionally run the complete verification suite
#
# Idempotent: repeated runs rebuild/refresh without touching configuration,
# credentials, memories, sessions or usage data.
set -euo pipefail

here="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
do_dist=0
do_verify=0
for arg in "$@"; do
  case "$arg" in
    --dist) do_dist=1 ;;
    --verify) do_verify=1 ;;
    -h | --help)
      sed -n '2,13p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "unknown option: $arg" >&2
      exit 2
      ;;
  esac
done

echo "[setup] FeatherAgent development setup ($here)"

# ---------------------------------------------------------------- Go runtime
if ! command -v go >/dev/null 2>&1; then
  echo "[setup] Go toolchain not found. Install go (for example: sudo pacman -S go) and rerun." >&2
  exit 1
fi

# ----------------------------------------------- Graphical application build
# The desktop client is compiled into featheragent (Wails/GTK4/WebKitGTK 6).
if [ "$(uname -s)" = "Linux" ]; then
  gui_missing=()
  if ! command -v pkg-config >/dev/null 2>&1; then
    gui_missing+=(pkg-config)
  else
    for module in gtk4 webkitgtk-6.0; do
      pkg-config --exists "$module" || gui_missing+=("$module")
    done
  fi
  if [ "${#gui_missing[@]}" -gt 0 ]; then
    echo "[setup] Graphical build dependencies missing: ${gui_missing[*]}" >&2
    echo "[setup] Install a C compiler and GUI development packages (Arch: sudo pacman -S --needed base-devel pkgconf gtk4 webkitgtk-6.0) and rerun." >&2
    exit 1
  fi
fi

if command -v npm >/dev/null 2>&1 && [ -d "$here/frontend/node_modules" ]; then
  echo "[setup] building embedded desktop frontend assets"
  (cd "$here/frontend" && npm run build)
else
  echo "[setup] using checked-in embedded desktop assets (run 'cd frontend && npm ci && npm run build' to refresh)"
fi

echo "[setup] building featheragent and graphical desktop client"
(cd "$here" && go build -trimpath -ldflags="-s -w" -o "$here/bin/featheragent" ./cmd/featheragent)

# ------------------------------------------------------------ RTK companion
if [ -f "$here/integrations/rtk/target/release/feather-rtk" ]; then
  echo "[setup] feather-rtk already built"
elif command -v cargo >/dev/null 2>&1; then
  echo "[setup] building feather-rtk (Rust companion)"
  (cd "$here/integrations/rtk" && cargo build --release --locked --bin feather-rtk)
else
  echo "[setup] Cargo not found and no prebuilt feather-rtk; RTK compression will be disabled." >&2
fi

# -------------------------------------------------------- DDGS Python bridge
# Optional integration: failure to provision web dependencies does not prevent
# FeatherAgent's core Go application or terminal tools from being built.
venv_python="$here/integrations/ddgs/.venv/bin/python"
if [ -x "$here/integrations/ddgs/.venv/Scripts/python.exe" ]; then
  venv_python="$here/integrations/ddgs/.venv/Scripts/python.exe"
fi
if [ -x "$venv_python" ] && "$venv_python" -c 'import ddgs, trafilatura' >/dev/null 2>&1; then
  echo "[setup] DDGS virtual environment already provisioned"
else
  echo "[setup] provisioning optional DDGS virtual environment (ddgs, trafilatura)"
  if ! "$here/integrations/ddgs/setup.sh"; then
    echo "[setup] warning: DDGS unavailable; core FeatherAgent functionality remains available" >&2
  fi
fi
# ------------------------------------------------------------------- verify
if [ "$do_verify" -eq 1 ]; then
  echo "[setup] running verification suite"
  "$here/verify.sh"
fi

# --------------------------------------------------------------------- dist
if [ "$do_dist" -eq 1 ]; then
  echo "[setup] assembling Arch Linux x86-64 distribution"
  "$here/pack-dist.sh"
fi

echo "[setup] done"
