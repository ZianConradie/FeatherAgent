#!/usr/bin/env bash
set -euo pipefail

here="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
python="${PYTHON:-python3}"

if ! command -v "$python" >/dev/null 2>&1; then
  echo "Python 3.10+ is required for the DDGS integration" >&2
  exit 1
fi
if ! "$python" -c 'import sys; raise SystemExit(0 if sys.version_info >= (3, 10) else 1)'; then
  echo "Python 3.10+ is required for the DDGS integration" >&2
  exit 1
fi

"$python" -m venv "$here/.venv"
"$here/.venv/bin/python" -m pip install --upgrade pip
"$here/.venv/bin/pip" install -r "$here/requirements.lock"
"$here/.venv/bin/python" -c 'import ddgs, trafilatura; print("DDGS integration ready")'
