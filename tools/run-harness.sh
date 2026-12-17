#!/usr/bin/env bash
# Launch the temporary interactive gateway testing harness.
#
# Usage:
#   tools/run-harness.sh [demo|status-flash]
#   FEATHERAGENT_HARNESS_SCENARIO=status-flash tools/run-harness.sh
#
# This harness runs the real gateway, HTTP transport and client TUI on an
# ephemeral loopback port using temporary session/usage/config directories and
# an isolated workspace. It never modifies the installed FeatherAgent or the
# normal per-user gateway, never calls a paid provider, and cleans up its
# temporary resources on exit.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
cd "$here/.."

if ! command -v go >/dev/null 2>&1; then
	echo "go is required to run the harness" >&2
	exit 1
fi

scenario="${1:-${FEATHERAGENT_HARNESS_SCENARIO:-demo}}"

go run ./internal/harness/cmd --scenario "$scenario"
