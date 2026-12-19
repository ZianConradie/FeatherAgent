# FeatherAgent v0.6.0 — The Efficiency Update

FeatherAgent v0.6.0 strengthens autonomous goal execution, context management, persistent recall, usage accounting, and delegated-agent lifecycle controls.

## Highlights

- **Goal mode:** persistent objectives, progress tracking, bounded execution and review, amendment handling, and lifecycle recovery across the TUI, desktop client, and gateway.
- **Context management:** progressive compaction, protected-fact retention, changed-file reads, repeated-read reduction, and archive-backed recall.
- **Subagent safety:** workers cannot control or recursively delegate other workers; parent-owned lifecycle and bounded admission handling remain enforced.
- **Usage and cache accounting:** session-level usage persistence and cache-aware reporting preserve unknown provider cache values rather than treating them as zero.
- **Benchmark qualification:** controlled local comparison against frozen v0.5.0, with optimization-sensitive shared scenarios and current-only mechanisms reported separately. The measured results include regressions as well as current-only improvements; they are local estimates and not billed provider usage or general savings claims.
- **Desktop and gateway:** retain v0.5.0 protocol `v1` compatibility and preserve existing gateway/session data during lifecycle operations.

## Compatibility and upgrade

- The gateway transport remains protocol `v1`; clients and gateway should be upgraded together. If a running gateway reports an incompatible build, stop it when no work is active, then start the updated application.
- Existing v0.5.0 session files remain readable without destructive migration. Back up session and configuration data before manual filesystem changes.
- Reinstalling packages is designed to preserve configuration, credentials, sessions, memories, and usage data. Review the platform-specific package instructions before upgrading.

## Platform support

- Linux AMD64 — supported; desktop mode requires GTK4, WebKitGTK 6 and a graphical session.
- Windows AMD64 — beta; desktop mode requires WebView2.
- macOS AMD64 and ARM64 — experimental; native automated build/package checks do not replace manual qualification.

Automated tests do not replace interactive manual platform testing.

## Known limitations

- Scripted benchmark results do not measure provider cache hits/performance, billed cost, live latency, or semantic model quality. Live-provider behavior, billed costs and semantic quality remain unverified. See [COMPARATIVE_EFFICIENCY_V0.6.0.md](internal/benchmark/COMPARATIVE_EFFICIENCY_V0.6.0.md) for measured scenarios and limitations.
- Subagents share a working tree; concurrent same-file edits still need coordination.
- Provider-specific live behavior and manual Windows/macOS qualification remain outstanding; manual Linux TUI and desktop checks passed on Arch Linux GNOME/Wayland. Native CI run `50494485706` passed Linux AMD64, macOS AMD64 and macOS ARM64 but still failed Windows AMD64 on a goal test whose 5-second total deadline covered a 4.71-second first round under CI contention; a test-only deadline and ordering fix passes repeated and full local verification, and native requalification remains pending. Milestone 6.8 is reopened until requalified.

## Verification status

This candidate passed Go tests, race tests, `go vet`, Go builds, frontend tests/type checks/build, Wails binding checks, and benchmark tests locally. Linux package smoke and non-interactive mode checks passed. The maintainer reported all seven manual Linux checks passed on Arch Linux GNOME/Wayland using the package from commit `91867c7`: isolated installation and DDGS provisioning, demo TUI, mock TUI and clean exit, live gateway TUI with a localhost-only configuration, headless mock execution and session persistence, desktop GUI interaction/session selection/settings/relaunch/gateway lifecycle, and cleanup. An optional `PySocks` warning during DDGS provisioning did not prevent installation. However, native CI run `50468489190` on commit `462c17e` passed Linux AMD64 but failed Windows AMD64 and macOS AMD64/ARM64; fixes addressed an archive handle leak, test path canonicalization, POSIX-only integration fixture commands, and a TUI test synchronization race. Native CI run `50489850949` on `9599c52` then passed Linux AMD64 and macOS ARM64 but failed Windows AMD64 and macOS AMD64 on `TestNetworkClientSupportsSecondClientAndReplaysAfterDetach` because the test waited for a streamed `assistant_delta` rather than terminal turn completion; the test now waits for `agent.completed` without changing production persistence or reconnection behavior. Native CI run `50494485706` on `c7b93a4` passed Linux AMD64, macOS AMD64 and macOS ARM64 but failed Windows AMD64 only on `TestGoalDefaultsJudgeModelUnlimitedRoundsAndPersistsGoalID`, where a 5-second total test deadline expired after a 4.71-second first round under Windows CI persistence contention despite goal continuation being triggered synchronously after rejection. Goal lifecycle tests now use bounded 20–30 second waits, and the reconnection test subscribes before starting; production behavior and assertions remain unchanged. The fixes pass repeated runs, race-detector runs, goal lifecycle checks, and the sequential local Go suite, but native CI requalification is pending and milestone 6.8 remains reopened. Windows/macOS native execution and interactive GUI qualification remain outstanding. See [RELEASE_QUALIFICATION_V0.6.0.md](RELEASE_QUALIFICATION_V0.6.0.md) before distribution.
