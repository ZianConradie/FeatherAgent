#!/usr/bin/env bash
# FeatherAgent complete verification suite.
set -euo pipefail

here="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
cd "$here"

unformatted="$(gofmt -l cmd internal)"
if [ -n "$unformatted" ]; then
  echo "gofmt needed:" >&2
  echo "$unformatted" >&2
  exit 1
fi
go vet ./...
go build ./...
go test -count=1 ./...
go test -race ./...
if command -v git >/dev/null 2>&1 && [ -d .git ]; then
  git diff --check
fi
echo "verification passed"
