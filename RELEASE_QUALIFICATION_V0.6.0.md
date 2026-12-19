# FeatherAgent v0.6.0 release qualification

## Scope

Qualifies the v0.6.0 release candidate from the 6.7 efficiency checkpoint. No provider calls, push, tag, publication, or v0.7.0 work.

## Local automated verification

| Gate | Result |
|---|---|
| Go test suite | Passed after version update; 1,009 tests, 41 packages |
| Go race suite | Passed after version update; 1,009 tests, 41 packages |
| `go vet` | Passed after version update |
| Go build | Passed after version update |
| Frontend tests | Passed after version update; 88 tests |
| Svelte/TypeScript checks | Passed after version update; 344 files, 0 errors/warnings |
| Frontend production build | Passed after version update; 218 modules |
| Wails binding integrity | Passed after version update; 2 tests |
| Benchmark suite | Passed after version update; 40 tests |
| Packaging smoke checks | Pending rerun after smoke-script correction; prior run found test invocation defect |
| Gateway, deployment, desktop and transport focused tests | Passed; 58 tests across 4 packages |
| Wails binding integrity rerun | Passed; 2 tests |

## Platform and manual verification

- Linux AMD64: archive built and checksum verified; isolated install reached executable help/version and dynamic-library checks. Smoke script then exited 1 because `featheragent -h` is interpreted as a prompt rather than Go flag help; corrected the smoke script to use `--help`. Rerun is in progress. RTK compression and reinstall-preservation assertions were not reached by the failed run.
- Linux modes: tests cover deterministic mock/demo paths and focused gateway/deployment behavior. The packaged launcher is a generic argument-forwarding wrapper, not four separate installers. No live provider mode was started. Desktop interactive launch cannot run in this non-TTY tool context; user must verify GUI interaction.
- Windows AMD64: beta; native build/package and interactive GUI/runtime checks require Windows.
- macOS AMD64 and ARM64: experimental; native build/package and interactive GUI checks require macOS.
- Provider behavior, live cache hits, billed cost, and semantic model quality were not tested. No paid provider requests were made.

## Manual checklist

1. On Linux desktop session, install from the built archive into a disposable prefix; launch `featheragent desktop`, verify window rendering, session creation, prompt entry with mock/local-safe setup, settings, close and relaunch.
2. In a terminal, run `featheragent --demo` and `featheragent --mock` in an interactive TTY; verify UI, input, tool output, and clean exit.
3. Run `featheragent --headless --mock "safe local prompt"`; verify completion without opening a TUI. Do not use live provider mode for this checklist.
4. With isolated `FEATHERAGENT_CONFIG_HOME`, run gateway `start`, `status`, `stop`, `status`, then `restart` and `status`; verify lifecycle and no orphan process.
5. Repeat native install, launch, upgrade-preservation, gateway, and GUI checks on Windows AMD64 and macOS AMD64/ARM64. Capture OS version and results.

## Release readiness

Final Linux package smoke result is pending. Interactive Linux GUI and TTY checks require user involvement; Windows/macOS native qualification remains outstanding. Do not describe v0.6.0 as fully release-qualified until these checks pass.
