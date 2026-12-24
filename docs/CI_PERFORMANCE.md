# CI performance baseline and optimization

Baseline captured from GitHub Actions run [51485097556](https://github.com/ZianConradie/FeatherAgent/actions/runs/51485097556), commit `0aa928b639079a97caf8900111421c94cc34f997`, on 2026-12-24. Queue time is measured from workflow creation to job start; execution time is job start to completion. The workflow wall time includes the latest job completion.

| Platform | Queue | Execution | Largest measured steps |
| --- | ---: | ---: | --- |
| Linux AMD64 | 4s | 6m39s | RTK release build 1m24s; race suite 1m29s; complete Go suite 31s; Linux system packages 27s |
| Windows AMD64 | 3s | 14m16s | RTK release build 4m10s; race suite 3m53s; complete Go suite 1m29s; frontend 27s |
| macOS AMD64 | 5s | 16m05s | RTK release build 5m56s; race suite 4m15s; complete Go suite 1m14s; frontend 44s |
| macOS ARM64 | 5m06s | 8m11s | RTK release build 2m23s; race suite 2m52s; complete Go suite 47s; frontend 16s |

The workflow wall time was 16m10s. Queue and execution are reported separately because macOS ARM64 queue delay was longer than five minutes while its execution was the second shortest. Baseline frontend and full Go qualification ran on all four matrix jobs. The complete Go suite and race suite therefore consumed roughly 16.5 platform-minutes combined even though one full qualification lane is sufficient; platform-specific terminal, packaging, installation, upgrade and artifact checks remain native.

## Changes

- Run frontend checks, full Go tests, Go race detection, vet, build, module verification and vulnerability scanning once in a shared Linux job.
- Keep the four native jobs for target architecture verification, platform-specific tests, native RTK build and pipe smoke test, packaging, install/uninstall, all supported upgrade paths, checksums and tagged artifact staging.
- Cache Cargo registry, Git dependencies and target output with keys scoped to runner OS, architecture, Cargo lockfile and Rust source; Cargo still performs the locked release build on cache hits.
- Cancel superseded branch and pull request runs while keeping release-tag runs outside cancellation.

## Qualification results

Native results and optimized timing comparisons are added after the branch's GitHub Actions run completes. Cold and warm Rust cache behavior is reported separately when both are observable. Local checks in this environment do not represent native Windows or macOS qualification.

## Timing-sensitive test finding

A local race run under concurrent Rust and Go builds exposed a five-second timeout in `TestWebSocketOversizedEventSetsRecoveryRequiredAndStops`; the oversized payload and recovery behavior were correct, but serialization did not finish inside that window. The test now waits for subscription completion, retains a 30-second watchdog for hangs, and removes a fixed 500 ms sleep after completion. The focused race test passed locally in 6.9 seconds. Existing full-suite verification was also running in the workspace during this check and was left undisturbed.
