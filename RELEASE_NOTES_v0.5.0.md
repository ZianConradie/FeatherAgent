# FeatherAgent v0.5.0 — Graphical Interface and Gateway Release

FeatherAgent v0.5.0 adds a native graphical desktop client alongside the fullscreen TUI and moves live clients onto a local managed gateway. Both interfaces share the same runtime, tools, permissions, sessions, usage accounting and safety boundaries.

## Highlights

- **Native graphical interface** (`featheragent desktop`): tiled workspace, streamed responses, structured Todo pane, tool-specific rendering, reasoning blocks, permission/clarification dialogs, session search/management, settings editor, usage panel, personal terminals and copy/cancel/clear/new-session commands.
- **Local gateway architecture:** one managed per-user gateway process owns session runtimes and presents an authenticated, versioned loopback HTTP/WebSocket contract. Live TUI and desktop clients attach with sequenced events, bounded replay, bounded history paging and automatic reconnection. See `PROTOCOL.md` and `SERVICE.md`.
- **Reliability and parity fixes:** fresh context usage across model rounds, retryable Stop/cancel for stalled turns, actionable configuration-busy errors, removal of stale historical tool reconstruction text, correct demo/mock mode reporting, session/generation guards against stale events and responses, and profile-tailored config handling.
- **Pane management:** maximum eight visible panes by default (configurable 1–32), running/protected panes never evicted, queue-on-full, immediate replacement of eligible completed panes, completion-based retention timers, previous-turn ordinary completed pane clearing on new prompts, protected `/clear`, largest-chat preservation, manual resizing/pinning/rearrangement.
- **Command parity:** GUI advertises only its implemented commands (`/cancel`, `/clear`, `/copy`, `/model`, `/new`, `/permissions`, `/settings`, `/usage`); the TUI advertises the full implemented set. Unsupported or interface-specific commands are documented in `README.md`.
- **Documentation and packaging:** README, changelog, gateway/lifecycle/troubleshooting guides, command matrix, history/replay limits and platform notes updated. Linux installer/build tooling accounts for GTK4/WebKitGTK 6 graphical dependencies. The obsolete `cmd/rssmeasure` development utility was removed from production packaging while benchmarks/tests remain.

## Compatibility and upgrade

- This release uses the local network protocol `v1` with compatibility handshake level 1. Update the client and gateway together. If the client reports an incompatible running gateway, stop it when it has no active work (`featheragent gateway stop`) and start the new build.
- Gateway lifecycle commands: `featheragent gateway start|stop|restart|status`. `desktop` and live TUI auto-start the gateway when stopped.
- Reinstalling the Linux package preserves configuration, credentials, sessions, memories and usage data.
- Existing projects' `.featheragent` state and JSONL sessions remain compatible. Event replay, queues and pending interactions are in-memory and are not restored after a gateway restart.

## Platform support

- Linux AMD64 — supported. Graphical runtime requires GTK4, WebKitGTK 6, libsoup3, libsecret, graphene and vulkan-icd-loader plus a display session.
- Windows AMD64 — beta. Graphical runtime requires the WebView2 runtime. Desktop personal terminals use native ConPTY. Gateway credentials and identity files are restricted to the current user's Windows DACL (ownership accepts the token user SID or the token's default file-owner SID for elevated accounts); inaccessible or unverifiable gateway processes are left untouched rather than automatically replaced.
- macOS AMD64 and ARM64 — experimental; native automated checks only, manual macOS qualification unavailable.

Automated CI/packaging tests do not replace interactive manual qualification.

## Known limitations

- History paging is bounded (1–1000 records per page, 8 MiB per page, desktop initial tail 500 records; encoded records capped at 64 MiB with 4 MiB chunk transport). Presentation snapshots contain at most the most recent 64 messages within a 1 MiB budget.
- Gateway event replay is bounded in memory (default 1,024 events, 16 MiB budget, 64-event subscriber buffer); slow subscribers disconnect and recover by snapshot/replay. Queue entries and pending interactions do not survive gateway restart or interrupted execution.
- Plan-mode terminal execution remains disabled pending sandbox hardening for filesystem Unix sockets outside the private runtime path.
- Shared configuration changes generally require a gateway restart; shared permission changes fail closed for new execution until restart or a session override.
- Web extraction is limited to the optional DDGS integration and public HTTP(S) HTML/XHTML/text; no JavaScript rendering, authentication, cookies, PDFs/office docs or persistent cache.
- Subagents share the working tree without automatic same-file write serialization, cannot recursively delegate and are disposable.
- Clipboard availability depends on the desktop/terminal environment; TUI `Ctrl+Shift+C` may be intercepted, with `Alt+C` as fallback.
- Historical benchmark documents describe local measurements and methodology, not performance guarantees or equivalent billing comparisons.

## Verification summary

Release validation covers the full Go test suite, race-enabled suite, `go vet`, formatting checks, `git diff --check`, frontend tests/typecheck/production build, Wails binding integrity, `verify.sh`, repeated gateway/client/transport/desktop/deployment tests (`-count=10`), Linux package build/smoke validation, and isolated mock runtime smoke tests. See the release report accompanying this candidate for exact results and remaining platform qualifications.

## Release candidate

- Binary: `dist/rc-v0.5.0-graphical/featheragent`
- SHA-256: `0edac18b51c27d6b04915b0ff475625542bf5f94bd6615ed100523815c505558`
- Linux distribution artifact: `featheragent-linux-amd64.tar.gz` with a matching `.sha256` sidecar (the artifact is rebuilt from the final sources; see its sidecar for the exact checksum).
