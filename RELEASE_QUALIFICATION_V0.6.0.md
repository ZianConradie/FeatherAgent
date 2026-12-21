# FeatherAgent v0.6.0 release qualification

> Historical qualification record. The interactive Windows qualification listed as outstanding below was completed by the maintainer on December 21, 2026, and Windows AMD64 was promoted to supported in v0.6.1. See [RELEASE_QUALIFICATION_V0.6.1.md](RELEASE_QUALIFICATION_V0.6.1.md) for the v0.6.1 release candidate evidence and current platform status.

## Scope and status

Qualifies the v0.6.0 release candidate from the 6.7 efficiency checkpoint, including the milestone 6.8 release qualification. No provider calls, push, tag, publication, or v0.7.0 work were performed.

- **Milestone 6.8 — complete.** Automated verification and maintainer-reported manual Linux GUI/TUI qualification passed on Arch Linux GNOME/Wayland using the package from commit `91867c7`. Native CI run `50496391125` on `0062097` then passed every applicable build, packaging, integration and complete Go test suite check on Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64. Earlier failed runs and their resolutions are recorded below. Native CI is automated qualification only; interactive manual qualification remains Linux-only, so platform labels remain Linux AMD64 supported, Windows AMD64 beta, and macOS AMD64/ARM64 experimental.
- **Windows AMD64 (beta):** automated native CI qualification passed on `0062097`; status remains beta because interactive manual qualification on Windows remains outstanding. Additional native Windows qualification on branch `v0.6.1-windows-qualification` (based on tag `v0.6.0`, commit `7cc4f93`) passed on Windows 11 Pro AMD64, including native builds, the full Go and frontend suites, final-artifact install/upgrade/uninstall, DDGS provisioning, and isolated Full/Terminal/Desktop/Headless package checks. An independent audit of commit `08ee5cb` then found and fixed three additional Windows defects (background descendant cleanup, remaining skills root/ancestor junction escapes, and stale gateway identity cleanup/reused-PID handling); all automated checks and final-artifact verification were repeated against rebuilt artifact SHA-256 `182e31943458fb3641197742bad3bf79966b90d38edb7f84c8b8fa26417f865b`. Interactive TUI/GUI confirmation still remains manual, so the beta label is unchanged.
- **macOS AMD64 and ARM64 (experimental):** automated native CI qualification passed on `0062097`; status remains experimental because interactive manual qualification on macOS remains outstanding.

## Automated verification (agent-run)

| Gate | Result |
|---|---|
| Native CI run `50468489190` (`462c17e`) | **Failed cross-platform qualification.** Linux AMD64 passed; Windows AMD64 failed 185 tests; macOS AMD64 and ARM64 failed `TestDifferentialReadExactReconstruction` |
| Native CI run `50489850949` (`9599c52`) | **Partially passed.** All four targets built and packaged. Linux AMD64 and macOS ARM64 passed; Windows AMD64 and macOS AMD64 each failed only `TestNetworkClientSupportsSecondClientAndReplaysAfterDetach` |
| Native CI run `50494485706` (`c7b93a4`) | **Partially passed.** All four targets built and packaged. Linux AMD64, macOS AMD64 and macOS ARM64 passed; Windows AMD64 failed only `TestGoalDefaultsJudgeModelUnlimitedRoundsAndPersistsGoalID` after a 4.71-second first round exhausted its 5-second total test deadline |
| Native CI run `50496391125` (`0062097`) | **Passed cross-platform qualification.** All four native targets, Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64, passed every applicable build, packaging, integration and complete Go test suite check |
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

Local verification passed 500 repeated runs and 50 race-detector runs of the affected test, plus the complete sequential local Go suite. Native CI requalification remained required at that stage and was completed by run `50496391125` below.

### Native CI run `50494485706` (`c7b93a4`) and round-three test timeout fix

All four targets built and packaged. Linux AMD64, macOS AMD64, and macOS ARM64 passed. Windows AMD64 failed only `TestGoalDefaultsJudgeModelUnlimitedRoundsAndPersistsGoalID` (`goal_test.go:77: goal did not complete; last update = ... Action:rejected ... Rounds:1`).

The failure was an overly tight test deadline under Windows CI contention, not a goal continuation, judging, or persistence defect. The test used one 5-second deadline for all three goal rounds. Windows log timestamps show round 1 goal `StartedAt 13:50:17.2446017` and judge rejection `UpdatedAt 13:50:21.9575737` — 4.71 seconds — leaving about 0.29 seconds for continuation and rounds 2 and 3. `runJudge` publishes the `rejected` update and synchronously calls `startGoalContinuationLocked` under the session lock, so continuation begins as soon as rejection is applied. Locally the test completes in about 0.01 seconds.

Goal lifecycle tests now use bounded but CI-tolerant wait deadlines: 30 seconds for the three-round gateway test and integration goal lifecycle waits, and 20 seconds for transport/desktop client goal waits and startup signals. `TestGoalReconnectionRecovery` now subscribes before `StartGoal` so the completion event cannot be missed. Production behavior and test assertions were unchanged.

Local verification passed 500 repeated runs and 50 race-detector runs of the affected test, all goal tests across the affected packages, `go vet`, Windows cross-compilation of the gateway and transport test binaries, and the complete sequential local Go suite. Native CI requalification remained required at that stage and was completed by run `50496391125` below.

### Native CI run `50496391125` (`0062097`) — cross-platform qualification passed

All four native targets passed every applicable build, packaging, integration and complete Go test suite check: Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64. This resolves the three earlier failed native CI attempts:

- **`50468489190` (`462c17e`):** failed Windows AMD64 and macOS AMD64/ARM64. Resolved by fixing the Windows archive handle leak, canonicalizing differential-read test paths, replacing POSIX-only integration fixture shell commands on Windows, and fixing TUI test synchronization.
- **`50489850949` (`9599c52`):** passed Linux AMD64 and macOS ARM64 but failed Windows AMD64 and macOS AMD64 on `TestNetworkClientSupportsSecondClientAndReplaysAfterDetach`. Resolved by waiting for terminal `agent.completed` turn completion instead of a streamed `assistant_delta` before detaching and reconnecting.
- **`50494485706` (`c7b93a4`):** passed Linux AMD64, macOS AMD64 and macOS ARM64 but failed Windows AMD64 on `TestGoalDefaultsJudgeModelUnlimitedRoundsAndPersistsGoalID`. Resolved by replacing the 5-second total goal lifecycle test deadline, which had covered a 4.71-second first round under CI contention, with bounded 20–30 second waits and subscribing before `StartGoal` in the reconnection test.

With run `50496391125` passing on the final test-only fix commit, milestone 6.8 is complete. Automated native qualification does not replace the still-outstanding interactive manual qualification on Windows and macOS, and platform support labels are unchanged.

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

## Native Windows AMD64 qualification (`v0.6.1-windows-qualification`)

This additional qualification was performed natively on Windows Pro AMD64 (`10.0.26300`, build 26300) on branch `v0.6.1-windows-qualification`, based on tag `v0.6.0` at commit `7cc4f93`. No WSL was used. No provider calls, push, tag, publication, version bump, or v0.7.0 work were performed. Platform labels are unchanged.

### Environment and dependency audit

- **Windows PowerShell 5.1** was the only PowerShell installed; `pwsh`/PowerShell 7 was absent. Windows 11 Pro, interactive desktop session, and Microsoft Edge WebView2 Runtime `159.0.4402.72` were present.
- **Go 1.27.5** was installed user-locally from the official Windows AMD64 ZIP after SHA-256 verification and added to `PATH` per shell.
- **Rust 1.100.1** (`stable-x86_64-pc-windows-gnu`) and **winlibs MinGW GCC 16.2.0** were installed user-locally from official distribution channels after checksum verification. Cargo builds used `CARGO_HOME=%USERPROFILE%\.cargo` and `RUSTUP_HOME=%USERPROFILE%\.rustup`.
- **Node/npm**, **Python 3.15.3** (official python.org installer, Authenticode-valid, user-local), and all build/test tools were isolated to user-local directories. No system-wide changes, execution-policy changes, or approval requests were required.
- `cargo build --manifest-path integrations/rtk/Cargo.toml --release --locked --bin feather-rtk` succeeded; `integrations\rtk\target\release\feather-rtk.exe --version` reported `feather-rtk 0.1.0`.
- The frontend build and package build used native Windows executables only. The packaged application reported `v0.6.0`.
- **Final audited artifact (Windows AMD64):** `C:\Users\zianc\AppData\Local\Temp\opencode\windows-qualification\Feather Agent Distribution\FeatherAgent-windows-amd64.zip` (15,235,214 bytes), with SHA-256 `182e31943458fb3641197742bad3bf79966b90d38edb7f84c8b8fa26417f865b` and matching `.sha256` sidecar.

### Automated verification

| Gate | Result |
|---|---|
| `go vet ./...` | Passed on final audited code; rerun after resumed qualification, exit status 0 |
| `go test -count=1 ./...` | Passed on final audited code; 1,021 test/subtest passes, 910 top-level tests, 31 test-bearing packages of 41 listed packages, 20 platform-specific skips, 0 failures |
| `go test -race -count=1 ./...` | Passed on final audited code; full Windows AMD64 race suite, 1,021 test/subtest passes, 910 top-level tests, 20 platform-specific skips, 0 failures, no data races |
| Frontend `npm run check` | Passed on final audited code; 0 errors, 0 warnings |
| Frontend `npm test -- --run` | Passed on final audited code; 88 tests in 2 files |
| Frontend `npm run build` | Passed on final audited code; 218 modules transformed |
| Native RTK build | Passed; `feather-rtk 0.1.0` |
| Final Windows archive build | Passed on final audited code; archive and SHA-256 checksum created (`182e31943458fb3641197742bad3bf79966b90d38edb7f84c8b8fa26417f865b`) |
| `packaging/windows/verify-package.ps1` | Passed against final artifact; payload, install, launch, upgrade-preservation and uninstall checks |
| Final-artifact checksum/install/upgrade/uninstall | Passed against final artifact; PowerShell 5.1 script parsing and execution; isolated spaced installation path; existing user `PATH` entry preserved; `-NoPath` upgrade did not modify `PATH`; credentials/session data preserved; version `v0.6.0`; bundled skill present; uninstall removed the install directory and its exact `PATH` entry |
| DDGS provisioning from final artifact | Passed against final artifact with Python 3.15.3; both direct `integrations\ddgs\setup.ps1` and installer `-ProvisionDDGS` created isolated virtual environments, installed pinned dependencies, imported `ddgs` and `trafilatura`, and local HTML extraction produced readable Markdown; the non-blocking `PySocks` warning remains |
| Isolated Full mode | Passed against final artifact; installed payload/version/help, RTK compression and version, mock turn and session listing, gateway `status/start/status/restart/status/stop/status`, both gateway PIDs gone after replacement/stop, owner-only gateway connection ACL, and live fullscreen TUI through the gateway in a ConPTY with an isolated localhost-only config; `/quit` left the detached gateway running, and `gateway stop` then stopped it |
| Isolated Terminal mode | Passed against final artifact; `--mock --tui` and `--demo` rendered in a ConPTY, reported `mode mock`/`mode demo`, completed/simulated output, exited cleanly, and left no gateway or connection metadata |
| Isolated Desktop mode | Passed against final artifact for argument rejection, native window launch and WebView2 initialization, embedded asset serving, process cleanup and gateway cleanup; interactive window behavior remains manual |
| Isolated Headless mode | Passed against final artifact; `--headless --mock "safe local prompt"` completed, emitted one session ID, persisted the session under the isolated config root, listed it via `--list-sessions`, emitted no alternate-screen sequence, and left no gateway |

### Defects found and fixed on Windows

1. **Windows PowerShell 5.1 parameter defaults broke DDGS/build scripts.** `[CmdletBinding()]` scripts that evaluated `$PSScriptRoot` inside a `param()` default (`packaging/windows/build.ps1`, `packaging/windows/setup-ddgs.ps1`) failed on Windows PowerShell 5.1 with `Join-Path : Cannot bind argument to parameter 'Path' because it is an empty string`. Defaults are now computed in the script body. A regression test checks all packaged Windows scripts and executes `setup-ddgs.ps1` through Windows PowerShell with its default `VenvPath`.
2. **DDGS verification used a quoting pattern Windows PowerShell 5.1 mangles.** `setup-ddgs.ps1` invoked Python with `-c '... print("DDGS ready")'`; Windows PowerShell 5.1 stripped the embedded double quotes before passing the native argument, producing `SyntaxError: '(' was never closed`. The command now uses a double-quoted PowerShell string with single quotes inside, and the verification exit status is checked. Final-artifact provisioning passed after the fix.
3. **A gateway started by a Windows TUI could die with the launching console.** The Windows gateway child inherited the client's console/job, so closing a ConPTY/terminal could terminate gateway-owned work; the isolated live-TUI check observed `Gateway stopped` after `/quit`. `detachedSysProcAttr` now spawns the gateway with `DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP`, a unit test asserts the flags, and the native ConPTY smoke now verifies the gateway remains running after the TUI detaches and stops only on `gateway stop`.
4. **Initial junction/reparse-point escapes and POSIX-only test fixtures.** Native Windows testing fixed skills/filesystem resolution so junctions within a skill or workspace directory could not escape that directory, converted platform-specific benchmark/integration fixtures to native PowerShell commands, and added real Windows descendant-process cancellation/timeout coverage. These changes preserve Linux/macOS behavior. The independent audit below found that root and ancestor links in skills discovery/mutation were still not rejected and fixed that remaining gap.
5. **Background terminal processes did not assign descendants to the Windows job object.** `TerminalTool.startBackground` started the background shell without the process lifecycle hook used by foreground execution, so `kill` and process-manager cleanup could terminate only the shell and leave descendants running. Background startup now calls `processStarted(cmd)` and performs full cancel/wait/cleanup on hook or registration failure. Regression coverage: `TestBackgroundKillStopsChildProcess` and `TestProcessManagerCleanupStopsBackgroundChildProcess`, which verify real Windows child processes cannot create completion markers after `kill` or manager `Close`.
6. **Skills root and ancestor junction/symlink escapes.** Skills discovery, reads and mutations rejected links below the skills root but could still traverse a linked skills root itself or an ancestor such as a project `.featheragent` directory or the global config directory. Scope root validation now rejects symbolic links/reparse points from the authorized project or config base through the skills root, before directory creation and again after creation. Regression coverage: `TestSkillsRejectRootAndAncestorLinks` covers project/global root links and project/global ancestor links for `List`, `Read`, `Mutate`, and verifies no outside skill file is written.
7. **Stale gateway identity files survived Windows termination and could block reused PIDs.** Windows gateway stop uses `TerminateProcess`, so the serving process's deferred identity cleanup did not run, leaving `%TEMP%\featheragent-gateway-<pid>.identity`; `Start` also treated any identity file named for its own PID as proof it was already a gateway, which could fail after Windows PID reuse (and was reproduced by a final race-suite run encountering pre-fix leftovers). Stop, stale-metadata cleanup and confirmed-dead cleanup now remove the corresponding identity file; the gateway tracks actual in-process service before refusing a nested start, removes stale own-PID identity files, and still refuses to replace unverifiable or live gateways. Regression coverage: `TestConfirmedDeadGatewayCleansStaleMetadata` (identity assertions for `Status`, `Connection` and `Stop`) and `TestStartIgnoresStaleIdentityForRecycledPID`; a live native `gateway start`/`restart`/`stop` check confirmed both old and stopped gateway identity files were removed.

Windows-specific path, file-operation, terminal/PowerShell execution, process cancellation, session persistence, permission-mode and owner-only gateway-file behavior are covered by the native Go suite and the package mode checks above. No tests were weakened, skipped for Windows, or made Linux-only to obtain a pass.

### Independent post-commit audit

Commit `08ee5cb6d2918535b2ef8ab1e99d507c5ddfe1b1` was independently audited against `v0.6.0` (`7cc4f93`). The audit reproduced all three additional defects above before fixing them, reran targeted regression tests, then repeated the complete Go suite (`1,021` passes / `910` top-level tests / `20` skips / `0` failures), complete race suite (same totals, no races), `go vet`, frontend tests/checks/build, and native Windows artifact build and verification. Final package checks used the exact ZIP and sidecar checksum path recorded under **Final audited artifact** above; no provider calls, pushes, tags, publication, version bump or beta-label removal were performed.

On resumption of the interrupted qualification, the saved final-audit JSON logs were verified to start after the last source edit and to contain `1,021` test/subtest passes, `910` top-level tests, `31` test-bearing packages passed of `41` listed packages, `20` platform-specific skips, `0` failures, and `0` data races for both the standard and race suites. `go vet ./...` was rerun against the final working tree and exited `0`. The saved final-audit verification logs confirmed `packaging/windows/verify-package.ps1`, artifact install/upgrade/uninstall (`version=v0.6.0`), and isolated Full/Terminal/Desktop/Headless mode checks passed against the same checksummed artifact `182e31943458fb3641197742bad3bf79966b90d38edb7f84c8b8fa26417f865b`.

### Remaining limitations and manual requirements

- No paid provider calls were made. Live-provider behavior, billed cost, provider cache behavior, live latency and semantic quality remain unverified.
- DDGS live search was not exercised (only provisioning and local HTML extraction); the non-blocking `PySocks` warning remains.
- PowerShell 7 was unavailable, so packaged PowerShell 7 parse checks from the cross-platform workflow could not be repeated locally; Windows PowerShell 5.1 parsing/execution passed. Native CI remains responsible for PowerShell 7 coverage.
- The desktop check launched the real WebView2 window and verified initialization/asset serving, but did not automate mouse/keyboard/settings interaction. Interactive Windows TUI/GUI qualification below remains outstanding, so Windows AMD64 remains beta.
- No system service manager integration was tested on Windows; only the supported `gateway start|stop|restart|status` lifecycle was qualified.

### Manual Windows TUI/GUI checklist

Run this on an interactive Windows desktop. Keep all paths, configuration, and install state under a disposable work directory. Do not enter a prompt against a paid provider. Record the Windows build, PowerShell version and WebView2 version with the results.

```powershell
$ZIP = 'C:\Users\zianc\AppData\Local\Temp\opencode\windows-qualification\Feather Agent Distribution\FeatherAgent-windows-amd64.zip'
$EXPECTED_SHA256 = '182e31943458fb3641197742bad3bf79966b90d38edb7f84c8b8fa26417f865b'
if ((Get-FileHash -Algorithm SHA256 -LiteralPath $ZIP).Hash.ToLowerInvariant() -ne $EXPECTED_SHA256) { throw 'Final artifact checksum mismatch' }
$WORK = Join-Path $env:TEMP ('featheragent-manual-' + [guid]::NewGuid().ToString('N'))
$EXTRACT = Join-Path $WORK 'downloaded'
$PKG = Join-Path $EXTRACT 'FeatherAgent'
$INSTALL = Join-Path $WORK 'Install Path'
$CONFIG = Join-Path $WORK 'Config'
$PROJECT = Join-Path $WORK 'project'
New-Item -ItemType Directory -Force -Path $EXTRACT, $CONFIG, $PROJECT | Out-Null
Expand-Archive -LiteralPath $ZIP -DestinationPath $EXTRACT
& (Join-Path $PKG 'install.ps1') -Archive $ZIP -InstallDir $INSTALL -NoPath
$env:FEATHERAGENT_CONFIG_HOME = $CONFIG
$env:FEATHERAGENT_RTK_BIN = Join-Path $INSTALL 'feather-rtk.exe'
$env:FEATHER_QA_KEY = 'unused'
Set-Location $PROJECT
$EXE = Join-Path $INSTALL 'featheragent.exe'
& $EXE --version
& $EXE --help
```

1. [ ] Verify `--version` prints `v0.6.0`, `--help` exits 0, the installed folder contains `featheragent.exe`, `feather-rtk.exe`, `integrations\ddgs\setup.ps1`, DDGS bridge/lock files, licenses and `FeatherAgent-SKILL.md`, and `& (Join-Path $INSTALL 'feather-rtk.exe') --version` prints `feather-rtk 0.1.0`.
2. [ ] **Demo TUI:** run `& $EXE --demo`. Verify animated simulated panes render without executing real commands, then type `/quit` and Enter. Confirm exit code 0 and `& $EXE gateway status` reports `Gateway stopped`.
3. [ ] **Mock TUI:** run `& $EXE --mock --tui`. Type `/help` and Enter, close help with Esc, type `hello` and Enter. Verify `FeatherAgent mock run complete.` and a chat/tool pane update, then `/quit` and Enter. Confirm exit code 0 and gateway status stopped.
4. [ ] **Live TUI without a provider call:**
   ```powershell
   New-Item -ItemType Directory -Force -Path (Join-Path $CONFIG 'featheragent') | Out-Null
   @'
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
   '@ | Set-Content -LiteralPath (Join-Path $CONFIG 'featheragent\config.yaml') -Encoding ascii
   & $EXE
   ```
   Verify `READY`, `mode gateway`, `local-test-model`, tiled panes, `/settings` opening/closing with Esc, input editing, and `/quit` + Enter. Then verify `& $EXE gateway status` still reports running, run `& $EXE gateway stop`, and confirm status is stopped. Close/reopen the terminal or Windows Terminal tab before checking status to prove the detached gateway survives client exit.
5. [ ] **Desktop GUI:** with the same localhost-only config, run `& $EXE desktop`. Verify the window renders, session creation/selection works, Settings opens/closes, model/permission controls respond, `/copy` reports success or an explicit clipboard error, and no WebView2 error appears. Do not send a prompt to a paid provider. Close the window, check `& $EXE gateway status`, relaunch `desktop` against the same session, close it, then run `& $EXE gateway stop` and confirm stopped.
6. [ ] **Headless:** run `& $EXE --headless --mock "safe local prompt"`. Verify `FeatherAgent mock run complete.` and one `[session ...]` line, no fullscreen alternate-screen UI, and `& $EXE --list-sessions` lists the session. Confirm the session directory exists under `$CONFIG\featheragent\sessions\<id>` and gateway status is stopped.
7. [ ] **Optional DDGS:** set `$env:FEATHERAGENT_DDGS_PYTHON` to a Python 3.10+ executable and run `& (Join-Path $INSTALL 'integrations\ddgs\setup.ps1')`. Verify `DDGS ready` and that no gateway is started. A live search is optional; if used, confirm it is the public DDGS backend rather than a paid provider.
8. [ ] **Cleanup:** run `& $EXE gateway stop`; run `& (Join-Path $INSTALL 'uninstall.ps1') -InstallDir $INSTALL`; confirm the install directory is gone, no isolated `featheragent`/gateway process remains, and any pre-existing production gateway was left untouched. Remove `$WORK` only after copying any desired logs.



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
8. [ ] Repeat native install, upgrade-preservation, gateway and GUI/TUI checks on Windows AMD64 and macOS AMD64/ARM64 and record OS versions and results. Native Windows AMD64 automated builds, suites, final-artifact install/upgrade/uninstall, DDGS provisioning and isolated Full/Terminal/Desktop/Headless checks were completed on `v0.6.1-windows-qualification` (see above); the interactive Windows TUI/GUI checklist remains outstanding, and macOS interactive checks remain outstanding.

## Outstanding limitations and unverified areas

- **Live-provider behavior** was not tested. No paid provider requests were made.
- **Billed costs, provider cache performance/hits, live latency and semantic model quality** remain unverified. Scripted local token estimates and current-only comparisons are not provider usage or savings claims.
- **Windows AMD64** remains beta. Automated native CI qualification and native build/package checks passed on `0062097`, but interactive manual qualification remains outstanding.
- **macOS AMD64 and ARM64** remain experimental. Automated native CI qualification and native build/package checks passed on `0062097`, but interactive manual qualification remains outstanding.
- The optional `PySocks` warning during DDGS provisioning is non-blocking but should be documented or cleaned up in a future maintenance change.
- The Linux archive must be rebuilt from the final documentation commit before publication so bundled notes match the release commit.

## Release readiness

Milestone 6.8 is complete. Automated Linux checks, maintainer-reported manual Linux checks, and native CI run `50496391125` on `0062097` all passed. The native run qualified all four targets (Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64) for their applicable automated build, packaging, integration and complete Go test suite checks after the earlier failed runs and their fixes recorded above. Platform labels remain Linux AMD64 supported, Windows AMD64 beta, and macOS AMD64/ARM64 experimental; interactive manual qualification remains Linux-only and outstanding on Windows and macOS.

Do not claim live-provider validation, billed cost savings, provider cache benefits or semantic quality from this qualification. Automated native CI qualification does not replace interactive manual Windows/macOS qualification and must be described as such.
