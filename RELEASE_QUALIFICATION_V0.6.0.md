# FeatherAgent v0.6.0 release qualification

## Scope and status

Qualifies the v0.6.0 release candidate from the 6.7 efficiency checkpoint, including the milestone 6.8 release qualification. No provider calls, push, tag, publication, or v0.7.0 work were performed.

- **Milestone 6.8 — reopened for cross-platform requalification.** Automated verification and maintainer-reported manual Linux GUI/TUI qualification passed on Arch Linux GNOME/Wayland using the package from commit `91867c7`. Native CI run `50468489190` on `462c17e` failed Windows AMD64 and macOS AMD64/ARM64. Native CI run `50489850949` on `9599c52` passed Linux AMD64 and macOS ARM64, but Windows AMD64 and macOS AMD64 failed `TestNetworkClientSupportsSecondClientAndReplaysAfterDetach` because the test synchronized on a streamed delta rather than turn completion. After that test-only fix, native CI run `50494485706` on `c7b93a4` passed Linux AMD64, macOS AMD64, and macOS ARM64, but Windows AMD64 failed `TestGoalDefaultsJudgeModelUnlimitedRoundsAndPersistsGoalID` because its 5-second total test deadline expired after a 4.71-second first round under Windows CI persistence contention. Heavier bounded test wait deadlines and one missing-event test ordering fix are committed locally; native CI requalification is pending.
- **Windows AMD64 (beta):** native qualification remains outstanding; status remains beta. Native CI run `50494485706` passed all but the goal test deadline above; requalification is required after the latest test-only fix.
- **macOS AMD64 and ARM64 (experimental):** native qualification remains outstanding; status remains experimental. Both passed native CI run `50494485706`; requalification is pending after the latest test-only fix.

## Automated verification (agent-run)

| Gate | Result |
|---|---|
| Native CI run `50468489190` (`462c17e`) | **Failed cross-platform qualification.** Linux AMD64 passed; Windows AMD64 failed 185 tests; macOS AMD64 and ARM64 failed `TestDifferentialReadExactReconstruction` |
| Native CI run `50489850949` (`9599c52`) | **Partially passed.** All four targets built and packaged. Linux AMD64 and macOS ARM64 passed; Windows AMD64 and macOS AMD64 each failed only `TestNetworkClientSupportsSecondClientAndReplaysAfterDetach` |
| Native CI run `50494485706` (`c7b93a4`) | **Partially passed.** All four targets built and packaged. Linux AMD64, macOS AMD64 and macOS ARM64 passed; Windows AMD64 failed only `TestGoalDefaultsJudgeModelUnlimitedRoundsAndPersistsGoalID` after a 4.71-second first round exhausted its 5-second total test deadline |
| Repeated affected desktop test after round-two fix | Passed 500 sequential runs and 50 race-detector runs (`TestNetworkClientSupportsSecondClientAndReplaysAfterDetach`) |
| Repeated affected goal test after round-three fix | Passed 500 sequential runs and 50 race-detector runs (`TestGoalDefaultsJudgeModelUnlimitedRoundsAndPersistsGoalID`) |
| Post-round-three goal lifecycle tests | Passed across `internal/gateway`, `internal/transport`, `internal/desktop`, `internal/integration`, and `internal/goal` with `GOMAXPROCS=1`, `-p 1`, `-parallel 1` |
| Post-round-three sequential local Go suite | Passed; `GOMAXPROCS=1`, `-count=1 -p 1 -parallel 1 ./...`, all packages |
| Post-round-three `go vet` and cross-compilation | Passed for `internal/gateway`, `internal/transport`, `internal/desktop`, and `internal/integration`; Windows AMD64 test binaries compiled for gateway and transport |
| Post-round-two sequential local Go suite | Passed; `GOMAXPROCS=1`, `-count=1 -p 1 -parallel 1 ./...`, all packages |
| Post-fix sequential local Go suite | Passed; `GOMAXPROCS=1`, `-count=1 -p 1 -parallel 1 ./...`, all packages |
| Post-fix targeted `go vet` | Passed for `internal/archive`, `internal/tools`, `internal/integration`, `internal/desktop`, and `internal/tui` |
| Post-fix cross-compilation | Windows AMD64 test binaries compiled for `internal/archive`, `internal/integration`, and `internal/desktop`; macOS ARM64 `internal/tools` and macOS AMD64 `internal/archive` test binaries compiled |
| Go test suite | Passed after version update; 1,009 tests, 41 packages |
| Go race suite | Passed after version update; 1,009 tests, 41 packages |
| `go vet` | Passed after version update |
| Go build | Passed after version update |
| Frontend tests | Passed after version update; 88 tests |
| Svelte/TypeScript checks | Passed after version update; 344 files, 0 errors/warnings |
| Frontend production build | Passed after version update; 218 modules |
| Wails binding integrity | Passed after version update; 2 tests |
| Benchmark suite | Passed after version update; 40 tests |
| Packaging smoke checks | Passed on rebuilt Linux AMD64 package; extraction, install, help/version, dynamic libraries, RTK, reinstall preservation and cleanup passed, plus independent Full, Terminal, Desktop and Headless mode qualification in isolated directories |
| Gateway, deployment, desktop and transport focused tests | Passed; 58 tests across 4 packages |
| Wails binding integrity rerun | Passed; 2 tests |
| Post-6.8 packaging and deployment rerun | Passed; `cmd/featheragent`, `internal/deployment`, `internal/desktop` with `GOMAXPROCS=1`, `-p 1`, `-parallel 1`; includes new stale-packaging regression tests |
| Post-6.8 Linux packaging smoke rerun | Passed; rebuilt `featheragent-arch-x86_64.tar.gz` checksum and all existing plus new mode checks |

### Linux packaged build and isolated mode coverage

- **Linux AMD64 package:** isolated package smoke passed from the rebuilt package. Verified archive checksum, package contents and architecture, isolated installation under a spaced path, executable help/version, resolved shared libraries, real RTK compression, reinstall preservation of credentials/session files, and cleanup. Original failure cause: stale ignored `bin/featheragent` was v0.5.0, so package was assembled from the wrong build artifact; a fresh v0.6.0 build fixed it. `pack-dist.sh` now derives the intended application version from `cmd/featheragent/main.go` and the RTK version from `integrations/rtk/Cargo.toml`, rejects stale `bin/featheragent` or `feather-rtk` before replacing `dist/featheragent`, and rechecks the copied package binaries before creating the archive. Regression tests cover stale application and RTK binaries, preservation of an existing distribution on failure, and successful matching-version packaging.
- **Full mode automated coverage:** installed independently in its own temporary package, prefix, HOME and configuration directory. Verified executable launcher and installed payload, version `v0.6.0`, help, resolved shared libraries, RTK `feather-rtk 0.1.0` and compression, mock runtime turn, session listing, gateway `status`/`start`/`status`/`restart`/`status`/`stop`/`status` with the stopped PID gone, and the live fullscreen TUI routed through the gateway in a pseudo-terminal using an isolated localhost-only config. `/quit` exited cleanly; the gateway remained running until `gateway stop`, then reported stopped. No provider request was made. This automated pseudo-terminal smoke is separate from the maintainer-reported manual TUI check below.
- **Terminal mode automated coverage:** installed independently and exercised with `featheragent --mock --tui` and `featheragent --demo` in a pseudo-terminal. Verified TUI rendering (`mode mock`/`mode demo`), a completed mock turn (`FeatherAgent mock run`), simulated demo output, and clean `/quit` exit with no gateway process or connection metadata created.
- **Desktop mode automated coverage:** installed independently, verified `featheragent desktop extra` argument rejection, and verified `featheragent desktop` reaches the native Wails/GTK window layer (`Platform Info`) and fails cleanly with a non-zero status when `DISPLAY=:9999` is unavailable; gateway cleanup left status stopped. Interactive window rendering, mouse/keyboard interaction, settings and relaunch are not covered by this automated check and are reported under maintainer manual verification below.
- **Headless mode automated coverage:** installed independently and ran `featheragent --headless --mock "safe local prompt"`. Verified completion output, session ID, persisted session under the isolated config root, no alternate-screen TUI escape sequences, no gateway or connection metadata, and session listing.

## Native CI failures and corrective changes

Native CI run `50468489190` on `462c17e` built and ran Linux AMD64, Windows AMD64, and macOS AMD64/ARM64, but the Go test step failed outside Linux.

- **Archive handle leak on Windows:** `ArchiveSession` kept an append-only file handle open after each write, so Windows rejected archive deletion/compaction renames and temporary-directory cleanup with sharing violations across archive, session, benchmark, gateway, compaction, goal mode, desktop, transport, and integration tests. Appends now open, write, fsync, and close per record, and disk compaction closes the source handle before replacing the file. A regression test checks that the archive handle is released after append and delete.
- **Differential read test path canonicalization:** `TestDifferentialReadExactReconstruction` compared a resolved output path from `FileSystem.resolve` (`filepath.EvalSymlinks`) against an unresolved `t.TempDir()` path, producing `/private/var` versus `/var` on macOS and expanded versus 8.3-short paths on Windows. The test now computes the expected canonical path first; production resolution behavior is unchanged.
- **Windows integration fixture shell syntax:** Production runtime integration tests embedded POSIX `for i in $(seq ...)`, `true`, and `sleep 30` commands that produced PowerShell `ParserError` failures on Windows. Test fixtures now generate equivalent PowerShell commands on Windows and POSIX shell commands elsewhere, with a focused fixture-syntax test. The production PowerShell wrapper was not changed.
- **Test synchronization:** The TUI configuration notification test now waits for the asynchronous adapter event instead of polling with an immediate non-blocking loop under `GOMAXPROCS=1`. The desktop reconnect test was also adjusted to wait for persisted history, but that synchronization was insufficient and was corrected after native CI run `50489850949` as described below.

### Native CI run `50489850949` (`9599c52`) and round-two test fix

All four targets built and packaged. Linux AMD64 and macOS ARM64 passed. Windows AMD64 and macOS AMD64 each failed exactly one test, `TestNetworkClientSupportsSecondClientAndReplaysAfterDetach` (`backend_test.go:497: reattached snapshot did not restore persisted assistant history`).

The failure was a test synchronization race, not a production persistence or reconnection defect. During a turn, the session runtime persists each streamed `assistant_delta` record before the turn finishes, while the gateway subscription snapshot reads authoritative runtime history updated by the final `agent.context_snapshot`. The round-two test wait considered the assistant text present as soon as the streamed delta existed in `History`, so on slower platform schedules it detached and reconnected while the turn was still in flight; the snapshot then legitimately reflected the incomplete runtime history. The gateway publishes `agent.completed` only after applying the final context snapshot, so the test now waits for that terminal event before detaching and reconnecting. Production persistence/reconnection code and assertions were unchanged.

Local verification passed 500 repeated runs and 50 race-detector runs of the affected test, plus the complete sequential local Go suite. Native CI requalification is still required before milestone 6.8 can be recorded complete again.

### Native CI run `50494485706` (`c7b93a4`) and round-three test timeout fix

All four targets built and packaged. Linux AMD64, macOS AMD64, and macOS ARM64 passed. Windows AMD64 failed only `TestGoalDefaultsJudgeModelUnlimitedRoundsAndPersistsGoalID` (`goal_test.go:77: goal did not complete; last update = ... Action:rejected ... Rounds:1`).

The failure was an overly tight test deadline under Windows CI contention, not a goal continuation, judging, or persistence defect. The test used one 5-second deadline for all three goal rounds. Windows log timestamps show round 1 goal `StartedAt 13:50:17.2446017` and judge rejection `UpdatedAt 13:50:21.9575737` — 4.71 seconds — leaving about 0.29 seconds for continuation and rounds 2 and 3. `runJudge` publishes the `rejected` update and synchronously calls `startGoalContinuationLocked` under the session lock, so continuation begins as soon as rejection is applied. Locally the test completes in about 0.01 seconds.

Goal lifecycle tests now use bounded but CI-tolerant wait deadlines: 30 seconds for the three-round gateway test and integration goal lifecycle waits, and 20 seconds for transport/desktop client goal waits and startup signals. `TestGoalReconnectionRecovery` now subscribes before `StartGoal` so the completion event cannot be missed. Production behavior and test assertions were unchanged.

Local verification passed 500 repeated runs and 50 race-detector runs of the affected test, all goal tests across the affected packages, `go vet`, Windows cross-compilation of the gateway and transport test binaries, and the complete sequential local Go suite. Native CI requalification is still required before milestone 6.8 can be recorded complete again.

## Maintainer-reported manual Linux verification

The maintainer reported all seven manual checks passed on a real Arch Linux GNOME/Wayland desktop using the packaged release candidate from commit `91867c7`:

1. **Isolated package installation and DDGS provisioning:** passed. An optional `PySocks` dependency warning appeared during DDGS provisioning and did not prevent installation or provisioning.
2. **Demo TUI:** passed.
3. **Mock TUI and clean exit:** passed.
4. **Live gateway TUI using the documented localhost-only configuration:** passed.
5. **Headless mock execution and session persistence:** passed.
6. **Desktop GUI interaction, session selection, settings, relaunch and gateway lifecycle:** passed.
7. **Isolated installation cleanup:** passed. The pre-existing production gateway was intentionally left running. No isolated test gateway remained.

This manual result is maintainer-reported; it is separate from the agent-run automated checks above.

## Manual Linux GUI and TUI procedure (completed)

The procedure below was completed by the maintainer on Arch Linux GNOME/Wayland and is retained for future regression checks. Keep everything inside a disposable prefix and do not enter a prompt against a paid provider.

```sh
export WORK="$(mktemp -d /tmp/featheragent-manual.XXXXXX)"
export HOME="$WORK/home"
export FEATHERAGENT_CONFIG_HOME="$WORK/config"
export FEATHERAGENT_PREFIX="$WORK/prefix"
mkdir -p "$HOME" "$FEATHERAGENT_CONFIG_HOME/featheragent" "$WORK/project"
tar -xzf dist/featheragent-arch-x86_64.tar.gz -C "$WORK"
bash "$WORK/featheragent/install.sh"
export PATH="$FEATHERAGENT_PREFIX/bin:$PATH"
cd "$WORK/project"
featheragent --version
```

1. [x] Verify the isolated install reports `v0.6.0`, `featheragent --help` exits cleanly, and `ldd "$FEATHERAGENT_PREFIX/lib/featheragent/bin/featheragent" | grep 'not found'` prints nothing.
2. [x] Terminal demo TUI: run `featheragent --demo`. Verify animated simulated panes render without executing real commands, then type `/quit` + Enter and confirm exit code 0.
3. [x] Terminal mock TUI: run `featheragent --mock --tui`, type `/help` + Enter and close with Esc, then type `hello` + Enter. Verify `FeatherAgent mock run complete.` and a tool/chat pane update, then `/quit` + Enter and confirm exit code 0. Verify `featheragent gateway status` reports `Gateway stopped`.
4. [x] Full live TUI without a provider call:
   ```sh
   cat > "$FEATHERAGENT_CONFIG_HOME/featheragent/config.yaml" <<'EOF'
   providers:
     local:
       base_url: http://127.0.0.1:1/v1
       api_key_env: FEATHER_QA_KEY
   models:
     main: main
   subagents:
     main:
       model: local-test-model
       provider: local
       description: Local QA model
   EOF
   export FEATHER_QA_KEY=unused
   featheragent
   ```
   Verify `READY`, `mode gateway`, tiled panes, `/settings` opening/closing with Esc, input editing and `/quit` + Enter. Then run `featheragent gateway status` (still running), `featheragent gateway stop`, and `featheragent gateway status` (stopped).
5. [x] Headless mode: run `featheragent --headless --mock "safe local prompt"`. Verify `FeatherAgent mock run complete.` and one `[session ...]` line appear without a fullscreen UI, then `featheragent --list-sessions` lists the session.
6. [x] Desktop GUI: with `DISPLAY` or `WAYLAND_DISPLAY` set to a working graphical session, run `featheragent desktop`. Verify the window renders, session creation/selection works, Settings opens/closes, permission/model controls respond, and no missing-library or WebKit error appears. Do not send a prompt to a paid provider. Close the window, confirm `featheragent gateway status`, relaunch `featheragent desktop` against the same session, then close and run `featheragent gateway stop`.
7. [x] Cleanup: run `featheragent gateway stop`, then `rm -rf "$WORK"`. Confirm no isolated `featheragent` gateway process remains while leaving any pre-existing production gateway running.
8. [ ] Repeat native install, upgrade-preservation, gateway and GUI/TUI checks on Windows AMD64 and macOS AMD64/ARM64 and record OS versions and results.

## Outstanding limitations and unverified areas

- **Live-provider behavior** was not tested. No paid provider requests were made.
- **Billed costs, provider cache performance/hits, live latency and semantic model quality** remain unverified. Scripted local token estimates and current-only comparisons are not provider usage or savings claims.
- **Windows AMD64** remains beta; native CI requalification of the cross-platform fixes, native build/package verification, and interactive manual qualification remain outstanding.
- **macOS AMD64 and ARM64** remain experimental; native CI requalification of the cross-platform fixes, native build/package verification, and interactive manual qualification remain outstanding.
- The optional `PySocks` warning during DDGS provisioning is non-blocking but should be documented or cleaned up in a future maintenance change.
- The Linux archive must be rebuilt from the final documentation commit before publication so bundled notes match the release commit.

## Release readiness

Milestone 6.8 is reopened for cross-platform qualification. Automated Linux checks and maintainer-reported manual Linux checks passed. Native CI run `50494485706` on `c7b93a4` passed Linux AMD64, macOS AMD64 and macOS ARM64, while Windows AMD64 failed only the goal defaults test because its 5-second total deadline covered a 4.71-second first round on a contended runner. The corrected bounded test waits pass repeated runs, race-detector runs, goal lifecycle tests and the sequential local Go suite, but the v0.6.0 candidate is not ready for final publication until native CI requalifies all targets and this record is updated. Platform labels remain Linux AMD64 supported, Windows AMD64 beta, and macOS AMD64/ARM64 experimental.

Do not claim live-provider validation, billed cost savings, provider cache benefits or semantic quality from this qualification. Native Windows/macOS qualification remains outstanding and must be described as such.
