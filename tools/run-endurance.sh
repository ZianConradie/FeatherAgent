#!/usr/bin/env bash
# Run the bounded local endurance harness with a chosen number of turns.
#
# Usage:
#   tools/run-endurance.sh [turns]
#   FEATHERAGENT_ENDURANCE_TURNS=500 tools/run-endurance.sh
#
# The harness uses a temporary workspace, session store, and archive, runs the
# real session runtime with a deterministic local provider, and never calls a
# paid provider. Metrics are logged at the end; this is a bounded endurance
# probe, not a multi-hour load test.
set -euo pipefail

here="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
cd "$here/.."

turns="${1:-${FEATHERAGENT_ENDURANCE_TURNS:-200}}"
if ! [[ "$turns" =~ ^[0-9]+$ ]] || [ "$turns" -lt 1 ]; then
  echo "turns must be a positive integer" >&2
  exit 1
fi

FEATHERAGENT_ENDURANCE_TURNS="$turns" go test ./internal/benchmark -run '^TestEnduranceHarness$' -count=1 -v -timeout=30m
