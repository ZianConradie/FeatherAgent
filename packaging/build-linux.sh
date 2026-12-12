#!/usr/bin/env bash
# Linux package builder reuses the established Arch distribution payload/layout.
set -euo pipefail
root="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
out="${1:-$root/dist}"
mkdir -p "$out"
(cd "$root" && ./pack-dist.sh)
cp "$root/dist/featheragent-arch-x86_64.tar.gz" "$out/featheragent-linux-amd64.tar.gz"
(cd "$out" && sha256sum featheragent-linux-amd64.tar.gz > featheragent-linux-amd64.tar.gz.sha256)
