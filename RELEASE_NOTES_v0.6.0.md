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
- Provider-specific live behavior and interactive manual Windows/macOS qualification remain outstanding; manual Linux TUI and desktop checks passed on Arch Linux GNOME/Wayland. Native CI run `50496391125` on `0062097` passed all four native targets for applicable build, packaging, integration and complete Go test checks. Earlier failures were resolved by archive handle, path canonicalization, Windows fixture command, test synchronization and goal test deadline/ordering fixes. Automated native qualification does not replace manual Windows/macOS qualification. Milestone 6.8 is complete; platform labels remain Linux AMD64 supported, Windows AMD64 beta, and macOS AMD64/ARM64 experimental.

## Verification status

This candidate passed Go tests, race tests, `go vet`, Go builds, frontend tests/type checks/build, Wails binding checks, and benchmark tests locally. Linux package smoke and non-interactive mode checks passed. The maintainer reported all seven manual Linux checks passed on Arch Linux GNOME/Wayland using the package from commit `91867c7`: isolated installation and DDGS provisioning, demo TUI, mock TUI and clean exit, live gateway TUI with a localhost-only configuration, headless mock execution and session persistence, desktop GUI interaction/session selection/settings/relaunch/gateway lifecycle, and cleanup. An optional `PySocks` warning during DDGS provisioning did not prevent installation. Native CI initially failed across platforms, and each failure was resolved: run `50468489190` on `462c17e` failed Windows AMD64 and macOS AMD64/ARM64, fixed by an archive handle leak fix, differential-read test path canonicalization, Windows-compatible integration fixture commands and TUI test synchronization; run `50489850949` on `9599c52` failed Windows AMD64 and macOS AMD64 on `TestNetworkClientSupportsSecondClientAndReplaysAfterDetach`, fixed by waiting for terminal `agent.completed` before detach/reconnect; and run `50494485706` on `c7b93a4` failed Windows AMD64 only on `TestGoalDefaultsJudgeModelUnlimitedRoundsAndPersistsGoalID`, fixed by replacing a 5-second total deadline that covered a 4.71-second first round under CI contention with bounded 20–30 second waits and subscribing before `StartGoal`. Native CI run `50496391125` on `0062097` then passed all four targets for every applicable build, packaging, integration and complete Go test suite check. Milestone 6.8 is complete. Automated native qualification does not replace interactive manual Windows/macOS qualification, which remains outstanding; interactive GUI qualification on those platforms is not claimed. See [RELEASE_QUALIFICATION_V0.6.0.md](RELEASE_QUALIFICATION_V0.6.0.md) before distribution.
