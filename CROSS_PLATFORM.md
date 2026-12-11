# Cross-platform compatibility tracker

**Target release:** FeatherAgent v0.3.0 (no version change in this work)

**Targets:** Linux AMD64 (regression baseline), Windows AMD64, macOS AMD64, macOS ARM64.

This document tracks the six planned milestones. Only Milestone 1 is in scope for the current implementation. Platform-specific limitations below are recorded, not claimed as fixed.

## GitHub-hosted runner availability

The CI workflow uses native runners rather than cross-compiling on one host:

| Target | Runner label | Expected native Go target | Availability notes |
|---|---|---|---|
| Linux AMD64 | `ubuntu-24.04` | `linux/amd64` | Standard GitHub-hosted image. |
| Windows AMD64 | `windows-2025` | `windows/amd64` | Windows Server 2025 hosted image. |
| macOS AMD64 | `macos-15-intel` | `darwin/amd64` | Dedicated Intel macOS 15 label; announced as available through August 2027. |
| macOS ARM64 | `macos-15` | `darwin/arm64` | Native Apple Silicon image; workflow verifies actual Go OS/architecture before tests. |

Runner availability is controlled by GitHub and account/repository eligibility. The workflow fails explicitly if a runner's actual `go env GOOS` or `GOARCH` differs from the target, rather than silently testing under emulation. Runner labels and availability were checked against GitHub-hosted runner documentation and the runner-images notice for macOS Intel (`macos-15-intel`).

## CI and local baseline (Milestone 1)

Workflow: `.github/workflows/cross-platform.yml`. It runs `go test -count=1 ./...` natively on all four targets for pushes, pull requests, and manual dispatch. No tests are excluded or marked passing without execution in CI.

Local host: Linux AMD64, Go `go1.27.4-X:nodwarf5`.

| Target | `GOOS=… GOARCH=… go build ./...` | Cross-target test compilation | Native runtime tests |
|---|---|---|---|
| Linux AMD64 | Passed | Covered by Linux test run | `./verify.sh` passed (includes uncached full suite and subsequent verification checks); native GitHub Actions run pending workflow execution. |
| Windows AMD64 | Passed | `GOOS=windows GOARCH=amd64 go test -exec=true ./...` compiled all test packages; this is **not test execution**. | Not executable on the Linux host; native CI is required. |
| macOS AMD64 | Passed | `GOOS=darwin GOARCH=amd64 go test -exec=true ./...` compiled all test packages; this is **not test execution**. | Not executable on the Linux host; native CI is required. |
| macOS ARM64 | Passed | `GOOS=darwin GOARCH=arm64 go test -exec=true ./...` compiled all test packages; this is **not test execution**. | Not executable on the Linux host; native CI is required. |

**Cross-compilation interpretation:** `go build ./...` passed for all four target tuples. An initial plain `GOOS=windows GOARCH=amd64 go test ./...` compiled tests but then failed trying to execute Windows `.exe` test binaries on Linux (`exec format error`). Likewise `GOOS=darwin GOARCH=arm64 go test -run '^$' ./...` failed at runtime with `exec format error`. These are host execution limitations, not compile failures. The later `-exec=true` invocations compile test binaries and use a no-op executor; their `ok` lines do not mean tests ran. No emulator was used.

### Test portability assessment

No tests have been skipped to obtain a green result. CI currently runs the full suite natively on each runner. The suite contains Unix-dependent runtime cases (for example `bash` in `cmd/featheragent/setup_test.go`; Unix shell syntax and tools such as `sh`, `sleep`, `cat`, `head`, `tr`, and `/dev/zero` in `internal/tools/process_lifecycle_test.go`; and platform-specific cancellation tests). Those tests have not been excluded: their native Windows failures, if any, should surface in CI and be fixed by making tests portable or placing genuinely OS-specific implementations/tests behind appropriate build constraints with equivalent target coverage. Do not replace execution with compile-only checks in CI.

### Known platform limitations / failures to resolve

- `internal/tools/pty_linux.go` implements PTYs with Linux `/dev/ptmx`, `/dev/pts` and ioctl calls. `internal/tools/pty_other.go` explicitly reports PTYs are Linux-only. Native Windows interactive PTY is a required later deliverable; macOS PTY support is also outstanding.
- `internal/tools/process_command_linux.go` terminates a Linux process group. `internal/tools/process_command_other.go` kills only the direct child, risking orphaned child processes on macOS and Windows.
- `internal/tools/process_command.go` selects `$SHELL` or `/bin/sh` and passes `-lc`, which is not the native Windows PowerShell invocation model.
- `cmd/featheragent/setup_test.go` invokes Bash to validate the shell credential file; test portability on Windows is outstanding and should be fixed without dropping credential quoting coverage.
- `internal/tools/process_lifecycle_test.go` assumes Unix shells, Unix commands and `/dev/zero`; those behavioral tests need portable test helpers or equivalent OS-specific tests, not blanket skipping.
- `internal/config/credentials.go` uses Unix mode bits and `chmod 600` guidance. Windows credential privacy/ACL behavior remains to be designed and tested.
- `integrations/ddgs/.venv` and its native extensions are host-specific; it cannot be treated as a cross-platform bundled environment.
- `setup.sh`, `pack-dist.sh`, and the generated `dist/featheragent/install.sh` are shell/Arch Linux-specific. Windows and macOS release packaging is not part of Milestone 1.
- RTK is currently built/package-checked as a Linux helper. **Requirement for the eventual implementation:** RTK must be supported on all four target tuples, while retaining the current Linux behavior.
- Linux Bubblewrap sandbox support remains Linux-specific and must retain its current policy/behavior; it is not a substitute for cross-platform sandboxing.

## Six-milestone plan

### 1. Platform baseline and CI — in progress

- [x] Add native GitHub Actions jobs for Linux AMD64, Windows AMD64, macOS AMD64, and macOS ARM64.
- [x] Assert actual native runner `GOOS`/`GOARCH`.
- [x] Cross-build application packages locally for all four tuples.
- [x] Compile test packages locally for Windows and both macOS targets without claiming runtime execution.
- [ ] Run the existing Linux verification suite and record its exact result.
- [ ] Observe native GitHub Actions results; repair test assumptions without skipping failures.
- [ ] Port or split Unix-only tests into portable shared tests and equivalent platform-specific coverage as native failures establish the required changes.

### 2. Paths, configuration, storage, and permissions — planned

Audit every global store (config, credentials, sessions, usage, skills, todos, memory) and use appropriate user directories; preserve project-local `.featheragent`. Define Windows credential privacy/ACL behavior, retain Unix permissions on Linux/macOS, and test drive/UNC/case/path-boundary behavior. Preserve Linux storage semantics.

### 3. Shell and process execution — planned

Add native shell discovery and argument construction (including PowerShell on Windows); preserve Unix behavior. Make cancellation and timeout cleanup terminate descendants on all targets. Keep MCP stdio launch as direct executable plus arguments, not implicit shell parsing. Keep Plan-mode sandbox policy fail-closed except where the existing Linux sandbox design safely applies.

### 4. Native interactive terminals — planned

Add PTY/resize/input support for macOS and **required native Windows interactive PTY support**. Preserve Linux PTY behavior. Test cancellation, resizing, keyboard input, Unicode, mouse, clipboard, Ctrl+C and child-process cleanup using real native terminals/runners where possible. Windows PTY is not optional for v0.3.0 acceptance.

### 5. Helpers, dependencies, and packaging — planned

Provide RTK for Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64, retaining the current Linux behavior. Replace host-specific bundled Python virtual environments with target-aware provisioning or a clearly optional integration. Produce native-target artifacts/install paths without requiring end-user compilers; retain Linux packaging and verify reinstall/data preservation. Minimize new dependencies.

### 6. Release qualification and documentation — planned

Run native automated suites and manual TUI/terminal smoke tests for all targets; verify each release archive, helper, installer, checksums, and first-run experience. Update supported-platform documentation only to match verified capabilities. Preserve Linux regression results. Do not release or bump version as part of this tracker.

## Acceptance principles

- No blanket test skips to achieve passing CI; every platform-specific test needs equivalent meaningful coverage.
- Cross-compilation is not runtime validation.
- Windows interactive PTY and RTK support across every target are release requirements.
- Linux behavior remains a regression gate throughout implementation.
- Prefer standard library/shared code and minimal dependencies where practical.
