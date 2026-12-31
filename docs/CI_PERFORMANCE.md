# CI performance baseline and optimization

## Baseline

Baseline captured from GitHub Actions run [51485097556](https://github.com/ZianConradie/FeatherAgent/actions/runs/51485097556), commit `0aa928b639079a97caf8900111421c94cc34f997`, on 2026-12-24. Queue time is workflow creation to job start; execution time is job start to completion. The workflow wall time is creation to the last job completion.

| Platform | Queue | Baseline execution | Largest measured baseline steps |
| --- | ---: | ---: | --- |
| Linux AMD64 | 4s | 6m39s | RTK release build 1m24s; race suite 1m29s; complete Go suite 31s; Linux system packages 27s |
| Windows AMD64 | 3s | 14m16s | RTK release build 4m10s; race suite 3m53s; complete Go suite 1m29s; frontend 27s |
| macOS AMD64 | 5s | 16m05s | RTK release build 5m56s; race suite 4m15s; complete Go suite 1m14s; frontend 44s |
| macOS ARM64 | 5m06s | 8m11s | RTK release build 2m23s; race suite 2m52s; complete Go suite 47s; frontend 16s |

Baseline wall time was 16m10s. macOS ARM64 spent over five minutes queued, so queue and execution are reported separately. Frontend and shared Go qualification ran on every native matrix job. Across the four jobs, race tests plus complete Go tests consumed about 16.5 platform-minutes.

## Changes

- Run frontend checks, full Go tests, race detection, vet, build, module verification and vulnerability scanning once in a shared Linux job.
- Keep the four native jobs for architecture checks, platform-specific tests, native RTK build and pipe smoke test, packaging, installation, all supported upgrade paths and checksums.
- Cache Cargo registry, Git dependencies and target output by runner OS, architecture, lockfile and Rust source. Cargo still runs the locked release build after cache restoration.
- Cancel superseded branch and pull request runs while keeping release-tag runs outside cancellation.
- Upload tag-built native packages as candidates. A downstream job verifies that all four platform artifacts and checksums are present and correct, then publishes the existing artifact names only after both shared and native qualification jobs pass.

## First optimized run (cold Cargo cache)

Run [51534775937](https://github.com/ZianConradie/FeatherAgent/actions/runs/51534775937) passed all five jobs. All four Cargo cache steps reported misses and saved native caches for a follow-up run. Queue stayed between 3 and 8 seconds for every job.

| Platform | Baseline execution | Optimized cold execution | Improvement | Cold RTK build |
| --- | ---: | ---: | ---: | ---: |
| Linux AMD64 | 6m39s | 5m31s | 17.0% | 1m53s |
| Windows AMD64 | 14m16s | 7m40s | 46.3% | 3m59s |
| macOS AMD64 | 16m05s | 6m45s | 58.0% | 4m48s |
| macOS ARM64 | 8m11s | 3m40s | 55.2% | 2m16s |

The shared Go and frontend job completed in 3m58s and ran concurrently with the native jobs. Workflow wall time fell from 16m10s to 7m43s, a 52.3% reduction. The 16 second frontend step now ran once. Go race detection took 1m57s on Linux; the complete suite, vulnerability scan, vet and build also ran once. Windows ConPTY and handle diagnostics, all four native package/install checks and all five prior-version upgrades passed on their native runners.

## Warm-cache comparison

Run [51536284481](https://github.com/ZianConradie/FeatherAgent/actions/runs/51536284481) passed the same five shared/native jobs. The four per-platform Cargo caches restored successfully. Queue was 3–11 seconds per job.

| Platform | Baseline execution | Cold run | Warm run | Warm improvement vs baseline | RTK cold → warm |
| --- | ---: | ---: | ---: | ---: | ---: |
| Linux AMD64 | 6m39s | 5m31s | 3m46s | 43.4% | 1m53s → 34s |
| Windows AMD64 | 14m16s | 7m40s | 4m51s | 66.0% | 3m59s → 1m23s |
| macOS AMD64 | 16m05s | 6m45s | 2m47s | 82.7% | 4m48s → 1m18s |
| macOS ARM64 | 8m11s | 3m40s | 2m00s | 75.6% | 2m16s → 49s |

Warm workflow wall time was 4m55s, a 69.6% reduction from the 16m10s baseline and 36.3% lower than the first cold run. The shared lane took 4m34s and overlapped the native jobs. The longest lane was Windows at 4m51s. The warm frontend step took 18s; race tests took 2m13s and the complete Go suite 43s in the shared lane.

The tag-only final artifact job was skipped on both branch runs. Its four-platform/checksum verifier passed locally with synthetic candidate archives. The tag workflow itself was not triggered because this task forbids creating tags or releases.

## Timing-sensitive test finding

A local race run under concurrent Rust and Go builds exposed a five-second timeout in `TestWebSocketOversizedEventSetsRecoveryRequiredAndStops`; the recovery behavior was correct, but serializing the oversized payload exceeded the fixed window. The test now waits for subscription completion, retains a 30-second watchdog for hangs, and removes a fixed 500 ms sleep after completion. The focused race test passed locally in 6.9 seconds. Local `go mod verify`, vet, build, full race suite and complete test suite passed. Frontend checks and all 103 tests passed locally; the cold local Cargo release build took 11m under contention and the warm build took 0.54s, so those workstation timings are not compared with hosted runners.

## Pull request cache scope and queue effects

The final PR run [51537349541](https://github.com/ZianConradie/FeatherAgent/actions/runs/51537349541) passed all jobs in 9m20s. Its queue was only 3–4 seconds per job, but the `macOS AMD64` RTK build took 6m57s. The cache action logged a miss: the PR merge ref could not read the cache written by the preceding branch-push run. It saved a cache in the PR scope for subsequent runs. This cold PR event is distinct from the warm branch-push measurement above.

The documentation push run [51537308651](https://github.com/ZianConradie/FeatherAgent/actions/runs/51537308651) passed in 7m03s. Its macOS ARM64 job queued for 5m04s, while its native execution took 1m59s. The other jobs queued for 3–6 seconds. This shows why workflow wall time and per-runner execution time are tracked separately.

## Final qualification audit

An independent comparison with the original v0.8.0 workflow found that the initial optimization had moved the complete Go suite and race detector to Linux only. That removed full-suite and race execution from Windows AMD64, macOS AMD64 and macOS ARM64. The final workflow restores both commands on every native runner. Frontend checks, vet, module verification, Go build and vulnerability scanning remain in the shared Linux job. The measurements above predate this correction and should be treated as exploratory timings, not as the final like-for-like result. Final native and merged-main timings are recorded in the pull request and workflow run.

The final subagent test also signals when its holding provider starts before queuing the parent message. This keeps the worker in its active model round until the mailbox assertion completes, avoiding a race with cancellation while preserving the message delivery assertion.

## v0.9.0 stabilization PR baseline

PR #21 head `aa028aa` passed [run 52679856504](https://github.com/ZianConradie/FeatherAgent/actions/runs/52679856504) on 2026-12-30. Workflow wall time was 10m36s. Job execution times were 1m22s for shared Go/frontend qualification, 10m31s for Linux AMD64, 6m52s for Windows AMD64, 9m18s for macOS AMD64, and 6m03s for macOS ARM64. The tagged-artifact job was skipped because this was a pull-request run. This is a baseline for the current stabilization workflow and includes platform tests and packaging checks added after the earlier optimization measurements above.


## Current continuation status

The latest integrated worktree has not yet produced a new hosted workflow run. Run 52679856504 remains the baseline above. Continuation changes add Windows PowerShell 5.1 and PowerShell Core checks for drive-root and UNC-root install rejection, an npm `ws` override, and refreshed frontend assets. Record updated shared and native job timings only after the new run completes.

The continuation head `9ad5744` passed run [52964356120](https://github.com/ZianConradie/FeatherAgent/actions/runs/52964356120) on 2026-12-31. Workflow wall time was 16m33s. Job execution was 1m37s for shared Go/frontend qualification, 11m07s for Linux AMD64, 9m57s for Windows AMD64, 16m27s for macOS AMD64, and 8m41s for macOS ARM64. All shared and native jobs passed. The macOS AMD64 lane was the longest. The tag-only artifact job was skipped for this pull-request run. GitHub emitted a non-failing Node.js 20 deprecation annotation for actions/checkout@v4, actions/setup-go@v5, and actions/setup-node@v4.


The later dialog-accessibility follow-up changes focus handling and embedded frontend assets. Its local frontend qualification reports 124 passing tests, zero Svelte/TypeScript warnings, a successful production build, and zero high-severity npm advisories. A new hosted run for this exact head is required.
