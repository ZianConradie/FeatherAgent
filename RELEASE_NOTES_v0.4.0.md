# FeatherAgent v0.4.0 — The Orchestration Update (Draft)

Status: development draft; not a published release.

## User-facing changes

- `/clear` removes completed ordinary tool panes from the current tiled view. It preserves conversation history/context, chat, running tools, todo/clarification panes, and subagent panes. Queued running panes remain eligible to appear as space opens.
- Maximum Panes is configurable in `/settings` and YAML as `max_panes`. It defaults to 8 and accepts 1–32; effective capacity also respects available terminal dimensions. Changes apply immediately.
- Delegation now passes a compact list of active assignments to later workers when no explicit context is supplied, helping agents coordinate without rejecting deliberate parallel review.

## Reliability and internal improvements

- Close racing worker creation releases its reserved concurrency slot.
- Added deterministic regression coverage for pane clearing, capacity, resize and subagent assignment/shutdown behavior.
- Existing async mailbox completion wakeups, bounded concurrency, permission forks, and disposable workers remain in use.

## Verification status

Pending final local, race, vet, package and native GitHub Actions verification. Not release-qualified until the development tracker records green results for all required platforms.

## Platform support

Linux AMD64 supported; Windows AMD64 beta; macOS AMD64 and ARM64 experimental (unchanged).
