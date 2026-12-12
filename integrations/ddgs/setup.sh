#!/usr/bin/env bash
# Provision the optional DDGS bridge into a machine-local virtual environment.
# Python is not required to build or run FeatherAgent's core functionality.
set -euo pipefail
here="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
venv="${FEATHERAGENT_DDGS_VENV:-$here/.venv}"

find_python() {
  if [ -n "${FEATHERAGENT_DDGS_PYTHON:-}" ]; then
    if [ -x "$FEATHERAGENT_DDGS_PYTHON" ]; then printf '%s\n' "$FEATHERAGENT_DDGS_PYTHON"; else command -v "$FEATHERAGENT_DDGS_PYTHON" 2>/dev/null; fi
    return
  fi
  if [ -n "${PYTHON:-}" ]; then
    if [ -x "$PYTHON" ]; then printf '%s\n' "$PYTHON"; else command -v "$PYTHON" 2>/dev/null; fi
    return
  fi
  for candidate in python3.13 python3.12 python3.11 python3.10 python3 python; do
    if command -v "$candidate" >/dev/null 2>&1 && "$candidate" -c 'import sys; raise SystemExit(sys.version_info < (3,10))' 2>/dev/null; then
      command -v "$candidate"; return 0
    fi
  done
  # Windows commonly exposes the Python launcher instead of python3 on PATH.
  if command -v py >/dev/null 2>&1 && py -3 -c 'import sys; raise SystemExit(sys.version_info < (3,10))' 2>/dev/null; then
    py -3 -c 'import sys; print(sys.executable)'; return 0
  fi
  return 1
}
python="$(find_python)" || {
  echo "[ddgs] Python 3.10+ not found; web tools remain unavailable. Install Python or set PYTHON to its executable, then rerun this script." >&2
  exit 1
}
if ! "$python" -c 'import sys; raise SystemExit(0 if sys.version_info >= (3,10) else 1)'; then
  echo "[ddgs] Python 3.10+ is required (selected: $python)." >&2
  exit 1
fi

echo "[ddgs] creating isolated environment: $venv"
"$python" -m venv "$venv"
venv_python="$venv/bin/python"
if [ -x "$venv/Scripts/python.exe" ]; then venv_python="$venv/Scripts/python.exe"; fi
"$venv_python" -m pip install --disable-pip-version-check --upgrade pip
"$venv_python" -m pip install --disable-pip-version-check -r "$here/requirements.lock"
"$venv_python" -c 'import ddgs, trafilatura; print("[ddgs] integration ready")'
